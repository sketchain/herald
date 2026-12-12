package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sketchain/litmus/internal/config"
)

const (
	claudeRedirect = "https://claude.ai/api/mcp/auth_callback"
	iosRedirect    = "litmus://oauth/callback"
)

func twoClients(claudeSecret, iosSecret string) config.AuthConfig {
	return config.AuthConfig{Clients: []config.ClientConfig{
		{ID: "litmus-claude-ai", Name: "claude.ai", Secret: claudeSecret, RedirectURIs: []string{claudeRedirect}},
		{ID: "litmus-ios", Name: "iOS", Secret: iosSecret, RedirectURIs: []string{iosRedirect}},
	}}
}

func authorize(t *testing.T, s *OAuthServer, clientID, redirect string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	pkce := newTestPKCE()
	req := httptest.NewRequest("GET", "/authorize?"+url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"code_challenge":        {pkce.Challenge},
		"code_challenge_method": {"S256"},
	}.Encode(), nil)
	w := httptest.NewRecorder()
	s.HandleAuthorize(w, req)
	if w.Code != http.StatusFound {
		return w, ""
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	return w, loc.Query().Get("code")
}

func postToken(t *testing.T, s *OAuthServer, form url.Values) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("POST", "/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.HandleToken(w, req)
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return w.Code, out
}

func exchange(t *testing.T, s *OAuthServer, code, clientID, secret, redirect string) (int, map[string]any) {
	t.Helper()
	return postToken(t, s, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientID},
		"client_secret": {secret},
		"redirect_uri":  {redirect},
		"code_verifier": {newTestPKCE().Verifier},
	})
}

func refresh(t *testing.T, s *OAuthServer, token, clientID, secret string) (int, map[string]any) {
	t.Helper()
	return postToken(t, s, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {token},
		"client_id":     {clientID},
		"client_secret": {secret},
	})
}

func login(t *testing.T, s *OAuthServer, clientID, secret, redirect string) (access, refreshToken string) {
	t.Helper()
	_, code := authorize(t, s, clientID, redirect)
	require.NotEmpty(t, code)
	status, tok := exchange(t, s, code, clientID, secret, redirect)
	require.Equal(t, http.StatusOK, status, tok)
	return tok["access_token"].(string), tok["refresh_token"].(string)
}

func TestMultiClient_WhenEachClientLogsIn_ThenTokensCarryTheirClient(t *testing.T) {
	t.Parallel()
	s := mustOAuth(twoClients("sa", "sb"), "https://litmus.test")

	ca, _ := login(t, s, "litmus-claude-ai", "sa", claudeRedirect)
	ia, _ := login(t, s, "litmus-ios", "sb", iosRedirect)

	claims, err := s.ValidateAccessToken(ca)
	require.NoError(t, err)
	assert.Equal(t, "litmus-claude-ai", claims.ClientID)
	assert.Equal(t, "claude.ai", s.ClientName(claims.ClientID))
	claims, err = s.ValidateAccessToken(ia)
	require.NoError(t, err)
	assert.Equal(t, "litmus-ios", claims.ClientID)
	assert.Equal(t, "iOS", s.ClientName(claims.ClientID))
}

func TestMultiClient_WhenRedirectBelongsToAnotherClient_ThenAuthorizeRejects(t *testing.T) {
	t.Parallel()
	s := mustOAuth(twoClients("sa", "sb"), "https://litmus.test")

	w, code := authorize(t, s, "litmus-ios", claudeRedirect)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, code)
	assert.Empty(t, w.Header().Get("Location"), "never redirect to another client's URI")

	w, _ = authorize(t, s, "unknown", claudeRedirect)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, w.Header().Get("Location"))
}

func TestMultiClient_WhenCodeExchangedByAnotherClient_ThenInvalidGrant(t *testing.T) {
	t.Parallel()
	s := mustOAuth(twoClients("sa", "sb"), "https://litmus.test")

	_, code := authorize(t, s, "litmus-claude-ai", claudeRedirect)
	require.NotEmpty(t, code)
	status, out := exchange(t, s, code, "litmus-ios", "sb", claudeRedirect)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_grant", out["error"])
}

func TestMultiClient_WhenSecretOfAnotherClientUsed_ThenInvalidClient(t *testing.T) {
	t.Parallel()
	s := mustOAuth(twoClients("sa", "sb"), "https://litmus.test")

	_, code := authorize(t, s, "litmus-ios", iosRedirect)
	status, out := exchange(t, s, code, "litmus-ios", "sa", iosRedirect)
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "invalid_client", out["error"])
}

func TestMultiClient_WhenRefreshTokenUsedByAnotherClient_ThenInvalidGrant(t *testing.T) {
	t.Parallel()
	s := mustOAuth(twoClients("sa", "sb"), "https://litmus.test")

	_, rt := login(t, s, "litmus-claude-ai", "sa", claudeRedirect)
	status, out := refresh(t, s, rt, "litmus-ios", "sb")
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_grant", out["error"])

	// The rightful client can still refresh, and the new tokens stay bound to it.
	status, out = refresh(t, s, rt, "litmus-claude-ai", "sa")
	require.Equal(t, http.StatusOK, status, out)
	claims, err := s.ValidateAccessToken(out["access_token"].(string))
	require.NoError(t, err)
	assert.Equal(t, "litmus-claude-ai", claims.ClientID)
}

func TestMultiClient_WhenAccessTokenUsedAsRefresh_ThenRejected(t *testing.T) {
	t.Parallel()
	s := mustOAuth(twoClients("sa", "sb"), "https://litmus.test")

	at, _ := login(t, s, "litmus-ios", "sb", iosRedirect)
	status, _ := refresh(t, s, at, "litmus-ios", "sb")
	assert.Equal(t, http.StatusBadRequest, status)
}

func TestMultiClient_WhenOneSecretRotated_ThenOnlyThatClientsTokensFail(t *testing.T) {
	t.Parallel()
	store := NewMemoryAuthStore()
	before, err := NewOAuthServerWithStore(twoClients("sa", "sb"), "https://litmus.test", store)
	require.NoError(t, err)
	ca, _ := login(t, before, "litmus-claude-ai", "sa", claudeRedirect)
	ia, irt := login(t, before, "litmus-ios", "sb", iosRedirect)

	// Restart with a new iOS secret (rotate-secret --client litmus-ios).
	after, err := NewOAuthServerWithStore(twoClients("sa", "sb-rotated"), "https://litmus.test", store)
	require.NoError(t, err)

	_, err = after.ValidateAccessToken(ca)
	require.NoError(t, err, "claude.ai tokens survive")
	_, err = after.ValidateAccessToken(ia)
	require.Error(t, err, "iOS access token invalidated")
	status, _ := refresh(t, after, irt, "litmus-ios", "sb-rotated")
	assert.Equal(t, http.StatusBadRequest, status, "iOS refresh token invalidated")
}

func TestMultiClient_WhenClientRemovedFromConfig_ThenItsTokensFail(t *testing.T) {
	t.Parallel()
	store := NewMemoryAuthStore()
	before, err := NewOAuthServerWithStore(twoClients("sa", "sb"), "https://litmus.test", store)
	require.NoError(t, err)
	ia, _ := login(t, before, "litmus-ios", "sb", iosRedirect)

	cfg := twoClients("sa", "sb")
	cfg.Clients = cfg.Clients[:1]
	after, err := NewOAuthServerWithStore(cfg, "https://litmus.test", store)
	require.NoError(t, err)
	_, err = after.ValidateAccessToken(ia)
	assert.Error(t, err)
}

func TestNewOAuthServer_WhenClientHasNoSecret_ThenError(t *testing.T) {
	t.Parallel()
	_, err := NewOAuthServer(twoClients("sa", ""), "https://litmus.test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "litmus-ios")
}
