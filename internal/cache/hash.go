package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest represents the unified incoming OpenAI-compatible payload
type ChatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature,omitempty"`
	Stream      bool      `json:"stream,omitempty"`
}

// canonicalPayload strips out non-deterministic fields (like stream flags) before hashing
type canonicalPayload struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
}

// GeneratePromptHash produces a deterministic SHA-256 Redis key for a given prompt payload
func GeneratePromptHash(req ChatRequest) (string, error) {
	normalizedMsgs := make([]Message, len(req.Messages))
	for i, m := range req.Messages {
		normalizedMsgs[i] = Message{
			Role:    strings.TrimSpace(strings.ToLower(m.Role)),
			Content: strings.TrimSpace(m.Content),
		}
	}

	canonical := canonicalPayload{
		Model:       strings.TrimSpace(strings.ToLower(req.Model)),
		Messages:    normalizedMsgs,
		Temperature: req.Temperature,
	}

	rawBytes, err := json.Marshal(canonical)
	if err != nil {
		return "", fmt.Errorf("failed to marshal canonical payload: %w", err)
	}

	hash := sha256.Sum256(rawBytes)
	return "workaway:cache:" + hex.EncodeToString(hash[:]), nil
}

// EstimateTokens approximates token count (~4 characters per token for English/code)
func EstimateTokens(req ChatRequest) int {
	totalChars := 0
	for _, m := range req.Messages {
		totalChars += len(m.Content) + len(m.Role)
	}
	estimated := totalChars / 4
	if estimated < 1 {
		return 1
	}
	return estimated
}
