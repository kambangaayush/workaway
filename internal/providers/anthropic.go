package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/kambangaayush/workaway/config"
	"github.com/kambangaayush/workaway/internal/cache"
)

type anthropicRequest struct {
	Model     string          `json:"model"`
	MaxTokens int             `json:"max_tokens"`
	Messages  []cache.Message `json:"messages"`
	Stream    bool            `json:"stream,omitempty"`
}

// BuildFallbackRequest formats the request for either native Anthropic or an OpenAI-compatible fallback (OpenRouter/Ollama)
func BuildFallbackRequest(ctx context.Context, provider config.ProviderDetail, chatReq cache.ChatRequest) (*http.Request, error) {
	// If the fallback provider is OpenRouter, Ollama, or Mock, use standard OpenAI schema
	if strings.ToLower(provider.Name) != "anthropic" {
		return BuildOpenAIRequest(ctx, provider, chatReq)
	}

	model := provider.DefaultModel
	if model == "" {
		model = "claude-3-haiku-20240307"
	}

	anthPayload := anthropicRequest{
		Model:     model,
		MaxTokens: 1024,
		Messages:  chatReq.Messages,
		Stream:    chatReq.Stream,
	}

	bodyBytes, err := json.Marshal(anthPayload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal anthropic payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.BaseURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create anthropic request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", provider.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	if chatReq.Stream {
		req.Header.Set("Accept", "text/event-stream")
	}

	return req, nil
}
