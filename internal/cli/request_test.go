package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/track"
	"github.com/sekogan/minime/internal/watch"
)

func (f pendingFixture) countByState(t *testing.T, ctx context.Context) map[model.SessionState]int {
	t.Helper()
	summaries, err := f.store.SessionSummaries(ctx)
	require.NoError(t, err)
	counts := map[model.SessionState]int{}
	for _, summary := range summaries {
		counts[summary.Session.State]++
	}
	return counts
}

func TestSessionsOfAnAgentWaitAtTheLiveLimitAndStartUnderIt(t *testing.T) {
	t.Parallel()
	const creatorInstance = model.InstanceID("k3f9")
	ctx := context.Background()
	f := newPendingFixture(t, 0)
	workDir := t.TempDir()
	tracker := track.New(f.store, f.bridges, f.windows, newSessionRequests([]string{workDir}), discardingSink{})
	creator, instance, err := model.NewSession("creator", "/work", model.NoTicket, "", creatorInstance, time.Now())
	require.NoError(t, err)
	require.NoError(t, f.store.Update(ctx, func() error {
		return errors.Join(f.store.AddInstance(ctx, instance), f.store.AddSession(ctx, creator))
	}))
	f.windows.live[creatorInstance] = model.NoTicket
	bridgeDir, err := f.bridges.CreateBridge(creatorInstance)
	require.NoError(t, err)
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	for _, key := range []string{"first", "second", "second"} {
		require.NoError(t, reporter.AddSession(creator.ID, model.SessionRequest{Key: key, WorkDir: workDir, InitialPrompt: "do it", TicketID: pendingTicketID}, time.Now()))
	}
	require.NoError(t, tracker.Refresh(ctx, time.Now()))

	for maxLive, want := range []map[model.SessionState]int{
		{model.StateReady: 1, model.StatePending: 2},
		{model.StateReady: 1, model.StatePending: 2},
		{model.StateReady: 2, model.StatePending: 1},
		{model.StateReady: 3},
	} {
		starter := watch.NewStarter(f.store, deadlineLauncher{launcher: f.newLauncher(t, f.store), maxLive: maxLive}, f.windows)
		require.NoError(t, starter.Start(ctx, time.Now()))
		require.Equal(t, want, f.countByState(t, ctx), "at most %d live sessions", maxLive)
	}
	started, err := f.store.SessionByID(ctx, launch.SessionIDFromKey("first"))
	require.NoError(t, err)
	require.Equal(t, creator.ID, started.CreatorSessionID)
	require.False(t, started.CreatedAt.IsZero())
}

func TestEveryCommandThatRefreshesAddsTheRequestedSession(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	allowedDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	file, err := os.OpenFile(filepath.Join(f.configHomeDir, relativeConfigPath), os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = file.WriteString("allowed-directories: [\"" + allowedDir + "\"]\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	reporter := bridge.NewReporter(filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID), bridge.LogFileName))
	request := func(key string) {
		for dir, suffix := range map[string]string{allowedDir: "", "/": " outside"} {
			require.NoError(t, reporter.AddSession(f.sessionID, model.SessionRequest{Key: key + suffix, WorkDir: dir, InitialPrompt: key}, time.Now()))
		}
	}
	requireAdded := func(key string) {
		require.Equal(t, allowedDir, f.loadSession(t, ctx, launch.SessionIDFromKey(key)).WorkDir, key)
		_, err := f.store.SessionByID(ctx, launch.SessionIDFromKey(key+" outside"))
		require.ErrorIs(t, err, model.ErrNotFound, key)
	}
	for _, args := range [][]string{
		{"tmux", "status"},
		{"watcher", "run"},
	} {
		key := args[0] + " " + args[1]
		request(key)
		_, errorText, err := f.runMM(t, ctx, args...)
		require.NoError(t, err, "%q: %s", args, errorText)
		requireAdded(key)
	}

	for _, key := range []string{"first list", "open list"} {
		request(key)
		if f.commandTarget == "" {
			f.startTerminal(t, f.pickerOutsideTmux(t))
		}
		f.waitForTexts(t, key)
		requireAdded(key)
	}
}
