package proxy

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"strings"
)

// StreamSSE pipes Server-Sent Events from the upstream response directly to the client
// without buffering the entire payload, returning the accumulated raw stream for caching.
func StreamSSE(w http.ResponseWriter, resp *http.Response) (string, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported by response writer", http.StatusInternalServerError)
		return "", nil
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(resp.StatusCode)

	var accumulated bytes.Buffer
	reader := bufio.NewReader(resp.Body)

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			_, _ = w.Write(line)
			flusher.Flush()
			accumulated.Write(line)
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return accumulated.String(), err
		}
	}

	return accumulated.String(), nil
}

// ReplayCachedSSE streams a previously cached SSE response back to the client
func ReplayCachedSSE(w http.ResponseWriter, cachedBody string) {
	flusher, ok := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	for _, line := range strings.SplitAfter(cachedBody, "\n") {
		if line == "" {
			continue
		}
		_, _ = w.Write([]byte(line))
		if ok {
			flusher.Flush()
		}
	}
}

// CopyStandardResponse reads a standard non-streaming JSON response, writes it to the client,
// and returns the body string so it can be cached in Redis.
func CopyStandardResponse(w http.ResponseWriter, resp *http.Response) (string, error) {
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(bodyBytes)

	return string(bodyBytes), nil
}
