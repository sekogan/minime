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

const (
	oldRows = `
INSERT INTO instances VALUES ('k3f9', 0, 'asks'), ('m2x7', 0, 'ends'), ('p5w1', 0, 'works');
INSERT INTO sessions VALUES
  ('asks', NULL, '/work', '', '', 'asking', 1000, 'working', 900, 'k3f9', '[]', 0, NULL, NULL),
  ('ends', NULL, '/work', '', '', 'asking', 1000, NULL, 900, 'm2x7', '[]', 0, NULL, NULL),
  ('works', NULL, '/work', '', '', 'working', 1000, NULL, 900, 'p5w1', '[]', 0, NULL, NULL);
`
	oldLinesOfAsks = `{"time":"2026-12-10T10:00:00Z","session":"asks","event":"start","source":"startup"}
{"time":"2026-12-10T10:01:00Z","session":"asks","event":"working","prompt":"fix it","name":"old name"}
{"time":"2026-12-10T10:02:00Z","session":"asks","event":"dialog","tool":"Bash"}
{"time":"2026-12-10T10:03:00Z","session":"asks","event":"dialog-end"}
{"time":"2026-12-10T10:04:00Z","session":"asks","event":"turn-end","message":"Go on?","waiting":false,"transcript-tail":[{"role":"assistant","text":"Go on?"}]}
{"time":"2026-12-10T10:05:00Z","session":"asks","event":"dialog","tool":"Bash"}
`
	oldLinesOfEnds = `{"time":"2026-12-10T10:00:00Z","session":"ends","event":"dialog","tool":"Bash"}
{"time":"2026-12-10T10:01:00Z","session":"ends","event":"end","name":"last name"}
`
)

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
	schema, err := os.ReadFile("../store/testdata/schema3.sql")
	require.NoError(t, err)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "model.db"))
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(context.Background(), "PRAGMA journal_mode=WAL; BEGIN; PRAGMA defer_foreign_keys = ON;"+string(schema)+oldRows+"COMMIT;")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	root := bridge.NewRoot(filepath.Join(dir, bridgesDirName))
	for instanceID, lines := range map[model.InstanceID]string{"k3f9": oldLinesOfAsks, "m2x7": oldLinesOfEnds, "p5w1": ""} {
		bridgeDir, err := root.CreateBridge(instanceID)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(bridgeDir, bridge.LogFileName), []byte(lines), 0o600))
	}
	return dir
}

func TestFirstRefreshAfterTheUpgradeStopsAllSessionsAndReadsTheOldLines(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := newOldDataDir(t)
	require.NoError(t, upgradeStore(ctx, &bytes.Buffer{}, dir))
	modelStore, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	root := bridge.NewRoot(filepath.Join(dir, bridgesDirName))
	windows := &fakeWindows{live: map[model.InstanceID]model.TicketID{}}
	require.NoError(t, track.New(modelStore, root, windows, discardingSink{}).Refresh(ctx, time.Now()))

	instances, err := modelStore.Instances(ctx)
	require.NoError(t, err)
	require.Empty(t, instances)
	summaries, err := modelStore.SessionSummaries(ctx)
	require.NoError(t, err)
	names := map[model.SessionID]string{}
	for _, summary := range summaries {
		require.Equal(t, model.StateStopped, summary.Session.State, summary.Session.ID)
		require.Equal(t, summary.Session.ID == "works", summary.Session.HasStoppedDuringTurn, summary.Session.ID)
		names[summary.Session.ID] = summary.Session.Name
	}
	require.Equal(t, map[model.SessionID]string{"asks": "old name", "ends": "last name", "works": ""}, names)
	tail, err := modelStore.TranscriptTail(ctx, "asks")
	require.NoError(t, err)
	require.Equal(t, []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Go on?"}}, tail)
}
