package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/kambangaayush/workaway/config"
	"github.com/kambangaayush/workaway/internal/cache"
)

// BuildOpenAIRequest formats a standard /v1/chat/completions HTTP request
func BuildOpenAIRequest(ctx context.Context, provider config.ProviderDetail, chatReq cache.ChatRequest) (*http.Request, error) {
	// Use provider's default model so failover between different providers works automatically
	if provider.DefaultModel != "" {
		chatReq.Model = provider.DefaultModel
	}

	bodyBytes, err := json.Marshal(chatReq)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal openai payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.BaseURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create upstream request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+provider.APIKey)
	if chatReq.Stream {
		req.Header.Set("Accept", "text/event-stream")
	}

	return req, nil
}
