package auth

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadOrCreateSecret_WhenNoFile_CreatesNewSecret(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	secret, err := LoadOrCreateSecret(dir, "c1")
	require.NoError(t, err)

	assert.Len(t, secret, 64, "secret should be 64 hex chars (32 bytes)")
	assertHexString(t, secret)

	// Verify file permissions
	info, err := os.Stat(filepath.Join(dir, SecretFileName("c1")))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}

func TestLoadOrCreateSecret_WhenFileExists_ReturnsExisting(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	existing := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	require.NoError(t, os.WriteFile(filepath.Join(dir, SecretFileName("c1")), []byte(existing), 0600))

	secret, err := LoadOrCreateSecret(dir, "c1")
	require.NoError(t, err)
	assert.Equal(t, existing, secret)
}

func TestLoadOrCreateSecret_CalledTwice_ReturnsSameSecret(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	first, err := LoadOrCreateSecret(dir, "c1")
	require.NoError(t, err)

	second, err := LoadOrCreateSecret(dir, "c1")
	require.NoError(t, err)

	assert.Equal(t, first, second)
}

func TestRotateSecret_GeneratesDifferentSecret(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	original, err := LoadOrCreateSecret(dir, "c1")
	require.NoError(t, err)

	rotated, err := RotateSecret(dir, "c1")
	require.NoError(t, err)

	assert.NotEqual(t, original, rotated)
	assert.Len(t, rotated, 64)
	assertHexString(t, rotated)
}

func TestRotateSecret_FileHasRestrictivePermissions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	_, err := RotateSecret(dir, "c1")
	require.NoError(t, err)

	info, err := os.Stat(filepath.Join(dir, SecretFileName("c1")))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}

func TestLoadOrCreateSecret_WhenEmptyFile_GeneratesNew(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, SecretFileName("c1")), []byte(""), 0600))

	secret, err := LoadOrCreateSecret(dir, "c1")
	require.NoError(t, err)

	assert.Len(t, secret, 64)
	assertHexString(t, secret)
}

func assertHexString(t *testing.T, s string) {
	t.Helper()
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			t.Errorf("non-hex character %q in string %q", c, s)
			return
		}
	}
}

func TestLoadOrCreateSecret_WhenSeveralClients_ThenEachHasItsOwnFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	a, err := LoadOrCreateSecret(dir, "litmus-claude-ai")
	require.NoError(t, err)
	b, err := LoadOrCreateSecret(dir, "litmus-ios")
	require.NoError(t, err)
	assert.NotEqual(t, a, b)
	assert.FileExists(t, filepath.Join(dir, "secret.litmus-claude-ai"))
	assert.FileExists(t, filepath.Join(dir, "secret.litmus-ios"))

	rotated, err := RotateSecret(dir, "litmus-ios")
	require.NoError(t, err)
	again, err := LoadOrCreateSecret(dir, "litmus-claude-ai")
	require.NoError(t, err)
	assert.Equal(t, a, again, "rotating one client leaves the others alone")
	assert.NotEqual(t, b, rotated)
}
