package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/sketchain/litmus/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
})

func TestRateLimit_WithinBurst_AllowsRequests(t *testing.T) {
	t.Parallel()

	mw := RateLimit(config.RateLimitConfig{RequestsPerMinute: 60, Burst: 5})
	handler := mw(okHandler)

	for i := range 5 {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer token-abc")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "request %d should succeed", i+1)
	}
}

func TestRateLimit_ExceedsBurst_Returns429(t *testing.T) {
	t.Parallel()

	mw := RateLimit(config.RateLimitConfig{RequestsPerMinute: 60, Burst: 3})
	handler := mw(okHandler)

	// Exhaust the burst
	for range 3 {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer token-xyz")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}

	// Next request should be rejected
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer token-xyz")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
}

func TestRateLimit_Returns429WithRetryAfterHeader(t *testing.T) {
	t.Parallel()

	mw := RateLimit(config.RateLimitConfig{RequestsPerMinute: 60, Burst: 1})
	handler := mw(okHandler)

	// Exhaust
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer token-hdr")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Trigger 429
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer token-hdr")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	retryAfter := rec.Header().Get("Retry-After")
	assert.NotEmpty(t, retryAfter, "Retry-After header must be present")

	seconds, err := strconv.ParseFloat(retryAfter, 64)
	require.NoError(t, err)
	assert.Greater(t, seconds, 0.0, "Retry-After must be positive")
}

func TestRateLimit_DifferentTokens_HaveSeparateLimits(t *testing.T) {
	t.Parallel()

	mw := RateLimit(config.RateLimitConfig{RequestsPerMinute: 60, Burst: 2})
	handler := mw(okHandler)

	// Token A: exhaust burst
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer token-a")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}

	// Token A should be limited
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer token-a")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)

	// Token B should still work
	req = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer token-b")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestRateLimit_NoToken_PassesThrough(t *testing.T) {
	t.Parallel()

	mw := RateLimit(config.RateLimitConfig{RequestsPerMinute: 60, Burst: 1})
	handler := mw(okHandler)

	// Without auth header, should pass through (auth middleware handles rejection)
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestRateLimit_DisabledWhenZero(t *testing.T) {
	t.Parallel()

	mw := RateLimit(config.RateLimitConfig{RequestsPerMinute: 0, Burst: 0})
	handler := mw(okHandler)

	for range 100 {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer token-unlimited")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
	}
}

func TestIPRateLimit_ExceedsBurst_Returns429(t *testing.T) {
	t.Parallel()

	mw := IPRateLimit(10, 2, TrustedProxies{})
	handler := mw(okHandler)

	// Exhaust burst
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
		req.RemoteAddr = "192.168.1.10:54321"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}

	// Should be rate limited
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
	req.RemoteAddr = "192.168.1.10:54321"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
}

func TestIPRateLimit_DifferentIPs_HaveSeparateLimits(t *testing.T) {
	t.Parallel()

	mw := IPRateLimit(10, 1, TrustedProxies{})
	handler := mw(okHandler)

	// IP 1: exhaust
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// IP 1: limited
	req = httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)

	// IP 2: should still work
	req = httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
	req.RemoteAddr = "10.0.0.2:1234"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func trustedProxies(t *testing.T, entries ...string) TrustedProxies {
	t.Helper()
	prefixes, err := config.ParseTrustedProxies(entries)
	require.NoError(t, err)
	return NewTrustedProxies(prefixes)
}

func TestIPRateLimit_WhenBehindTrustedProxy_ThenLimitsPerForwardedClient(t *testing.T) {
	t.Parallel()

	mw := IPRateLimit(10, 1, trustedProxies(t, config.DefaultTrustedProxies()...))
	handler := mw(okHandler)

	do := func(remote, xff string) int {
		req := httptest.NewRequest(http.MethodPost, "/token", nil)
		req.RemoteAddr = remote
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	require.Equal(t, http.StatusOK, do("127.0.0.1:1234", "203.0.113.50"))
	// Same client through the proxy, spoofed extra hop on the left: still limited.
	assert.Equal(t, http.StatusTooManyRequests, do("127.0.0.1:5678", "198.51.100.9, 203.0.113.50"))
	// Another client behind the same proxy has its own bucket.
	assert.Equal(t, http.StatusOK, do("127.0.0.1:9999", "203.0.113.51"))
}

func TestIPRateLimit_WhenPeerUntrusted_ThenForgedForwardedForCannotBypass(t *testing.T) {
	t.Parallel()

	mw := IPRateLimit(10, 1, trustedProxies(t, config.DefaultTrustedProxies()...))
	handler := mw(okHandler)

	for i, want := range []int{http.StatusOK, http.StatusTooManyRequests, http.StatusTooManyRequests} {
		req := httptest.NewRequest(http.MethodPost, "/token", nil)
		req.RemoteAddr = "198.51.100.7:4000"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("10.0.0.%d", i+1))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assert.Equal(t, want, rec.Code, "request %d", i)
	}
}

func TestClientIP_WhenResolvingClientAddress_ThenOnlyTrustedHopsAreSkipped(t *testing.T) {
	t.Parallel()

	defaults := config.DefaultTrustedProxies()
	docker := append([]string{"172.18.0.1"}, defaults...)
	chain := []string{"10.0.0.0/8", "127.0.0.1", "2001:db8:ffff::/48"}

	tests := []struct {
		name       string
		trusted    []string
		remoteAddr string
		xff        []string // one element per header line
		wantIP     string
	}{
		{name: "no proxy, RemoteAddr with port", trusted: defaults, remoteAddr: "192.168.1.1:12345", wantIP: "192.168.1.1"},
		{name: "untrusted peer: forged XFF ignored", trusted: defaults, remoteAddr: "198.51.100.7:4000", xff: []string{"1.2.3.4"}, wantIP: "198.51.100.7"},
		{name: "untrusted peer: forged multi-hop XFF ignored", trusted: defaults, remoteAddr: "198.51.100.7:4000", xff: []string{"127.0.0.1, 10.0.0.1"}, wantIP: "198.51.100.7"},
		{name: "nothing trusted: XFF ignored even from loopback", trusted: nil, remoteAddr: "127.0.0.1:1234", xff: []string{"203.0.113.10"}, wantIP: "127.0.0.1"},
		{name: "trusted proxy, single XFF", trusted: defaults, remoteAddr: "127.0.0.1:1234", xff: []string{"203.0.113.10"}, wantIP: "203.0.113.10"},
		{name: "trusted proxy, no XFF: proxy address", trusted: defaults, remoteAddr: "127.0.0.1:1234", wantIP: "127.0.0.1"},
		{name: "trusted proxy, spoofed left entry: rightmost untrusted wins", trusted: defaults, remoteAddr: "127.0.0.1:1234", xff: []string{"1.1.1.1, 203.0.113.10"}, wantIP: "203.0.113.10"},
		{name: "multi-level: trusted hops skipped from the right", trusted: chain, remoteAddr: "127.0.0.1:1234", xff: []string{"6.6.6.6, 203.0.113.10, 10.1.2.3, 10.9.9.9"}, wantIP: "203.0.113.10"},
		{name: "multi-level across header lines", trusted: chain, remoteAddr: "127.0.0.1:1234", xff: []string{"6.6.6.6, 203.0.113.10", "10.1.2.3"}, wantIP: "203.0.113.10"},
		{name: "all hops trusted: leftmost", trusted: chain, remoteAddr: "127.0.0.1:1234", xff: []string{"10.0.0.5, 10.0.0.6"}, wantIP: "10.0.0.5"},
		{name: "docker bridge gateway trusted", trusted: docker, remoteAddr: "172.18.0.1:50000", xff: []string{"203.0.113.10"}, wantIP: "203.0.113.10"},
		{name: "docker: other container not trusted", trusted: docker, remoteAddr: "172.18.0.5:50000", xff: []string{"203.0.113.10"}, wantIP: "172.18.0.5"},
		{name: "IPv6 peer untrusted", trusted: defaults, remoteAddr: "[2001:db8::1]:443", xff: []string{"203.0.113.10"}, wantIP: "2001:db8::1"},
		{name: "IPv6 loopback proxy, IPv6 client", trusted: defaults, remoteAddr: "[::1]:8420", xff: []string{"2001:db8::abcd"}, wantIP: "2001:db8::abcd"},
		{name: "IPv6 trusted range skipped", trusted: chain, remoteAddr: "127.0.0.1:1", xff: []string{"2001:db8::7, 2001:db8:ffff::1"}, wantIP: "2001:db8::7"},
		{name: "IPv6 entry with brackets and port", trusted: defaults, remoteAddr: "127.0.0.1:1", xff: []string{"[2001:db8::9]:5555"}, wantIP: "2001:db8::9"},
		{name: "IPv4 entry with port", trusted: defaults, remoteAddr: "127.0.0.1:1", xff: []string{"203.0.113.10:5555"}, wantIP: "203.0.113.10"},
		{name: "IPv4-mapped IPv6 peer matches IPv4 range", trusted: defaults, remoteAddr: "[::ffff:127.0.0.1]:1", xff: []string{"203.0.113.10"}, wantIP: "203.0.113.10"},
		{name: "malformed rightmost entry is untrusted", trusted: defaults, remoteAddr: "127.0.0.1:1", xff: []string{"203.0.113.10, not-an-ip"}, wantIP: "unparsed:not-an-ip"},
		{name: "malformed entry left of real client is never reached", trusted: defaults, remoteAddr: "127.0.0.1:1", xff: []string{"garbage, 203.0.113.10"}, wantIP: "203.0.113.10"},
		{name: "empty trailing entry is untrusted", trusted: defaults, remoteAddr: "127.0.0.1:1", xff: []string{"203.0.113.10,"}, wantIP: "unparsed:"},
		{name: "overlong malformed entry is truncated", trusted: defaults, remoteAddr: "127.0.0.1:1", xff: []string{strings.Repeat("x", 200)}, wantIP: "unparsed:" + strings.Repeat("x", 64)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remoteAddr
			for _, line := range tt.xff {
				req.Header.Add("X-Forwarded-For", line)
			}
			assert.Equal(t, tt.wantIP, clientIP(req, trustedProxies(t, tt.trusted...)))
		})
	}
}
