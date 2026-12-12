package router

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	iosHint    = "✏️ 用户在 iOS 上手动修改过"
	iosHintEN  = "edited by the user on iOS"
	iosLabel   = "用户（iOS）/ user (iOS)"
	statusMCP  = "/status/mcp"
	publicBase = "https://mcp.example.test/status"
)

// tokenPair runs the full OAuth flow for a client and returns both tokens.
func (e *env) tokenPair(t *testing.T, c testClient) (access, refresh string) {
	t.Helper()
	tok := e.exchange(t, e.codeExchangeForm(t, c, publicBase+"/authorize"), publicBase+"/token")
	return tok["access_token"].(string), tok["refresh_token"].(string)
}

func postTokenForm(t *testing.T, e *env, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(e.srv.URL+"/status/token", form) //nolint:gosec,noctx // test server URL
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return resp.StatusCode, out
}

// --- Tokens are bound to their OAuth client ---

func TestOAuthClients_WhenTokenUsedAcrossClients_ThenRejected(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)
	_, iosRefresh := e.tokenPair(t, iosClient)

	// An iOS authorization code cannot be exchanged with claude.ai credentials.
	form := e.codeExchangeForm(t, iosClient, publicBase+"/authorize")
	form.Set("client_id", claudeClient.id)
	form.Set("client_secret", claudeClient.secret)
	status, out := postTokenForm(t, e, form)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_grant", out["error"])

	// An iOS refresh token cannot be refreshed by claude.ai.
	status, out = postTokenForm(t, e, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {iosRefresh},
		"client_id":     {claudeClient.id},
		"client_secret": {claudeClient.secret},
	})
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_grant", out["error"])

	// One client's secret does not authenticate the other client.
	status, out = postTokenForm(t, e, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {iosRefresh},
		"client_id":     {iosClient.id},
		"client_secret": {claudeClient.secret},
	})
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "invalid_client", out["error"])

	// The rightful client still can.
	status, out = postTokenForm(t, e, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {iosRefresh},
		"client_id":     {iosClient.id},
		"client_secret": {iosClient.secret},
	})
	require.Equal(t, http.StatusOK, status, out)
	c := e.connect(t, e.srv.URL+statusMCP, out["access_token"].(string))
	_, isErr := call(t, c, "project_overview", nil)
	assert.False(t, isErr)
}

func TestOAuthClients_WhenRedirectOfOtherClient_ThenAuthorizeRefuses(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {iosClient.id},
		"redirect_uri":          {claudeClient.redirect},
		"code_challenge":        {"x"},
		"code_challenge_method": {"S256"},
	}
	resp, err := noRedirect().Get(e.srv.URL + "/status/authorize?" + q.Encode())
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Location"))
}

// --- Change source ---

func TestChangeSource_WhenUserEditsOnIOS_ThenEveryReaderSeesTheHint(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)
	s := seed(t, e)
	web := e.connect(t, e.srv.URL+statusMCP, e.mainTokenAs(t, claudeClient))
	ios := e.connect(t, e.srv.URL+statusMCP, e.mainTokenAs(t, iosClient))
	thread := e.connect(t, e.srv.URL+statusMCP, s.threadToken)

	// A second thread the iOS user does not touch.
	other := callResult(t, web, "open_thread", map[string]any{"project": "alpha", "name": "untouched"})
	require.False(t, other.IsError)
	otherID := structured(t, other)["thread"].(map[string]any)["id"].(string)

	// The user edits the seeded thread and the project on iOS.
	res := callResult(t, ios, "update_todo", map[string]any{"thread_id": s.threadID, "todo_id": s.todo1, "text": "one (by hand)"})
	require.False(t, res.IsError, resultText(res))
	th := structured(t, res)["thread"].(map[string]any)
	assert.Equal(t, "main:iOS", th["updated_by"])
	assert.Equal(t, true, th["updated_by_user"])
	res = callResult(t, ios, "update_project_info", map[string]any{"project": "alpha", "goal": "Ship v2"})
	require.False(t, res.IsError, resultText(res))
	p := structured(t, res)["project"].(map[string]any)
	assert.Equal(t, "main:iOS", p["updated_by"])
	assert.Equal(t, true, p["updated_by_user"])

	// Main (claude.ai) sees the hint in every read.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"project_overview", nil},
		{"project_overview", map[string]any{"project": "alpha"}},
		{"list_threads", nil},
		{"get_thread", map[string]any{"thread_id": s.threadID}},
	} {
		out, isErr := call(t, web, tc.tool, tc.args)
		require.False(t, isErr, out)
		assert.Contains(t, out, iosHint, "%s %v", tc.tool, tc.args)
		assert.Contains(t, out, iosHintEN, "%s %v", tc.tool, tc.args)
		assert.Contains(t, out, iosLabel, "%s %v", tc.tool, tc.args)
		assert.NotContains(t, out, "main:iOS", "%s: raw actor is rendered as the user", tc.tool)
	}
	out, _ := call(t, web, "get_thread", map[string]any{"thread_id": otherID})
	assert.NotContains(t, out, iosHint, "untouched thread has no hint")
	assert.Contains(t, out, "主线程（claude.ai）/ main (claude.ai)")

	res = callResult(t, web, "get_thread", map[string]any{"thread_id": s.threadID})
	ev := structured(t, res)["thread"].(map[string]any)["events"].([]any)[0].(map[string]any)
	assert.Equal(t, "main:iOS", ev["actor"])
	assert.Equal(t, true, ev["actor_is_user"])
	res = callResult(t, web, "project_overview", nil)
	ps := structured(t, res)["projects"].([]any)[0].(map[string]any)
	assert.Equal(t, true, ps["last_updated_by_user"])

	// The thread token sees the hint on its own thread only, without
	// project-level content or other threads.
	res = callResult(t, thread, "get_my_thread", nil)
	require.False(t, res.IsError)
	out = resultText(res)
	assert.Contains(t, out, iosHint)
	assert.NotContains(t, out, "Ship v2", "no project-level content")
	assert.NotContains(t, out, "untouched", "no other threads")
	assert.NotContains(t, out, otherID)
	my := structured(t, res)["thread"].(map[string]any)
	assert.Equal(t, s.threadID, my["id"])
	assert.Equal(t, true, my["updated_by_user"])
	assert.NotContains(t, my, "goal")

	// Once the thread writes again, it is the latest modifier.
	_, isErr := call(t, thread, "set_current", map[string]any{"text": "picked up the user's edit"})
	require.False(t, isErr)
	out, _ = call(t, thread, "get_my_thread", nil)
	assert.NotContains(t, out, iosHint)
	assert.Contains(t, out, "线程 / thread "+s.threadID)
}

func TestChangeSource_WhenClaudeEdits_ThenNoUserHint(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)
	s := seed(t, e)
	web := e.connect(t, e.srv.URL+statusMCP, e.mainToken(t))

	res := callResult(t, web, "set_status", map[string]any{"thread_id": s.threadID, "status": "blocked"})
	require.False(t, res.IsError)
	th := structured(t, res)["thread"].(map[string]any)
	assert.Equal(t, "main:claude.ai", th["updated_by"])
	assert.Equal(t, false, th["updated_by_user"])

	out, _ := call(t, web, "get_thread", map[string]any{"thread_id": s.threadID})
	assert.NotContains(t, out, iosHint)
	assert.Contains(t, out, "主线程（claude.ai）/ main (claude.ai)")
}

// --- update_project_info / project_overview options ---

func TestUpdateProjectInfo_OverHTTP_RenamesAndReportsConflicts(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)
	seed(t, e)
	web := e.connect(t, e.srv.URL+statusMCP, e.mainToken(t))

	_, isErr := call(t, web, "create_project", map[string]any{"name": "beta"})
	require.False(t, isErr)

	res := callResult(t, web, "update_project_info", map[string]any{"project": "alpha", "name": "beta"})
	assert.True(t, res.IsError)
	assert.Contains(t, resultText(res), "❌ [conflict]")
	sc := structured(t, res)
	assert.Equal(t, "conflict", sc["code"])
	assert.NotEmpty(t, sc["message"])

	res = callResult(t, web, "update_project_info", map[string]any{"project": "alpha", "name": "alpha-2", "description": "renamed"})
	require.False(t, res.IsError, resultText(res))
	p := structured(t, res)["project"].(map[string]any)
	assert.Equal(t, "alpha-2", p["name"])
	assert.Equal(t, "renamed", p["description"])
}

func TestProjectOverview_WhenIncludeHidden_ThenHiddenThreadsListed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)
	s := seed(t, e)
	web := e.connect(t, e.srv.URL+statusMCP, e.mainToken(t))
	_, isErr := call(t, web, "hide_thread", map[string]any{"thread_id": s.threadID})
	require.False(t, isErr)

	res := callResult(t, web, "project_overview", map[string]any{"project": "alpha"})
	require.False(t, res.IsError)
	d := structured(t, res)["project"].(map[string]any)
	assert.Empty(t, d["threads"])
	assert.Equal(t, false, d["include_hidden"])
	assert.EqualValues(t, 1, d["thread_counts"].(map[string]any)["hidden"])
	assert.NotContains(t, resultText(res), s.threadID)

	res = callResult(t, web, "project_overview", map[string]any{"project": "alpha", "include_hidden": true})
	require.False(t, res.IsError)
	d = structured(t, res)["project"].(map[string]any)
	threads := d["threads"].([]any)
	require.Len(t, threads, 1)
	assert.Equal(t, true, threads[0].(map[string]any)["hidden"])
	assert.Contains(t, resultText(res), s.threadID)
	assert.Contains(t, resultText(res), "🙈 hidden")
}

// --- structuredContent ---

func TestStructuredContent_ProjectOverviewAllScope_MatchesSchema(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)
	web := e.connect(t, e.srv.URL+statusMCP, e.mainToken(t))
	schemas := outputSchemas(t, web)

	// Empty registry: projects is an empty array, not missing.
	res := callResult(t, web, "project_overview", nil)
	sc := structured(t, res)
	assert.Empty(t, validateSchema(schemas["project_overview"], sc, ""))
	assert.Equal(t, "all", sc["scope"])
	assert.Equal(t, []any{}, sc["projects"])

	s := seed(t, e)
	_, isErr := call(t, web, "update_todo", map[string]any{"thread_id": s.threadID, "todo_id": s.todo1, "state": "done"})
	require.False(t, isErr)
	res = callResult(t, web, "project_overview", nil)
	sc = structured(t, res)
	assert.Empty(t, validateSchema(schemas["project_overview"], sc, ""))
	p := sc["projects"].([]any)[0].(map[string]any)
	assert.Equal(t, "alpha", p["name"])
	assert.EqualValues(t, 1, p["todos_done"])
	assert.EqualValues(t, 2, p["todos_total"])
	assert.EqualValues(t, 1, p["thread_counts"].(map[string]any)["active"])
	assert.Equal(t, "main:claude.ai", p["last_updated_by"])
}

func TestStructuredContent_NotFoundAndInvalid_CarryCode(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)
	web := e.connect(t, e.srv.URL+statusMCP, e.mainToken(t))

	for _, tc := range []struct {
		tool string
		args map[string]any
		code string
	}{
		{"get_thread", map[string]any{"thread_id": "thr_missing"}, "not_found"},
		{"set_status", map[string]any{"thread_id": "thr_missing", "status": "done"}, "not_found"},
		{"create_project", map[string]any{"name": " "}, "invalid_argument"},
		{"update_project_info", map[string]any{"project": "nope", "goal": "x"}, "not_found"},
	} {
		res := callResult(t, web, tc.tool, tc.args)
		assert.True(t, res.IsError, tc.tool)
		sc := structured(t, res)
		assert.Empty(t, validateSchema(errorSchema, sc, ""), tc.tool)
		assert.Equal(t, tc.code, sc["code"], tc.tool)
		assert.True(t, strings.HasPrefix(resultText(res), "❌ ["+tc.code+"]"), resultText(res))
	}
}

func TestOutputSchemas_AreObjectsWithProperties(t *testing.T) {
	t.Parallel()
	e := newEnv(t, publicBase)
	s := seed(t, e)
	for _, token := range []string{e.mainToken(t), s.projectToken, s.threadToken} {
		c := e.connect(t, e.srv.URL+statusMCP, token)
		for name, schema := range outputSchemas(t, c) {
			assert.Equal(t, "object", schema["type"], name)
			assert.NotEmpty(t, schema["properties"], name)
			assert.NotEmpty(t, schema["required"], name)
		}
	}
}

func TestValidateSchema_DetectsViolations(t *testing.T) {
	t.Parallel()
	schema := map[string]any{
		"type":     "object",
		"required": []any{"id", "when"},
		"properties": map[string]any{
			"id":    map[string]any{"type": "string"},
			"when":  map[string]any{"type": "string", "format": "date-time"},
			"state": map[string]any{"type": "string", "enum": []any{"a", "b"}},
			"n":     map[string]any{"type": "integer"},
		},
	}
	assert.Empty(t, validateSchema(schema, map[string]any{"id": "x", "when": "2026-12-12T08:00:00Z", "state": "a", "n": float64(3)}, ""))
	errs := validateSchema(schema, map[string]any{"when": "yesterday", "state": "c", "n": 1.5, "extra": true}, "")
	assert.Len(t, errs, 5, "%v", errs)
}
