package store

// migrations holds all schema migrations in order.
// Each migration is a SQL string that creates or alters tables.
// Migrations are applied in order and tracked via the schema_migrations table.
//
// The legacy Herald schema (tasks / task_events, tracked in schema_version)
// is dropped without data migration.
var migrations = []string{
	// Migration 1: drop legacy task tables, create OAuth tables
	`DROP TABLE IF EXISTS task_events;
	DROP TABLE IF EXISTS tasks;
	DROP TABLE IF EXISTS schema_version;

	CREATE TABLE IF NOT EXISTS oauth_tokens (
		token_hash TEXT PRIMARY KEY,
		token_type TEXT NOT NULL,
		client_id TEXT NOT NULL,
		scope TEXT NOT NULL DEFAULT '',
		expires_at TEXT NOT NULL,
		revoked INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT (datetime('now'))
	);

	CREATE INDEX IF NOT EXISTS idx_oauth_tokens_client_id ON oauth_tokens(client_id);

	CREATE TABLE IF NOT EXISTS oauth_codes (
		code_hash TEXT PRIMARY KEY,
		client_id TEXT NOT NULL,
		redirect_uri TEXT NOT NULL DEFAULT '',
		code_challenge TEXT NOT NULL DEFAULT '',
		scope TEXT NOT NULL DEFAULT '',
		expires_at TEXT NOT NULL,
		used INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT (datetime('now'))
	);`,

	// Migration 2: multi-agent status registry
	`CREATE TABLE IF NOT EXISTS projects (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE,
		description TEXT NOT NULL DEFAULT '',
		goal TEXT NOT NULL DEFAULT '',
		direction TEXT NOT NULL DEFAULT '',
		decisions TEXT NOT NULL DEFAULT '',
		token_hash TEXT NOT NULL UNIQUE,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS threads (
		id TEXT PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id),
		name TEXT NOT NULL,
		current TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'blocked', 'done')),
		hidden INTEGER NOT NULL DEFAULT 0,
		token_hash TEXT NOT NULL UNIQUE,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_threads_project_id ON threads(project_id);

	CREATE TABLE IF NOT EXISTS todos (
		id TEXT PRIMARY KEY,
		thread_id TEXT NOT NULL REFERENCES threads(id),
		text TEXT NOT NULL,
		state TEXT NOT NULL DEFAULT 'todo' CHECK (state IN ('todo', 'doing', 'done')),
		position INTEGER NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_todos_thread_id ON todos(thread_id, position);

	CREATE TABLE IF NOT EXISTS events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id TEXT NOT NULL,
		thread_id TEXT NOT NULL DEFAULT '',
		actor TEXT NOT NULL,
		action TEXT NOT NULL,
		before TEXT NOT NULL DEFAULT '',
		after TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_events_thread_id ON events(thread_id, id);
	CREATE INDEX IF NOT EXISTS idx_events_project_id ON events(project_id, id);`,

	// Migration 3: record who made the latest change of each project and
	// thread ("main:<client>", "thread:<id>", "project:<name>"); the time is
	// updated_at. Backfilled from the event log.
	`ALTER TABLE projects ADD COLUMN updated_by TEXT NOT NULL DEFAULT '';
	ALTER TABLE threads ADD COLUMN updated_by TEXT NOT NULL DEFAULT '';

	UPDATE projects SET updated_by = COALESCE(
		(SELECT actor FROM events WHERE events.project_id = projects.id AND events.thread_id = '' ORDER BY events.id DESC LIMIT 1), '');
	UPDATE threads SET updated_by = COALESCE(
		(SELECT actor FROM events WHERE events.thread_id = threads.id ORDER BY events.id DESC LIMIT 1), '');`,
}
