package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/kambangaayush/workaway/internal/cache"
	"github.com/kambangaayush/workaway/internal/circuitbreaker"
	"github.com/kambangaayush/workaway/internal/proxy"
	"github.com/kambangaayush/workaway/internal/ratelimit"
)

type GatewayHandler struct {
	cache   *cache.RedisClient
	limiter *ratelimit.TokenBucketLimiter
	cb      *circuitbreaker.CircuitBreaker
	router  *proxy.Router
}

func NewGatewayHandler(
	c *cache.RedisClient,
	l *ratelimit.TokenBucketLimiter,
	cb *circuitbreaker.CircuitBreaker,
	r *proxy.Router,
) *GatewayHandler {
	return &GatewayHandler{
		cache:   c,
		limiter: l,
		cb:      cb,
		router:  r,
	}
}

func (h *GatewayHandler) HandleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	var chatReq cache.ChatRequest
	if err := json.NewDecoder(r.Body).Decode(&chatReq); err != nil {
		http.Error(w, `{"error":"invalid JSON payload"}`, http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	// 1. Check SHA-256 Deterministic Prompt Cache first
	cacheKey, err := cache.GeneratePromptHash(chatReq)
	if err == nil {
		if cachedVal, err := h.cache.Get(ctx, cacheKey); err == nil && cachedVal != "" {
			log.Printf("[Cache] HIT for key %s", cacheKey[:28])
			w.Header().Set("X-WorkAway-Cache", "HIT")
			w.Header().Set("X-WorkAway-Circuit-State", string(h.cb.GetState()))

			if chatReq.Stream {
				proxy.ReplayCachedSSE(w, cachedVal)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(cachedVal))
			return
		}
	}

	// 2. Enforce Token-Bucket Rate Limiting on Cache Miss
	estimatedTokens := cache.EstimateTokens(chatReq)
	clientID := r.RemoteAddr
	if apiKey := r.Header.Get("Authorization"); apiKey != "" {
		clientID = apiKey
	}

	allowed, remaining, err := h.limiter.Allow(ctx, clientID, estimatedTokens)
	if err != nil {
		log.Printf("[RateLimit] Redis error (failing open): %v", err)
	} else {
		w.Header().Set("X-RateLimit-Remaining-Tokens", strconv.Itoa(remaining))
		if !allowed {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(fmt.Sprintf(
				`{"error":"rate limit exceeded: requested %d tokens, %d remaining in bucket"}`,
				estimatedTokens, remaining,
			)))
			return
		}
	}

	// 3. Forward Request via Circuit-Breaker Router
	resp, providerUsed, err := h.router.Route(ctx, chatReq)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"upstream failure: %s"}`, err.Error()), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	w.Header().Set("X-WorkAway-Cache", "MISS")
	w.Header().Set("X-WorkAway-Provider", providerUsed)
	w.Header().Set("X-WorkAway-Circuit-State", string(h.cb.GetState()))

	// 4. Stream SSE or Return Standard JSON & Cache Successful Responses
	var rawResponse string
	if chatReq.Stream {
		rawResponse, err = proxy.StreamSSE(w, resp)
	} else {
		rawResponse, err = proxy.CopyStandardResponse(w, resp)
	}

	if err == nil && resp.StatusCode == http.StatusOK && rawResponse != "" && cacheKey != "" {
		go func(k, v string) {
			bgCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = h.cache.Set(bgCtx, k, v)
		}(cacheKey, rawResponse)
	}
}

func (h *GatewayHandler) HandleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(fmt.Sprintf(`{"status":"ok","circuit_breaker":%q}`, h.cb.GetState())))
}
