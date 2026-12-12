package registry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sketchain/litmus/internal/store"
)

// Thread statuses.
const (
	StatusActive  = "active"
	StatusBlocked = "blocked"
	StatusDone    = "done"
)

// Todo states.
const (
	TodoTodo  = "todo"
	TodoDoing = "doing"
	TodoDone  = "done"
)

// Field length limits (in characters).
const (
	maxNameLen     = 100
	maxDescLen     = 2000
	maxMarkdownLen = 65536
	maxCurrentLen  = 1000
	maxTodoLen     = 1000
	summaryLen     = 200
	threadEvents   = 20
)

// ErrorCode classifies registry errors.
type ErrorCode string

const (
	CodeForbidden ErrorCode = "forbidden"
	CodeNotFound  ErrorCode = "not_found"
	CodeInvalid   ErrorCode = "invalid_argument"
	CodeConflict  ErrorCode = "conflict"
)

// Error is a registry error safe to show to the caller.
type Error struct {
	Code    ErrorCode
	Message string
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }

func forbidden(format string, args ...any) error {
	return &Error{Code: CodeForbidden, Message: fmt.Sprintf(format, args...)}
}

func notFound(format string, args ...any) error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...)}
}

func invalid(format string, args ...any) error {
	return &Error{Code: CodeInvalid, Message: fmt.Sprintf(format, args...)}
}

// Service applies the permission rules on top of the store.
type Service struct {
	db  *store.SQLiteStore
	now func() time.Time
}

// NewService creates a registry service backed by db.
func NewService(db *store.SQLiteStore) *Service {
	return &Service{db: db, now: time.Now}
}

// --- Authentication ---

// ResolveToken maps a project or thread token to an identity.
// It returns ErrUnknownToken when the token matches nothing.
func (s *Service) ResolveToken(ctx context.Context, token string) (*Identity, error) {
	hash := HashToken(token)
	switch {
	case strings.HasPrefix(token, ProjectTokenPrefix):
		p, err := s.db.GetProjectByTokenHash(ctx, hash)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrUnknownToken
		}
		if err != nil {
			return nil, err
		}
		return &Identity{Kind: KindProject, ProjectID: p.ID, ProjectName: p.Name}, nil
	case strings.HasPrefix(token, ThreadTokenPrefix):
		t, err := s.db.GetThreadByTokenHash(ctx, hash)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrUnknownToken
		}
		if err != nil {
			return nil, err
		}
		p, err := s.db.GetProject(ctx, t.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("loading thread project: %w", err)
		}
		return &Identity{Kind: KindThread, ProjectID: p.ID, ProjectName: p.Name, ThreadID: t.ID}, nil
	default:
		return nil, ErrUnknownToken
	}
}

// Reclaim un-hides the caller's thread when a thread token is used again.
// It reports whether the thread was hidden. Other identities are a no-op.
func (s *Service) Reclaim(ctx context.Context, who *Identity) (bool, error) {
	if who.Kind != KindThread {
		return false, nil
	}
	t, err := s.db.GetThread(ctx, who.ThreadID)
	if err != nil {
		return false, fmt.Errorf("loading thread: %w", err)
	}
	if !t.Hidden {
		return false, nil
	}
	t.Hidden = false
	s.touchThread(who, t)
	ev := s.event(who, t.ProjectID, t.ID, "auto_unhide", "hidden", "visible")
	if err := s.db.UpdateThread(ctx, t, ev); err != nil {
		return false, err
	}
	return true, nil
}

// --- Helpers ---

// touchThread / touchProject record the time and author of a change.
func (s *Service) touchThread(who *Identity, t *store.Thread) {
	t.UpdatedAt = s.now()
	t.UpdatedBy = who.Actor()
}

func (s *Service) touchProject(who *Identity, p *store.Project) {
	p.UpdatedAt = s.now()
	p.UpdatedBy = who.Actor()
}

func (s *Service) event(who *Identity, projectID, threadID, action, before, after string) *store.Event {
	return &store.Event{
		ProjectID: projectID,
		ThreadID:  threadID,
		Actor:     who.Actor(),
		Action:    action,
		Before:    summarize(before),
		After:     summarize(after),
		CreatedAt: s.now(),
	}
}

func summarize(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= summaryLen {
		return s
	}
	r := []rune(s)
	return string(r[:summaryLen]) + "…"
}

func requireMain(who *Identity, tool string) error {
	if who.Kind != KindMain {
		return forbidden("%s 仅限主线程调用 / %s is only available to the main thread (caller: %s token)", tool, tool, who.Kind)
	}
	return nil
}

func checkLen(field, v string, max int) error {
	if n := utf8.RuneCountInString(v); n > max {
		return invalid("%s 过长（%d > %d 字符）/ %s is too long (%d > %d characters)", field, n, max, field, n, max)
	}
	return nil
}

func requireText(field, v string, max int) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", invalid("%s 不能为空 / %s must not be empty", field, field)
	}
	return v, checkLen(field, v, max)
}

func (s *Service) project(ctx context.Context, ref string) (*store.Project, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, invalid("必须指定 project / project is required")
	}
	p, err := s.db.GetProject(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("项目不存在 / project not found: %s", ref)
	}
	return p, err
}

func (s *Service) thread(ctx context.Context, id string) (*store.Thread, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, invalid("必须指定 thread_id / thread_id is required")
	}
	t, err := s.db.GetThread(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("线程不存在 / thread not found: %s", id)
	}
	return t, err
}

// targetThread resolves the thread a thread-side tool acts on.
// Main must name it; a thread token may only act on itself.
func (s *Service) targetThread(ctx context.Context, who *Identity, threadID, tool string) (*store.Thread, error) {
	threadID = strings.TrimSpace(threadID)
	switch who.Kind {
	case KindMain:
		return s.thread(ctx, threadID)
	case KindThread:
		if threadID != "" && threadID != who.ThreadID {
			return nil, forbidden("线程 token 只能操作自己的线程（%s），不能操作 %s / a thread token can only act on its own thread (%s), not %s",
				who.ThreadID, threadID, who.ThreadID, threadID)
		}
		return s.thread(ctx, who.ThreadID)
	default:
		return nil, forbidden("项目 token 只能调用 open_thread，不能调用 %s / a project token can only call open_thread, not %s", tool, tool)
	}
}

// --- Projects (main only) ---

// CreateProject creates a project and returns its token (shown only once).
func (s *Service) CreateProject(ctx context.Context, who *Identity, name, description string) (*store.Project, string, error) {
	if err := requireMain(who, "create_project"); err != nil {
		return nil, "", err
	}
	name, err := requireText("name", name, maxNameLen)
	if err != nil {
		return nil, "", err
	}
	description = strings.TrimSpace(description)
	if err := checkLen("description", description, maxDescLen); err != nil {
		return nil, "", err
	}
	token, hash := newToken(ProjectTokenPrefix)
	now := s.now()
	p := &store.Project{
		ID:          newID("prj_"),
		Name:        name,
		Description: description,
		TokenHash:   hash,
		CreatedAt:   now,
		UpdatedAt:   now,
		UpdatedBy:   who.Actor(),
	}
	ev := s.event(who, p.ID, "", "create_project", "", name)
	err = s.db.CreateProject(ctx, p, ev)
	if errors.Is(err, store.ErrConflict) {
		return nil, "", conflictName(name)
	}
	if err != nil {
		return nil, "", err
	}
	return p, token, nil
}

// RotateProjectToken replaces a project's token; the old one stops working immediately.
func (s *Service) RotateProjectToken(ctx context.Context, who *Identity, ref string) (*store.Project, string, error) {
	if err := requireMain(who, "rotate_project_token"); err != nil {
		return nil, "", err
	}
	p, err := s.project(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	token, hash := newToken(ProjectTokenPrefix)
	p.TokenHash = hash
	s.touchProject(who, p)
	if err := s.db.UpdateProject(ctx, p, s.event(who, p.ID, "", "rotate_project_token", "", "")); err != nil {
		return nil, "", err
	}
	return p, token, nil
}

// ProjectPatch lists the project fields to change; nil fields are kept.
type ProjectPatch struct {
	Name        *string
	Description *string
	Goal        *string
	Direction   *string
	Decisions   *string
}

func conflictName(name string) error {
	return &Error{Code: CodeConflict, Message: fmt.Sprintf("项目名已存在 / project name already exists: %s", name)}
}

// UpdateProjectInfo replaces whichever of name / description / goal /
// direction / decisions are given. The name must stay unique.
func (s *Service) UpdateProjectInfo(ctx context.Context, who *Identity, ref string, patch ProjectPatch) (*store.Project, error) {
	if err := requireMain(who, "update_project_info"); err != nil {
		return nil, err
	}
	if patch == (ProjectPatch{}) {
		return nil, invalid("至少传一个字段：name / description / goal / direction / decisions / at least one of name, description, goal, direction, decisions is required")
	}
	p, err := s.project(ctx, ref)
	if err != nil {
		return nil, err
	}
	var changed []string
	if patch.Name != nil {
		name, err := requireText("name", *patch.Name, maxNameLen)
		if err != nil {
			return nil, err
		}
		p.Name = name
		changed = append(changed, "name")
	}
	if patch.Description != nil {
		d := strings.TrimSpace(*patch.Description)
		if err := checkLen("description", d, maxDescLen); err != nil {
			return nil, err
		}
		p.Description = d
		changed = append(changed, "description")
	}
	for _, f := range []struct {
		name string
		v    *string
		dst  *string
	}{{"goal", patch.Goal, &p.Goal}, {"direction", patch.Direction, &p.Direction}, {"decisions", patch.Decisions, &p.Decisions}} {
		if f.v == nil {
			continue
		}
		if err := checkLen(f.name, *f.v, maxMarkdownLen); err != nil {
			return nil, err
		}
		*f.dst = *f.v
		changed = append(changed, f.name)
	}
	s.touchProject(who, p)
	err = s.db.UpdateProject(ctx, p, s.event(who, p.ID, "", "update_project_info", "", strings.Join(changed, ",")))
	if errors.Is(err, store.ErrConflict) {
		return nil, conflictName(p.Name)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// ProjectSummary is one row of the all-projects overview.
type ProjectSummary struct {
	Project    store.Project
	Threads    int // visible threads
	Hidden     int
	Active     int
	Blocked    int
	Done       int
	TodosDone  int
	TodosTotal int
	// LastUpdated / LastUpdatedBy: the latest change to the project or any of
	// its threads (hidden ones included).
	LastUpdated   time.Time
	LastUpdatedBy string
}

// ThreadSummary is a thread with its todo counts and project name.
type ThreadSummary struct {
	Thread      store.Thread
	ProjectName string
	TodosDone   int
	TodosTotal  int
}

// ProjectDetail is the overview of a single project.
type ProjectDetail struct {
	Summary ProjectSummary
	Threads []ThreadSummary // visible threads, plus hidden ones when asked for
}

// Overview lists every project with aggregated thread and todo counts.
func (s *Service) Overview(ctx context.Context, who *Identity) ([]ProjectSummary, error) {
	if err := requireMain(who, "project_overview"); err != nil {
		return nil, err
	}
	projects, err := s.db.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	threads, err := s.db.ListThreads(ctx, store.ThreadFilter{IncludeHidden: true})
	if err != nil {
		return nil, err
	}
	counts, err := s.db.TodoCounts(ctx)
	if err != nil {
		return nil, err
	}
	return summarizeProjects(projects, threads, counts), nil
}

func summarizeProjects(projects []store.Project, threads []store.Thread, counts map[string]store.TodoCount) []ProjectSummary {
	byID := make(map[string]*ProjectSummary, len(projects))
	out := make([]ProjectSummary, len(projects))
	for i, p := range projects {
		out[i] = ProjectSummary{Project: p, LastUpdated: p.UpdatedAt, LastUpdatedBy: p.UpdatedBy}
		byID[p.ID] = &out[i]
	}
	for _, t := range threads {
		ps, ok := byID[t.ProjectID]
		if !ok {
			continue
		}
		if t.UpdatedAt.After(ps.LastUpdated) {
			ps.LastUpdated = t.UpdatedAt
			ps.LastUpdatedBy = t.UpdatedBy
		}
		if t.Hidden {
			ps.Hidden++
			continue
		}
		ps.Threads++
		switch t.Status {
		case StatusActive:
			ps.Active++
		case StatusBlocked:
			ps.Blocked++
		case StatusDone:
			ps.Done++
		}
		c := counts[t.ID]
		ps.TodosDone += c.Done
		ps.TodosTotal += c.Total
	}
	return out
}

// ProjectOverview returns a project's content, counts and threads. Hidden
// threads are counted always and listed only when includeHidden is set.
func (s *Service) ProjectOverview(ctx context.Context, who *Identity, ref string, includeHidden bool) (*ProjectDetail, error) {
	if err := requireMain(who, "project_overview"); err != nil {
		return nil, err
	}
	p, err := s.project(ctx, ref)
	if err != nil {
		return nil, err
	}
	threads, err := s.listThreads(ctx, store.ThreadFilter{ProjectID: p.ID, IncludeHidden: true})
	if err != nil {
		return nil, err
	}
	raw := make([]store.Thread, len(threads))
	counts := make(map[string]store.TodoCount, len(threads))
	for i, t := range threads {
		raw[i] = t.Thread
		counts[t.Thread.ID] = store.TodoCount{Done: t.TodosDone, Total: t.TodosTotal}
	}
	d := &ProjectDetail{Summary: summarizeProjects([]store.Project{*p}, raw, counts)[0], Threads: []ThreadSummary{}}
	for _, t := range threads {
		if t.Thread.Hidden && !includeHidden {
			continue
		}
		d.Threads = append(d.Threads, t)
	}
	return d, nil
}

func (s *Service) listThreads(ctx context.Context, f store.ThreadFilter) ([]ThreadSummary, error) {
	threads, err := s.db.ListThreads(ctx, f)
	if err != nil {
		return nil, err
	}
	counts, err := s.db.TodoCounts(ctx)
	if err != nil {
		return nil, err
	}
	projects, err := s.db.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(projects))
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	out := make([]ThreadSummary, 0, len(threads))
	for _, t := range threads {
		c := counts[t.ID]
		out = append(out, ThreadSummary{Thread: t, ProjectName: names[t.ProjectID], TodosDone: c.Done, TodosTotal: c.Total})
	}
	return out, nil
}

func validStatus(status string) bool {
	return status == StatusActive || status == StatusBlocked || status == StatusDone
}

// ListThreads lists threads across projects.
func (s *Service) ListThreads(ctx context.Context, who *Identity, projectRef, status string, includeHidden bool) ([]ThreadSummary, error) {
	if err := requireMain(who, "list_threads"); err != nil {
		return nil, err
	}
	f := store.ThreadFilter{Status: strings.TrimSpace(status), IncludeHidden: includeHidden}
	if f.Status != "" && !validStatus(f.Status) {
		return nil, invalid("status 只能是 active / blocked / done / status must be one of active, blocked, done")
	}
	if strings.TrimSpace(projectRef) != "" {
		p, err := s.project(ctx, projectRef)
		if err != nil {
			return nil, err
		}
		f.ProjectID = p.ID
	}
	return s.listThreads(ctx, f)
}

// ThreadDetail is a thread with all its todos and, for main, recent events.
type ThreadDetail struct {
	ThreadSummary
	Todos  []store.Todo
	Events []store.Event
}

// summary completes a thread with its project name and todo counts.
func (s *Service) summary(ctx context.Context, t *store.Thread) (*ThreadSummary, error) {
	p, err := s.db.GetProject(ctx, t.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("loading project: %w", err)
	}
	c, err := s.db.ThreadTodoCount(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	return &ThreadSummary{Thread: *t, ProjectName: p.Name, TodosDone: c.Done, TodosTotal: c.Total}, nil
}

// written returns the summary of a thread just written, reloaded so that
// changes made by the store (todo touches) are included.
func (s *Service) written(ctx context.Context, threadID string, err error) (*ThreadSummary, error) {
	if err != nil {
		return nil, err
	}
	t, err := s.db.GetThread(ctx, threadID)
	if err != nil {
		return nil, fmt.Errorf("reloading thread: %w", err)
	}
	return s.summary(ctx, t)
}

func (s *Service) detail(ctx context.Context, t *store.Thread, withEvents bool) (*ThreadDetail, error) {
	sum, err := s.summary(ctx, t)
	if err != nil {
		return nil, err
	}
	todos, err := s.db.ListTodos(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	d := &ThreadDetail{ThreadSummary: *sum, Todos: todos}
	if withEvents {
		if d.Events, err = s.db.ListThreadEvents(ctx, t.ID, threadEvents); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// GetThread returns a thread's details, todos and its 20 most recent events.
func (s *Service) GetThread(ctx context.Context, who *Identity, threadID string) (*ThreadDetail, error) {
	if err := requireMain(who, "get_thread"); err != nil {
		return nil, err
	}
	t, err := s.thread(ctx, threadID)
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, t, true)
}

// RenameThread changes a thread's display name.
func (s *Service) RenameThread(ctx context.Context, who *Identity, threadID, name string) (*ThreadSummary, error) {
	if err := requireMain(who, "rename_thread"); err != nil {
		return nil, err
	}
	name, err := requireText("name", name, maxNameLen)
	if err != nil {
		return nil, err
	}
	t, err := s.thread(ctx, threadID)
	if err != nil {
		return nil, err
	}
	before := t.Name
	t.Name = name
	s.touchThread(who, t)
	return s.written(ctx, t.ID, s.db.UpdateThread(ctx, t, s.event(who, t.ProjectID, t.ID, "rename_thread", before, name)))
}

// SetHidden hides or un-hides a thread (main thread only).
func (s *Service) SetHidden(ctx context.Context, who *Identity, threadID string, hidden bool) (*ThreadSummary, error) {
	tool := "unhide_thread"
	if hidden {
		tool = "hide_thread"
	}
	if err := requireMain(who, tool); err != nil {
		return nil, err
	}
	t, err := s.thread(ctx, threadID)
	if err != nil {
		return nil, err
	}
	return s.written(ctx, t.ID, s.setHidden(ctx, who, t, hidden, tool))
}

func (s *Service) setHidden(ctx context.Context, who *Identity, t *store.Thread, hidden bool, action string) error {
	before, after := visibility(t.Hidden), visibility(hidden)
	t.Hidden = hidden
	s.touchThread(who, t)
	return s.db.UpdateThread(ctx, t, s.event(who, t.ProjectID, t.ID, action, before, after))
}

func visibility(hidden bool) string {
	if hidden {
		return "hidden"
	}
	return "visible"
}

// --- Threads ---

// OpenThread creates a thread and returns its token (shown only once).
// A project token opens in its own project; main must name the project.
func (s *Service) OpenThread(ctx context.Context, who *Identity, projectRef, name string) (*store.Thread, *store.Project, string, error) {
	var p *store.Project
	var err error
	switch who.Kind {
	case KindProject:
		p, err = s.db.GetProject(ctx, who.ProjectID)
		if err != nil {
			return nil, nil, "", fmt.Errorf("loading project: %w", err)
		}
		if ref := strings.TrimSpace(projectRef); ref != "" && ref != p.ID && ref != p.Name {
			return nil, nil, "", forbidden("项目 token 只能在自己的项目（%s）下建线程 / a project token can only open threads in its own project (%s)", p.Name, p.Name)
		}
	case KindMain:
		if p, err = s.project(ctx, projectRef); err != nil {
			return nil, nil, "", err
		}
	default:
		return nil, nil, "", forbidden("线程 token 不能新建线程 / a thread token cannot open threads")
	}

	name = strings.TrimSpace(name)
	if name == "" {
		name = p.Name + "-" + newID("")[:6]
	}
	if err := checkLen("name", name, maxNameLen); err != nil {
		return nil, nil, "", err
	}
	token, hash := newToken(ThreadTokenPrefix)
	now := s.now()
	t := &store.Thread{
		ID:        newID("thr_"),
		ProjectID: p.ID,
		Name:      name,
		Status:    StatusActive,
		TokenHash: hash,
		CreatedAt: now,
		UpdatedAt: now,
		UpdatedBy: who.Actor(),
	}
	if err := s.db.CreateThread(ctx, t, s.event(who, p.ID, t.ID, "open_thread", "", name)); err != nil {
		return nil, nil, "", err
	}
	return t, p, token, nil
}

// MyThread returns the caller's own thread with its todos.
func (s *Service) MyThread(ctx context.Context, who *Identity) (*ThreadDetail, error) {
	if who.Kind != KindThread {
		return nil, forbidden("get_my_thread 仅限线程 token；主线程请用 get_thread / get_my_thread requires a thread token; the main thread should use get_thread")
	}
	t, err := s.thread(ctx, who.ThreadID)
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, t, false)
}

// HideSelf hides the caller's own thread. Using the token again un-hides it.
func (s *Service) HideSelf(ctx context.Context, who *Identity) (*ThreadSummary, error) {
	if who.Kind != KindThread {
		return nil, forbidden("hide_self 仅限线程 token；主线程请用 hide_thread / hide_self requires a thread token; the main thread should use hide_thread")
	}
	t, err := s.thread(ctx, who.ThreadID)
	if err != nil {
		return nil, err
	}
	return s.written(ctx, t.ID, s.setHidden(ctx, who, t, true, "hide_self"))
}

// SetCurrent replaces the thread's one-line "currently doing" text.
func (s *Service) SetCurrent(ctx context.Context, who *Identity, threadID, text string) (*ThreadSummary, error) {
	t, err := s.targetThread(ctx, who, threadID, "set_current")
	if err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	if err := checkLen("text", text, maxCurrentLen); err != nil {
		return nil, err
	}
	before := t.Current
	t.Current = text
	s.touchThread(who, t)
	return s.written(ctx, t.ID, s.db.UpdateThread(ctx, t, s.event(who, t.ProjectID, t.ID, "set_current", before, text)))
}

// SetStatus changes the thread status (active / blocked / done).
func (s *Service) SetStatus(ctx context.Context, who *Identity, threadID, status string) (*ThreadSummary, error) {
	t, err := s.targetThread(ctx, who, threadID, "set_status")
	if err != nil {
		return nil, err
	}
	status = strings.TrimSpace(status)
	if !validStatus(status) {
		return nil, invalid("status 只能是 active / blocked / done / status must be one of active, blocked, done")
	}
	before := t.Status
	t.Status = status
	s.touchThread(who, t)
	return s.written(ctx, t.ID, s.db.UpdateThread(ctx, t, s.event(who, t.ProjectID, t.ID, "set_status", before, status)))
}

func validTodoState(state string) bool {
	return state == TodoTodo || state == TodoDoing || state == TodoDone
}

// TodoChange is the result of a todo write: the todo (as removed, for
// remove_todo) and its thread after the change.
type TodoChange struct {
	Todo   store.Todo
	Thread ThreadSummary
}

func (s *Service) todoChange(ctx context.Context, td *store.Todo, err error) (*TodoChange, error) {
	sum, err := s.written(ctx, td.ThreadID, err)
	if err != nil {
		return nil, err
	}
	return &TodoChange{Todo: *td, Thread: *sum}, nil
}

// AddTodo appends a todo to the thread.
func (s *Service) AddTodo(ctx context.Context, who *Identity, threadID, text string) (*TodoChange, error) {
	t, err := s.targetThread(ctx, who, threadID, "add_todo")
	if err != nil {
		return nil, err
	}
	text, err = requireText("text", text, maxTodoLen)
	if err != nil {
		return nil, err
	}
	now := s.now()
	td := &store.Todo{ID: newID("todo_"), ThreadID: t.ID, Text: text, State: TodoTodo, CreatedAt: now, UpdatedAt: now}
	return s.todoChange(ctx, td, s.db.CreateTodo(ctx, td, s.event(who, t.ProjectID, t.ID, "add_todo", "", td.ID+" "+text)))
}

func (s *Service) todoOf(ctx context.Context, t *store.Thread, todoID string) (*store.Todo, error) {
	todoID = strings.TrimSpace(todoID)
	if todoID == "" {
		return nil, invalid("必须指定 todo_id / todo_id is required")
	}
	td, err := s.db.GetTodo(ctx, todoID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && td.ThreadID != t.ID) {
		return nil, notFound("线程 %s 中没有待办 %s / todo %s not found in thread %s", t.ID, todoID, todoID, t.ID)
	}
	return td, err
}

// UpdateTodo changes one todo's text and/or state without touching the others.
func (s *Service) UpdateTodo(ctx context.Context, who *Identity, threadID, todoID string, text, state *string) (*TodoChange, error) {
	t, err := s.targetThread(ctx, who, threadID, "update_todo")
	if err != nil {
		return nil, err
	}
	if text == nil && state == nil {
		return nil, invalid("至少传 text 或 state 之一 / at least one of text, state is required")
	}
	td, err := s.todoOf(ctx, t, todoID)
	if err != nil {
		return nil, err
	}
	before := td.State + " " + td.Text
	if text != nil {
		v, err := requireText("text", *text, maxTodoLen)
		if err != nil {
			return nil, err
		}
		td.Text = v
	}
	if state != nil {
		v := strings.TrimSpace(*state)
		if !validTodoState(v) {
			return nil, invalid("state 只能是 todo / doing / done / state must be one of todo, doing, done")
		}
		td.State = v
	}
	td.UpdatedAt = s.now()
	ev := s.event(who, t.ProjectID, t.ID, "update_todo", td.ID+" "+before, td.ID+" "+td.State+" "+td.Text)
	return s.todoChange(ctx, td, s.db.UpdateTodo(ctx, td, ev))
}

// RemoveTodo deletes one todo from the thread.
func (s *Service) RemoveTodo(ctx context.Context, who *Identity, threadID, todoID string) (*TodoChange, error) {
	t, err := s.targetThread(ctx, who, threadID, "remove_todo")
	if err != nil {
		return nil, err
	}
	td, err := s.todoOf(ctx, t, todoID)
	if err != nil {
		return nil, err
	}
	ev := s.event(who, t.ProjectID, t.ID, "remove_todo", td.ID+" "+td.State+" "+td.Text, "")
	return s.todoChange(ctx, td, s.db.DeleteTodo(ctx, t.ID, td.ID, s.now(), ev))
}
