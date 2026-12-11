package router

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/btouchard/herald/internal/auth"
	"github.com/btouchard/herald/internal/config"
	heraldmcp "github.com/btouchard/herald/internal/mcp"
	"github.com/btouchard/herald/internal/registry"
	"github.com/btouchard/herald/internal/store"
	_ "modernc.org/sqlite"
)

const (
	testClientID     = "test-client"
	testClientSecret = "test-secret"
	testRedirect     = "https://claude.ai/api/mcp/auth_callback"
)

type env struct {
	srv       *httptest.Server
	reg       *registry.Service
	dbPath    string
	publicURL string
	prefix    string
}

func newEnv(t *testing.T, publicURL string) *env {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := store.NewSQLiteStore(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	reg := registry.NewService(db)
	cfg := config.Defaults().Auth
	cfg.ClientID = testClientID
	cfg.ClientSecret = testClientSecret
	oauth := auth.NewOAuthServerWithStore(cfg, publicURL, auth.NewSQLiteAuthStore(db))
	mcpServer := heraldmcp.NewServer(&heraldmcp.Deps{Registry: reg, MCPURL: publicURL + "/mcp", Version: "test"})

	h, err := New(Options{OAuth: oauth, Tokens: reg, MCP: server.NewStreamableHTTPServer(mcpServer)})
	require.NoError(t, err)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	prefix, err := BasePath(publicURL)
	require.NoError(t, err)
	return &env{srv: srv, reg: reg, dbPath: dbPath, publicURL: publicURL, prefix: prefix}
}

// local maps a public URL onto the test server, as the reverse proxy would.
func (e *env) local(t *testing.T, public string) string {
	t.Helper()
	u, err := url.Parse(public)
	require.NoError(t, err)
	return e.srv.URL + u.Path
}

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func getJSON(t *testing.T, rawURL string) map[string]any {
	t.Helper()
	resp, err := http.Get(rawURL) //nolint:gosec,noctx // test server URL
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode, rawURL)
	var out map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out
}

// oauthFlow runs authorize → token against the given endpoints (public URLs)
// and returns the access token.
func (e *env) oauthFlow(t *testing.T, authorizeURL, tokenURL string) string {
	t.Helper()
	verifier := "verifier-0123456789-0123456789-0123456789-abcdef"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {testClientID},
		"redirect_uri":          {testRedirect},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"st"},
	}
	resp, err := noRedirect().Get(e.local(t, authorizeURL) + "?" + q.Encode())
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	code := loc.Query().Get("code")
	require.NotEmpty(t, code, "authorization code in redirect: %s", loc)

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {testClientID},
		"client_secret": {testClientSecret},
		"redirect_uri":  {testRedirect},
		"code_verifier": {verifier},
	}
	resp, err = http.PostForm(e.local(t, tokenURL), form) //nolint:gosec,noctx // test server URL
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var tok map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&tok))
	access, _ := tok["access_token"].(string)
	require.NotEmpty(t, access)
	return access
}

// mainToken obtains a main-thread token through regular discovery.
func (e *env) mainToken(t *testing.T) string {
	t.Helper()
	meta := getJSON(t, e.local(t, e.publicURL+"/.well-known/oauth-authorization-server"))
	return e.oauthFlow(t, meta["authorization_endpoint"].(string), meta["token_endpoint"].(string))
}

func (e *env) connect(t *testing.T, mcpURL, token string) *client.Client {
	t.Helper()
	c, err := client.NewStreamableHttpClient(mcpURL, transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer " + token}))
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, c.Start(ctx))
	t.Cleanup(func() { _ = c.Close() })
	init := mcp.InitializeRequest{}
	init.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	init.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "1"}
	_, err = c.Initialize(ctx, init)
	require.NoError(t, err)
	return c
}

func call(t *testing.T, c *client.Client, tool string, args map[string]any) (string, bool) {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Name = tool
	req.Params.Arguments = args
	res, err := c.CallTool(context.Background(), req)
	require.NoError(t, err)
	var b strings.Builder
	for _, content := range res.Content {
		if tc, ok := content.(mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func toolNames(t *testing.T, c *client.Client) []string {
	t.Helper()
	res, err := c.ListTools(context.Background(), mcp.ListToolsRequest{})
	require.NoError(t, err)
	names := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

// --- Subpath deployment ---

func TestSubpath_DiscoveryAndOAuthFlow_WorkUnderPrefix(t *testing.T) {
	t.Parallel()
	const public = "https://mcp.example.test/status"
	e := newEnv(t, public)

	// 1. Unauthenticated MCP request → 401 pointing at the prefixed resource metadata.
	resp, err := http.Post(e.srv.URL+"/status/mcp", "application/json", strings.NewReader(`{}`)) //nolint:noctx // test
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Equal(t, `Bearer resource_metadata="`+public+`/.well-known/oauth-protected-resource"`, resp.Header.Get("WWW-Authenticate"))

	// 2. Protected resource metadata (RFC 9728), at the prefixed location and the
	//    path-inserted root location.
	for _, p := range []string{
		"/status/.well-known/oauth-protected-resource",
		"/status/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-protected-resource/status/mcp",
		"/.well-known/oauth-protected-resource/status",
	} {
		prm := getJSON(t, e.srv.URL+p)
		assert.Equal(t, public+"/mcp", prm["resource"], p)
		assert.Equal(t, []any{public}, prm["authorization_servers"], p)
	}

	// 3. Authorization server metadata (RFC 8414): path-inserted, prefixed, and
	//    OpenID discovery fallbacks all advertise prefixed endpoints.
	for _, p := range []string{
		"/.well-known/oauth-authorization-server/status",
		"/status/.well-known/oauth-authorization-server",
		"/.well-known/openid-configuration/status",
		"/status/.well-known/openid-configuration",
	} {
		meta := getJSON(t, e.srv.URL+p)
		assert.Equal(t, public, meta["issuer"], p)
		assert.Equal(t, public+"/authorize", meta["authorization_endpoint"], p)
		assert.Equal(t, public+"/token", meta["token_endpoint"], p)
		assert.Contains(t, meta["code_challenge_methods_supported"], "S256", p)
	}
	jwks := getJSON(t, e.srv.URL+"/status/jwks.json")
	assert.Equal(t, []any{}, jwks["keys"])

	// 4. Full OAuth flow via the advertised (prefixed) endpoints, then MCP.
	meta := getJSON(t, e.srv.URL+"/.well-known/oauth-authorization-server/status")
	token := e.oauthFlow(t, meta["authorization_endpoint"].(string), meta["token_endpoint"].(string))

	c := e.connect(t, e.srv.URL+"/status/mcp", token)
	assert.Contains(t, toolNames(t, c), "project_overview")
	out, isErr := call(t, c, "create_project", map[string]any{"name": "demo"})
	require.False(t, isErr, out)
	assert.Contains(t, out, "pt_")
}

func TestSubpath_WhenProxyStripsPrefix_RoutesStillWork(t *testing.T) {
	t.Parallel()
	const public = "https://mcp.example.test/status"
	e := newEnv(t, public)

	meta := getJSON(t, e.srv.URL+"/.well-known/oauth-authorization-server")
	assert.Equal(t, public+"/token", meta["token_endpoint"], "URLs keep the public prefix")
	prm := getJSON(t, e.srv.URL+"/.well-known/oauth-protected-resource")
	assert.Equal(t, public+"/mcp", prm["resource"])

	// Exchange against stripped paths directly.
	token := e.oauthFlow(t, "http://x/authorize", "http://x/token")
	c := e.connect(t, e.srv.URL+"/mcp", token)
	out, isErr := call(t, c, "project_overview", nil)
	require.False(t, isErr, out)

	resp, err := http.Get(e.srv.URL + "/status/health") //nolint:noctx // test
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestSubpath_UnknownPathsOutsidePrefix_Return404(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "https://mcp.example.test/status")

	for _, p := range []string{"/statusx/mcp", "/other/.well-known/oauth-authorization-server", "/.well-known/oauth-authorization-server/other"} {
		resp, err := http.Get(e.srv.URL + p) //nolint:noctx // test
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, p)
	}
}

func TestRootDeployment_DiscoveryWithoutPrefix(t *testing.T) {
	t.Parallel()
	const public = "https://status.example.test"
	e := newEnv(t, public)

	meta := getJSON(t, e.srv.URL+"/.well-known/oauth-authorization-server")
	assert.Equal(t, public+"/authorize", meta["authorization_endpoint"])
	token := e.oauthFlow(t, meta["authorization_endpoint"].(string), meta["token_endpoint"].(string))
	c := e.connect(t, e.srv.URL+"/mcp", token)
	_, isErr := call(t, c, "project_overview", nil)
	assert.False(t, isErr)
}

// --- Permission matrix ---

var allTools = []string{
	"add_todo", "create_project", "get_my_thread", "get_thread", "hide_self", "hide_thread",
	"list_threads", "open_thread", "project_overview", "remove_todo", "rename_thread",
	"rotate_project_token", "set_current", "set_status", "unhide_thread", "update_project_info", "update_todo",
}

// expected permission matrix: tool → identity kinds allowed.
var matrix = map[string]map[registry.Kind]bool{
	"create_project":       {registry.KindMain: true},
	"rotate_project_token": {registry.KindMain: true},
	"update_project_info":  {registry.KindMain: true},
	"project_overview":     {registry.KindMain: true},
	"list_threads":         {registry.KindMain: true},
	"get_thread":           {registry.KindMain: true},
	"rename_thread":        {registry.KindMain: true},
	"hide_thread":          {registry.KindMain: true},
	"unhide_thread":        {registry.KindMain: true},
	"open_thread":          {registry.KindMain: true, registry.KindProject: true},
	"get_my_thread":        {registry.KindThread: true},
	"hide_self":            {registry.KindThread: true},
	"set_current":          {registry.KindMain: true, registry.KindThread: true},
	"set_status":           {registry.KindMain: true, registry.KindThread: true},
	"add_todo":             {registry.KindMain: true, registry.KindThread: true},
	"update_todo":          {registry.KindMain: true, registry.KindThread: true},
	"remove_todo":          {registry.KindMain: true, registry.KindThread: true},
}

type seeded struct {
	projectToken string
	threadID     string
	threadToken  string
	todo1, todo2 string
}

func seed(t *testing.T, e *env) seeded {
	t.Helper()
	ctx := context.Background()
	main := &registry.Identity{Kind: registry.KindMain}
	_, ptok, err := e.reg.CreateProject(ctx, main, "alpha", "")
	require.NoError(t, err)
	pwho, err := e.reg.ResolveToken(ctx, ptok)
	require.NoError(t, err)
	th, _, ttok, err := e.reg.OpenThread(ctx, pwho, "", "worker")
	require.NoError(t, err)
	t1, err := e.reg.AddTodo(ctx, main, th.ID, "one")
	require.NoError(t, err)
	t2, err := e.reg.AddTodo(ctx, main, th.ID, "two")
	require.NoError(t, err)
	return seeded{projectToken: ptok, threadID: th.ID, threadToken: ttok, todo1: t1.ID, todo2: t2.ID}
}

// argsFor returns valid arguments, so an allowed call succeeds and a denied
// call can only fail on permissions.
func argsFor(tool string, s seeded, k registry.Kind) map[string]any {
	threadID := s.threadID
	if k == registry.KindThread {
		threadID = "" // thread tokens address their own thread implicitly
	}
	withThread := func(m map[string]any) map[string]any {
		if threadID != "" {
			m["thread_id"] = threadID
		}
		return m
	}
	switch tool {
	case "create_project":
		return map[string]any{"name": "new-" + k.String()}
	case "rotate_project_token":
		return map[string]any{"project": "alpha"}
	case "update_project_info":
		return map[string]any{"project": "alpha", "goal": "g"}
	case "project_overview":
		return map[string]any{"project": "alpha"}
	case "list_threads":
		return map[string]any{}
	case "get_thread", "hide_thread", "unhide_thread":
		return map[string]any{"thread_id": s.threadID}
	case "rename_thread":
		return map[string]any{"thread_id": s.threadID, "name": "renamed"}
	case "open_thread":
		if k == registry.KindMain {
			return map[string]any{"project": "alpha"}
		}
		return map[string]any{}
	case "set_current":
		return withThread(map[string]any{"text": "busy"})
	case "set_status":
		return withThread(map[string]any{"status": "blocked"})
	case "add_todo":
		return withThread(map[string]any{"text": "three"})
	case "update_todo":
		return withThread(map[string]any{"todo_id": s.todo1, "state": "done"})
	case "remove_todo":
		return withThread(map[string]any{"todo_id": s.todo2})
	default:
		return map[string]any{}
	}
}

func TestPermissionMatrix_EveryIdentityTimesEveryTool(t *testing.T) {
	t.Parallel()
	require.Len(t, matrix, len(allTools))

	for _, kind := range []registry.Kind{registry.KindMain, registry.KindProject, registry.KindThread} {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, "https://mcp.example.test/status")
			s := seed(t, e)
			var token string
			switch kind {
			case registry.KindMain:
				token = e.mainToken(t)
			case registry.KindProject:
				token = s.projectToken
			case registry.KindThread:
				token = s.threadToken
			}
			c := e.connect(t, e.srv.URL+"/status/mcp", token)

			// tools/list shows exactly the allowed tools.
			var want []string
			for _, tool := range allTools {
				if matrix[tool][kind] {
					want = append(want, tool)
				}
			}
			assert.Equal(t, want, toolNames(t, c))

			// tools/call: allowed calls succeed, denied calls fail explicitly.
			for _, tool := range allTools {
				out, isErr := call(t, c, tool, argsFor(tool, s, kind))
				if matrix[tool][kind] {
					assert.False(t, isErr, "%s as %s should be allowed: %s", tool, kind, out)
				} else {
					assert.True(t, isErr, "%s as %s should be denied", tool, kind)
					assert.Contains(t, out, "[forbidden]", "%s as %s: %s", tool, kind, out)
				}
			}
		})
	}
}

func TestThreadToken_NamingAnotherThread_IsForbiddenOverHTTP(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "https://mcp.example.test/status")
	s := seed(t, e)
	ctx := context.Background()
	pwho, err := e.reg.ResolveToken(ctx, s.projectToken)
	require.NoError(t, err)
	other, _, _, err := e.reg.OpenThread(ctx, pwho, "", "other")
	require.NoError(t, err)

	c := e.connect(t, e.srv.URL+"/status/mcp", s.threadToken)
	for _, tool := range []string{"set_current", "set_status", "add_todo", "update_todo", "remove_todo"} {
		args := argsFor(tool, s, registry.KindThread)
		args["thread_id"] = other.ID
		out, isErr := call(t, c, tool, args)
		assert.True(t, isErr, tool)
		assert.Contains(t, out, "[forbidden]", tool)
	}
}

// --- Tokens over HTTP ---

func TestTokens_InvalidOrRotatedTokens_AreRejectedWith401(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "https://mcp.example.test/status")
	s := seed(t, e)

	status := func(token string) int {
		req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/status/mcp", strings.NewReader(`{}`)) //nolint:noctx // test
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusUnauthorized, status("pt_unknown"))
	assert.Equal(t, http.StatusUnauthorized, status("tt_unknown"))
	assert.Equal(t, http.StatusUnauthorized, status("not-a-jwt"))

	main := e.mainToken(t)
	c := e.connect(t, e.srv.URL+"/status/mcp", main)
	out, isErr := call(t, c, "rotate_project_token", map[string]any{"project": "alpha"})
	require.False(t, isErr, out)
	assert.Equal(t, http.StatusUnauthorized, status(s.projectToken), "old project token revoked immediately")

	newToken := out[strings.Index(out, "pt_"):]
	newToken = strings.Fields(newToken)[0]
	pc := e.connect(t, e.srv.URL+"/status/mcp", newToken)
	_, isErr = call(t, pc, "open_thread", nil)
	assert.False(t, isErr, "new project token works")
}

func TestTokens_PlaintextNeverPersisted(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "https://mcp.example.test/status")
	s := seed(t, e)

	db, err := sql.Open("sqlite", e.dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	for _, table := range []string{"projects", "threads", "todos", "events"} {
		rows, err := db.Query(fmt.Sprintf("SELECT * FROM %s", table)) //nolint:gosec // fixed table names
		require.NoError(t, err)
		cols, err := rows.Columns()
		require.NoError(t, err)
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			require.NoError(t, rows.Scan(ptrs...))
			for _, v := range vals {
				str := fmt.Sprint(v)
				assert.NotContains(t, str, s.projectToken, table)
				assert.NotContains(t, str, s.threadToken, table)
			}
		}
		require.NoError(t, rows.Err())
		_ = rows.Close()
	}
}

func TestHideSelf_ThenAnyToolCallWithSameToken_AutoUnhides(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "https://mcp.example.test/status")
	s := seed(t, e)
	main := e.connect(t, e.srv.URL+"/status/mcp", e.mainToken(t))
	tc := e.connect(t, e.srv.URL+"/status/mcp", s.threadToken)

	_, isErr := call(t, tc, "hide_self", nil)
	require.False(t, isErr)
	out, _ := call(t, main, "list_threads", nil)
	assert.Contains(t, out, "No matching threads", "hidden thread is not listed")

	// Protocol traffic that is not a tool call (tools/list) does not reclaim.
	_ = toolNames(t, tc)
	out, _ = call(t, main, "list_threads", nil)
	assert.Contains(t, out, "No matching threads")

	// Any tool call with the original token does.
	out, isErr = call(t, tc, "get_my_thread", nil)
	require.False(t, isErr, out)
	assert.Contains(t, out, "自动取消隐藏")
	out, _ = call(t, main, "list_threads", nil)
	assert.Contains(t, out, s.threadID)

	// Main can hide it again; the thread token brings it back on its next call.
	_, isErr = call(t, main, "hide_thread", map[string]any{"thread_id": s.threadID})
	require.False(t, isErr)
	_, isErr = call(t, tc, "set_current", map[string]any{"text": "back"})
	require.False(t, isErr)
	out, _ = call(t, main, "get_thread", map[string]any{"thread_id": s.threadID})
	assert.NotContains(t, out, "已隐藏")
	assert.Contains(t, out, "auto_unhide")
}

func TestOverviewOutput_ShowsProjectLayerAndThreadLines(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "https://mcp.example.test/status")
	s := seed(t, e)
	main := e.connect(t, e.srv.URL+"/status/mcp", e.mainToken(t))

	_, isErr := call(t, main, "update_project_info", map[string]any{"project": "alpha", "goal": "Ship v1", "decisions": "- SQLite"})
	require.False(t, isErr)
	_, isErr = call(t, main, "set_current", map[string]any{"thread_id": s.threadID, "text": "writing tests"})
	require.False(t, isErr)
	_, isErr = call(t, main, "update_todo", map[string]any{"thread_id": s.threadID, "todo_id": s.todo1, "state": "done"})
	require.False(t, isErr)

	out, isErr := call(t, main, "project_overview", map[string]any{"project": "alpha"})
	require.False(t, isErr)
	for _, want := range []string{"Ship v1", "- SQLite", "worker", s.threadID, "writing tests", "1/2"} {
		assert.Contains(t, out, want)
	}
	out, isErr = call(t, main, "project_overview", nil)
	require.False(t, isErr)
	assert.Contains(t, out, "alpha")
	assert.Contains(t, out, "1/2")
}
