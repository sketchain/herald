package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	s, err := NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSQLiteStore_Migration_CreatesTablesAndVersion(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	var version int
	err := s.db.QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&version)
	require.NoError(t, err)
	assert.Equal(t, len(migrations), version)
}

func TestSQLiteStore_StoreAndGetToken(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	token := &TokenRecord{
		TokenHash: "hash-abc123",
		TokenType: "access",
		ClientID:  "test-client",
		Scope:     "tasks",
		ExpiresAt: time.Now().Add(time.Hour).Truncate(time.Second),
		CreatedAt: time.Now().Truncate(time.Second),
	}

	require.NoError(t, s.StoreToken(token))

	got, err := s.GetToken("hash-abc123")
	require.NoError(t, err)
	assert.Equal(t, "access", got.TokenType)
	assert.Equal(t, "test-client", got.ClientID)
	assert.Equal(t, "tasks", got.Scope)
}

func TestSQLiteStore_GetToken_RejectsRevoked(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	token := &TokenRecord{
		TokenHash: "hash-revoke",
		TokenType: "refresh",
		ClientID:  "c",
		ExpiresAt: time.Now().Add(time.Hour),
		CreatedAt: time.Now(),
	}
	require.NoError(t, s.StoreToken(token))
	require.NoError(t, s.RevokeToken("hash-revoke"))

	_, err := s.GetToken("hash-revoke")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "revoked")
}

func TestSQLiteStore_GetToken_RejectsExpired(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	token := &TokenRecord{
		TokenHash: "hash-expired",
		TokenType: "access",
		ClientID:  "c",
		ExpiresAt: time.Now().Add(-time.Hour),
		CreatedAt: time.Now(),
	}
	require.NoError(t, s.StoreToken(token))

	_, err := s.GetToken("hash-expired")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expired")
}

func TestSQLiteStore_StoreAndConsumeAuthCode(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	code := &AuthCodeRecord{
		CodeHash:      "code-hash-123",
		ClientID:      "test-client",
		RedirectURI:   "https://callback.test/cb",
		CodeChallenge: "challenge-value",
		Scope:         "tasks",
		ExpiresAt:     time.Now().Add(10 * time.Minute).Truncate(time.Second),
	}
	require.NoError(t, s.StoreAuthCode(code))

	got, err := s.ConsumeAuthCode("code-hash-123")
	require.NoError(t, err)
	assert.Equal(t, "test-client", got.ClientID)
	assert.Equal(t, "challenge-value", got.CodeChallenge)

	// Second consume should fail
	_, err = s.ConsumeAuthCode("code-hash-123")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already used")
}

func TestSQLiteStore_ConsumeAuthCode_RejectsExpired(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	code := &AuthCodeRecord{
		CodeHash:  "code-expired",
		ClientID:  "c",
		ExpiresAt: time.Now().Add(-time.Minute),
	}
	require.NoError(t, s.StoreAuthCode(code))

	_, err := s.ConsumeAuthCode("code-expired")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expired")
}

func TestSQLiteStore_Cleanup_RemovesExpiredAndRevoked(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	// Store expired token
	require.NoError(t, s.StoreToken(&TokenRecord{
		TokenHash: "hash-old",
		TokenType: "access",
		ClientID:  "c",
		ExpiresAt: time.Now().Add(-time.Hour),
		CreatedAt: time.Now(),
	}))

	// Store valid token
	require.NoError(t, s.StoreToken(&TokenRecord{
		TokenHash: "hash-valid",
		TokenType: "access",
		ClientID:  "c",
		ExpiresAt: time.Now().Add(time.Hour),
		CreatedAt: time.Now(),
	}))

	// Store used code
	require.NoError(t, s.StoreAuthCode(&AuthCodeRecord{
		CodeHash:  "code-used",
		ClientID:  "c",
		ExpiresAt: time.Now().Add(time.Hour),
		Used:      false,
	}))
	_, err := s.ConsumeAuthCode("code-used")
	require.NoError(t, err)

	require.NoError(t, s.Cleanup())

	// Expired token should be gone
	_, err = s.GetToken("hash-old")
	require.Error(t, err)

	// Valid token should remain
	_, err = s.GetToken("hash-valid")
	require.NoError(t, err)
}

func TestNewSQLiteStore_SetsFilePermissions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "subdir", "test.db")

	s, err := NewSQLiteStore(dbPath)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()

	// Check directory permissions
	dirInfo, err := os.Stat(filepath.Join(dir, "subdir"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0700), dirInfo.Mode().Perm(), "directory should be 0700")

	// Check file permissions
	fileInfo, err := os.Stat(dbPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), fileInfo.Mode().Perm(), "database file should be 0600")
}

func TestNewSQLiteStore_FixesLoosePermissions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "loose.db")

	// Create file with overly permissive mode
	require.NoError(t, os.WriteFile(dbPath, nil, 0600))

	s, err := NewSQLiteStore(dbPath)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()

	info, err := os.Stat(dbPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm(), "permissions should be tightened to 0600")
}

func TestNewSQLiteStore_WhenLegacyHeraldSchema_DropsTaskTables(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	s, err := NewSQLiteStore(dbPath)
	require.NoError(t, err)
	// Simulate a pre-existing legacy database.
	_, err = s.db.Exec(`DROP TABLE schema_migrations;
		CREATE TABLE schema_version (version INTEGER PRIMARY KEY);
		INSERT INTO schema_version (version) VALUES (3);
		CREATE TABLE tasks (id TEXT PRIMARY KEY);
		CREATE TABLE task_events (id INTEGER PRIMARY KEY);`)
	require.NoError(t, err)
	require.NoError(t, s.Close())

	s, err = NewSQLiteStore(dbPath)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()

	for _, table := range []string{"tasks", "task_events", "schema_version"} {
		var n int
		require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n))
		assert.Zero(t, n, "legacy table %s should be dropped", table)
	}
}
