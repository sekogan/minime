package store

import (
	"context"
	"database/sql"
	_ "embed"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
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

func TestOldDatabaseNamesTheUpgradeCommand(t *testing.T) {
	t.Parallel()
	store := newVersion1Store(t)
	_, err := store.Load(context.Background())
	require.ErrorIs(t, err, errSchemaVersion)
	require.ErrorContains(t, err, "mm store upgrade")
	require.ErrorIs(t, store.Update(context.Background(), changeNothing), errSchemaVersion)
}

func TestUpgradeKeepsAllDataAndMovesTheOffset(t *testing.T) {
	t.Parallel()
	store := newVersion1Store(t)
	upgradeStore(t, store)
	loaded := loadModel(t, store)
	require.Equal(t, newModel(t,
		[]model.Ticket{{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityBlocker}},
		[]model.Instance{{ID: tiedInstance, LogOffset: 1 << 40, ForegroundSessionID: tiedID}},
		[]model.Session{
			{
				ID: tiedID, TicketID: ticketID, WorkDir: "/work/tied", Name: "a name", PromptHead: "a prompt",
				State: model.StateAsking, StateSince: timeFromMillis(1000), StateBeforeDialog: model.StateWaiting,
				LastSeenAt: timeFromMillis(900), InstanceID: tiedInstance, Priority: model.PriorityMinor,
			},
			{
				ID: freeID, WorkDir: "/work/free", State: model.StateStopped, StateSince: timeFromMillis(2000),
				LastSeenAt: timeFromMillis(1900), HasStoppedDuringTurn: true,
			},
		}), loaded)
	requireTail(t, store, tiedID, []model.TranscriptMessage{{Role: model.MessageRoleUser, Text: "fix it"}})
	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		return m.MarkSeen(tiedID, startTime)
	}))
}

func TestUpgradedDatabaseHasTheSchemaOfANewOne(t *testing.T) {
	t.Parallel()
	upgraded := newVersion1Store(t)
	upgradeStore(t, upgraded)
	fresh := newStore(t, t.TempDir())
	loadModel(t, fresh)
	require.Equal(t, readSchemaTexts(t, fresh), readSchemaTexts(t, upgraded))
	var problems string
	require.NoError(t, openRaw(t, upgraded).QueryRowContext(context.Background(), "PRAGMA integrity_check").Scan(&problems))
	require.Equal(t, "ok", problems)
	require.ErrorIs(t, openRaw(t, upgraded).QueryRowContext(context.Background(), "PRAGMA foreign_key_check").Scan(&problems), sql.ErrNoRows)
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
	upgradeStore(t, restored)
	require.Equal(t, loadModel(t, store), loadModel(t, restored))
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
	require.Len(t, loadModel(t, store).Sessions(), 2)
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
