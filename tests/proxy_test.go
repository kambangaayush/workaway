package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kambangaayush/workaway/config"
	"github.com/kambangaayush/workaway/internal/cache"
	"github.com/kambangaayush/workaway/internal/circuitbreaker"
	"github.com/kambangaayush/workaway/internal/proxy"
)

func TestCircuitBreakerStateTransitions(t *testing.T) {
	cfg := config.CircuitBreakerConfig{
		FailureThreshold:    3,
		RecoveryTimeoutSec:  1, // 1 second recovery for fast testing
		HalfOpenMaxRequests: 2,
	}

	cb := circuitbreaker.NewCircuitBreaker(cfg)

	// 1. Initial state must be CLOSED
	if cb.GetState() != circuitbreaker.StateClosed {
		t.Fatalf("expected initial state CLOSED, got %s", cb.GetState())
	}

	// 2. Record 3 consecutive failures -> must trip to OPEN
	cb.RecordFailure()
	cb.RecordFailure()
	cb.RecordFailure()

	if cb.GetState() != circuitbreaker.StateOpen {
		t.Fatalf("expected state OPEN after 3 failures, got %s", cb.GetState())
	}
	if cb.AllowPrimary() {
		t.Errorf("expected AllowPrimary() to be false while OPEN")
	}

	// 3. Wait for recovery timeout -> must transition to HALF-OPEN
	time.Sleep(1100 * time.Millisecond)
	if !cb.AllowPrimary() {
		t.Errorf("expected AllowPrimary() to be true after recovery timeout")
	}
	if cb.GetState() != circuitbreaker.StateHalfOpen {
		t.Fatalf("expected state HALF-OPEN, got %s", cb.GetState())
	}

	// 4. Record 2 probe successes -> must lock back to CLOSED
	cb.RecordSuccess()
	cb.RecordSuccess()

	if cb.GetState() != circuitbreaker.StateClosed {
		t.Fatalf("expected state CLOSED after 2 half-open successes, got %s", cb.GetState())
	}
}

func TestRouterAutomaticFailoverOn503(t *testing.T) {
	// Failing primary upstream server (returns 503)
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer primarySrv.Close()

	// Healthy fallback upstream server (returns 200)
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"model":"fallback-test","choices":[{"message":{"role":"assistant","content":"OK"}}]}`))
	}))
	defer fallbackSrv.Close()

	providersCfg := config.ProvidersConfig{
		Primary: config.ProviderDetail{
			Name:       "test-primary",
			BaseURL:    primarySrv.URL,
			TimeoutSec: 5,
		},
		Fallback: config.ProviderDetail{
			Name:       "test-fallback",
			BaseURL:    fallbackSrv.URL,
			TimeoutSec: 5,
		},
	}

	cb := circuitbreaker.NewCircuitBreaker(config.CircuitBreakerConfig{
		FailureThreshold:    2,
		RecoveryTimeoutSec:  10,
		HalfOpenMaxRequests: 1,
	})

	router := proxy.NewRouter(providersCfg, cb)
	req := cache.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []cache.Message{{Role: "user", Content: "Ping"}},
	}

	resp, providerUsed, err := router.Route(context.Background(), req)
	if err != nil {
		t.Fatalf("expected failover to succeed, got error: %v", err)
	}
	defer resp.Body.Close()

	if providerUsed != "test-fallback" {
		t.Errorf("expected request to fail over to test-fallback, got %s", providerUsed)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200 from fallback, got %d", resp.StatusCode)
	}
}

func TestRouterAutomaticFailoverOn429(t *testing.T) {
	// Rate-limited primary upstream server (returns 429 Too Many Requests)
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded","type":"rate_limit_error"}}`))
	}))
	defer primarySrv.Close()

	// Healthy fallback upstream server (returns 200)
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"model":"fallback-ollama","choices":[{"message":{"role":"assistant","content":"Served by fallback"}}]}}`))
	}))
	defer fallbackSrv.Close()

	providersCfg := config.ProvidersConfig{
		Primary: config.ProviderDetail{
			Name:       "groq-primary",
			BaseURL:    primarySrv.URL,
			TimeoutSec: 5,
		},
		Fallback: config.ProviderDetail{
			Name:       "ollama-fallback",
			BaseURL:    fallbackSrv.URL,
			TimeoutSec: 5,
		},
	}

	cb := circuitbreaker.NewCircuitBreaker(config.CircuitBreakerConfig{
		FailureThreshold:    2,
		RecoveryTimeoutSec:  10,
		HalfOpenMaxRequests: 1,
	})

	router := proxy.NewRouter(providersCfg, cb)
	req := cache.ChatRequest{
		Model:    "openai/gpt-oss-20b",
		Messages: []cache.Message{{Role: "user", Content: "Test 429 failover"}},
	}

	// First 429 must immediately fail over to fallback while keeping circuit CLOSED (1/2 failures)
	resp1, provider1, err := router.Route(context.Background(), req)
	if err != nil {
		t.Fatalf("expected 429 failover to succeed, got error: %v", err)
	}
	defer resp1.Body.Close()

	if provider1 != "ollama-fallback" {
		t.Errorf("expected failover to ollama-fallback on 429, got %s", provider1)
	}
	if resp1.StatusCode != http.StatusOK {
		t.Errorf("expected status 200 from fallback, got %d", resp1.StatusCode)
	}
	if cb.GetState() != circuitbreaker.StateClosed {
		t.Errorf("expected circuit breaker to remain CLOSED after 1 failure, got %s", cb.GetState())
	}

	// Second consecutive 429 must trip the circuit breaker to OPEN (2/2 failures)
	resp2, provider2, err := router.Route(context.Background(), req)
	if err != nil {
		t.Fatalf("expected second 429 failover to succeed, got error: %v", err)
	}
	defer resp2.Body.Close()

	if provider2 != "ollama-fallback" {
		t.Errorf("expected failover to ollama-fallback, got %s", provider2)
	}
	if cb.GetState() != circuitbreaker.StateOpen {
		t.Errorf("expected circuit breaker to trip OPEN after 2 consecutive 429s, got %s", cb.GetState())
	}
}
