package middleware

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/sketchain/litmus/internal/config"
)

// tokenBucket implements a simple token bucket rate limiter.
type tokenBucket struct {
	tokens     float64
	maxTokens  float64
	refillRate float64 // tokens per second
	lastRefill time.Time
}

func newTokenBucket(maxTokens int, refillRate float64) *tokenBucket {
	return &tokenBucket{
		tokens:     float64(maxTokens),
		maxTokens:  float64(maxTokens),
		refillRate: refillRate,
		lastRefill: time.Now(),
	}
}

// allow checks if a request is allowed and consumes a token if so.
// Returns true if allowed, and the time to wait before retrying if not.
func (b *tokenBucket) allow(now time.Time) (bool, time.Duration) {
	elapsed := now.Sub(b.lastRefill).Seconds()
	b.tokens += elapsed * b.refillRate
	if b.tokens > b.maxTokens {
		b.tokens = b.maxTokens
	}
	b.lastRefill = now

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}

	wait := time.Duration((1 - b.tokens) / b.refillRate * float64(time.Second))
	return false, wait
}

// rateLimiter manages per-key token buckets with periodic cleanup.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	burst   int
	rate    float64 // tokens per second
	cleanup time.Duration
}

func newRateLimiter(requestsPerMinute, burst int) *rateLimiter {
	rl := &rateLimiter{
		buckets: make(map[string]*tokenBucket),
		burst:   burst,
		rate:    float64(requestsPerMinute) / 60.0,
		cleanup: 10 * time.Minute,
	}
	go rl.cleanupLoop()
	return rl
}

// allow checks if the key is within its rate limit.
func (rl *rateLimiter) allow(key string) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	bucket, ok := rl.buckets[key]
	if !ok {
		bucket = newTokenBucket(rl.burst, rl.rate)
		rl.buckets[key] = bucket
	}

	return bucket.allow(time.Now())
}

// cleanupLoop removes stale entries that haven't been used recently.
func (rl *rateLimiter) cleanupLoop() {
	ticker := time.NewTicker(rl.cleanup)
	defer ticker.Stop()

	for range ticker.C {
		rl.mu.Lock()
		now := time.Now()
		for key, bucket := range rl.buckets {
			// Remove buckets that are full and haven't been used in a while.
			// A bucket is "stale" if its last refill was long enough ago
			// that it would be fully replenished.
			timeSinceUse := now.Sub(bucket.lastRefill)
			if timeSinceUse > rl.cleanup {
				delete(rl.buckets, key)
			}
		}
		rl.mu.Unlock()
	}
}

// RateLimit returns per-Bearer-token rate limiting middleware.
// It extracts the token from the Authorization header and applies limits per token.
func RateLimit(cfg config.RateLimitConfig) func(http.Handler) http.Handler {
	if cfg.RequestsPerMinute <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}

	rl := newRateLimiter(cfg.RequestsPerMinute, cfg.Burst)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := extractBearerToken(r)
			if key == "" {
				// No token — fall through to auth middleware which will reject it.
				next.ServeHTTP(w, r)
				return
			}

			allowed, retryAfter := rl.allow(key)
			if !allowed {
				slog.Warn("rate limit exceeded",
					"retry_after", retryAfter.Seconds())
				w.Header().Set("Retry-After", fmt.Sprintf("%.0f", retryAfter.Seconds()+1))
				http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// IPRateLimit returns per-IP rate limiting middleware for unauthenticated endpoints.
// The client IP is resolved with clientIP: X-Forwarded-For is only honoured when
// the connection comes from one of the trusted proxies.
func IPRateLimit(requestsPerMinute, burst int, trusted TrustedProxies) func(http.Handler) http.Handler {
	if requestsPerMinute <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}

	rl := newRateLimiter(requestsPerMinute, burst)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := clientIP(r, trusted)

			allowed, retryAfter := rl.allow(key)
			if !allowed {
				slog.Warn("ip rate limit exceeded",
					"ip", key,
					"retry_after", retryAfter.Seconds())
				w.Header().Set("Retry-After", fmt.Sprintf("%.0f", retryAfter.Seconds()+1))
				http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// extractBearerToken extracts the bearer token from the Authorization header.
func extractBearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	if header == "" {
		return ""
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

// TrustedProxies is the set of reverse proxy addresses whose X-Forwarded-For
// header is believed. The zero value trusts nobody.
type TrustedProxies struct {
	prefixes []netip.Prefix
}

// NewTrustedProxies builds the set from parsed prefixes (see
// config.ParseTrustedProxies).
func NewTrustedProxies(prefixes []netip.Prefix) TrustedProxies {
	return TrustedProxies{prefixes: prefixes}
}

// contains reports whether addr belongs to a trusted proxy. IPv4-mapped IPv6
// addresses are matched as IPv4.
func (t TrustedProxies) contains(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	for _, p := range t.prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// parseHostAddr parses "ip", "ip:port" or "[ipv6]:port".
func parseHostAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().WithZone(""), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	return netip.Addr{}, false
}

// clientIP returns the address used as the rate-limit key.
//
// X-Forwarded-For can be forged by anyone, so it is only read when the direct
// peer (RemoteAddr) is a trusted proxy. Then the chain is walked from the right
// (the hop closest to us), skipping trusted proxies: the first untrusted entry
// is the client. Entries that do not parse count as untrusted (keyed as
// "unparsed:<entry>"). If every entry
// is trusted, the leftmost one is used. Otherwise RemoteAddr is the client and
// X-Forwarded-For is ignored.
func clientIP(r *http.Request, trusted TrustedProxies) string {
	remote, ok := parseHostAddr(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}
	if !trusted.contains(remote) {
		return remote.String()
	}

	var hops []string
	for _, header := range r.Header.Values("X-Forwarded-For") {
		for _, hop := range strings.Split(header, ",") {
			hops = append(hops, strings.TrimSpace(hop))
		}
	}
	if len(hops) == 0 {
		return remote.String()
	}
	var leftmost netip.Addr
	for i := len(hops) - 1; i >= 0; i-- {
		addr, ok := parseHostAddr(hops[i])
		if !ok {
			return unparsedKey(hops[i])
		}
		if !trusted.contains(addr) {
			return addr.String()
		}
		leftmost = addr
	}
	return leftmost.String()
}

// unparsedKey is the rate-limit key for an X-Forwarded-For entry that is not an
// IP address. It is bounded so a malformed header cannot create huge keys.
func unparsedKey(hop string) string {
	const maxLen = 64
	if len(hop) > maxLen {
		hop = hop[:maxLen]
	}
	return "unparsed:" + hop
}
