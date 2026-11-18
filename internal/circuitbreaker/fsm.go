package circuitbreaker

import (
	"log"
	"sync"
	"time"

	"github.com/kambangaayush/workaway/config"
)

type State string

const (
	StateClosed   State = "CLOSED"
	StateOpen     State = "OPEN"
	StateHalfOpen State = "HALF-OPEN"
)

type CircuitBreaker struct {
	mu                  sync.Mutex
	state               State
	failures            int
	halfOpenSuccesses   int
	lastFailureTime     time.Time
	failureThreshold    int
	recoveryTimeout     time.Duration
	halfOpenMaxRequests int
}

func NewCircuitBreaker(cfg config.CircuitBreakerConfig) *CircuitBreaker {
	return &CircuitBreaker{
		state:               StateClosed,
		failureThreshold:    cfg.FailureThreshold,
		recoveryTimeout:     cfg.RecoveryTimeout(),
		halfOpenMaxRequests: cfg.HalfOpenMaxRequests,
	}
}

// AllowPrimary checks whether the primary upstream provider should be tried.
// Returns false when the circuit is OPEN, signaling immediate failover.
func (cb *CircuitBreaker) AllowPrimary() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	switch cb.state {
	case StateClosed:
		return true
	case StateOpen:
		if time.Since(cb.lastFailureTime) >= cb.recoveryTimeout {
			log.Printf("[CircuitBreaker] Recovery timeout elapsed. Transitioning OPEN -> HALF-OPEN")
			cb.state = StateHalfOpen
			cb.halfOpenSuccesses = 0
			return true
		}
		return false
	case StateHalfOpen:
		return true
	default:
		return true
	}
}

// RecordSuccess resets failure counters or closes the circuit from HALF-OPEN.
func (cb *CircuitBreaker) RecordSuccess() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if cb.state == StateHalfOpen {
		cb.halfOpenSuccesses++
		if cb.halfOpenSuccesses >= cb.halfOpenMaxRequests {
			log.Printf("[CircuitBreaker] Probe succeeded (%d/%d). Transitioning HALF-OPEN -> CLOSED",
				cb.halfOpenSuccesses, cb.halfOpenMaxRequests)
			cb.state = StateClosed
			cb.failures = 0
			cb.halfOpenSuccesses = 0
		}
		return
	}

	cb.failures = 0
}

// RecordFailure increments the failure count and trips the breaker to OPEN when threshold is reached.
func (cb *CircuitBreaker) RecordFailure() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	cb.failures++
	cb.lastFailureTime = time.Now()

	if cb.state == StateHalfOpen {
		log.Printf("[CircuitBreaker] Probe failed in HALF-OPEN. Tripping back to OPEN")
		cb.state = StateOpen
		return
	}

	if cb.state == StateClosed && cb.failures >= cb.failureThreshold {
		log.Printf("[CircuitBreaker] Failure threshold reached (%d/%d). Tripping CLOSED -> OPEN",
			cb.failures, cb.failureThreshold)
		cb.state = StateOpen
	}
}

// GetState returns the current FSM state for headers and telemetry.
func (cb *CircuitBreaker) GetState() State {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.state
}
