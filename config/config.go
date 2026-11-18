
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server         ServerConfig         `yaml:"server"`
	Redis          RedisConfig          `yaml:"redis"`
	RateLimit      RateLimitConfig      `yaml:"ratelimit"`
	CircuitBreaker CircuitBreakerConfig `yaml:"circuit_breaker"`
	Providers      ProvidersConfig      `yaml:"providers"`
	GatewayAPIKey  string               `yaml:"-"`
}

type ServerConfig struct {
	Port            string `yaml:"port"`
	ReadTimeoutSec  int    `yaml:"read_timeout_sec"`
	WriteTimeoutSec int    `yaml:"write_timeout_sec"`
}

type RedisConfig struct {
	Address         string `yaml:"address"`
	Password        string `yaml:"password"`
	DB              int    `yaml:"db"`
	CacheTTLSeconds int    `yaml:"cache_ttl_seconds"`
}

type RateLimitConfig struct {
	RequestsPerMinute int `yaml:"requests_per_minute"`
	TokensPerMinute   int `yaml:"tokens_per_minute"`
	BurstTokens       int `yaml:"burst_tokens"`
}

type CircuitBreakerConfig struct {
	FailureThreshold    int `yaml:"failure_threshold"`
	RecoveryTimeoutSec  int `yaml:"recovery_timeout_sec"`
	HalfOpenMaxRequests int `yaml:"half_open_max_requests"`
}

type ProviderDetail struct {
	Name         string `yaml:"name"`
	BaseURL      string `yaml:"base_url"`
	DefaultModel string `yaml:"default_model"`
	TimeoutSec   int    `yaml:"timeout_sec"`
	APIKey       string `yaml:"-"`
}

type ProvidersConfig struct {
	Primary  ProviderDetail `yaml:"primary"`
	Fallback ProviderDetail `yaml:"fallback"`
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse yaml: %w", err)
	}

	// Inject API keys from environment variables (or fallback to mock mode)
	cfg.Providers.Primary.APIKey = os.Getenv("PRIMARY_API_KEY")
	if cfg.Providers.Primary.APIKey == "" {
		cfg.Providers.Primary.APIKey = "mock-primary-key"
	}

	cfg.Providers.Fallback.APIKey = os.Getenv("FALLBACK_API_KEY")
	if cfg.Providers.Fallback.APIKey == "" {
		cfg.Providers.Fallback.APIKey = "mock-fallback-key"
	}

	cfg.GatewayAPIKey = os.Getenv("GATEWAY_CLIENT_KEY")
	if cfg.GatewayAPIKey == "" {
		cfg.GatewayAPIKey = "dev-workaway-key-123"
	}

	if redisAddr := os.Getenv("REDIS_ADDRESS"); redisAddr != "" {
		cfg.Redis.Address = redisAddr
	}

	return &cfg, nil
}

func (r *RedisConfig) CacheTTL() time.Duration {
	return time.Duration(r.CacheTTLSeconds) * time.Second
}

func (c *CircuitBreakerConfig) RecoveryTimeout() time.Duration {
	return time.Duration(c.RecoveryTimeoutSec) * time.Second
}
