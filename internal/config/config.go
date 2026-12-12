package config

import "time"

// Config is the root configuration for Litmus.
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
	// Clients are the OAuth clients allowed to act as the main thread
	// (e.g. claude.ai and the Litmus-iOS app). Each has its own secret.
	Clients         []ClientConfig `yaml:"clients"`
	AccessTokenTTL  time.Duration  `yaml:"access_token_ttl"`
	RefreshTokenTTL time.Duration  `yaml:"refresh_token_ttl"`

	// Legacy single-client keys, rejected with a migration hint.
	LegacyClientID     string   `yaml:"client_id"`
	LegacyClientSecret string   `yaml:"client_secret"`
	LegacyRedirectURIs []string `yaml:"redirect_uris"`
}

// ClientConfig is one OAuth client.
type ClientConfig struct {
	// ID is the OAuth client_id.
	ID string `yaml:"id"`
	// Name is shown in change history as main:<name>, e.g. "claude.ai" or "iOS".
	Name string `yaml:"name"`
	// RedirectURIs are matched exactly.
	RedirectURIs []string `yaml:"redirect_uris"`
	// Secret never comes from YAML: it is read from the environment
	// (ClientSecretEnv) or from the client's secret file.
	Secret string `yaml:"-"`
}

type DatabaseConfig struct {
	Path string `yaml:"path"`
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
			Clients:         DefaultClients(),
			AccessTokenTTL:  1 * time.Hour,
			RefreshTokenTTL: 30 * 24 * time.Hour,
		},
		Database: DatabaseConfig{
			Path: "~/.config/litmus/litmus.db",
		},
		RateLimit: RateLimitConfig{
			RequestsPerMinute: 300,
			Burst:             200,
		},
	}
}

// DefaultClients are used when the config file defines no auth.clients.
func DefaultClients() []ClientConfig {
	return []ClientConfig{
		{
			ID:   "litmus-claude-ai",
			Name: "claude.ai",
			RedirectURIs: []string{
				"https://claude.ai/oauth/callback",
				"https://claude.ai/api/oauth/callback",
				"https://claude.ai/api/mcp/auth_callback",
			},
		},
		{
			ID:           "litmus-ios",
			Name:         "iOS",
			RedirectURIs: []string{"litmus://oauth/callback"},
		},
	}
}
