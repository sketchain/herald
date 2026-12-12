// Package router assembles the HTTP handler: OAuth discovery and endpoints,
// the authenticated /mcp endpoint and health checks, all reachable under the
// path prefix of the configured public URL.
package router

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/sketchain/litmus/internal/auth"
	"github.com/sketchain/litmus/internal/config"
	authmw "github.com/sketchain/litmus/internal/mcp/middleware"
)

// Options are the dependencies of the HTTP handler.
type Options struct {
	OAuth  *auth.OAuthServer
	Tokens authmw.TokenResolver
	MCP    http.Handler
	// RateLimit holds the per-token limit on /mcp and the per-IP limit on
	// /authorize and /token (0 disables either).
	RateLimit config.RateLimitConfig
	// TrustedProxies are the reverse proxies whose X-Forwarded-For is believed
	// when resolving the client IP for the OAuth rate limit. Zero value: none.
	TrustedProxies authmw.TrustedProxies
}

// BasePath returns the path prefix of a public URL ("" for a bare host).
func BasePath(publicURL string) (string, error) {
	if publicURL == "" {
		return "", nil
	}
	u, err := url.Parse(publicURL)
	if err != nil {
		return "", fmt.Errorf("parsing public_url: %w", err)
	}
	return strings.TrimRight(u.Path, "/"), nil
}

// New returns the HTTP handler.
//
// When the public URL carries a path prefix (https://host/<name>), every route
// answers both with and without the prefix, so it works whether or not the
// reverse proxy strips it. The RFC 8414 / RFC 9728 "path-inserted" discovery
// URLs (https://host/.well-known/oauth-authorization-server/<name>, ...) are
// served as well, for proxies that route them here.
func New(o Options) (http.Handler, error) {
	base, err := BasePath(o.OAuth.PublicURL())
	if err != nil {
		return nil, err
	}

	r := chi.NewRouter()
	r.Use(authmw.SecurityHeaders)

	// Protected Resource Metadata (RFC 9728) — public, static.
	prm := []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/mcp",
	}
	// Authorization Server Metadata (RFC 8414) and OpenID discovery fallback.
	asm := []string{"/.well-known/oauth-authorization-server"}
	oidc := []string{"/.well-known/openid-configuration"}
	if base != "" {
		prm = append(prm,
			"/.well-known/oauth-protected-resource"+base,
			"/.well-known/oauth-protected-resource"+base+"/mcp")
		asm = append(asm, "/.well-known/oauth-authorization-server"+base)
		oidc = append(oidc, "/.well-known/openid-configuration"+base)
	}
	for _, p := range prm {
		r.Get(p, o.OAuth.HandleProtectedResourceMetadata)
	}
	for _, p := range asm {
		r.Get(p, o.OAuth.HandleMetadata)
	}
	for _, p := range oidc {
		r.Get(p, o.OAuth.HandleOpenIDConfiguration)
	}
	r.Get("/jwks.json", o.OAuth.HandleJWKS)

	// OAuth endpoints (no auth required, IP rate limited against brute force)
	r.Group(func(r chi.Router) {
		r.Use(authmw.IPRateLimit(o.RateLimit.OAuthRequestsPerMinute, o.RateLimit.OAuthBurst, o.TrustedProxies))
		r.Get("/authorize", o.OAuth.HandleAuthorize)
		r.Post("/token", o.OAuth.HandleToken)
	})

	// MCP endpoint (rate limited + Bearer token required)
	resourceMetadataURL := o.OAuth.PublicURL() + "/.well-known/oauth-protected-resource"
	r.Group(func(r chi.Router) {
		r.Use(authmw.RateLimit(o.RateLimit))
		r.Use(authmw.BearerAuth(o.OAuth, o.Tokens, resourceMetadataURL))
		r.Handle("/mcp", o.MCP)
	})

	// Favicon (embedded SVG — overrides parent domain favicon for Custom Connector icon)
	r.Get("/favicon.ico", serveFavicon)
	r.Get("/favicon.svg", serveFavicon)

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	return stripPrefix(base, r), nil
}

// stripPrefix removes the base path from matching requests and leaves the
// rest untouched (already-stripped requests and root discovery URLs).
func stripPrefix(base string, next http.Handler) http.Handler {
	if base == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == base || strings.HasPrefix(p, base+"/") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(p, base)
			if r2.URL.Path == "" {
				r2.URL.Path = "/"
			}
			r2.URL.RawPath = ""
			next.ServeHTTP(w, r2)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Favicon — yellow-green tilted rounded square with dark "L".
const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">
<g transform="rotate(-3 256 256)">
<rect x="18" y="18" width="476" height="476" rx="95" fill="#c8ff00"/>
<g fill="#0a0a0f">
  <rect x="166" y="120" width="60" height="272" rx="8"/>
  <rect x="166" y="332" width="190" height="60" rx="8"/>
</g>
</g>
</svg>`

func serveFavicon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(faviconSVG))
}
