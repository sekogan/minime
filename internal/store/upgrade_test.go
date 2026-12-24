package store

import (
	"context"
	"database/sql"
	_ "embed"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

//go:embed testdata/schema2.sql
var schema2 string

const rows2 = `
INSERT INTO tickets VALUES ('PROJ-1', 'fix it', 'Bug', 'bug', 40);
INSERT INTO instances VALUES ('instance-1', 1099511627776, 'tied-session');
INSERT INTO sessions VALUES
  ('tied-session', 'PROJ-1', '/work/tied', 'a name', 'a prompt', 'asking', 1000, 'waiting', 900, 'instance-1',
   '[{"role":"user","text":"fix it"}]', 0, 10),
  ('free-session', NULL, '/work/free', '', '', 'stopped', 2000, NULL, 1900, NULL, '[]', 1, NULL);
`

func newVersion2Database(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(databasePath(dir), nil, databasePerm))
	execDatabase(t, dir, "PRAGMA journal_mode=WAL; BEGIN; PRAGMA defer_foreign_keys = ON;"+schema2+rows2+"COMMIT;")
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

// readSchemaTexts returns the SQL of each table and index without white
// space. ALTER TABLE does not keep the layout of the text.
func readSchemaTexts(t *testing.T, dir string) map[string]string {
	t.Helper()
	db := openPath(t, databasePath(dir))
	result, err := db.QueryContext(context.Background(), "SELECT type || ' ' || name, coalesce(sql, '') FROM sqlite_schema")
	require.NoError(t, err)
	defer func() { _ = result.Close() }()
	texts := map[string]string{}
	for result.Next() {
		var name, text string
		require.NoError(t, result.Scan(&name, &text))
		texts[name] = strings.Join(strings.Fields(text), "")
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

func TestOldDatabaseNamesTheUpgradeCommand(t *testing.T) {
	t.Parallel()
	_, err := Open(context.Background(), newVersion2Database(t))
	require.ErrorIs(t, err, errSchemaVersion)
	require.ErrorContains(t, err, "mm store upgrade")
}

func TestUpgradeKeepsAllRowsAndMakesNoSessionPending(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := newVersion2Database(t)
	upgradeDatabase(t, dir)
	store := newStore(t, dir)

	ticket, err := store.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, model.Ticket{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityBlocker}, ticket)
	instances, err := store.Instances(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.Instance{{ID: tiedInstance, LogOffset: 1 << 40, ForegroundSessionID: tiedID}}, instances)
	summaries, err := store.SessionSummaries(ctx)
	require.NoError(t, err)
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
	}, summaries)
	require.Empty(t, model.PendingSessions(summaries))
	requireTail(t, store, tiedID, []model.TranscriptMessage{{Role: model.MessageRoleUser, Text: "fix it"}})
	_, err = store.SyncedAt(ctx, "x")
	require.ErrorIs(t, err, model.ErrNotFound)
}

func TestUpgradedDatabaseHasTheSchemaOfANewOne(t *testing.T) {
	t.Parallel()
	upgraded, fresh := newVersion2Database(t), t.TempDir()
	upgradeDatabase(t, upgraded)
	newStore(t, fresh)
	require.Equal(t, readSchemaTexts(t, fresh), readSchemaTexts(t, upgraded))
	db := openPath(t, databasePath(upgraded))
	var problems string
	require.NoError(t, db.QueryRowContext(context.Background(), "PRAGMA integrity_check").Scan(&problems))
	require.Equal(t, "ok", problems)
	require.ErrorIs(t, db.QueryRowContext(context.Background(), "PRAGMA foreign_key_check").Scan(&problems), sql.ErrNoRows)
}

func TestUpgradeLeavesACopyThatCanReplaceTheDatabase(t *testing.T) {
	t.Parallel()
	dir := newVersion2Database(t)
	backupPath := upgradeDatabase(t, dir)
	info, err := os.Stat(backupPath)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(databasePerm), info.Mode().Perm())
	require.NoFileExists(t, backupPath+walSuffix)

	restored := t.TempDir()
	require.NoError(t, os.Rename(backupPath, databasePath(restored)))
	require.Equal(t, readSchemaTexts(t, newVersion2Database(t)), readSchemaTexts(t, restored))
	var mode string
	require.NoError(t, openPath(t, databasePath(restored)).QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode))
	require.Equal(t, journalMode, mode)
	upgradeDatabase(t, restored)
	summaries, err := newStore(t, restored).SessionSummaries(context.Background())
	require.NoError(t, err)
	require.Len(t, summaries, 2)
}

func TestFailedUpgradeChangesNothingAndCanRunAgain(t *testing.T) {
	t.Parallel()
	dir := newVersion2Database(t)
	execDatabase(t, dir, "CREATE TABLE watchers (id TEXT)")
	before := readSchemaTexts(t, dir)
	_, err := Upgrade(context.Background(), dir)
	require.ErrorContains(t, err, databasePath(dir))
	require.Equal(t, before, readSchemaTexts(t, dir))
	execDatabase(t, dir, "DROP TABLE watchers")
	upgradeDatabase(t, dir)
	summaries, err := newStore(t, dir).SessionSummaries(context.Background())
	require.NoError(t, err)
	require.Len(t, summaries, 2)
}

func TestUpgradeRejectsAnyOtherVersion(t *testing.T) {
	t.Parallel()
	dir := newVersion2Database(t)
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
	dir := newVersion2Database(t)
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
	ticket, err := newStore(t, dir).TicketByID(context.Background(), ticketID)
	require.NoError(t, err)
	require.Equal(t, "changed", ticket.Title)
}
