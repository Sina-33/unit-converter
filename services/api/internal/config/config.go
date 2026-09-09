// Package config loads and validates process configuration from the
// environment. Configuration is read exactly once at startup; nothing below
// this package reads os.Getenv.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env            string
	HTTPAddr       string
	PublicOrigins  []string
	DatabaseURL    string
	RedisURL       string
	JWTSecret      string
	AccessTTL      time.Duration
	RefreshTTL     time.Duration
	AgentBaseURL   string
	AgentSharedKey string
	Storage        Storage
	MaxUploadBytes int64
	LogLevel       string
	OTLPEndpoint   string
	ServiceName    string
}

type Storage struct {
	Endpoint  string
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	UseSSL    bool
}

func (c Config) IsProduction() bool { return c.Env == "production" }

// Load reads configuration and fails fast on anything missing or unsafe.
func Load() (Config, error) {
	c := Config{
		Env:            env("AGENTOS_ENV", "development"),
		HTTPAddr:       env("AGENTOS_HTTP_ADDR", ":8080"),
		PublicOrigins:  splitList(env("AGENTOS_PUBLIC_ORIGINS", "http://localhost:5173")),
		DatabaseURL:    env("AGENTOS_DATABASE_URL", ""),
		RedisURL:       env("AGENTOS_REDIS_URL", "redis://localhost:6379/0"),
		JWTSecret:      env("AGENTOS_JWT_SECRET", ""),
		AgentBaseURL:   env("AGENTOS_AGENT_BASE_URL", "http://localhost:8090"),
		AgentSharedKey: env("AGENTOS_AGENT_SHARED_KEY", ""),
		LogLevel:       env("AGENTOS_LOG_LEVEL", "info"),
		OTLPEndpoint:   env("AGENTOS_OTLP_ENDPOINT", ""),
		ServiceName:    env("AGENTOS_SERVICE_NAME", "agentos-api"),
		Storage: Storage{
			Endpoint:  env("AGENTOS_S3_ENDPOINT", "http://localhost:9000"),
			Region:    env("AGENTOS_S3_REGION", "us-east-1"),
			Bucket:    env("AGENTOS_S3_BUCKET", "agentos"),
			AccessKey: env("AGENTOS_S3_ACCESS_KEY", ""),
			SecretKey: env("AGENTOS_S3_SECRET_KEY", ""),
			UseSSL:    envBool("AGENTOS_S3_USE_SSL", false),
		},
	}

	var err error
	if c.AccessTTL, err = envDuration("AGENTOS_ACCESS_TTL", 15*time.Minute); err != nil {
		return c, err
	}
	if c.RefreshTTL, err = envDuration("AGENTOS_REFRESH_TTL", 720*time.Hour); err != nil {
		return c, err
	}
	if c.MaxUploadBytes, err = envInt64("AGENTOS_MAX_UPLOAD_BYTES", 50<<20); err != nil {
		return c, err
	}

	return c, c.validate()
}

func (c Config) validate() error {
	var missing []string
	if c.DatabaseURL == "" {
		missing = append(missing, "AGENTOS_DATABASE_URL")
	}
	if c.JWTSecret == "" {
		missing = append(missing, "AGENTOS_JWT_SECRET")
	}
	if c.AgentSharedKey == "" {
		missing = append(missing, "AGENTOS_AGENT_SHARED_KEY")
	}
	// Object storage holds every uploaded document and generated artifact.
	// Booting without it would mean an API that accepts uploads it cannot keep.
	if c.Storage.AccessKey == "" {
		missing = append(missing, "AGENTOS_S3_ACCESS_KEY")
	}
	if c.Storage.SecretKey == "" {
		missing = append(missing, "AGENTOS_S3_SECRET_KEY")
	}
	if c.Storage.Bucket == "" {
		missing = append(missing, "AGENTOS_S3_BUCKET")
	}
	if len(missing) > 0 {
		return fmt.Errorf("config: missing required variables: %s", strings.Join(missing, ", "))
	}
	// A short secret is a real vulnerability, not a style issue: refuse to boot.
	if len(c.JWTSecret) < 32 {
		return fmt.Errorf("config: AGENTOS_JWT_SECRET must be at least 32 bytes")
	}
	if len(c.AgentSharedKey) < 32 {
		return fmt.Errorf("config: AGENTOS_AGENT_SHARED_KEY must be at least 32 bytes")
	}
	if c.IsProduction() {
		for _, o := range c.PublicOrigins {
			if o == "*" {
				return fmt.Errorf("config: wildcard CORS origin is not allowed in production")
			}
		}
	}
	if c.MaxUploadBytes <= 0 {
		return fmt.Errorf("config: AGENTOS_MAX_UPLOAD_BYTES must be positive")
	}
	return nil
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envDuration(key string, def time.Duration) (time.Duration, error) {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("config: %s: %w", key, err)
	}
	return d, nil
}

func envInt64(key string, def int64) (int64, error) {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("config: %s: %w", key, err)
	}
	return n, nil
}

func splitList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
