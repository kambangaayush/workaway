package tests

import (
	"testing"

	"github.com/kambangaayush/workaway/internal/cache"
)

func TestDeterministicPromptHashing(t *testing.T) {
	req1 := cache.ChatRequest{
		Model:       "GPT-4o-Mini",
		Temperature: 0.7,
		Stream:      false,
		Messages: []cache.Message{
			{Role: "User", Content: "  What is WorkAway?  "},
		},
	}

	// Identical semantic prompt with different casing, whitespace, and stream flag
	req2 := cache.ChatRequest{
		Model:       "gpt-4o-mini",
		Temperature: 0.7,
		Stream:      true,
		Messages: []cache.Message{
			{Role: "user", Content: "What is WorkAway?"},
		},
	}

	hash1, err := cache.GeneratePromptHash(req1)
	if err != nil {
		t.Fatalf("unexpected error hashing req1: %v", err)
	}

	hash2, err := cache.GeneratePromptHash(req2)
	if err != nil {
		t.Fatalf("unexpected error hashing req2: %v", err)
	}

	if hash1 != hash2 {
		t.Errorf("expected identical SHA-256 hashes for normalized prompts, got %s vs %s", hash1, hash2)
	}
}

func TestDistinctPromptsProduceUniqueHashes(t *testing.T) {
	req1 := cache.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []cache.Message{{Role: "user", Content: "Hello A"}},
	}
	req2 := cache.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []cache.Message{{Role: "user", Content: "Hello B"}},
	}

	hash1, _ := cache.GeneratePromptHash(req1)
	hash2, _ := cache.GeneratePromptHash(req2)

	if hash1 == hash2 {
		t.Errorf("expected distinct hashes for different prompts, both produced %s", hash1)
	}
}

func TestEstimateTokens(t *testing.T) {
	req := cache.ChatRequest{
		Messages: []cache.Message{
			{Role: "user", Content: "Explain reverse proxy load balancing in Go."},
		},
	}

	tokens := cache.EstimateTokens(req)
	if tokens <= 0 {
		t.Errorf("expected positive token estimate, got %d", tokens)
	}
}