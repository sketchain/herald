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
}
