package mcp

import (
	"time"

	"github.com/sketchain/litmus/internal/registry"
	"github.com/sketchain/litmus/internal/store"
)

// This file defines structuredContent: the machine-readable half of every
// tool result. Litmus-iOS reads only this, so the JSON field names are a
// public contract — add fields, never rename or remove them. Each tool's
// outputSchema is derived from these types (see schema.go).

// Timestamp is a time serialized as RFC 3339 in UTC, to the second
// (2026-12-12T08:30:00Z).
type Timestamp time.Time

// MarshalJSON implements json.Marshaler.
func (t Timestamp) MarshalJSON() ([]byte, error) {
	return []byte(`"` + time.Time(t).UTC().Format(time.RFC3339) + `"`), nil
}

func ts(t time.Time) Timestamp { return Timestamp(t) }

// --- Building blocks ---

// ErrorOut is the structuredContent of every failed call (isError: true).
type ErrorOut struct {
	Code    string `json:"code" enum:"forbidden,not_found,invalid_argument,conflict,internal"`
	Message string `json:"message" desc:"Bilingual explanation / 中英双语说明"`
}

// Source is who made the latest change and when.
type Source struct {
	UpdatedAt     Timestamp `json:"updated_at"`
	UpdatedBy     string    `json:"updated_by" desc:"main:<client name> | thread:<thread id> | project:<project name>; empty for data older than this field"`
	UpdatedByUser bool      `json:"updated_by_user" desc:"true when the latest change was made by the owner on iOS (main:iOS)"`
}

func sourceOf(at time.Time, by string) Source {
	return Source{UpdatedAt: ts(at), UpdatedBy: by, UpdatedByUser: registry.IsUserActor(by)}
}

// ThreadCounts counts a project's threads by status. Status counts cover
// visible threads only; hidden threads are counted separately.
type ThreadCounts struct {
	Visible int `json:"visible"`
	Active  int `json:"active"`
	Blocked int `json:"blocked"`
	Done    int `json:"done"`
	Hidden  int `json:"hidden"`
}

// ProjectOut is a project's own fields (project-level content included).
type ProjectOut struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Goal        string    `json:"goal" desc:"markdown"`
	Direction   string    `json:"direction" desc:"markdown"`
	Decisions   string    `json:"decisions" desc:"markdown"`
	CreatedAt   Timestamp `json:"created_at"`
	Source
}

func projectOut(p *store.Project) ProjectOut {
	return ProjectOut{
		ID: p.ID, Name: p.Name, Description: p.Description,
		Goal: p.Goal, Direction: p.Direction, Decisions: p.Decisions,
		CreatedAt: ts(p.CreatedAt), Source: sourceOf(p.UpdatedAt, p.UpdatedBy),
	}
}

// ProjectSummaryOut is one row of the project list.
type ProjectSummaryOut struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	ThreadCounts ThreadCounts `json:"thread_counts"`
	TodosDone    int          `json:"todos_done" desc:"done todos of visible threads"`
	TodosTotal   int          `json:"todos_total" desc:"todos of visible threads"`
	CreatedAt    Timestamp    `json:"created_at"`
	// Source is the latest change to the project's own fields.
	Source
	// LastUpdated* is the latest change to the project or any of its threads.
	LastUpdatedAt     Timestamp `json:"last_updated_at" desc:"latest change to the project or any of its threads"`
	LastUpdatedBy     string    `json:"last_updated_by"`
	LastUpdatedByUser bool      `json:"last_updated_by_user"`
}

func projectSummaryOut(ps registry.ProjectSummary) ProjectSummaryOut {
	p := ps.Project
	return ProjectSummaryOut{
		ID: p.ID, Name: p.Name, Description: p.Description,
		ThreadCounts: ThreadCounts{Visible: ps.Threads, Active: ps.Active, Blocked: ps.Blocked, Done: ps.Done, Hidden: ps.Hidden},
		TodosDone:    ps.TodosDone, TodosTotal: ps.TodosTotal,
		CreatedAt:     ts(p.CreatedAt),
		Source:        sourceOf(p.UpdatedAt, p.UpdatedBy),
		LastUpdatedAt: ts(ps.LastUpdated), LastUpdatedBy: ps.LastUpdatedBy, LastUpdatedByUser: registry.IsUserActor(ps.LastUpdatedBy),
	}
}

// ProjectDetailOut is a project with its content and threads.
type ProjectDetailOut struct {
	ProjectSummaryOut
	Goal          string      `json:"goal" desc:"markdown"`
	Direction     string      `json:"direction" desc:"markdown"`
	Decisions     string      `json:"decisions" desc:"markdown"`
	IncludeHidden bool        `json:"include_hidden" desc:"whether threads lists hidden threads"`
	Threads       []ThreadOut `json:"threads"`
}

// ThreadOut is a thread with its todo counts.
type ThreadOut struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	ProjectName string    `json:"project_name"`
	Name        string    `json:"name"`
	Current     string    `json:"current" desc:"one sentence: what the thread is doing now"`
	Status      string    `json:"status" enum:"active,blocked,done"`
	Hidden      bool      `json:"hidden"`
	TodosDone   int       `json:"todos_done"`
	TodosTotal  int       `json:"todos_total"`
	CreatedAt   Timestamp `json:"created_at"`
	Source
}

func threadOut(t registry.ThreadSummary) ThreadOut {
	th := t.Thread
	return ThreadOut{
		ID: th.ID, ProjectID: th.ProjectID, ProjectName: t.ProjectName,
		Name: th.Name, Current: th.Current, Status: th.Status, Hidden: th.Hidden,
		TodosDone: t.TodosDone, TodosTotal: t.TodosTotal,
		CreatedAt: ts(th.CreatedAt), Source: sourceOf(th.UpdatedAt, th.UpdatedBy),
	}
}

func threadsOut(list []registry.ThreadSummary) []ThreadOut {
	out := make([]ThreadOut, 0, len(list))
	for _, t := range list {
		out = append(out, threadOut(t))
	}
	return out
}

// TodoOut is one todo.
type TodoOut struct {
	ID        string    `json:"id"`
	ThreadID  string    `json:"thread_id"`
	Text      string    `json:"text"`
	State     string    `json:"state" enum:"todo,doing,done"`
	Position  int       `json:"position" desc:"sort key, ascending"`
	CreatedAt Timestamp `json:"created_at"`
	UpdatedAt Timestamp `json:"updated_at"`
}

func todoOut(td store.Todo) TodoOut {
	return TodoOut{ID: td.ID, ThreadID: td.ThreadID, Text: td.Text, State: td.State, Position: td.Position,
		CreatedAt: ts(td.CreatedAt), UpdatedAt: ts(td.UpdatedAt)}
}

// EventOut is one change record.
type EventOut struct {
	ID          int64     `json:"id"`
	ProjectID   string    `json:"project_id"`
	ThreadID    string    `json:"thread_id"`
	Actor       string    `json:"actor" desc:"main:<client name> | thread:<thread id> | project:<project name>"`
	ActorIsUser bool      `json:"actor_is_user" desc:"true for the owner on iOS (main:iOS)"`
	Action      string    `json:"action"`
	Before      string    `json:"before"`
	After       string    `json:"after"`
	CreatedAt   Timestamp `json:"created_at"`
}

// ThreadDetailOut is a thread with all its todos and recent events.
type ThreadDetailOut struct {
	ThreadOut
	Todos  []TodoOut  `json:"todos"`
	Events []EventOut `json:"events" desc:"most recent first (up to 20); empty for get_my_thread"`
}

func threadDetailOut(d *registry.ThreadDetail) ThreadDetailOut {
	out := ThreadDetailOut{ThreadOut: threadOut(d.ThreadSummary), Todos: make([]TodoOut, 0, len(d.Todos)), Events: make([]EventOut, 0, len(d.Events))}
	for _, td := range d.Todos {
		out.Todos = append(out.Todos, todoOut(td))
	}
	for _, e := range d.Events {
		out.Events = append(out.Events, EventOut{
			ID: e.ID, ProjectID: e.ProjectID, ThreadID: e.ThreadID,
			Actor: e.Actor, ActorIsUser: registry.IsUserActor(e.Actor), Action: e.Action,
			Before: e.Before, After: e.After, CreatedAt: ts(e.CreatedAt),
		})
	}
	return out
}

// --- Tool results ---

// ProjectTokenResult: create_project, rotate_project_token.
type ProjectTokenResult struct {
	Project      ProjectOut `json:"project"`
	ProjectToken string     `json:"project_token" desc:"pt_… shown only once"`
}

// ProjectResult: update_project_info.
type ProjectResult struct {
	Project ProjectOut `json:"project"`
}

// OverviewResult: project_overview. scope "all" fills projects, scope
// "project" fills project.
type OverviewResult struct {
	Scope    string               `json:"scope" enum:"all,project"`
	Projects *[]ProjectSummaryOut `json:"projects,omitempty" desc:"scope=all: every project"`
	Project  *ProjectDetailOut    `json:"project,omitempty" desc:"scope=project: the requested project"`
}

// ThreadsResult: list_threads.
type ThreadsResult struct {
	Threads []ThreadOut `json:"threads"`
}

// ThreadDetailResult: get_thread, get_my_thread.
type ThreadDetailResult struct {
	Thread ThreadDetailOut `json:"thread"`
}

// ThreadResult: rename_thread, hide_thread, unhide_thread, set_current,
// set_status, hide_self.
type ThreadResult struct {
	Thread ThreadOut `json:"thread"`
}

// OpenThreadResult: open_thread.
type OpenThreadResult struct {
	Thread      ThreadOut `json:"thread"`
	ThreadToken string    `json:"thread_token" desc:"tt_… shown only once"`
	MCPURL      string    `json:"mcp_url"`
}

// TodoResult: add_todo, update_todo, remove_todo (todo as removed).
type TodoResult struct {
	Todo   TodoOut   `json:"todo"`
	Thread ThreadOut `json:"thread" desc:"the thread after the change"`
}
