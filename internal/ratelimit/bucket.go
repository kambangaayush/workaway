package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/kambangaayush/workaway/config"
	"github.com/redis/go-redis/v9"
)

type TokenBucketLimiter struct {
	rdb        *redis.Client
	refillRate float64 // Tokens added per second
	capacity   int     // Max burst capacity
}

// Lua script guarantees atomic token check-and-deduct inside Redis
var tokenBucketLua = redis.NewScript(`
local key = KEYS[1]
local capacity = tonumber(ARGV[1])
local refill_rate = tonumber(ARGV[2])
local requested = tonumber(ARGV[3])
local now = tonumber(ARGV[4])

local data = redis.call("HMGET", key, "tokens", "last_updated")
local tokens = tonumber(data[1])
local last_updated = tonumber(data[2])

if tokens == nil then
    tokens = capacity
    last_updated = now
else
    local elapsed = math.max(0, now - last_updated)
    tokens = math.min(capacity, tokens + (elapsed * refill_rate))
    last_updated = now
end

if tokens < requested then
    redis.call("HMSET", key, "tokens", tokens, "last_updated", last_updated)
    redis.call("EXPIRE", key, 120)
    return {0, math.floor(tokens)}
end

tokens = tokens - requested
redis.call("HMSET", key, "tokens", tokens, "last_updated", last_updated)
redis.call("EXPIRE", key, 120)
return {1, math.floor(tokens)}
`)

func NewTokenBucketLimiter(rdb *redis.Client, cfg config.RateLimitConfig) *TokenBucketLimiter {
	// Convert Tokens-Per-Minute into Tokens-Per-Second refill rate
	refillPerSec := float64(cfg.TokensPerMinute) / 60.0
	capacity := cfg.BurstTokens
	if capacity <= 0 {
		capacity = cfg.TokensPerMinute
	}

	return &TokenBucketLimiter{
		rdb:        rdb,
		refillRate: refillPerSec,
		capacity:   capacity,
	}
}

// Allow checks if the client has enough tokens in their bucket and deducts them atomically
func (l *TokenBucketLimiter) Allow(ctx context.Context, clientID string, tokensRequested int) (bool, int, error) {
	key := fmt.Sprintf("workaway:ratelimit:%s", clientID)
	now := float64(time.Now().UnixMilli()) / 1000.0

	res, err := tokenBucketLua.Run(
		ctx,
		l.rdb,
		[]string{key},
		l.capacity,
		l.refillRate,
		tokensRequested,
		now,
	).Slice()

	if err != nil {
		return false, 0, fmt.Errorf("rate limit script execution failed: %w", err)
	}

	allowed := res[0].(int64) == 1
	remaining := int(res[1].(int64))
	return allowed, remaining, nil
}
