package proxy

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/kambangaayush/workaway/config"
	"github.com/kambangaayush/workaway/internal/cache"
	"github.com/kambangaayush/workaway/internal/circuitbreaker"
	"github.com/kambangaayush/workaway/internal/providers"
)

type Router struct {
	primaryCfg  config.ProviderDetail
	fallbackCfg config.ProviderDetail
	cb          *circuitbreaker.CircuitBreaker
	httpClient  *http.Client
}

func NewRouter(cfg config.ProvidersConfig, cb *circuitbreaker.CircuitBreaker) *Router {
	return &Router{
		primaryCfg:  cfg.Primary,
		fallbackCfg: cfg.Fallback,
		cb:          cb,
		httpClient:  &http.Client{},
	}
}

// Route executes the upstream LLM call with automatic circuit-breaker failover.
// Returns the upstream *http.Response, the name of the provider used, and any error.
func (r *Router) Route(ctx context.Context, chatReq cache.ChatRequest) (*http.Response, string, error) {
	if r.cb.AllowPrimary() {
		resp, err := r.callPrimary(ctx, chatReq)
		if isPrimaryHealthy(resp, err) {
			r.cb.RecordSuccess()
			return resp, r.primaryCfg.Name, nil
		}

		// Close failed primary body if present before failing over
		if resp != nil {
			_ = resp.Body.Close()
			log.Printf("[Router] Primary (%s) returned HTTP %d. Failing over to %s",
				r.primaryCfg.Name, resp.StatusCode, r.fallbackCfg.Name)
		} else {
			log.Printf("[Router] Primary (%s) error: %v. Failing over to %s",
				r.primaryCfg.Name, err, r.fallbackCfg.Name)
		}

		r.cb.RecordFailure()
	} else {
		log.Printf("[Router] Circuit is OPEN. Routing directly to fallback (%s)", r.fallbackCfg.Name)
	}

	// Execute Fallback Provider
	resp, err := r.callFallback(ctx, chatReq)
	if err != nil {
		return nil, r.fallbackCfg.Name, fmt.Errorf("both primary and fallback providers failed: %w", err)
	}

	return resp, r.fallbackCfg.Name, nil
}

// isPrimaryHealthy treats network errors, 5xx server errors, and HTTP 429 rate limits as failover triggers.
func isPrimaryHealthy(resp *http.Response, err error) bool {
	if err != nil || resp == nil {
		return false
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return false
	}
	return true
}

func (r *Router) callPrimary(ctx context.Context, chatReq cache.ChatRequest) (*http.Response, error) {
	timeout := time.Duration(r.primaryCfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	req, err := providers.BuildOpenAIRequest(reqCtx, r.primaryCfg, chatReq)
	if err != nil {
		cancel()
		return nil, err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	return resp, nil
}

func (r *Router) callFallback(ctx context.Context, chatReq cache.ChatRequest) (*http.Response, error) {
	timeout := time.Duration(r.fallbackCfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	req, err := providers.BuildFallbackRequest(reqCtx, r.fallbackCfg, chatReq)
	if err != nil {
		cancel()
		return nil, err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	return resp, nil
}
