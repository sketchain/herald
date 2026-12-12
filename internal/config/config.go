package config

import "time"

// Config is the root configuration for Herald.
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Auth      AuthConfig      `yaml:"auth"`
	Database  DatabaseConfig  `yaml:"database"`
	RateLimit RateLimitConfig `yaml:"rate_limit"`
}

type ServerConfig struct {
	Host      string `yaml:"host"`
	Port      int    `yaml:"port"`
	PublicURL string `yaml:"public_url"`
	LogLevel  string `yaml:"log_level"`
	LogFile   string `yaml:"log_file"`
}

type AuthConfig struct {
	ClientID        string        `yaml:"client_id"`
	ClientSecret    string        `yaml:"client_secret"`
	AccessTokenTTL  time.Duration `yaml:"access_token_ttl"`
	RefreshTokenTTL time.Duration `yaml:"refresh_token_ttl"`
	RedirectURIs    []string      `yaml:"redirect_uris"`
}

type DatabaseConfig struct {
	Path          string `yaml:"path"`
	RetentionDays int    `yaml:"retention_days"`
}

type RateLimitConfig struct {
	RequestsPerMinute int `yaml:"requests_per_minute"`
	Burst             int `yaml:"burst"`
}

// Defaults returns a Config with sensible default values.
func Defaults() *Config {
	return &Config{
		Server: ServerConfig{
			Host:     "127.0.0.1",
			Port:     8420,
			LogLevel: "info",
		},
		Auth: AuthConfig{
			ClientID:        "herald-claude-chat",
			AccessTokenTTL:  1 * time.Hour,
			RefreshTokenTTL: 30 * 24 * time.Hour,
			RedirectURIs: []string{
				"https://claude.ai/oauth/callback",
				"https://claude.ai/api/oauth/callback",
				"https://claude.ai/api/mcp/auth_callback",
			},
		},
		Database: DatabaseConfig{
			Path:          "~/.config/herald/herald.db",
			RetentionDays: 90,
		},
		RateLimit: RateLimitConfig{
			RequestsPerMinute: 300,
			Burst:             200,
		},
	}
}
