package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type benchRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type stageResult struct {
	name          string
	totalReqs     int
	totalDuration time.Duration
	latencies     []time.Duration
	status200     int64
	status429     int64
	errors        int64
	cacheHits     int64
	cacheMisses   int64
	providers     map[string]int
}

func main() {
	gatewayURL := flag.String("url", "http://localhost:8080/v1/chat/completions", "WorkAway chat completions endpoint")
	mockToggleURL := flag.String("mock", "http://localhost:9090/mock/toggle-fail", "Mock primary outage toggle endpoint")
	apiKey := flag.String("key", "dev-workaway-key-123", "Gateway Bearer API key")
	totalReqs := flag.Int("n", 200, "Total requests per benchmark stage")
	concurrency := flag.Int("c", 25, "Number of concurrent worker goroutines")
	runFailover := flag.Bool("failover", true, "Run Stage 3 chaos failover test against local mock upstream")
	flag.Parse()

	// Pooled HTTP client prevents socket/port exhaustion under high concurrency
	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        200,
			MaxIdleConnsPerHost: 200,
			IdleConnTimeout:     30 * time.Second,
		},
	}

	fmt.Printf("=== WorkAway Load & Failover Benchmark ===\n")
	fmt.Printf("Target: %s | Requests/Stage: %d | Concurrency: %d\n\n", *gatewayURL, *totalReqs, *concurrency)

	// Stage 1: Concurrent Cache MISS Routing
	missRes := runStage(client, *gatewayURL, *apiKey, "Stage 1: Concurrent Routing (Cache MISS)", *totalReqs, *concurrency, func(id int) string {
		return fmt.Sprintf("Benchmark unique routing prompt #%d-%d", time.Now().UnixNano(), id)
	}, nil)
	printReport(missRes)

	// Stage 2: Concurrent Cache HIT Speed
	sharedPrompt := fmt.Sprintf("Benchmark deterministic cache hit prompt #%d", time.Now().UnixNano())
	// Send 1 warm-up request and wait briefly for async Redis SET to complete
	_, _, _, _ = sendPrompt(client, *gatewayURL, *apiKey, sharedPrompt)
	time.Sleep(100 * time.Millisecond)

	hitRes := runStage(client, *gatewayURL, *apiKey, "Stage 2: Redis Cache Replay (Cache HIT)", *totalReqs, *concurrency, func(id int) string {
		return sharedPrompt
	}, nil)
	printReport(hitRes)

	if missRes.status200 > 0 && hitRes.status200 > 0 {
		missP50 := percentile(missRes.latencies, 0.50)
		hitP50 := percentile(hitRes.latencies, 0.50)
		if hitP50 > 0 {
			fmt.Printf(">> Cache Speedup (p50): %.1fx faster (%v -> %v)\n\n",
				float64(missP50)/float64(hitP50), missP50.Round(time.Microsecond), hitP50.Round(time.Microsecond))
		}
	}

	// Stage 3: Live Chaos Failover Uptime Test
	if *runFailover {
		var outageTriggered atomic.Bool
		var outageRecovered atomic.Bool

		failoverRes := runStage(client, *gatewayURL, *apiKey, "Stage 3: Chaos Failover Uptime (Primary 503 -> Fallback)", *totalReqs, *concurrency, func(id int) string {
			return fmt.Sprintf("Failover chaos test prompt #%d-%d", time.Now().UnixNano(), id)
		}, func(completed int) {
			// Trip primary outage at 20% progress
			if completed >= *totalReqs/5 && !outageTriggered.Swap(true) {
				toggleMockOutage(client, *mockToggleURL, "INJECTING 503 OUTAGE")
			}
			// Restore primary health at 75% progress
			if completed >= (*totalReqs*3)/4 && !outageRecovered.Swap(true) {
				toggleMockOutage(client, *mockToggleURL, "RESTORING PRIMARY HEALTH")
			}
		})
		printReport(failoverRes)
	}
}

func runStage(
	client *http.Client,
	url string,
	apiKey string,
	name string,
	total int,
	workers int,
	promptFn func(id int) string,
	onProgress func(completed int),
) stageResult {
	res := stageResult{
		name:      name,
		totalReqs: total,
		latencies: make([]time.Duration, total),
		providers: make(map[string]int),
	}

	var mu sync.Mutex
	var nextID atomic.Int64
	var completed atomic.Int64
	var wg sync.WaitGroup

	startStage := time.Now()

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				id := int(nextID.Add(1) - 1)
				if id >= total {
					return
				}

				reqStart := time.Now()
				status, cacheHdr, providerHdr, err := sendPrompt(client, url, apiKey, promptFn(id))
				elapsed := time.Since(reqStart)

				res.latencies[id] = elapsed

				if err != nil || status >= 500 {
					atomic.AddInt64(&res.errors, 1)
				} else if status == http.StatusTooManyRequests {
					atomic.AddInt64(&res.status429, 1)
				} else if status == http.StatusOK {
					atomic.AddInt64(&res.status200, 1)
				}

				if cacheHdr == "HIT" {
					atomic.AddInt64(&res.cacheHits, 1)
				} else if cacheHdr == "MISS" {
					atomic.AddInt64(&res.cacheMisses, 1)
				}

				if providerHdr != "" {
					mu.Lock()
					res.providers[providerHdr]++
					mu.Unlock()
				}

				done := int(completed.Add(1))
				if onProgress != nil {
					onProgress(done)
				}
			}
		}()
	}

	wg.Wait()
	res.totalDuration = time.Since(startStage)
	return res
}

func sendPrompt(client *http.Client, url, apiKey, prompt string) (int, string, string, error) {
	payload, _ := json.Marshal(benchRequest{
		Model:    "gpt-4o-mini",
		Messages: []chatMessage{{Role: "user", Content: prompt}},
	})

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return 0, "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return 0, "", "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.StatusCode, resp.Header.Get("X-Workaway-Cache"), resp.Header.Get("X-Workaway-Provider"), nil
}

func toggleMockOutage(client *http.Client, toggleURL, label string) {
	req, err := http.NewRequest(http.MethodPost, toggleURL, nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		fmt.Printf("   [Chaos Event] %s\n", label)
	}
}

func printReport(r stageResult) {
	sort.Slice(r.latencies, func(i, j int) bool {
		return r.latencies[i] < r.latencies[j]
	})

	var sum time.Duration
	for _, d := range r.latencies {
		sum += d
	}
	avg := sum / time.Duration(len(r.latencies))
	rps := float64(r.totalReqs) / r.totalDuration.Seconds()
	uptime := (float64(r.status200+r.status429) / float64(r.totalReqs)) * 100.0

	fmt.Printf("--- %s ---\n", r.name)
	fmt.Printf("Throughput:   %.1f req/sec (Total: %v)\n", rps, r.totalDuration.Round(time.Millisecond))
	fmt.Printf("Status Codes: 200 OK: %d | 429 Rate-Limited: %d | 5xx/Err: %d\n", r.status200, r.status429, r.errors)
	fmt.Printf("Availability: %.2f%% uptime\n", uptime)
	fmt.Printf("Cache Stats:  HIT: %d | MISS: %d\n", r.cacheHits, r.cacheMisses)
	fmt.Printf("Latency:      p50: %v | p95: %v | p99: %v | avg: %v\n",
		percentile(r.latencies, 0.50).Round(time.Microsecond),
		percentile(r.latencies, 0.95).Round(time.Microsecond),
		percentile(r.latencies, 0.99).Round(time.Microsecond),
		avg.Round(time.Microsecond),
	)
	if len(r.providers) > 0 {
		fmt.Printf("Routing Split: %v\n", r.providers)
	}
	fmt.Println()
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}
