package config

import (
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// searchPaths returns the ordered list of config file locations to try.
func searchPaths() []string {
	paths := []string{
		"/etc/litmus/litmus.yaml",
	}

	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".config", "litmus", "litmus.yaml"))
	}

	paths = append(paths, "litmus.yaml")

	if envPath := os.Getenv("LITMUS_CONFIG"); envPath != "" {
		paths = append(paths, envPath)
	}

	return paths
}

// Load reads configuration from YAML files and environment variables.
// Files are loaded in order (each overrides the previous):
// /etc/litmus/litmus.yaml < ~/.config/litmus/litmus.yaml < ./litmus.yaml < $LITMUS_CONFIG
// LITMUS_* environment variables (see applyEnv) override every file.
func Load() (*Config, error) {
	cfg := Defaults()

	for _, path := range searchPaths() {
		if err := loadFile(cfg, path); err != nil {
			return nil, fmt.Errorf("loading config %s: %w", path, err)
		}
	}

	if err := applyEnv(cfg); err != nil {
		return nil, err
	}

	if err := validate(cfg); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// LoadFromFile reads configuration from a specific file path.
func LoadFromFile(path string) (*Config, error) {
	cfg := Defaults()

	if err := loadFile(cfg, path); err != nil {
		return nil, fmt.Errorf("loading config %s: %w", path, err)
	}

	if err := applyEnv(cfg); err != nil {
		return nil, err
	}

	if err := validate(cfg); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// Environment variables that override the corresponding config fields.
const (
	EnvHost         = "LITMUS_HOST"
	EnvPort         = "LITMUS_PORT"
	EnvPublicURL    = "LITMUS_PUBLIC_URL"
	EnvLogLevel     = "LITMUS_LOG_LEVEL"
	EnvDatabasePath = "LITMUS_DB_PATH"
	// EnvTrustedProxies replaces server.trusted_proxies: comma-separated IPs /
	// CIDR ranges (empty string = trust no proxy).
	EnvTrustedProxies = "LITMUS_TRUSTED_PROXIES"
	// EnvClientSecretPrefix + the normalized client ID holds that client's
	// secret; see ClientSecretEnv.
	EnvClientSecretPrefix = "LITMUS_CLIENT_SECRET_"
)

// ClientSecretEnv returns the environment variable holding a client's secret:
// LITMUS_CLIENT_SECRET_ followed by the client ID in upper case, with every
// character other than A-Z and 0-9 replaced by "_"
// (litmus-ios → LITMUS_CLIENT_SECRET_LITMUS_IOS).
func ClientSecretEnv(clientID string) string {
	var b strings.Builder
	b.WriteString(EnvClientSecretPrefix)
	for _, r := range strings.ToUpper(clientID) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// applyEnv overrides config fields with non-empty LITMUS_* environment variables.
func applyEnv(cfg *Config) error {
	str := map[string]*string{
		EnvHost:         &cfg.Server.Host,
		EnvPublicURL:    &cfg.Server.PublicURL,
		EnvLogLevel:     &cfg.Server.LogLevel,
		EnvDatabasePath: &cfg.Database.Path,
	}
	for name, dst := range str {
		if v := os.Getenv(name); v != "" {
			*dst = v
		}
	}
	if v := os.Getenv(EnvPort); v != "" {
		port, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("%s must be a number, got %q", EnvPort, v)
		}
		cfg.Server.Port = port
	}
	if v, ok := os.LookupEnv(EnvTrustedProxies); ok {
		cfg.Server.TrustedProxies = strings.Split(v, ",")
	}
	for i := range cfg.Auth.Clients {
		if v := os.Getenv(ClientSecretEnv(cfg.Auth.Clients[i].ID)); v != "" {
			cfg.Auth.Clients[i].Secret = v
		}
	}
	return nil
}

// IsLoopback reports whether host only accepts local connections.
func IsLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func loadFile(cfg *Config, path string) error {
	data, err := os.ReadFile(path) //nolint:gosec // path comes from trusted config search paths
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading file: %w", err)
	}

	slog.Debug("loading config file", "path", path)

	expanded := os.ExpandEnv(string(data))

	if err := yaml.Unmarshal([]byte(expanded), cfg); err != nil {
		return fmt.Errorf("parsing YAML: %w", err)
	}

	return nil
}

// ExpandHome replaces a leading ~ with the user's home directory.
func ExpandHome(path string) string {
	if !strings.HasPrefix(path, "~") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}

func validate(cfg *Config) error {
	if cfg.Server.Port < 1 || cfg.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1 and 65535, got %d", cfg.Server.Port)
	}

	if strings.TrimSpace(cfg.Server.Host) == "" {
		return fmt.Errorf("server.host must not be empty")
	}

	if cfg.Server.PublicURL != "" {
		u, err := url.Parse(cfg.Server.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("server.public_url must be an absolute http(s) URL without query or fragment (a path prefix is allowed), got %q", cfg.Server.PublicURL)
		}
		cfg.Server.PublicURL = strings.TrimRight(cfg.Server.PublicURL, "/")
	}

	if _, err := ParseTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return err
	}

	if cfg.RateLimit.OAuthRequestsPerMinute < 0 || cfg.RateLimit.OAuthBurst < 0 {
		return fmt.Errorf("rate_limit.oauth_requests_per_minute and rate_limit.oauth_burst must not be negative")
	}
	if cfg.RateLimit.OAuthRequestsPerMinute > 0 && cfg.RateLimit.OAuthBurst < 1 {
		return fmt.Errorf("rate_limit.oauth_burst must be at least 1 when OAuth rate limiting is enabled")
	}

	if err := validateAuth(&cfg.Auth); err != nil {
		return err
	}

	cfg.Database.Path = ExpandHome(cfg.Database.Path)

	return nil
}

var clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func validateAuth(a *AuthConfig) error {
	if a.LegacyClientID != "" || a.LegacyClientSecret != "" || len(a.LegacyRedirectURIs) > 0 {
		return fmt.Errorf("auth.client_id / auth.client_secret / auth.redirect_uris were replaced by the auth.clients list (id, name, redirect_uris; secrets come from %s<ID> or the secret.<id> file) — see configs/litmus.example.yaml", EnvClientSecretPrefix)
	}
	if len(a.Clients) == 0 {
		return fmt.Errorf("auth.clients must define at least one OAuth client")
	}
	ids := make(map[string]bool, len(a.Clients))
	names := make(map[string]bool, len(a.Clients))
	envs := make(map[string]string, len(a.Clients))
	for i := range a.Clients {
		c := &a.Clients[i]
		c.ID = strings.TrimSpace(c.ID)
		c.Name = strings.TrimSpace(c.Name)
		if !clientIDPattern.MatchString(c.ID) {
			return fmt.Errorf("auth.clients[%d].id must match %s, got %q", i, clientIDPattern, c.ID)
		}
		if c.Name == "" {
			return fmt.Errorf("auth.clients[%d].name must not be empty (client %s)", i, c.ID)
		}
		if ids[c.ID] {
			return fmt.Errorf("auth.clients: duplicate id %q", c.ID)
		}
		if names[strings.ToLower(c.Name)] {
			return fmt.Errorf("auth.clients: duplicate name %q", c.Name)
		}
		env := ClientSecretEnv(c.ID)
		if other, ok := envs[env]; ok {
			return fmt.Errorf("auth.clients: ids %q and %q map to the same secret variable %s", other, c.ID, env)
		}
		if len(c.RedirectURIs) == 0 {
			return fmt.Errorf("auth.clients[%d].redirect_uris must not be empty (client %s)", i, c.ID)
		}
		ids[c.ID], names[strings.ToLower(c.Name)], envs[env] = true, true, c.ID
	}
	return nil
}
