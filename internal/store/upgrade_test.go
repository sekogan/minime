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

func newVersion1Database(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(databasePath(dir), nil, databasePerm))
	execDatabase(t, dir, "PRAGMA journal_mode=WAL; BEGIN;"+schema1+rows1+"COMMIT;")
	return dir
}

func databasePath(dir string) string {
	return filepath.Join(dir, databaseFileName)
}

func openPath(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := openDatabase(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func execDatabase(t *testing.T, dir, query string) {
	t.Helper()
	db := openPath(t, databasePath(dir))
	_, err := db.ExecContext(context.Background(), query)
	require.NoError(t, err)
	require.NoError(t, db.Close())
}

func readSchemaTexts(t *testing.T, dir string) []string {
	t.Helper()
	result, err := openPath(t, databasePath(dir)).QueryContext(context.Background(), "SELECT type || ' ' || name || ' ' || tbl_name || ' ' || coalesce(sql, '') FROM sqlite_schema ORDER BY 1")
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

func upgradeDatabase(t *testing.T, dir string) string {
	t.Helper()
	backupPath, err := Upgrade(context.Background(), dir)
	require.NoError(t, err)
	return backupPath
}

func readSummaries(t *testing.T, dir string) []model.SessionSummary {
	t.Helper()
	summaries, err := newStore(t, dir).SessionSummaries(context.Background())
	require.NoError(t, err)
	return summaries
}

func TestOldDatabaseNamesTheUpgradeCommand(t *testing.T) {
	t.Parallel()
	_, err := Open(context.Background(), newVersion1Database(t))
	require.ErrorIs(t, err, errSchemaVersion)
	require.ErrorContains(t, err, "mm store upgrade")
}

func TestUpgradeKeepsAllDataAndMovesTheOffset(t *testing.T) {
	t.Parallel()
	dir := newVersion1Database(t)
	upgradeDatabase(t, dir)
	store := newStore(t, dir)
	ctx := context.Background()
	ticket, err := store.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, model.Ticket{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityBlocker}, ticket)
	instances, err := store.Instances(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.Instance{{ID: tiedInstance, LogOffset: 1 << 40, ForegroundSessionID: tiedID}}, instances)
	require.Equal(t, []model.SessionSummary{
		{Session: model.Session{
			ID: freeID, WorkDir: "/work/free", State: model.StateStopped, StateSince: timeFromMillis(2000),
			LastSeenAt: timeFromMillis(1900), HasStoppedDuringTurn: true,
		}},
		{TicketPriority: model.PriorityBlocker, Session: model.Session{
			ID: tiedID, TicketID: ticketID, WorkDir: "/work/tied", Name: "a name", PromptHead: "a prompt",
			State: model.StateAsking, StateSince: timeFromMillis(1000), StateBeforeDialog: model.StateWaiting,
			LastSeenAt: timeFromMillis(900), InstanceID: tiedInstance, Priority: model.PriorityMinor,
		}},
	}, readSummaries(t, dir))
	requireTail(t, store, tiedID, []model.TranscriptMessage{{Role: model.MessageRoleUser, Text: "fix it"}})
	session, err := store.SessionByID(ctx, tiedID)
	require.NoError(t, err)
	session.LastSeenAt = startTime
	require.NoError(t, store.UpdateSession(ctx, session))
}

func TestUpgradedDatabaseHasTheSchemaOfANewOne(t *testing.T) {
	t.Parallel()
	upgraded, fresh := newVersion1Database(t), t.TempDir()
	upgradeDatabase(t, upgraded)
	newStore(t, fresh)
	require.Equal(t, readSchemaTexts(t, fresh), readSchemaTexts(t, upgraded))
	var problems string
	require.NoError(t, openPath(t, databasePath(upgraded)).QueryRowContext(context.Background(), "PRAGMA integrity_check").Scan(&problems))
	require.Equal(t, "ok", problems)
	require.ErrorIs(t, openPath(t, databasePath(upgraded)).QueryRowContext(context.Background(), "PRAGMA foreign_key_check").Scan(&problems), sql.ErrNoRows)
}

func TestUpgradeLeavesACopyOfTheOldDatabase(t *testing.T) {
	t.Parallel()
	dir := newVersion1Database(t)
	path := upgradeDatabase(t, dir)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(databasePerm), info.Mode().Perm())
	require.NoFileExists(t, path+walSuffix)

	restored := t.TempDir()
	require.NoError(t, os.Rename(path, databasePath(restored)))
	db := openPath(t, databasePath(restored))
	var version int
	require.NoError(t, db.QueryRowContext(context.Background(), "PRAGMA user_version").Scan(&version))
	require.Equal(t, 1, version)
	var mode string
	require.NoError(t, db.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode))
	require.Equal(t, "wal", mode)
	require.NoError(t, db.Close())
	upgradeDatabase(t, restored)
	require.Equal(t, readSummaries(t, dir), readSummaries(t, restored))
}

func TestFailedUpgradeChangesNothingAndCanRunAgain(t *testing.T) {
	t.Parallel()
	dir := newVersion1Database(t)
	execDatabase(t, dir, "CREATE TABLE old_sessions (id TEXT)")
	before := readSchemaTexts(t, dir)
	_, err := Upgrade(context.Background(), dir)
	require.ErrorContains(t, err, databasePath(dir))
	require.Equal(t, before, readSchemaTexts(t, dir))
	execDatabase(t, dir, "DROP TABLE old_sessions")
	upgradeDatabase(t, dir)
	require.Len(t, readSummaries(t, dir), 2)
}

func TestUpgradeRejectsAnyOtherVersion(t *testing.T) {
	t.Parallel()
	dir := newVersion1Database(t)
	backupPath := upgradeDatabase(t, dir)
	before, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	_, err = Upgrade(context.Background(), dir)
	require.ErrorIs(t, err, errSchemaVersion)
	after, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Equal(t, before, after)

	missing := t.TempDir()
	_, err = Upgrade(context.Background(), missing)
	require.Error(t, err)
	require.NoFileExists(t, databasePath(missing))
}

func TestUpgradeWaitsForARunningChange(t *testing.T) {
	t.Parallel()
	dir := newVersion1Database(t)
	db := openPath(t, databasePath(dir))
	_, err := db.ExecContext(context.Background(), "BEGIN IMMEDIATE")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = Upgrade(ctx, dir)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoFileExists(t, filepath.Join(dir, backupFileName))
	_, err = db.ExecContext(context.Background(), "UPDATE tickets SET title = 'changed'; COMMIT")
	require.NoError(t, err)
	upgradeDatabase(t, dir)
	var title string
	require.NoError(t, openPath(t, databasePath(dir)).QueryRowContext(context.Background(), "SELECT title FROM tickets").Scan(&title))
	require.Equal(t, "changed", title)
}
