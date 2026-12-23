package store

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

//go:embed testdata/schema1.sql
var schema1 string

const rows1 = `
INSERT INTO tickets VALUES ('PROJ-1', 'fix it', 'Bug', 'bug', 40);
INSERT INTO sessions VALUES
  ('tied-session', 'PROJ-1', '/work/tied', 'a name', 'a prompt', 'asking', 1000, 'waiting', 900, 'instance-1', 1099511627776,
   '[{"role":"user","text":"fix it"}]', 0, 10),
  ('free-session', NULL, '/work/free', '', '', 'stopped', 2000, NULL, 1900, NULL, 0, '[]', 1, NULL);
`

func newVersion1Store(t *testing.T) *Store {
	t.Helper()
	store := newStore(t, t.TempDir())
	require.NoError(t, os.WriteFile(store.path(), nil, databasePerm))
	executeRaw(t, store, "PRAGMA journal_mode=WAL; BEGIN;"+schema1+rows1+"COMMIT;")
	return store
}

func readSchemaTexts(t *testing.T, store *Store) []string {
	t.Helper()
	result, err := openRaw(t, store).QueryContext(context.Background(), "SELECT type || ' ' || name || ' ' || tbl_name || ' ' || coalesce(sql, '') FROM sqlite_schema ORDER BY 1")
	require.NoError(t, err)
	defer func() { _ = result.Close() }()
	var texts []string
	for result.Next() {
		var text string
		require.NoError(t, result.Scan(&text))
		texts = append(texts, text)
	}
	require.NoError(t, result.Err())
	return texts
}

func upgradeStore(t *testing.T, store *Store) string {
	t.Helper()
	backupPath, err := Upgrade(context.Background(), store.dir)
	require.NoError(t, err)
	return backupPath
}

func TestUpgradeLeavesACopyOfTheOldDatabase(t *testing.T) {
	t.Parallel()
	store := newVersion1Store(t)
	path := upgradeStore(t, store)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(databasePerm), info.Mode().Perm())
	require.NoFileExists(t, path+walSuffix)

	restored := newStore(t, t.TempDir())
	require.NoError(t, os.Rename(path, restored.path()))
	db := openRaw(t, restored)
	var version int
	require.NoError(t, db.QueryRowContext(context.Background(), "PRAGMA user_version").Scan(&version))
	require.Equal(t, 1, version)
	var mode string
	require.NoError(t, db.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode))
	require.Equal(t, "wal", mode)
	require.NoError(t, db.Close())
}

func TestFailedUpgradeChangesNothingAndCanRunAgain(t *testing.T) {
	t.Parallel()
	store := newVersion1Store(t)
	executeRaw(t, store, "CREATE TABLE old_sessions (id TEXT)")
	before := readSchemaTexts(t, store)
	_, err := Upgrade(context.Background(), store.dir)
	require.ErrorContains(t, err, store.path())
	require.Equal(t, before, readSchemaTexts(t, store))
	executeRaw(t, store, "DROP TABLE old_sessions")
	upgradeStore(t, store)
}

func TestUpgradeRejectsAnyOtherVersion(t *testing.T) {
	t.Parallel()
	store := newVersion1Store(t)
	backupPath := upgradeStore(t, store)
	before, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	_, err = Upgrade(context.Background(), store.dir)
	require.ErrorIs(t, err, errSchemaVersion)
	after, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Equal(t, before, after)

	missing := t.TempDir()
	_, err = Upgrade(context.Background(), missing)
	require.Error(t, err)
	require.NoFileExists(t, filepath.Join(missing, databaseFileName))
}

func TestUpgradeWaitsForARunningChange(t *testing.T) {
	t.Parallel()
	store := newVersion1Store(t)
	db := openRaw(t, store)
	_, err := db.ExecContext(context.Background(), "BEGIN IMMEDIATE")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = Upgrade(ctx, store.dir)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoFileExists(t, filepath.Join(store.dir, backupFileName))
	_, err = db.ExecContext(context.Background(), "UPDATE tickets SET title = 'changed'; COMMIT")
	require.NoError(t, err)
	upgradeStore(t, store)
	var title string
	require.NoError(t, openRaw(t, store).QueryRowContext(context.Background(), "SELECT title FROM tickets").Scan(&title))
	require.Equal(t, "changed", title)
}
