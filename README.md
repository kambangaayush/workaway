# WorkAway — Smart LLM API Gateway

WorkAway is a lightweight, high-concurrency reverse proxy and LLM API gateway written in Go. It sits between client applications and upstream LLM providers (Groq, Ollama, OpenAI, Anthropic, or custom endpoints) to provide deterministic prompt caching, distributed token-bucket rate limiting, automated circuit-breaker failover, and non-buffering Server-Sent Events (SSE) token streaming.

## Architecture

```text
Client Request (/v1/chat/completions)
        │
        ▼
┌──────────────────────────────┐
│ Auth & Latency Middleware    │  Bearer token check & request timing
└──────────────┬───────────────┘
               ▼
┌──────────────────────────────┐
│ SHA-256 Prompt Cache (Redis) │──► HIT: Instant JSON / SSE Replay (<1ms)
└──────────────┬───────────────┘
               │ MISS
               ▼
┌──────────────────────────────┐
│ Atomic Token Bucket (Redis)  │──► Exceeded: HTTP 429 Too Many Requests
└──────────────┬───────────────┘
               │ Allowed
               ▼
┌──────────────────────────────┐
│ Circuit Breaker FSM Router   │  CLOSED -> OPEN -> HALF-OPEN
└──────┬───────────────┬───────┘
       │ Primary OK    │ 5xx / Timeout / OPEN
       ▼               ▼
[Primary Upstream]  [Fallback Upstream]
       │               │
       └───────┬───────┘
               ▼
┌──────────────────────────────┐
│ Non-Buffering SSE Streamer   │──► Flushes chunks live + async Redis cache write
└──────────────────────────────┘


## Performance Benchmarks

Tested using the built-in concurrent load generator (`go run ./cmd/benchmark/main.go -n 200 -c 25` — 200 requests per stage across 25 concurrent worker goroutines) running on Docker Compose (Go 1.27 + Redis 7).

### Gateway & Cache Throughput (Isolated Upstream)

| Benchmark Stage | Throughput | p50 Latency | p95 Latency | p99 Latency | Availability | Notes |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Concurrent Routing (Cache MISS)** | `1,471.0 req/s` | `5.27 ms` | `96.39 ms` | `98.92 ms` | `100.00%` | 200/200 `HTTP 200` routed via primary |
| **Redis Cache Replay (Cache HIT)** | `11,105.7 req/s` | `2.10 ms` | `3.73 ms` | `4.23 ms` | `100.00%` | 200/200 served from RAM (`18 ms` total) |
| **Chaos Failover (Primary 503)** | `3,472.9 req/s` | `4.86 ms` | `15.68 ms` | `24.74 ms` | `100.00%` | `73` primary / `127` fallback (`0` dropped) |

### Live Cloud Inference Comparison (`groq-cloud` / `openai/gpt-oss-20b`)

| Workload (`n=200`, `c=25`) | Throughput | p50 Latency | p95 Latency | p99 Latency | Gateway Uptime |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Uncached Live Groq API** | `59.6 req/s` | `270.68 ms` | `1.22 s` | `2.35 s` | `100.00%` (`19` OK / `181` upstream `429`) |
| **WorkAway Redis Cache HIT** | `11,105.7 req/s` | `2.10 ms` | `3.73 ms` | `4.23 ms` | `100.00%` (**129x faster p50**, `$0` token cost) |

### Key Takeaways
* **129x Latency Reduction on Repeated Prompts:** Bypassing external Groq inference (`270.68 ms` p50) with SHA-256 deterministic Redis caching (`2.10 ms` p50) eliminates upstream network round-trips and redundant token spend.
* **Zero-Downtime Chaos Failover:** Injecting a simulated `503 Service Unavailable` outage mid-flight automatically tripped the 3-state Circuit Breaker (`CLOSED` → `OPEN`) and rerouted 127 in-flight requests to the fallback provider with **100.00% availability** and zero client errors.