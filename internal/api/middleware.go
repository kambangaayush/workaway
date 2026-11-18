package api

import (
	"log"
	"net/http"
	"strings"
	"time"
)

// AuthAndLoggingMiddleware enforces Bearer token auth and logs request latency
func AuthAndLoggingMiddleware(expectedKey string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		authHeader := r.Header.Get("Authorization")
		token := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer"))

		if expectedKey != "" && token != expectedKey {
			http.Error(w, `{"error":"unauthorized: invalid gateway API key"}`, http.StatusUnauthorized)
			return
		}

		next(w, r)

		log.Printf("[Gateway] %s %s completed in %v", r.Method, r.URL.Path, time.Since(start))
	}
}
