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
	assert.Equal(t, time.Hour, cfg.Auth.AccessTokenTTL)
	assert.Equal(t, 30*24*time.Hour, cfg.Auth.RefreshTokenTTL)
}

func TestLoadFromFile_ParsesYAML(t *testing.T) {
	t.Parallel()

	content := `
server:
  host: "127.0.0.1"
  port: 9000
  public_url: "https://herald.test.com"
  log_level: "debug"
`

	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, 9000, cfg.Server.Port)
	assert.Equal(t, "https://herald.test.com", cfg.Server.PublicURL)
	assert.Equal(t, "debug", cfg.Server.LogLevel)
}

func TestLoadFromFile_ExpandsEnvVars(t *testing.T) {
	t.Setenv("HERALD_TEST_SECRET", "super-secret-value")

	content := `
auth:
  client_secret: "${HERALD_TEST_SECRET}"
`
	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, "super-secret-value", cfg.Auth.ClientSecret)
}

func TestLoadFromFile_RejectsBindAllInterfaces(t *testing.T) {
	t.Parallel()

	content := `
server:
  host: "0.0.0.0"
  port: 8420
`
	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	_, err := LoadFromFile(tmpFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "0.0.0.0")
}

func TestLoadFromFile_RejectsInvalidPort(t *testing.T) {
	t.Parallel()

	content := `
server:
  port: 99999
`
	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	_, err := LoadFromFile(tmpFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "port")
}

func TestLoadFromFile_NonexistentFileReturnsDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := LoadFromFile("/tmp/herald-nonexistent-config-file.yaml")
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

	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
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
	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	_, err := LoadFromFile(tmpFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "port")
}

func TestLoadFromFile_ParsesAllAuthFields(t *testing.T) {
	t.Parallel()

	content := `
auth:
  client_id: "test-client"
  client_secret: "test-secret"
  access_token_ttl: 2h
  refresh_token_ttl: 48h
  redirect_uris:
    - "https://example.com/callback"
    - "https://other.com/callback"
`
	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	cfg, err := LoadFromFile(tmpFile)
	require.NoError(t, err)

	assert.Equal(t, "test-client", cfg.Auth.ClientID)
	assert.Equal(t, "test-secret", cfg.Auth.ClientSecret)
	assert.Equal(t, 2*time.Hour, cfg.Auth.AccessTokenTTL)
	assert.Equal(t, 48*time.Hour, cfg.Auth.RefreshTokenTTL)
	assert.Equal(t, []string{"https://example.com/callback", "https://other.com/callback"}, cfg.Auth.RedirectURIs)
}

func TestLoadFromFile_ParsesRateLimit(t *testing.T) {
	t.Parallel()

	content := `
rate_limit:
  requests_per_minute: 120
  burst: 20
`
	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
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
	tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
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
			tmpFile := filepath.Join(t.TempDir(), "herald.yaml")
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
