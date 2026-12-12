package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when a write violates a uniqueness constraint.
var ErrConflict = errors.New("conflict")

// Project is a registry project: the top-level grouping of agent threads.
type Project struct {
	ID          string
	Name        string
	Description string
	Goal        string
	Direction   string
	Decisions   string
	TokenHash   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// UpdatedBy is the actor of the latest change (time: UpdatedAt).
	UpdatedBy string
}

// Thread is one agent working inside a project.
type Thread struct {
	ID        string
	ProjectID string
	Name      string
	Current   string
	Status    string
	Hidden    bool
	TokenHash string
	CreatedAt time.Time
	UpdatedAt time.Time
	// UpdatedBy is the actor of the latest change (time: UpdatedAt).
	UpdatedBy string
}

// Todo is one item in a thread's todo list.
type Todo struct {
	ID        string
	ThreadID  string
	Text      string
	State     string
	Position  int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Event is an append-only change record.
type Event struct {
	ID        int64
	ProjectID string
	ThreadID  string
	Actor     string
	Action    string
	Before    string
	After     string
	CreatedAt time.Time
}

// ThreadFilter restricts ListThreads.
type ThreadFilter struct {
	ProjectID     string
	Status        string
	IncludeHidden bool
}

// TodoCount is the todo completion count of one thread.
type TodoCount struct {
	Done  int
	Total int
}

func regTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseRegTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func (s *SQLiteStore) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	if err := fn(tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("rollback: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func insertEvent(ctx context.Context, tx *sql.Tx, e *Event) error {
	if e == nil {
		return nil
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO events (project_id, thread_id, actor, action, before, after, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.ProjectID, e.ThreadID, e.Actor, e.Action, e.Before, e.After, regTime(e.CreatedAt))
	if err != nil {
		return fmt.Errorf("inserting event: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("reading event id: %w", err)
	}
	e.ID = id
	return nil
}

// --- Projects ---

const projectCols = `id, name, description, goal, direction, decisions, token_hash, created_at, updated_at, updated_by`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProject(r rowScanner) (*Project, error) {
	var p Project
	var created, updated string
	if err := r.Scan(&p.ID, &p.Name, &p.Description, &p.Goal, &p.Direction, &p.Decisions, &p.TokenHash, &created, &updated, &p.UpdatedBy); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scanning project: %w", err)
	}
	p.CreatedAt = parseRegTime(created)
	p.UpdatedAt = parseRegTime(updated)
	return &p, nil
}

// CreateProject inserts a project and its creation event atomically.
func (s *SQLiteStore) CreateProject(ctx context.Context, p *Project, ev *Event) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects (`+projectCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.Name, p.Description, p.Goal, p.Direction, p.Decisions, p.TokenHash, regTime(p.CreatedAt), regTime(p.UpdatedAt), p.UpdatedBy)
		if isUniqueViolation(err) {
			return ErrConflict
		}
		if err != nil {
			return fmt.Errorf("inserting project: %w", err)
		}
		return insertEvent(ctx, tx, ev)
	})
}

// GetProject looks a project up by ID, then by exact name.
func (s *SQLiteStore) GetProject(ctx context.Context, idOrName string) (*Project, error) {
	return scanProject(s.db.QueryRowContext(ctx,
		`SELECT `+projectCols+` FROM projects WHERE id = ? OR name = ? ORDER BY id = ? DESC LIMIT 1`,
		idOrName, idOrName, idOrName))
}

// GetProjectByTokenHash returns the project owning the given token hash.
func (s *SQLiteStore) GetProjectByTokenHash(ctx context.Context, hash string) (*Project, error) {
	return scanProject(s.db.QueryRowContext(ctx, `SELECT `+projectCols+` FROM projects WHERE token_hash = ?`, hash))
}

// ListProjects returns all projects ordered by name.
func (s *SQLiteStore) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectCols+` FROM projects ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// UpdateProject persists every mutable project field and appends an event.
// A name already used by another project yields ErrConflict.
func (s *SQLiteStore) UpdateProject(ctx context.Context, p *Project, ev *Event) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE projects SET name = ?, description = ?, goal = ?, direction = ?, decisions = ?, token_hash = ?, updated_at = ?, updated_by = ? WHERE id = ?`,
			p.Name, p.Description, p.Goal, p.Direction, p.Decisions, p.TokenHash, regTime(p.UpdatedAt), p.UpdatedBy, p.ID)
		if isUniqueViolation(err) {
			return ErrConflict
		}
		if err != nil {
			return fmt.Errorf("updating project: %w", err)
		}
		if err := expectOneRow(res); err != nil {
			return err
		}
		return insertEvent(ctx, tx, ev)
	})
}

func expectOneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("reading rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Threads ---

const threadCols = `id, project_id, name, current, status, hidden, token_hash, created_at, updated_at, updated_by`

func scanThread(r rowScanner) (*Thread, error) {
	var t Thread
	var hidden int
	var created, updated string
	if err := r.Scan(&t.ID, &t.ProjectID, &t.Name, &t.Current, &t.Status, &hidden, &t.TokenHash, &created, &updated, &t.UpdatedBy); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scanning thread: %w", err)
	}
	t.Hidden = hidden != 0
	t.CreatedAt = parseRegTime(created)
	t.UpdatedAt = parseRegTime(updated)
	return &t, nil
}

// CreateThread inserts a thread and its creation event atomically.
func (s *SQLiteStore) CreateThread(ctx context.Context, t *Thread, ev *Event) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO threads (`+threadCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			t.ID, t.ProjectID, t.Name, t.Current, t.Status, boolToInt(t.Hidden), t.TokenHash, regTime(t.CreatedAt), regTime(t.UpdatedAt), t.UpdatedBy)
		if isUniqueViolation(err) {
			return ErrConflict
		}
		if err != nil {
			return fmt.Errorf("inserting thread: %w", err)
		}
		return insertEvent(ctx, tx, ev)
	})
}

// GetThread returns a thread by ID.
func (s *SQLiteStore) GetThread(ctx context.Context, id string) (*Thread, error) {
	return scanThread(s.db.QueryRowContext(ctx, `SELECT `+threadCols+` FROM threads WHERE id = ?`, id))
}

// GetThreadByTokenHash returns the thread owning the given token hash.
func (s *SQLiteStore) GetThreadByTokenHash(ctx context.Context, hash string) (*Thread, error) {
	return scanThread(s.db.QueryRowContext(ctx, `SELECT `+threadCols+` FROM threads WHERE token_hash = ?`, hash))
}

// ListThreads returns threads matching the filter, most recently updated first.
func (s *SQLiteStore) ListThreads(ctx context.Context, f ThreadFilter) ([]Thread, error) {
	q := `SELECT ` + threadCols + ` FROM threads WHERE 1=1`
	var args []any
	if f.ProjectID != "" {
		q += ` AND project_id = ?`
		args = append(args, f.ProjectID)
	}
	if f.Status != "" {
		q += ` AND status = ?`
		args = append(args, f.Status)
	}
	if !f.IncludeHidden {
		q += ` AND hidden = 0`
	}
	q += ` ORDER BY updated_at DESC, id`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("listing threads: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Thread
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// UpdateThread persists every mutable thread field and appends an event.
func (s *SQLiteStore) UpdateThread(ctx context.Context, t *Thread, ev *Event) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE threads SET name = ?, current = ?, status = ?, hidden = ?, updated_at = ?, updated_by = ? WHERE id = ?`,
			t.Name, t.Current, t.Status, boolToInt(t.Hidden), regTime(t.UpdatedAt), t.UpdatedBy, t.ID)
		if err != nil {
			return fmt.Errorf("updating thread: %w", err)
		}
		if err := expectOneRow(res); err != nil {
			return err
		}
		return insertEvent(ctx, tx, ev)
	})
}

// touchThread records a todo change on its thread: time and actor (taken
// from the change event).
func touchThread(ctx context.Context, tx *sql.Tx, threadID string, at time.Time, ev *Event) error {
	by := ""
	if ev != nil {
		by = ev.Actor
	}
	res, err := tx.ExecContext(ctx, `UPDATE threads SET updated_at = ?, updated_by = ? WHERE id = ?`, regTime(at), by, threadID)
	if err != nil {
		return fmt.Errorf("touching thread: %w", err)
	}
	return expectOneRow(res)
}

// --- Todos ---

const todoCols = `id, thread_id, text, state, position, created_at, updated_at`

func scanTodo(r rowScanner) (*Todo, error) {
	var t Todo
	var created, updated string
	if err := r.Scan(&t.ID, &t.ThreadID, &t.Text, &t.State, &t.Position, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scanning todo: %w", err)
	}
	t.CreatedAt = parseRegTime(created)
	t.UpdatedAt = parseRegTime(updated)
	return &t, nil
}

// CreateTodo appends a todo at the end of its thread's list.
// Position is assigned here; the thread's updated_at is bumped.
func (s *SQLiteStore) CreateTodo(ctx context.Context, t *Todo, ev *Event) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var maxPos sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(position) FROM todos WHERE thread_id = ?`, t.ThreadID).Scan(&maxPos); err != nil {
			return fmt.Errorf("reading todo position: %w", err)
		}
		t.Position = int(maxPos.Int64) + 1
		_, err := tx.ExecContext(ctx, `INSERT INTO todos (`+todoCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			t.ID, t.ThreadID, t.Text, t.State, t.Position, regTime(t.CreatedAt), regTime(t.UpdatedAt))
		if err != nil {
			return fmt.Errorf("inserting todo: %w", err)
		}
		if err := touchThread(ctx, tx, t.ThreadID, t.UpdatedAt, ev); err != nil {
			return err
		}
		return insertEvent(ctx, tx, ev)
	})
}

// GetTodo returns a todo by ID.
func (s *SQLiteStore) GetTodo(ctx context.Context, id string) (*Todo, error) {
	return scanTodo(s.db.QueryRowContext(ctx, `SELECT `+todoCols+` FROM todos WHERE id = ?`, id))
}

// ListTodos returns a thread's todos in list order.
func (s *SQLiteStore) ListTodos(ctx context.Context, threadID string) ([]Todo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+todoCols+` FROM todos WHERE thread_id = ? ORDER BY position, id`, threadID)
	if err != nil {
		return nil, fmt.Errorf("listing todos: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Todo
	for rows.Next() {
		t, err := scanTodo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// UpdateTodo changes one todo's text and state only, bumping its thread.
func (s *SQLiteStore) UpdateTodo(ctx context.Context, t *Todo, ev *Event) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE todos SET text = ?, state = ?, updated_at = ? WHERE id = ? AND thread_id = ?`,
			t.Text, t.State, regTime(t.UpdatedAt), t.ID, t.ThreadID)
		if err != nil {
			return fmt.Errorf("updating todo: %w", err)
		}
		if err := expectOneRow(res); err != nil {
			return err
		}
		if err := touchThread(ctx, tx, t.ThreadID, t.UpdatedAt, ev); err != nil {
			return err
		}
		return insertEvent(ctx, tx, ev)
	})
}

// DeleteTodo removes one todo from a thread, bumping the thread.
func (s *SQLiteStore) DeleteTodo(ctx context.Context, threadID, todoID string, at time.Time, ev *Event) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM todos WHERE id = ? AND thread_id = ?`, todoID, threadID)
		if err != nil {
			return fmt.Errorf("deleting todo: %w", err)
		}
		if err := expectOneRow(res); err != nil {
			return err
		}
		if err := touchThread(ctx, tx, threadID, at, ev); err != nil {
			return err
		}
		return insertEvent(ctx, tx, ev)
	})
}

// ThreadTodoCount returns the done/total todo count of one thread.
func (s *SQLiteStore) ThreadTodoCount(ctx context.Context, threadID string) (TodoCount, error) {
	var c TodoCount
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN state = 'done' THEN 1 ELSE 0 END), 0), COUNT(*) FROM todos WHERE thread_id = ?`, threadID).
		Scan(&c.Done, &c.Total)
	if err != nil {
		return c, fmt.Errorf("counting thread todos: %w", err)
	}
	return c, nil
}

// TodoCounts returns done/total todo counts keyed by thread ID.
func (s *SQLiteStore) TodoCounts(ctx context.Context) (map[string]TodoCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT thread_id, SUM(CASE WHEN state = 'done' THEN 1 ELSE 0 END), COUNT(*) FROM todos GROUP BY thread_id`)
	if err != nil {
		return nil, fmt.Errorf("counting todos: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]TodoCount)
	for rows.Next() {
		var id string
		var c TodoCount
		if err := rows.Scan(&id, &c.Done, &c.Total); err != nil {
			return nil, fmt.Errorf("scanning todo count: %w", err)
		}
		out[id] = c
	}
	return out, rows.Err()
}

// --- Events ---

// ListThreadEvents returns the most recent events of a thread, newest first.
func (s *SQLiteStore) ListThreadEvents(ctx context.Context, threadID string, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, project_id, thread_id, actor, action, before, after, created_at
		FROM events WHERE thread_id = ? ORDER BY id DESC LIMIT ?`, threadID, limit)
	if err != nil {
		return nil, fmt.Errorf("listing events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Event
	for rows.Next() {
		var e Event
		var created string
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.ThreadID, &e.Actor, &e.Action, &e.Before, &e.After, &created); err != nil {
			return nil, fmt.Errorf("scanning event: %w", err)
		}
		e.CreatedAt = parseRegTime(created)
		out = append(out, e)
	}
	return out, rows.Err()
}
