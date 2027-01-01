package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

//go:embed testdata/schema10.sql
var schema10 string

var upgradeTime = timeFromMillis(9000)

const rows10 = `
INSERT INTO tickets VALUES ('PROJ-1', 'fix it', 'Bug', 'bug', 40, 500, 700);
INSERT INTO tickets VALUES ('PROJ-2', 'no session', 'Bug', 'bug', NULL, 500, 700);
INSERT INTO instances VALUES ('instance-1', 1099511627776, 'linked-session', 1);
INSERT INTO sessions VALUES
  ('linked-session', 'PROJ-1', '/work/linked', 'a name', 'a prompt', 'asking', 1000, 900, 'instance-1',
   '[{"role":"user","text":"fix it"}]', 0, 10, NULL, NULL, NULL, NULL, NULL),
  ('free-session', NULL, '/work/free', '', '', 'stopped', 2000, 1900, NULL, '[]', 1, NULL, NULL, NULL, NULL, NULL, NULL),
  ('pending-session', 'PROJ-1', '/work/pending', '', '', 'pending', 3000, 0, NULL, '[]', 0, NULL, 'do it', 'free-session', 2500, 2900, 2950);
UPDATE limits SET starts_full_at = 4000, starts_per_hour = 2, start_failure_count = 2,
  last_failed_session_id = 'pending-session', start_retry_at = 6000;
INSERT INTO user_facing_errors VALUES (1, 'instance-1', NULL, 'a text', 'a cause', 'raw', 2, 7000);
`

func newVersion10Database(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(databasePath(dir), nil, databasePerm))
	execDatabase(t, dir, "PRAGMA journal_mode=WAL; BEGIN; PRAGMA defer_foreign_keys = ON;"+schema10+rows10+"COMMIT;")
	return dir
}

func databasePath(dir string) string {
	return filepath.Join(dir, databaseFileName)
}

func openPath(t *testing.T, path string) *sql.DB {
	t.Helper()
	return openRaw(t, &Store{path: path})
}

func execDatabase(t *testing.T, dir, query string) {
	t.Helper()
	executeRaw(t, &Store{path: databasePath(dir)}, query)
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

func readSchemaVersion(t *testing.T, path string) int {
	t.Helper()
	var version int
	require.NoError(t, openPath(t, path).QueryRowContext(context.Background(), schemaVersionQuery).Scan(&version))
	return version
}

func upgradeDatabase(t *testing.T, dir string) string {
	t.Helper()
	backupPath, err := Upgrade(context.Background(), dir, upgradeTime)
	require.NoError(t, err)
	return backupPath
}

func TestUpgradeKeepsAllRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := newVersion10Database(t)
	upgradeDatabase(t, dir)
	store := newStore(t, dir)

	ticket, err := store.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, model.Ticket{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityBlocker, CreatedAt: timeFromMillis(500), UpdatedAt: timeFromMillis(700), ActivityAt: timeFromMillis(3000)}, ticket)
	instances, err := store.Instances(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.Instance{{ID: linkedInstance, LogOffset: 1 << 40, ForegroundSessionID: linkedID, IsPendingStart: true}}, instances)
	summaries, err := store.SessionSummaries(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.SessionSummary{
		{Session: model.Session{
			ID: freeID, WorkDir: "/work/free", State: model.StateStopped, StateSince: timeFromMillis(2000),
			LastSeenAt: timeFromMillis(1900), HasStoppedDuringTurn: true,
		}},
		{TicketPriority: model.PriorityBlocker, TicketCreatedAt: timeFromMillis(500), Session: model.Session{
			ID: linkedID, TicketID: ticketID, WorkDir: "/work/linked", Name: "a name", PromptHead: "a prompt",
			State: model.StateAsking, StateSince: timeFromMillis(1000),
			LastSeenAt: timeFromMillis(900), InstanceID: linkedInstance, Priority: model.PriorityMinor,
		}},
		{TicketPriority: model.PriorityBlocker, TicketCreatedAt: timeFromMillis(500), Session: model.Session{
			ID: pendingID, TicketID: ticketID, WorkDir: "/work/pending", State: model.StatePending,
			StateSince: timeFromMillis(3000), LastSeenAt: timeFromMillis(0), InitialPrompt: "do it",
			CreatorSessionID: freeID, CreatedAt: timeFromMillis(2500), StartFailedAt: timeFromMillis(2900),
			ParkedAt: timeFromMillis(2950),
		}},
	}, summaries)
	bucket, err := store.StartBucket(ctx)
	require.NoError(t, err)
	require.Equal(t, model.StartBucket{FullAt: timeFromMillis(4000), PerHour: 2}, bucket)
	failures, err := store.StartFailures(ctx)
	require.NoError(t, err)
	require.Equal(t, model.StartFailures{Count: 2, LastSessionID: pendingID, RetryAt: timeFromMillis(6000)}, failures)
	stored, err := store.UserFacingErrors(ctx)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, "a text", stored[0].Text)
	requireTail(t, store, linkedID, []model.TranscriptMessage{{Role: model.MessageRoleUser, Text: "fix it"}})
}

func TestUpgradeGivesEachTicketAnActivityTime(t *testing.T) {
	t.Parallel()
	dir := newVersion10Database(t)
	upgradeDatabase(t, dir)
	summaries, err := newStore(t, dir).TicketSummaries(context.Background())
	require.NoError(t, err)
	require.Len(t, summaries, 2)
	require.Equal(t, timeFromMillis(3000), summaries[0].Ticket.ActivityAt, "the latest change of its sessions")
	require.Equal(t, upgradeTime, summaries[1].Ticket.ActivityAt, "a ticket without a session")
	for _, summary := range summaries {
		require.Zero(t, summary.Ticket.ExpiredAt)
	}
}

func TestUpgradedDatabaseHasTheSchemaOfANewOne(t *testing.T) {
	t.Parallel()
	upgraded, fresh := newVersion10Database(t), t.TempDir()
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
	dir := newVersion10Database(t)
	backupPath := upgradeDatabase(t, dir)
	info, err := os.Stat(backupPath)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(databasePerm), info.Mode().Perm())
	require.NoFileExists(t, backupPath+walSuffix)

	restored := t.TempDir()
	require.NoError(t, os.Rename(backupPath, databasePath(restored)))
	require.Equal(t, readSchemaTexts(t, newVersion10Database(t)), readSchemaTexts(t, restored))
	var mode string
	require.NoError(t, openPath(t, databasePath(restored)).QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode))
	require.Equal(t, journalMode, mode)
	upgradeDatabase(t, restored)
	summaries, err := newStore(t, restored).SessionSummaries(context.Background())
	require.NoError(t, err)
	require.Len(t, summaries, 3)
}

func TestFailedUpgradeChangesNothingAndCanRunAgain(t *testing.T) {
	t.Parallel()
	dir := newVersion10Database(t)
	execDatabase(t, dir, "ALTER TABLE sessions ADD COLUMN expired_at INTEGER")
	before := readSchemaTexts(t, dir)
	_, err := Upgrade(context.Background(), dir, upgradeTime)
	require.ErrorContains(t, err, databasePath(dir))
	require.Equal(t, before, readSchemaTexts(t, dir))
	require.Equal(t, oldSchemaVersion, readSchemaVersion(t, databasePath(dir)))
	execDatabase(t, dir, "ALTER TABLE sessions DROP COLUMN expired_at")
	upgradeDatabase(t, dir)
	summaries, err := newStore(t, dir).SessionSummaries(context.Background())
	require.NoError(t, err)
	require.Len(t, summaries, 3)
}

func TestUpgradeRejectsAnyOtherVersion(t *testing.T) {
	t.Parallel()
	dir := newVersion10Database(t)
	backupPath := upgradeDatabase(t, dir)
	before, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	_, err = Upgrade(context.Background(), dir, upgradeTime)
	require.ErrorIs(t, err, errSchemaVersion)
	after, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	require.Equal(t, before, after)

	for _, version := range []int{9, 12} {
		other := newVersion10Database(t)
		execDatabase(t, other, fmt.Sprintf("PRAGMA user_version = %d", version))
		_, err = Upgrade(context.Background(), other, upgradeTime)
		require.ErrorIs(t, err, errSchemaVersion)
		require.Equal(t, version, readSchemaVersion(t, databasePath(other)))
		require.NoFileExists(t, filepath.Join(other, backupFileName))
	}

	missing := t.TempDir()
	_, err = Upgrade(context.Background(), missing, upgradeTime)
	require.Error(t, err)
	require.NoFileExists(t, databasePath(missing))
}

func TestOneOfTwoUpgradesAtOnceSucceeds(t *testing.T) {
	t.Parallel()
	dir := newVersion10Database(t)
	results := make(chan error, 2)
	for range cap(results) {
		go func() {
			_, err := Upgrade(context.Background(), dir, upgradeTime)
			results <- err
		}()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, errSchemaVersion)
	require.Equal(t, oldSchemaVersion, readSchemaVersion(t, filepath.Join(dir, backupFileName)))
	summaries, err := newStore(t, dir).SessionSummaries(context.Background())
	require.NoError(t, err)
	require.Len(t, summaries, 3)
}

func TestUpgradeWaitsForARunningChange(t *testing.T) {
	t.Parallel()
	dir := newVersion10Database(t)
	db := openPath(t, databasePath(dir))
	_, err := db.ExecContext(context.Background(), "BEGIN IMMEDIATE")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = Upgrade(ctx, dir, upgradeTime)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoFileExists(t, filepath.Join(dir, backupFileName))
	_, err = db.ExecContext(context.Background(), "UPDATE tickets SET title = 'changed'; COMMIT")
	require.NoError(t, err)
	upgradeDatabase(t, dir)
	ticket, err := newStore(t, dir).TicketByID(context.Background(), ticketID)
	require.NoError(t, err)
	require.Equal(t, "changed", ticket.Title)
}

func TestFailedCopyKeepsTheEarlierCopy(t *testing.T) {
	t.Parallel()
	dir := newVersion10Database(t)
	backupPath := filepath.Join(dir, backupFileName)
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, writeBackup(cancelledCtx, databasePath(dir), backupPath), context.Canceled)
	require.NoFileExists(t, backupPath)

	require.NoError(t, writeBackup(context.Background(), databasePath(dir), backupPath))
	require.ErrorIs(t, writeBackup(cancelledCtx, databasePath(dir), backupPath), context.Canceled)
	require.Equal(t, oldSchemaVersion, readSchemaVersion(t, backupPath))
	requireNoPrivateDirectory(t, dir)
}
