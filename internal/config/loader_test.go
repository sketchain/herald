package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaults_SetsExpectedValues(t *testing.T) {
	t.Parallel()

	cfg := Defaults()

	assert.Equal(t, "127.0.0.1", cfg.Server.Host)
	assert.Equal(t, 8420, cfg.Server.Port)
	assert.Equal(t, "info", cfg.Server.LogLevel)
	assert.Equal(t, 300, cfg.RateLimit.RequestsPerMinute)
	assert.Equal(t, 10, cfg.RateLimit.OAuthRequestsPerMinute)
	assert.Equal(t, 5, cfg.RateLimit.OAuthBurst)
	assert.Equal(t, []string{"127.0.0.1/32", "::1/128"}, cfg.Server.TrustedProxies)
	assert.Equal(t, time.Hour, cfg.Auth.AccessTokenTTL)
	assert.Equal(t, 30*24*time.Hour, cfg.Auth.RefreshTokenTTL)
}

func TestLoadFromFile_ParsesYAML(t *testing.T) {
	t.Parallel()

	content := `
server:
  host: "127.0.0.1"
  port: 9000
  public_url: "https://litmus.test.com"
  log_level: "debug"
`

	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, 9000, cfg.Server.Port)
	assert.Equal(t, "https://litmus.test.com", cfg.Server.PublicURL)
	assert.Equal(t, "debug", cfg.Server.LogLevel)
}

func TestLoadFromFile_ExpandsEnvVars(t *testing.T) {
	t.Setenv("LITMUS_TEST_URL", "https://expanded.example.com")

	content := `
server:
  public_url: "${LITMUS_TEST_URL}"
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, "https://expanded.example.com", cfg.Server.PublicURL)
}

func TestLoadFromFile_WhenHostIsAllInterfaces_ThenAccepted(t *testing.T) {
	t.Parallel()

	content := `
server:
  host: "0.0.0.0"
  port: 8420
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)
	assert.Equal(t, "0.0.0.0", cfg.Server.Host)
}

func TestLoadFromFile_WhenEnvSet_ThenEnvOverridesFile(t *testing.T) {
	t.Setenv(EnvHost, "0.0.0.0")
	t.Setenv(EnvPort, "9100")
	t.Setenv(EnvPublicURL, "https://mcp.example.com/status/")
	t.Setenv(EnvDatabasePath, "/data/litmus.db")
	t.Setenv("LITMUS_CLIENT_SECRET_LITMUS_IOS", "from-env")

	content := `
server:
  host: "127.0.0.1"
  port: 8420
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)
	assert.Equal(t, "0.0.0.0", cfg.Server.Host)
	assert.Equal(t, 9100, cfg.Server.Port)
	assert.Equal(t, "https://mcp.example.com/status", cfg.Server.PublicURL)
	assert.Equal(t, "/data/litmus.db", cfg.Database.Path)
	require.Len(t, cfg.Auth.Clients, 2)
	assert.Equal(t, "", cfg.Auth.Clients[0].Secret)
	assert.Equal(t, "from-env", cfg.Auth.Clients[1].Secret)
}

func TestLoadFromFile_WhenEnvPortInvalid_ThenError(t *testing.T) {
	t.Setenv(EnvPort, "abc")

	_, err := LoadFromFile(filepath.Join(t.TempDir(), "missing.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), EnvPort)
}

func TestIsLoopback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"localhost", true},
		{"0.0.0.0", false},
		{"192.168.1.10", false},
		{"::", false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, IsLoopback(tt.host), tt.host)
	}
}

func TestLoadFromFile_RejectsInvalidPort(t *testing.T) {
	t.Parallel()

	content := `
server:
  port: 99999
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	_, err := LoadFromFile(tmpFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "port")
}

func TestLoadFromFile_NonexistentFileReturnsDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := LoadFromFile("/tmp/litmus-nonexistent-config-file.yaml")
	require.NoError(t, err)

	assert.Equal(t, 8420, cfg.Server.Port)
	assert.Equal(t, "127.0.0.1", cfg.Server.Host)
}

func TestExpandHome_ReplacesLeadingTilde(t *testing.T) {
	t.Parallel()

	home, err := os.UserHomeDir()
	require.NoError(t, err)

	result := ExpandHome("~/some/path")
	assert.Equal(t, filepath.Join(home, "some/path"), result)
}

func TestExpandHome_LeavesAbsolutePathsUnchanged(t *testing.T) {
	t.Parallel()

	result := ExpandHome("/absolute/path")
	assert.Equal(t, "/absolute/path", result)
}

func TestLoadFromFile_InvalidYAML_ReturnsError(t *testing.T) {
	t.Parallel()

	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte("{{invalid yaml:::"), 0600))

	_, err := LoadFromFile(tmpFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parsing YAML")
}

func TestLoadFromFile_RejectsPortZero(t *testing.T) {
	t.Parallel()

	content := `
server:
  port: 0
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	_, err := LoadFromFile(tmpFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "port")
}

func TestLoadFromFile_ParsesAuthClients(t *testing.T) {
	t.Parallel()

	content := `
auth:
  access_token_ttl: 2h
  refresh_token_ttl: 48h
  clients:
    - id: "web"
      name: "claude.ai"
      redirect_uris:
        - "https://example.com/callback"
        - "https://other.com/callback"
    - id: "phone"
      name: "iOS"
      redirect_uris: ["litmus://oauth/callback"]
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, 2*time.Hour, cfg.Auth.AccessTokenTTL)
	assert.Equal(t, 48*time.Hour, cfg.Auth.RefreshTokenTTL)
	require.Len(t, cfg.Auth.Clients, 2, "the YAML list replaces the default clients")
	assert.Equal(t, ClientConfig{ID: "web", Name: "claude.ai", RedirectURIs: []string{"https://example.com/callback", "https://other.com/callback"}}, cfg.Auth.Clients[0])
	assert.Equal(t, ClientConfig{ID: "phone", Name: "iOS", RedirectURIs: []string{"litmus://oauth/callback"}}, cfg.Auth.Clients[1])
}

func TestDefaults_DefineClaudeAndIOSClients(t *testing.T) {
	t.Parallel()

	cfg := Defaults()
	require.Len(t, cfg.Auth.Clients, 2)
	assert.Equal(t, "claude.ai", cfg.Auth.Clients[0].Name)
	assert.Len(t, cfg.Auth.Clients[0].RedirectURIs, 3)
	assert.Equal(t, "iOS", cfg.Auth.Clients[1].Name)
	assert.Equal(t, []string{"litmus://oauth/callback"}, cfg.Auth.Clients[1].RedirectURIs)
}

func TestLoadFromFile_WhenAuthClientsInvalid_ThenError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"legacy client_id", "auth:\n  client_id: x\n", "auth.clients"},
		{"legacy client_secret", "auth:\n  client_secret: x\n", "auth.clients"},
		{"empty list", "auth:\n  clients: []\n", "at least one"},
		{"bad id", "auth:\n  clients:\n    - {id: \"a b\", name: n, redirect_uris: [u]}\n", "id must match"},
		{"no name", "auth:\n  clients:\n    - {id: a, redirect_uris: [u]}\n", "name must not be empty"},
		{"no redirect", "auth:\n  clients:\n    - {id: a, name: n}\n", "redirect_uris"},
		{"duplicate id", "auth:\n  clients:\n    - {id: a, name: n, redirect_uris: [u]}\n    - {id: a, name: m, redirect_uris: [u]}\n", "duplicate id"},
		{"duplicate name", "auth:\n  clients:\n    - {id: a, name: n, redirect_uris: [u]}\n    - {id: b, name: N, redirect_uris: [u]}\n", "duplicate name"},
		{"env collision", "auth:\n  clients:\n    - {id: a.b, name: n, redirect_uris: [u]}\n    - {id: a_b, name: m, redirect_uris: [u]}\n", "same secret variable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
			require.NoError(t, os.WriteFile(tmpFile, []byte(tt.content), 0600))
			_, err := LoadFromFile(tmpFile)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestClientSecretEnv_NormalizesID(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "LITMUS_CLIENT_SECRET_LITMUS_IOS", ClientSecretEnv("litmus-ios"))
	assert.Equal(t, "LITMUS_CLIENT_SECRET_LITMUS_CLAUDE_AI", ClientSecretEnv("litmus-claude-ai"))
	assert.Equal(t, "LITMUS_CLIENT_SECRET_A_B_1", ClientSecretEnv("a.b-1"))
}

func TestLoadFromFile_ParsesRateLimit(t *testing.T) {
	t.Parallel()

	content := `
rate_limit:
  requests_per_minute: 120
  burst: 20
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, 120, cfg.RateLimit.RequestsPerMinute)
	assert.Equal(t, 20, cfg.RateLimit.Burst)
}

func TestLoadFromFile_PartialOverride_KeepsDefaults(t *testing.T) {
	t.Parallel()

	content := `
server:
  port: 9999
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, 9999, cfg.Server.Port)
	assert.Equal(t, "127.0.0.1", cfg.Server.Host, "default host should be preserved")
	assert.Equal(t, 300, cfg.RateLimit.RequestsPerMinute, "default rate limit should be preserved")
}

func TestLoadFromFile_PublicURL_AcceptsPathPrefixAndTrimsSlash(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "bare host", in: "https://status.example.com", want: "https://status.example.com"},
		{name: "path prefix", in: "https://mcp.example.com/status", want: "https://mcp.example.com/status"},
		{name: "trailing slash", in: "https://mcp.example.com/status/", want: "https://mcp.example.com/status"},
		{name: "relative", in: "/status", wantErr: true},
		{name: "query", in: "https://mcp.example.com/status?x=1", wantErr: true},
		{name: "scheme", in: "ftp://mcp.example.com", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
			require.NoError(t, os.WriteFile(tmpFile, []byte("server:\n  public_url: \""+tt.in+"\"\n"), 0600))

			cfg, err := LoadFromFile(tmpFile)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "public_url")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Server.PublicURL)
		})
	}
}

func TestLoadFromFile_WhenTrustedProxiesAndOAuthLimitsSet_ThenParsed(t *testing.T) {
	t.Parallel()

	content := `
server:
  trusted_proxies: ["172.18.0.1", "10.0.0.0/8"]
rate_limit:
  oauth_requests_per_minute: 30
  oauth_burst: 10
`
	tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, []string{"172.18.0.1", "10.0.0.0/8"}, cfg.Server.TrustedProxies)
	assert.Equal(t, 30, cfg.RateLimit.OAuthRequestsPerMinute)
	assert.Equal(t, 10, cfg.RateLimit.OAuthBurst)
	assert.Equal(t, 300, cfg.RateLimit.RequestsPerMinute, "unset rate limits keep their defaults")
}

func TestLoadFromFile_WhenTrustedProxiesEnvSet_ThenReplacesList(t *testing.T) {
	t.Setenv(EnvTrustedProxies, "127.0.0.1/32, 172.30.0.1")

	cfg, err := LoadFromFile(filepath.Join(t.TempDir(), "missing.yaml"))
	require.NoError(t, err)

	assert.Equal(t, []string{"127.0.0.1/32", " 172.30.0.1"}, cfg.Server.TrustedProxies)
	prefixes, err := ParseTrustedProxies(cfg.Server.TrustedProxies)
	require.NoError(t, err)
	assert.Len(t, prefixes, 2)
}

func TestLoadFromFile_WhenTrustedProxiesEnvEmpty_ThenTrustsNoProxy(t *testing.T) {
	t.Setenv(EnvTrustedProxies, "")

	cfg, err := LoadFromFile(filepath.Join(t.TempDir(), "missing.yaml"))
	require.NoError(t, err)

	prefixes, err := ParseTrustedProxies(cfg.Server.TrustedProxies)
	require.NoError(t, err)
	assert.Empty(t, prefixes)
}

func TestLoadFromFile_WhenProxyOrOAuthLimitInvalid_ThenError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
	}{
		{"not an IP", "server:\n  trusted_proxies: [\"proxy.local\"]\n"},
		{"bad CIDR", "server:\n  trusted_proxies: [\"10.0.0.0/33\"]\n"},
		{"negative oauth rate", "rate_limit:\n  oauth_requests_per_minute: -1\n"},
		{"zero burst while enabled", "rate_limit:\n  oauth_burst: 0\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmpFile := filepath.Join(t.TempDir(), "litmus.yaml")
			require.NoError(t, os.WriteFile(tmpFile, []byte(tt.content), 0600))
			_, err := LoadFromFile(tmpFile)
			assert.Error(t, err)
		})
	}
}

func TestParseTrustedProxies_WhenEntriesValid_ThenNormalised(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		entry string
		want  string
	}{
		{"bare IPv4 is a /32", "172.18.0.1", "172.18.0.1/32"},
		{"bare IPv6 is a /128", "::1", "::1/128"},
		{"CIDR is masked", "10.1.2.3/8", "10.0.0.0/8"},
		{"IPv6 CIDR", "2001:db8::/32", "2001:db8::/32"},
		{"IPv4-mapped address becomes IPv4", "::ffff:192.168.1.1", "192.168.1.1/32"},
		{"IPv4-mapped range becomes IPv4", "::ffff:10.0.0.0/104", "10.0.0.0/8"},
		{"whitespace trimmed", "  127.0.0.1/32 ", "127.0.0.1/32"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseTrustedProxies([]string{tt.entry})
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, tt.want, got[0].String())
		})
	}
}
