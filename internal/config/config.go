package config

import (
	"fmt"
	"net/netip"
	"strings"
	"time"
)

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
	// TrustedProxies are the reverse proxies (IPs or CIDR ranges) whose
	// X-Forwarded-For header is believed when rate limiting by client IP.
	// Connections from any other address are keyed by their own address.
	TrustedProxies []string `yaml:"trusted_proxies"`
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
	// Per Bearer token on /mcp.
	RequestsPerMinute int `yaml:"requests_per_minute"`
	Burst             int `yaml:"burst"`
	// Per client IP on the OAuth endpoints (/authorize, /token). 0 disables.
	OAuthRequestsPerMinute int `yaml:"oauth_requests_per_minute"`
	OAuthBurst             int `yaml:"oauth_burst"`
}

// DefaultTrustedProxies trusts only a reverse proxy on the same host.
func DefaultTrustedProxies() []string {
	return []string{"127.0.0.1/32", "::1/128"}
}

// ParseTrustedProxies parses IP addresses and CIDR ranges ("127.0.0.1",
// "10.0.0.0/8", "::1/128"). A bare IP stands for exactly that address.
// IPv4-mapped IPv6 addresses are normalised to IPv4.
func ParseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	prefixes := make([]netip.Prefix, 0, len(entries))
	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			p, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("server.trusted_proxies: %q is not an IP or CIDR: %w", entry, err)
			}
			if p.Addr().Is4In6() {
				bits := p.Bits() - 96
				if bits < 0 {
					return nil, fmt.Errorf("server.trusted_proxies: %q mixes IPv4-mapped and IPv6 ranges", entry)
				}
				p = netip.PrefixFrom(p.Addr().Unmap(), bits)
			}
			prefixes = append(prefixes, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(entry)
		if err != nil {
			return nil, fmt.Errorf("server.trusted_proxies: %q is not an IP or CIDR: %w", entry, err)
		}
		a = a.Unmap().WithZone("")
		prefixes = append(prefixes, netip.PrefixFrom(a, a.BitLen()))
	}
	return prefixes, nil
}

// Defaults returns a Config with sensible default values.
func Defaults() *Config {
	return &Config{
		Server: ServerConfig{
			Host:           "127.0.0.1",
			Port:           8420,
			LogLevel:       "info",
			TrustedProxies: DefaultTrustedProxies(),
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
			RequestsPerMinute:      300,
			Burst:                  200,
			OAuthRequestsPerMinute: 10,
			OAuthBurst:             5,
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
