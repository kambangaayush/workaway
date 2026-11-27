# WorkAway — Smart LLM API Gateway

WorkAway is a lightweight, high-concurrency reverse proxy and LLM API gateway written in Go. It sits between client applications and upstream LLM providers (Groq, Ollama, OpenAI, Anthropic, or custom endpoints) behind a single OpenAI-compatible `/v1/chat/completions` endpoint to provide deterministic prompt caching, distributed token-bucket rate limiting, automated circuit-breaker failover, and non-buffering Server-Sent Events (SSE) token streaming.

## Key Features
- **Deterministic SHA-256 Prompt Caching:** Normalizes request payloads into canonical keys stored in Redis for sub-5ms cache replays.
- **Atomic Token-Bucket Rate Limiting:** Enforces per-client Tokens-Per-Minute (TPM) quotas using an embedded Redis Lua script to eliminate concurrency race conditions.
- **3-State Circuit Breaker FSM:** Automatically fails over from cloud primary (`groq-cloud`) to local fallback (`ollama-llama`) on network errors, `HTTP 5xx`, and `HTTP 429` rate limits (`CLOSED` → `OPEN` → `HALF-OPEN`).
- **Non-Buffering SSE Streaming:** Flushes live `text/event-stream` token chunks via `http.Flusher` while asynchronously persisting completed responses to Redis.
- **One-Command Containerized Stack:** Multi-stage Alpine Docker build orchestrated with Redis 7 via Docker Compose.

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
│ SHA-256 Prompt Cache (Redis) │──► HIT: Instant JSON / SSE Replay (~2.1ms)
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
       │ Primary OK    │ 429 / 5xx / Timeout / OPEN
       ▼               ▼
[Primary Upstream]  [Fallback Upstream]
       │               │
       └───────┬───────┘
               ▼
┌──────────────────────────────┐
│ Non-Buffering SSE Streamer   │──► Flushes chunks live + async Redis cache write
└──────────────────────────────┘
```

## Repository Structure

```text
workaway/
├── build/
│   ├── Dockerfile              # Multi-stage Go 1.27 -> Alpine 3.20 image
│   └── docker-compose.yml      # Gateway + Redis 7 orchestration (workaway-net)
├── cmd/
│   ├── workaway/               # Gateway entrypoint & local :9090 mock server
│   └── benchmark/              # Concurrent load & chaos failover generator
├── config/
│   └── config.yaml             # Server, Redis, rate limit, breaker & provider config
├── internal/
│   ├── api/                    # HTTP handlers & auth/latency middleware
│   ├── cache/                  # SHA-256 prompt normalization & Redis client
│   ├── circuitbreaker/         # Thread-safe 3-state FSM implementation
│   ├── providers/              # Multi-provider request/header adapters
│   ├── proxy/                  # Failover router & non-buffering SSE streamer
│   └── ratelimit/              # Embedded Redis Lua token-bucket limiter
└── tests/                      # Unit tests (hashing, FSM, 503 & 429 failover)
```

## Prerequisites
- **Docker Desktop** (or Docker Engine + Docker Compose v2)
- **Go 1.27+** (for running unit tests and the benchmark CLI)
- *(Optional, for live hybrid mode)* A free **Groq API key** and **Ollama** installed locally with `ollama pull llama3.2:1b`

## Quickstart & Reproduction

### 1. Clone the Repository

```bash
git clone [https://github.com/zannenmugen/workaway.git](https://github.com/zannenmugen/workaway.git)
cd workaway
```

### 2. Choose Your Mode

#### Option A: Zero-Key Local Reproduction (Recommended for Testing & Benchmarks)
No external API keys or Ollama installation required. WorkAway includes a built-in local mock upstream on port `:9090` with a chaos outage switch.

1. Open `config/config.yaml`, comment out the `groq-cloud` / `ollama-llama` `providers:` block, and uncomment the local `:9090` mock `providers:` block.
2. Boot the stack:
   ```bash
   docker compose -f build/docker-compose.yml up -d --build
   ```

#### Option B: Live Hybrid Cloud + Local Mode (Groq Primary → Ollama Fallback)
1. Ensure Ollama is running on your host with the fallback model pulled:
   ```bash
   ollama pull llama3.2:1b
   ```
2. Keep the `groq-cloud` + `ollama-llama` block active in `config/config.yaml` (using `http://host.docker.internal:11434/v1/chat/completions` when running inside Docker, or `localhost:11434` when running locally with `go run`).
3. Export your Groq API key and start the stack:

   **macOS / Linux (Bash/Zsh):**
   ```bash
   export PRIMARY_API_KEY="gsk_your_actual_groq_key"
   docker compose -f build/docker-compose.yml up -d --build
   ```

   **Windows (PowerShell):**
   ```powershell
   $env:PRIMARY_API_KEY="gsk_your_actual_groq_key"
   docker compose -f build/docker-compose.yml up -d --build
   ```

   *(Alternatively, copy `build/.env.example` to `build/.env` and set `PRIMARY_API_KEY` there so Docker Compose loads it automatically.)*

## Testing Live Requests

### 1. Verify Deterministic Caching (`MISS` → `HIT`)
Run the same request twice and inspect the `X-Workaway-Cache` response header.

**macOS / Linux:**
```bash
curl -i -X POST http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer dev-workaway-key-123" \
  -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-oss-20b","messages":[{"role":"user","content":"Define a reverse proxy in 8 words."}]}'
```

**Windows (PowerShell):**
```powershell
'{"model":"openai/gpt-oss-20b","messages":[{"role":"user","content":"Define a reverse proxy in 8 words."}]}' | curl.exe -i -X POST "http://localhost:8080/v1/chat/completions" -H "Authorization: Bearer dev-workaway-key-123" -H "Content-Type: application/json" --data-binary "@-"
```

- **First request:** `X-Workaway-Cache: MISS`, `X-Workaway-Circuit-State: CLOSED`, `X-Ratelimit-Remaining-Tokens` decrements.
- **Second request:** `X-Workaway-Cache: HIT` — replayed immediately from Redis without hitting the upstream provider or deducting tokens.

### 2. Verify Non-Buffering SSE Streaming

**macOS / Linux:**
```bash
curl -i -N -X POST http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer dev-workaway-key-123" \
  -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-oss-20b","stream":true,"messages":[{"role":"user","content":"Count from 1 to 5."}]}'
```

**Windows (PowerShell):**
```powershell
'{"model":"openai/gpt-oss-20b","stream":true,"messages":[{"role":"user","content":"Count from 1 to 5."}]}' | curl.exe -i -N -X POST "http://localhost:8080/v1/chat/completions" -H "Authorization: Bearer dev-workaway-key-123" -H "Content-Type: application/json" --data-binary "@-"
```

## Running Automated Unit Tests

Unit tests use Go's `httptest` package and run standalone without Docker, Redis, or external API keys:

```bash
go test -v ./tests/...
```

Verifies:
- Deterministic SHA-256 prompt hashing & collision separation (`TestDeterministicPromptHashing`, `TestDistinctPromptsProduceUniqueHashes`)
- Prompt token estimation (`TestEstimateTokens`)
- Full 3-state Circuit Breaker lifecycle (`TestCircuitBreakerStateTransitions`)
- Automatic failover on upstream `HTTP 503` and `HTTP 429` (`TestRouterAutomaticFailoverOn503`, `TestRouterAutomaticFailoverOn429`)

## Performance Benchmarks

Reproduce the full 3-stage concurrent load & chaos failover benchmark (make sure **Option A** local `:9090` mock mode is active in `config/config.yaml` with `burst_tokens: 50000`):

```bash
go run ./cmd/benchmark/main.go -n 200 -c 25
```

Tested with 200 requests per stage across 25 concurrent worker goroutines running on Docker Compose (Go 1.27 + Redis 7).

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
- **129x Latency Reduction on Repeated Prompts:** Bypassing external Groq inference (`270.68 ms` p50) with SHA-256 deterministic Redis caching (`2.10 ms` p50) eliminates upstream network round-trips and redundant token spend.
- **Zero-Downtime Chaos Failover:** Injecting a simulated `503 Service Unavailable` outage mid-flight automatically tripped the 3-state Circuit Breaker (`CLOSED` → `OPEN`) and rerouted 127 in-flight requests to the fallback provider with **100.00% availability** and zero client errors.

## Environment Variables & Cleanup

| Variable | Default | Description |
| :--- | :--- | :--- |
| `PRIMARY_API_KEY` | `mock-primary-key` | Upstream API key for the primary provider (e.g., Groq `gsk_...`) |
| `FALLBACK_API_KEY` | `mock-fallback-key` | Upstream API key for fallback (not required for local Ollama) |
| `GATEWAY_CLIENT_KEY` | `dev-workaway-key-123` | Bearer token required from clients hitting `/v1/chat/completions` |
| `REDIS_ADDR` | `redis:6379` | Redis address inside Docker (`localhost:6379` for local `go run`) |

To stop and remove running containers:

```bash
docker compose -f build/docker-compose.yml down
```
