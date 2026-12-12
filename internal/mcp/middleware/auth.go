package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/sketchain/litmus/internal/auth"
	"github.com/sketchain/litmus/internal/registry"
)

// TokenResolver maps project / thread tokens to an identity.
type TokenResolver interface {
	ResolveToken(ctx context.Context, token string) (*registry.Identity, error)
}

// BearerAuth authenticates every request on /mcp and stores the caller
// identity in the request context:
//   - pt_... project token  → project identity
//   - tt_... thread token   → thread identity
//   - anything else         → OAuth 2.1 access token → main thread, tagged
//     with the OAuth client that obtained it
//
// The resourceMetadataURL is included in the WWW-Authenticate header per RFC 9728.
func BearerAuth(oauth *auth.OAuthServer, tokens TokenResolver, resourceMetadataURL string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := r.Header.Get("Authorization")
			if header == "" {
				challengeAuth(w, resourceMetadataURL, "missing Authorization header")
				return
			}

			parts := strings.SplitN(header, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
				challengeAuth(w, resourceMetadataURL, "invalid Authorization header format")
				return
			}

			token := strings.TrimSpace(parts[1])
			var who *registry.Identity
			if registry.IsRegistryToken(token) {
				id, err := tokens.ResolveToken(r.Context(), token)
				if err != nil {
					if !errors.Is(err, registry.ErrUnknownToken) {
						slog.Error("token lookup failed", "error", err)
						http.Error(w, "internal error", http.StatusInternalServerError)
						return
					}
					invalidToken(w, resourceMetadataURL, "invalid or revoked token")
					return
				}
				who = id
			} else {
				claims, err := oauth.ValidateAccessToken(token)
				if err != nil {
					slog.Debug("token validation failed", "error", err)
					invalidToken(w, resourceMetadataURL, "invalid or expired token")
					return
				}
				who = &registry.Identity{
					Kind:       registry.KindMain,
					ClientID:   claims.ClientID,
					ClientName: oauth.ClientName(claims.ClientID),
				}
			}

			next.ServeHTTP(w, r.WithContext(registry.WithIdentity(r.Context(), who)))
		})
	}
}

// challengeAuth sends a 401 with a Bearer challenge for unauthenticated requests.
// Includes resource_metadata URL per MCP spec (RFC 9728) so clients can discover the auth server.
func challengeAuth(w http.ResponseWriter, resourceMetadataURL, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+resourceMetadataURL+`"`)
	http.Error(w, msg, http.StatusUnauthorized)
}

// invalidToken sends a 401 for requests with an invalid/expired Bearer token.
func invalidToken(w http.ResponseWriter, resourceMetadataURL, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", resource_metadata="`+resourceMetadataURL+`"`)
	http.Error(w, msg, http.StatusUnauthorized)
}
