package cli

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/track"
)

const oldRows = `
INSERT INTO instances VALUES ('k3f9', 0, 'asks'), ('p5w1', 0, 'works');
INSERT INTO sessions VALUES
  ('asks', NULL, '/work', '', '', 'asking', 1000, 900, 'k3f9', '[]', 0, NULL, NULL),
  ('works', NULL, '/work', '', '', 'working', 1000, 900, 'p5w1', '[]', 0, NULL, NULL);
`

func TestStoreUpgradeRejectsArgumentsAndAMissingDatabase(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, storeUpgradeCommand.run(context.Background(), []string{"x"}), errUnexpectedArguments)
	var stdout bytes.Buffer
	require.Error(t, upgradeStore(context.Background(), &stdout, t.TempDir()))
	require.Empty(t, stdout.String())
}

func newOldDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	schema, err := os.ReadFile("../store/testdata/schema4.sql")
	require.NoError(t, err)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "model.db"))
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(context.Background(), "PRAGMA journal_mode=WAL; BEGIN; PRAGMA defer_foreign_keys = ON;"+string(schema)+oldRows+"COMMIT;")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	root := bridge.NewRoot(filepath.Join(dir, bridgesDirName))
	for _, instanceID := range []model.InstanceID{"k3f9", "p5w1"} {
		_, err := root.CreateBridge(instanceID)
		require.NoError(t, err)
	}
	return dir
}

func TestFirstRefreshAfterTheUpgradeStopsAllSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := newOldDataDir(t)
	require.NoError(t, upgradeStore(ctx, &bytes.Buffer{}, dir))
	modelStore, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	root := bridge.NewRoot(filepath.Join(dir, bridgesDirName))
	windows := &fakeWindows{live: map[model.InstanceID]model.TicketID{}}
	require.NoError(t, track.New(modelStore, root, windows, newSessionRequests(nil), discardingSink{}).Refresh(ctx, time.Now()))

	instances, err := modelStore.Instances(ctx)
	require.NoError(t, err)
	require.Empty(t, instances)
	summaries, err := modelStore.SessionSummaries(ctx)
	require.NoError(t, err)
	require.Len(t, summaries, 2)
	for _, summary := range summaries {
		require.Equal(t, model.StateStopped, summary.Session.State, summary.Session.ID)
		require.Equal(t, summary.Session.ID == "works", summary.Session.HasStoppedDuringTurn, summary.Session.ID)
	}
}
