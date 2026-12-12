package registry

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sketchain/litmus/internal/store"
)

var mainID = &Identity{Kind: KindMain}

type fixture struct {
	svc          *Service
	db           *store.SQLiteStore
	project      *store.Project
	projectToken string
	projectWho   *Identity
	threadA      *store.Thread
	tokenA       string
	whoA         *Identity
	threadB      *store.Thread
	whoB         *Identity
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	f := &fixture{svc: NewService(db), db: db}
	f.project, f.projectToken, err = f.svc.CreateProject(ctx, mainID, "alpha", "first project")
	require.NoError(t, err)
	f.projectWho, err = f.svc.ResolveToken(ctx, f.projectToken)
	require.NoError(t, err)

	var tokenB string
	f.threadA, _, f.tokenA, err = f.svc.OpenThread(ctx, f.projectWho, "", "worker-a")
	require.NoError(t, err)
	f.threadB, _, tokenB, err = f.svc.OpenThread(ctx, f.projectWho, "", "worker-b")
	require.NoError(t, err)
	f.whoA, err = f.svc.ResolveToken(ctx, f.tokenA)
	require.NoError(t, err)
	f.whoB, err = f.svc.ResolveToken(ctx, tokenB)
	require.NoError(t, err)
	return f
}

func requireCode(t *testing.T, err error, code ErrorCode) {
	t.Helper()
	require.Error(t, err)
	regErr, ok := errors.AsType[*Error](err)
	require.True(t, ok, "expected *registry.Error, got %T: %v", err, err)
	assert.Equal(t, code, regErr.Code, regErr.Message)
}

func TestTokens_HaveTypePrefixAndAtLeast32BytesOfEntropy(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	assert.True(t, strings.HasPrefix(f.projectToken, ProjectTokenPrefix))
	assert.True(t, strings.HasPrefix(f.tokenA, ThreadTokenPrefix))
	// 32 bytes base64url-encoded without padding = 43 characters.
	assert.Len(t, strings.TrimPrefix(f.projectToken, ProjectTokenPrefix), 43)
	assert.Len(t, strings.TrimPrefix(f.tokenA, ThreadTokenPrefix), 43)
}

func TestTokens_AreStoredOnlyAsHashes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	p, err := f.db.GetProject(ctx, f.project.ID)
	require.NoError(t, err)
	assert.Equal(t, HashToken(f.projectToken), p.TokenHash)
	assert.NotContains(t, p.TokenHash, f.projectToken)

	th, err := f.db.GetThread(ctx, f.threadA.ID)
	require.NoError(t, err)
	assert.Equal(t, HashToken(f.tokenA), th.TokenHash)
}

func TestResolveToken_WhenUnknownOrForeignPrefix_ReturnsErrUnknownToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	for _, tok := range []string{"pt_nope", "tt_nope", "random", f.projectToken + "x"} {
		_, err := f.svc.ResolveToken(ctx, tok)
		assert.ErrorIs(t, err, ErrUnknownToken, tok)
	}
}

func TestRotateProjectToken_InvalidatesOldTokenImmediately(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, newToken, err := f.svc.RotateProjectToken(ctx, mainID, "alpha")
	require.NoError(t, err)
	assert.NotEqual(t, f.projectToken, newToken)

	_, err = f.svc.ResolveToken(ctx, f.projectToken)
	assert.ErrorIs(t, err, ErrUnknownToken)

	who, err := f.svc.ResolveToken(ctx, newToken)
	require.NoError(t, err)
	assert.Equal(t, KindProject, who.Kind)
	assert.Equal(t, f.project.ID, who.ProjectID)

	// Existing thread tokens keep working.
	_, err = f.svc.ResolveToken(ctx, f.tokenA)
	require.NoError(t, err)
}

func TestCreateProject_WhenNameTaken_ReturnsConflict(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	_, _, err := f.svc.CreateProject(context.Background(), mainID, "alpha", "")
	requireCode(t, err, CodeConflict)
}

func TestOpenThread_WhenNameOmitted_GeneratesProjectPrefixedName(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	th, _, _, err := f.svc.OpenThread(context.Background(), f.projectWho, "", "")
	require.NoError(t, err)
	assert.Regexp(t, `^alpha-[0-9a-f]{6}$`, th.Name)
	assert.Equal(t, StatusActive, th.Status)
}

func TestOpenThread_WhenProjectTokenNamesOtherProject_IsForbidden(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	_, _, err := f.svc.CreateProject(ctx, mainID, "beta", "")
	require.NoError(t, err)

	_, _, _, err = f.svc.OpenThread(ctx, f.projectWho, "beta", "x")
	requireCode(t, err, CodeForbidden)
}

func TestOpenThread_WhenMainOmitsProject_IsInvalid(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	_, _, _, err := f.svc.OpenThread(context.Background(), mainID, "", "x")
	requireCode(t, err, CodeInvalid)
}

func TestThreadToken_CannotActOnAnotherThread(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, err := f.svc.SetCurrent(ctx, f.whoA, f.threadB.ID, "hijack")
	requireCode(t, err, CodeForbidden)
	_, err = f.svc.SetStatus(ctx, f.whoA, f.threadB.ID, StatusDone)
	requireCode(t, err, CodeForbidden)
	_, err = f.svc.AddTodo(ctx, f.whoA, f.threadB.ID, "x")
	requireCode(t, err, CodeForbidden)

	// Todos of another thread are not reachable either, even by ID.
	todoB, err := f.svc.AddTodo(ctx, f.whoB, "", "b's item")
	require.NoError(t, err)
	_, err = f.svc.UpdateTodo(ctx, f.whoA, "", todoB.Todo.ID, nil, new(TodoDone))
	requireCode(t, err, CodeNotFound)
	_, err = f.svc.RemoveTodo(ctx, f.whoA, "", todoB.Todo.ID)
	requireCode(t, err, CodeNotFound)

	got, err := f.db.GetTodo(ctx, todoB.Todo.ID)
	require.NoError(t, err)
	assert.Equal(t, TodoTodo, got.State, "foreign todo must be untouched")
}

func TestThreadToken_WhenThreadIDIsOwn_IsAccepted(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	th, err := f.svc.SetCurrent(context.Background(), f.whoA, f.threadA.ID, "working")
	require.NoError(t, err)
	assert.Equal(t, "working", th.Thread.Current)
}

func TestMain_ThreadSideWrites_RequireThreadID(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, err := f.svc.SetCurrent(ctx, mainID, "", "x")
	requireCode(t, err, CodeInvalid)

	th, err := f.svc.SetStatus(ctx, mainID, f.threadB.ID, StatusBlocked)
	require.NoError(t, err)
	assert.Equal(t, StatusBlocked, th.Thread.Status)
}

func TestProjectToken_CannotUseThreadSideTools(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	_, err := f.svc.SetCurrent(context.Background(), f.projectWho, f.threadA.ID, "x")
	requireCode(t, err, CodeForbidden)
}

func TestUpdateTodo_ChangesOnlyTheTargetItem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	t1, err := f.svc.AddTodo(ctx, f.whoA, "", "one")
	require.NoError(t, err)
	t2, err := f.svc.AddTodo(ctx, f.whoA, "", "two")
	require.NoError(t, err)
	t3, err := f.svc.AddTodo(ctx, f.whoA, "", "three")
	require.NoError(t, err)

	_, err = f.svc.UpdateTodo(ctx, f.whoA, "", t2.Todo.ID, new("two (edited)"), new(TodoDoing))
	require.NoError(t, err)
	_, err = f.svc.UpdateTodo(ctx, f.whoA, "", t3.Todo.ID, nil, new(TodoDone))
	require.NoError(t, err)

	todos, err := f.db.ListTodos(ctx, f.threadA.ID)
	require.NoError(t, err)
	require.Len(t, todos, 3)
	assert.Equal(t, []string{t1.Todo.ID, t2.Todo.ID, t3.Todo.ID}, []string{todos[0].ID, todos[1].ID, todos[2].ID}, "order preserved")
	assert.Equal(t, "one", todos[0].Text)
	assert.Equal(t, TodoTodo, todos[0].State)
	assert.Equal(t, "two (edited)", todos[1].Text)
	assert.Equal(t, TodoDoing, todos[1].State)
	assert.Equal(t, "three", todos[2].Text, "text untouched when only state is given")
	assert.Equal(t, TodoDone, todos[2].State)

	_, err = f.svc.RemoveTodo(ctx, f.whoA, "", t2.Todo.ID)
	require.NoError(t, err)
	todos, err = f.db.ListTodos(ctx, f.threadA.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{t1.Todo.ID, t3.Todo.ID}, []string{todos[0].ID, todos[1].ID})
}

func TestUpdateTodo_WhenNothingToChangeOrBadState_IsInvalid(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	td, err := f.svc.AddTodo(ctx, f.whoA, "", "one")
	require.NoError(t, err)

	_, err = f.svc.UpdateTodo(ctx, f.whoA, "", td.Todo.ID, nil, nil)
	requireCode(t, err, CodeInvalid)
	_, err = f.svc.UpdateTodo(ctx, f.whoA, "", td.Todo.ID, nil, new("finished"))
	requireCode(t, err, CodeInvalid)
	_, err = f.svc.SetStatus(ctx, f.whoA, "", "paused")
	requireCode(t, err, CodeInvalid)
}

func TestWrites_AppendEventsWithActorAndBeforeAfter(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, err := f.svc.SetCurrent(ctx, f.whoA, "", "first")
	require.NoError(t, err)
	_, err = f.svc.SetCurrent(ctx, f.whoA, "", "second")
	require.NoError(t, err)
	td, err := f.svc.AddTodo(ctx, f.whoA, "", "item")
	require.NoError(t, err)
	_, err = f.svc.UpdateTodo(ctx, mainID, f.threadA.ID, td.Todo.ID, nil, new(TodoDone))
	require.NoError(t, err)
	_, err = f.svc.RenameThread(ctx, mainID, f.threadA.ID, "renamed")
	require.NoError(t, err)

	d, err := f.svc.GetThread(ctx, mainID, f.threadA.ID)
	require.NoError(t, err)
	actions := make([]string, len(d.Events))
	for i, e := range d.Events {
		actions[i] = e.Action
	}
	assert.Equal(t, []string{"rename_thread", "update_todo", "add_todo", "set_current", "set_current", "open_thread"}, actions)

	assert.Equal(t, "main", d.Events[0].Actor)
	assert.Equal(t, "worker-a", d.Events[0].Before)
	assert.Equal(t, "renamed", d.Events[0].After)
	assert.Equal(t, "thread:"+f.threadA.ID, d.Events[3].Actor)
	assert.Equal(t, "first", d.Events[3].Before)
	assert.Equal(t, "second", d.Events[3].After)
	assert.Equal(t, "project:alpha", d.Events[5].Actor)
}

func TestGetThread_ReturnsAtMost20RecentEvents(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	for i := range 25 {
		_, err := f.svc.SetCurrent(ctx, f.whoA, "", strings.Repeat("x", i+1))
		require.NoError(t, err)
	}
	d, err := f.svc.GetThread(ctx, mainID, f.threadA.ID)
	require.NoError(t, err)
	require.Len(t, d.Events, 20)
	assert.Equal(t, strings.Repeat("x", 25), d.Events[0].After, "newest first")
}

func TestHideSelf_ThenReclaim_UnhidesAndRecordsEvent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, err := f.svc.HideSelf(ctx, f.whoA)
	require.NoError(t, err)
	visible, err := f.svc.ListThreads(ctx, mainID, "", "", false)
	require.NoError(t, err)
	assert.Len(t, visible, 1, "hidden thread excluded by default")
	all, err := f.svc.ListThreads(ctx, mainID, "", "", true)
	require.NoError(t, err)
	assert.Len(t, all, 2)

	reclaimed, err := f.svc.Reclaim(ctx, f.whoA)
	require.NoError(t, err)
	assert.True(t, reclaimed)
	th, err := f.db.GetThread(ctx, f.threadA.ID)
	require.NoError(t, err)
	assert.False(t, th.Hidden)

	again, err := f.svc.Reclaim(ctx, f.whoA)
	require.NoError(t, err)
	assert.False(t, again, "no-op when already visible")

	events, err := f.db.ListThreadEvents(ctx, f.threadA.ID, 5)
	require.NoError(t, err)
	assert.Equal(t, "auto_unhide", events[0].Action)
	assert.Equal(t, "hide_self", events[1].Action)
}

func TestOverview_CountsVisibleThreadsAndTodos(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, err := f.svc.SetStatus(ctx, f.whoB, "", StatusBlocked)
	require.NoError(t, err)
	td, err := f.svc.AddTodo(ctx, f.whoA, "", "a1")
	require.NoError(t, err)
	_, err = f.svc.AddTodo(ctx, f.whoA, "", "a2")
	require.NoError(t, err)
	_, err = f.svc.UpdateTodo(ctx, f.whoA, "", td.Todo.ID, nil, new(TodoDone))
	require.NoError(t, err)
	hidden, _, _, err := f.svc.OpenThread(ctx, f.projectWho, "", "gone")
	require.NoError(t, err)
	_, err = f.svc.SetHidden(ctx, mainID, hidden.ID, true)
	require.NoError(t, err)

	list, err := f.svc.Overview(ctx, mainID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	ps := list[0]
	assert.Equal(t, 2, ps.Threads)
	assert.Equal(t, 1, ps.Hidden)
	assert.Equal(t, 1, ps.Active)
	assert.Equal(t, 1, ps.Blocked)
	assert.Equal(t, 0, ps.Done)
	assert.Equal(t, 1, ps.TodosDone)
	assert.Equal(t, 2, ps.TodosTotal)

	d, err := f.svc.ProjectOverview(ctx, mainID, f.project.ID, false)
	require.NoError(t, err)
	assert.Len(t, d.Threads, 2)
	assert.Equal(t, 1, d.Summary.Hidden)

	d, err = f.svc.ProjectOverview(ctx, mainID, f.project.ID, true)
	require.NoError(t, err)
	assert.Len(t, d.Threads, 3, "include_hidden lists hidden threads too")
	assert.Equal(t, 1, d.Summary.Hidden)
}

func TestUpdateProjectInfo_ReplacesOnlyGivenFields(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, err := f.svc.UpdateProjectInfo(ctx, mainID, "alpha", ProjectPatch{Goal: new("# Goal"), Direction: new("north")})
	require.NoError(t, err)
	p, err := f.svc.UpdateProjectInfo(ctx, mainID, "alpha", ProjectPatch{Decisions: new("- use sqlite")})
	require.NoError(t, err)
	assert.Equal(t, "# Goal", p.Goal)
	assert.Equal(t, "north", p.Direction)
	assert.Equal(t, "- use sqlite", p.Decisions)
	assert.Equal(t, "alpha", p.Name)
	assert.Equal(t, "first project", p.Description)

	_, err = f.svc.UpdateProjectInfo(ctx, mainID, "alpha", ProjectPatch{})
	requireCode(t, err, CodeInvalid)
}

func TestUpdateProjectInfo_WhenNameAndDescriptionGiven_ThenRenamesAndKeepsRest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, err := f.svc.UpdateProjectInfo(ctx, mainID, "alpha", ProjectPatch{Goal: new("g")})
	require.NoError(t, err)
	p, err := f.svc.UpdateProjectInfo(ctx, mainID, "alpha", ProjectPatch{Name: new("  beta "), Description: new("")})
	require.NoError(t, err)
	assert.Equal(t, "beta", p.Name)
	assert.Empty(t, p.Description)
	assert.Equal(t, "g", p.Goal)

	got, err := f.db.GetProject(ctx, f.project.ID)
	require.NoError(t, err)
	assert.Equal(t, "beta", got.Name)
	who, err := f.svc.ResolveToken(ctx, f.projectToken)
	require.NoError(t, err)
	assert.Equal(t, "beta", who.ProjectName, "project token keeps working after a rename")

	_, err = f.svc.UpdateProjectInfo(ctx, mainID, "beta", ProjectPatch{Name: new(" ")})
	requireCode(t, err, CodeInvalid)
}

func TestUpdateProjectInfo_WhenNameTaken_ReturnsConflict(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, _, err := f.svc.CreateProject(ctx, mainID, "gamma", "")
	require.NoError(t, err)
	_, err = f.svc.UpdateProjectInfo(ctx, mainID, "alpha", ProjectPatch{Name: new("gamma")})
	requireCode(t, err, CodeConflict)

	got, err := f.db.GetProject(ctx, f.project.ID)
	require.NoError(t, err)
	assert.Equal(t, "alpha", got.Name, "nothing changed")
}

func TestUpdatedBy_RecordsLatestModifierOfProjectsAndThreads(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	ios := &Identity{Kind: KindMain, ClientID: "litmus-ios", ClientName: "iOS"}
	web := &Identity{Kind: KindMain, ClientID: "litmus-claude-ai", ClientName: "claude.ai"}

	assert.Equal(t, "project:alpha", f.threadA.UpdatedBy, "creator of the thread")
	assert.Equal(t, "main", f.project.UpdatedBy)

	// Thread writes: last writer wins, todo changes included.
	ch, err := f.svc.AddTodo(ctx, f.whoA, "", "x")
	require.NoError(t, err)
	assert.Equal(t, "thread:"+f.threadA.ID, ch.Thread.Thread.UpdatedBy)
	ch, err = f.svc.UpdateTodo(ctx, ios, f.threadA.ID, ch.Todo.ID, new("y"), nil)
	require.NoError(t, err)
	assert.Equal(t, "main:iOS", ch.Thread.Thread.UpdatedBy)
	assert.Equal(t, 1, ch.Thread.TodosTotal)
	sum, err := f.svc.SetStatus(ctx, web, f.threadA.ID, StatusBlocked)
	require.NoError(t, err)
	assert.Equal(t, "main:claude.ai", sum.Thread.UpdatedBy)

	// Project writes and the aggregate in the overview.
	p, err := f.svc.UpdateProjectInfo(ctx, ios, "alpha", ProjectPatch{Goal: new("g")})
	require.NoError(t, err)
	assert.Equal(t, "main:iOS", p.UpdatedBy)
	list, err := f.svc.Overview(ctx, web)
	require.NoError(t, err)
	assert.Equal(t, "main:iOS", list[0].LastUpdatedBy)
	_, err = f.svc.SetCurrent(ctx, f.whoB, "", "busy")
	require.NoError(t, err)
	list, err = f.svc.Overview(ctx, web)
	require.NoError(t, err)
	assert.Equal(t, "thread:"+f.threadB.ID, list[0].LastUpdatedBy, "latest change among project and threads")
	assert.Equal(t, "main:iOS", list[0].Project.UpdatedBy, "project's own modifier unchanged")

	// Events record main:<client>.
	d, err := f.svc.GetThread(ctx, web, f.threadA.ID)
	require.NoError(t, err)
	assert.Equal(t, "main:claude.ai", d.Events[0].Actor)
	assert.Equal(t, "main:iOS", d.Events[1].Actor)
}

func TestIsUserActor(t *testing.T) {
	t.Parallel()
	assert.True(t, IsUserActor("main:iOS"))
	assert.True(t, IsUserActor("main:ios"))
	assert.False(t, IsUserActor("main:claude.ai"))
	assert.False(t, IsUserActor("thread:iOS"))
	assert.False(t, IsUserActor("main"))
	assert.Equal(t, "main:iOS", (&Identity{Kind: KindMain, ClientName: "iOS"}).Actor())
}

func TestMainOnlyOperations_RejectProjectAndThreadTokens(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	for _, who := range []*Identity{f.projectWho, f.whoA} {
		_, _, err := f.svc.CreateProject(ctx, who, "x", "")
		requireCode(t, err, CodeForbidden)
		_, err = f.svc.Overview(ctx, who)
		requireCode(t, err, CodeForbidden)
		_, err = f.svc.GetThread(ctx, who, f.threadA.ID)
		requireCode(t, err, CodeForbidden)
		_, err = f.svc.ListThreads(ctx, who, "", "", false)
		requireCode(t, err, CodeForbidden)
	}
	_, err := f.svc.MyThread(ctx, mainID)
	requireCode(t, err, CodeForbidden)
	_, err = f.svc.HideSelf(ctx, f.projectWho)
	requireCode(t, err, CodeForbidden)
}
