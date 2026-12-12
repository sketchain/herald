package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/sketchain/litmus/internal/config"
)

// Client is one registered OAuth client. Tokens are signed with a key
// derived from the client's own secret, so rotating one client's secret
// invalidates only that client's tokens.
type Client struct {
	ID           string
	Name         string
	redirectURIs []string
	secretHash   [sha256.Size]byte // SHA-256 of the client secret — never stored in plaintext
	signingKey   []byte            // HMAC key for this client's JWTs
}

// OAuthServer implements OAuth 2.1 with PKCE for the main-thread clients
// (claude.ai Custom Connector, Litmus-iOS, ...).
type OAuthServer struct {
	clients   map[string]*Client
	publicURL string

	accessTTL  time.Duration
	refreshTTL time.Duration

	store AuthStore
}

// NewOAuthServer creates an OAuth 2.1 server from config with in-memory storage.
func NewOAuthServer(cfg config.AuthConfig, publicURL string) (*OAuthServer, error) {
	return NewOAuthServerWithStore(cfg, publicURL, NewMemoryAuthStore())
}

// NewOAuthServerWithStore creates an OAuth 2.1 server with the given auth store.
// Every client must have a non-empty secret.
func NewOAuthServerWithStore(cfg config.AuthConfig, publicURL string, store AuthStore) (*OAuthServer, error) {
	if len(cfg.Clients) == 0 {
		return nil, errors.New("no OAuth client configured")
	}
	clients := make(map[string]*Client, len(cfg.Clients))
	for _, c := range cfg.Clients {
		if c.ID == "" || c.Secret == "" {
			return nil, fmt.Errorf("OAuth client %q has no id or no secret", c.ID)
		}
		if _, dup := clients[c.ID]; dup {
			return nil, fmt.Errorf("duplicate OAuth client id %q", c.ID)
		}
		mac := hmac.New(sha256.New, []byte(c.Secret))
		mac.Write([]byte("litmus-jwt-signing-key"))
		clients[c.ID] = &Client{
			ID:           c.ID,
			Name:         c.Name,
			redirectURIs: append([]string(nil), c.RedirectURIs...),
			secretHash:   sha256.Sum256([]byte(c.Secret)),
			signingKey:   mac.Sum(nil),
		}
	}

	accessTTL := cfg.AccessTokenTTL
	if accessTTL == 0 {
		accessTTL = time.Hour
	}
	refreshTTL := cfg.RefreshTokenTTL
	if refreshTTL == 0 {
		refreshTTL = 30 * 24 * time.Hour
	}

	return &OAuthServer{
		clients:    clients,
		publicURL:  strings.TrimRight(publicURL, "/"),
		accessTTL:  accessTTL,
		refreshTTL: refreshTTL,
		store:      store,
	}, nil
}

// client returns the registered client with this ID, or nil.
func (s *OAuthServer) client(id string) *Client {
	return s.clients[id]
}

// ClientName returns the display name of a registered client ("" if unknown).
func (s *OAuthServer) ClientName(id string) string {
	if c := s.client(id); c != nil {
		return c.Name
	}
	return ""
}

// authenticate returns the client when id and secret match a registered client.
// The secret is compared in constant time.
func (s *OAuthServer) authenticate(id, secret string) *Client {
	c := s.client(id)
	if c == nil {
		return nil
	}
	h := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(h[:], c.secretHash[:]) != 1 {
		return nil
	}
	return c
}

// allowsRedirect checks the URI against the client's allowlist (exact match).
func (c *Client) allowsRedirect(uri string) bool {
	return slices.Contains(c.redirectURIs, uri)
}

// PublicURL returns the externally visible base URL (scheme, host and any path prefix).
func (s *OAuthServer) PublicURL() string {
	return s.publicURL
}

// HandleMetadata serves the OAuth 2.1 server metadata (RFC 8414).
// GET /.well-known/oauth-authorization-server
// All URLs are derived from the public URL and therefore keep its path prefix.
func (s *OAuthServer) HandleMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.authServerMetadata())
}

// HandleOpenIDConfiguration serves the same metadata at the OpenID discovery
// location. MCP clients probe {prefix}/.well-known/openid-configuration as the
// last discovery fallback, which is the only candidate that stays under the
// path prefix when a reverse proxy routes nothing else to this server. The
// OIDC-required fields are present so such clients accept the document; no
// ID tokens are ever issued.
// GET /.well-known/openid-configuration
func (s *OAuthServer) HandleOpenIDConfiguration(w http.ResponseWriter, r *http.Request) {
	metadata := s.authServerMetadata()
	metadata["jwks_uri"] = s.publicURL + "/jwks.json"
	metadata["subject_types_supported"] = []string{"public"}
	metadata["id_token_signing_alg_values_supported"] = []string{"RS256"}
	writeJSON(w, metadata)
}

// HandleJWKS serves an empty key set: access tokens are opaque to clients.
// GET /jwks.json
func (s *OAuthServer) HandleJWKS(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{"keys": []interface{}{}})
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *OAuthServer) authServerMetadata() map[string]interface{} {
	return map[string]interface{}{
		"issuer":                                s.publicURL,
		"authorization_endpoint":                s.publicURL + "/authorize",
		"token_endpoint":                        s.publicURL + "/token",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic"},
	}
}

// HandleProtectedResourceMetadata serves the Protected Resource Metadata (RFC 9728).
// GET /.well-known/oauth-protected-resource
func (s *OAuthServer) HandleProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	metadata := map[string]interface{}{
		"resource":                 s.publicURL + "/mcp",
		"authorization_servers":    []string{s.publicURL},
		"bearer_methods_supported": []string{"header"},
	}
	writeJSON(w, metadata)
}

// HandleAuthorize handles the authorization endpoint.
// GET /oauth/authorize
func (s *OAuthServer) HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	responseType := q.Get("response_type")
	clientID := q.Get("client_id")
	redirectURI := q.Get("redirect_uri")
	codeChallenge := q.Get("code_challenge")
	codeChallengeMethod := q.Get("code_challenge_method")
	state := q.Get("state")
	scope := q.Get("scope")

	// Validate client_id and redirect_uri BEFORE any redirect to prevent open
	// redirect. If either is invalid, respond with HTTP 400 JSON — never
	// redirect to an untrusted URI.
	client := s.client(clientID)
	if client == nil {
		slog.Warn("authorization request with unknown client_id", "client_id", clientID)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error":             "invalid_client",
			"error_description": "unknown client_id",
		})
		return
	}
	if redirectURI == "" || !client.allowsRedirect(redirectURI) {
		slog.Warn("authorization request with invalid redirect_uri",
			"redirect_uri", redirectURI,
			"client_id", clientID)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error":             "invalid_request",
			"error_description": "redirect_uri is missing or not registered",
		})
		return
	}

	if responseType != "code" {
		oauthError(w, r, redirectURI, state, "unsupported_response_type", "only 'code' is supported")
		return
	}

	// PKCE is mandatory per OAuth 2.1 — reject requests without code_challenge.
	if codeChallenge == "" {
		oauthError(w, r, redirectURI, state, "invalid_request", "code_challenge is required (PKCE)")
		return
	}

	if codeChallengeMethod != "S256" {
		oauthError(w, r, redirectURI, state, "invalid_request", "code_challenge_method must be S256")
		return
	}

	// For MVP: auto-approve (no login page yet).
	// Generate authorization code and redirect.
	code, codeHash := generateCode()

	s.store.StoreCode(&AuthCode{
		CodeHash:      codeHash,
		ClientID:      clientID,
		RedirectURI:   redirectURI,
		CodeChallenge: codeChallenge,
		Scope:         scope,
		ExpiresAt:     time.Now().Add(10 * time.Minute),
	})

	slog.Info("authorization code issued",
		"client_id", clientID,
		"client", client.Name,
		"scope", scope)

	redirectURL := buildRedirect(redirectURI, map[string]string{
		"code":  code,
		"state": state,
	})

	http.Redirect(w, r, redirectURL, http.StatusFound)
}

// HandleToken handles the token endpoint.
// POST /oauth/token
func (s *OAuthServer) HandleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		tokenError(w, http.StatusBadRequest, "invalid_request", "malformed form data")
		return
	}

	grantType := r.FormValue("grant_type")

	switch grantType {
	case "authorization_code":
		s.handleAuthorizationCode(w, r)
	case "refresh_token":
		s.handleRefreshToken(w, r)
	default:
		tokenError(w, http.StatusBadRequest, "unsupported_grant_type", "")
	}
}

func (s *OAuthServer) handleAuthorizationCode(w http.ResponseWriter, r *http.Request) {
	code := r.FormValue("code")
	clientID, clientSecret := clientCredentials(r)
	redirectURI := r.FormValue("redirect_uri")
	codeVerifier := r.FormValue("code_verifier")

	client := s.authenticate(clientID, clientSecret)
	if client == nil {
		tokenError(w, http.StatusUnauthorized, "invalid_client", "")
		return
	}

	codeHash := HashToken(code)
	authCode, err := s.store.ConsumeCode(codeHash)
	if err != nil {
		tokenError(w, http.StatusBadRequest, "invalid_grant", err.Error())
		return
	}

	// The code is bound to the client it was issued to.
	if authCode.ClientID != client.ID {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "authorization code was issued to another client")
		return
	}

	// Verify redirect_uri matches the one used during authorization
	if redirectURI != authCode.RedirectURI {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
		return
	}

	// PKCE verification — always enforced, never optional.
	if codeVerifier == "" {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "code_verifier is required (PKCE)")
		return
	}
	if !verifyPKCE(codeVerifier, authCode.CodeChallenge) {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
		return
	}

	s.issueTokenPair(w, client, authCode.Scope)
}

func (s *OAuthServer) handleRefreshToken(w http.ResponseWriter, r *http.Request) {
	refreshToken := r.FormValue("refresh_token")
	clientID, clientSecret := clientCredentials(r)

	client := s.authenticate(clientID, clientSecret)
	if client == nil {
		tokenError(w, http.StatusUnauthorized, "invalid_client", "")
		return
	}

	// Verify the refresh token JWT with the authenticated client's key: a
	// token issued to another client fails here.
	claims, err := VerifyToken(refreshToken, client.signingKey)
	if err != nil {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "invalid refresh token")
		return
	}

	if claims.TokenType != "refresh" {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "not a refresh token")
		return
	}
	if claims.ClientID != client.ID {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "refresh token was issued to another client")
		return
	}

	// Check the token is stored, not revoked and bound to this client
	tokenHash := HashToken(refreshToken)
	stored, err := s.store.GetToken(tokenHash)
	if err != nil {
		tokenError(w, http.StatusBadRequest, "invalid_grant", err.Error())
		return
	}
	if stored.ClientID != client.ID || stored.TokenType != "refresh" {
		tokenError(w, http.StatusBadRequest, "invalid_grant", "refresh token was issued to another client")
		return
	}

	// Revoke old refresh token (rotation)
	s.store.RevokeToken(tokenHash)

	s.issueTokenPair(w, client, claims.Scope)
}

func (s *OAuthServer) issueTokenPair(w http.ResponseWriter, client *Client, scope string) {
	now := time.Now()
	clientID := client.ID

	accessClaims := TokenClaims{
		Subject:   "litmus-user",
		ClientID:  clientID,
		Scope:     scope,
		TokenType: "access",
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(s.accessTTL).Unix(),
		Issuer:    s.publicURL,
	}

	accessToken, err := SignToken(accessClaims, client.signingKey)
	if err != nil {
		tokenError(w, http.StatusInternalServerError, "server_error", "failed to sign access token")
		return
	}

	refreshClaims := TokenClaims{
		Subject:   "litmus-user",
		ClientID:  clientID,
		Scope:     scope,
		TokenType: "refresh",
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(s.refreshTTL).Unix(),
		Issuer:    s.publicURL,
	}

	refreshToken, err := SignToken(refreshClaims, client.signingKey)
	if err != nil {
		tokenError(w, http.StatusInternalServerError, "server_error", "failed to sign refresh token")
		return
	}

	// Store tokens
	s.store.StoreToken(&StoredToken{
		TokenHash: HashToken(accessToken),
		TokenType: "access",
		ClientID:  clientID,
		Scope:     scope,
		ExpiresAt: now.Add(s.accessTTL),
	})

	s.store.StoreToken(&StoredToken{
		TokenHash: HashToken(refreshToken),
		TokenType: "refresh",
		ClientID:  clientID,
		Scope:     scope,
		ExpiresAt: now.Add(s.refreshTTL),
	})

	slog.Info("tokens issued", "client_id", clientID, "client", client.Name, "scope", scope)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"access_token":  accessToken,
		"token_type":    "Bearer",
		"expires_in":    int(s.accessTTL.Seconds()),
		"refresh_token": refreshToken,
		"scope":         scope,
	})
}

// clientCredentials reads client credentials from HTTP Basic auth
// (client_secret_basic) or, failing that, from the form (client_secret_post).
func clientCredentials(r *http.Request) (id, secret string) {
	if u, p, ok := r.BasicAuth(); ok {
		if du, err := url.QueryUnescape(u); err == nil {
			u = du
		}
		if dp, err := url.QueryUnescape(p); err == nil {
			p = dp
		}
		return u, p
	}
	return r.FormValue("client_id"), r.FormValue("client_secret")
}

// verifyPKCE checks that SHA256(code_verifier) == code_challenge
// using constant-time comparison to prevent timing attacks.
func verifyPKCE(codeVerifier, codeChallenge string) bool {
	h := sha256.Sum256([]byte(codeVerifier))
	computed := base64.RawURLEncoding.EncodeToString(h[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(codeChallenge)) == 1
}

func generateCode() (raw string, hash string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read always succeeds on supported platforms
	raw = hex.EncodeToString(b)
	hash = HashToken(raw)
	return
}

func buildRedirect(baseURI string, params map[string]string) string {
	u, err := url.Parse(baseURI)
	if err != nil {
		return baseURI
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func oauthError(w http.ResponseWriter, r *http.Request, redirectURI, state, errCode, desc string) {
	if redirectURI != "" {
		u := buildRedirect(redirectURI, map[string]string{
			"error":             errCode,
			"error_description": desc,
			"state":             state,
		})
		http.Redirect(w, r, u, http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":             errCode,
		"error_description": desc,
	})
}

func tokenError(w http.ResponseWriter, status int, errCode, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	resp := map[string]string{"error": errCode}
	if desc != "" {
		resp["error_description"] = desc
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// StartCleanupLoop runs periodic cleanup of expired tokens and codes.
func (s *OAuthServer) StartCleanupLoop(done <-chan struct{}) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.store.Cleanup()
		case <-done:
			return
		}
	}
}

// ValidateAccessToken verifies an access token string (for middleware).
// The token must be signed with the key of the client named in it, that
// client must still be configured, and the stored record must belong to it.
func (s *OAuthServer) ValidateAccessToken(tokenStr string) (*TokenClaims, error) {
	unverified, err := peekClaims(tokenStr)
	if err != nil {
		return nil, err
	}
	client := s.client(unverified.ClientID)
	if client == nil {
		return nil, errors.New("token issued to an unknown client")
	}

	claims, err := VerifyToken(tokenStr, client.signingKey)
	if err != nil {
		return nil, err
	}

	if claims.TokenType != "access" {
		return nil, errors.New("not an access token")
	}

	stored, err := s.store.GetToken(HashToken(tokenStr))
	if err != nil {
		return nil, fmt.Errorf("token not recognized: %w", err)
	}
	if stored.ClientID != client.ID || stored.TokenType != "access" {
		return nil, errors.New("token record belongs to another client")
	}

	return claims, nil
}
