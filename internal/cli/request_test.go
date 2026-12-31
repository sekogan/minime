package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/track"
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

func TestSessionsOfAnAgentWaitAtTheSessionLimitAndStartUnderIt(t *testing.T) {
	t.Parallel()
	const creatorInstance = model.InstanceID("k3f9")
	ctx := context.Background()
	f := newPendingFixture(t, 0)
	workDir := t.TempDir()
	tracker := track.New(f.store, f.bridges, f.windows, newSessionRequests([]string{workDir}, defaultMaxPending), droppingNavigator{}, errorlog.New(f.store, noStatusLine{}))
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

	for maxInstances, want := range []map[model.SessionState]int{
		{model.StateReady: 1, model.StatePending: 2},
		{model.StateReady: 1, model.StatePending: 2},
		{model.StateReady: 2, model.StatePending: 1},
		{model.StateReady: 3},
	} {
		f.startWithin(t, limitsOf(maxInstances), time.Now())
		require.Equal(t, want, f.countByState(t, ctx), "at most %d windows", maxInstances)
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
	const share = 3
	_, err = fmt.Fprintf(file, "  max-pending-sessions: %d\nallowed-directories: [%q]\n", 2*share, allowedDir)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	reporter := bridge.NewReporter(filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID), bridge.LogFileName))
	request := func(key string) {
		outside := model.SessionRequest{Key: key + " outside", WorkDir: "/", InitialPrompt: key}
		allowed := model.SessionRequest{Key: key, WorkDir: allowedDir, InitialPrompt: key}
		require.NoError(t, reporter.AddSession(f.sessionID, outside, time.Now()))
		require.NoError(t, reporter.AddSession(f.sessionID, allowed, time.Now()))
	}
	requireAdded := func(key string) {
		require.Equal(t, allowedDir, f.loadSession(t, ctx, launch.SessionIDFromKey(key)).WorkDir, key)
		_, err := f.store.SessionByID(ctx, launch.SessionIDFromKey(key+" outside"))
		require.ErrorIs(t, err, model.ErrNotFound, key)
	}
	emptyBucket := model.StartBucket{FullAt: time.Now().Add(1000 * time.Hour), PerHour: defaultStartsPerHour}
	require.NoError(t, f.store.UpdateStartBucket(ctx, emptyBucket))
	request("status")
	_, errorText, err := f.runMM(t, ctx, "tmux", "status")
	require.NoError(t, err, errorText)
	requireAdded("status")

	for _, key := range []string{"first list", "open list"} {
		request(key)
		if f.commandTarget == "" {
			f.startTerminal(t, f.pickerOutsideTmux(t))
			f.waitForTexts(t, oneErrorTitle, "the directory is not allowed")
			f.sendKeys(t, "Escape")
		}
		f.waitForTexts(t, key)
		requireAdded(key)
	}
	request("over the share")
	require.NoError(t, reporter.SetPriority(f.sessionID, model.PriorityBlocker, time.Now()))
	f.waitFor(t, "the open list applies the line after the requests", func() bool {
		return f.loadSession(t, ctx, f.sessionID).Priority == model.PriorityBlocker
	})
	_, err = f.store.SessionByID(ctx, launch.SessionIDFromKey("over the share"))
	require.ErrorIs(t, err, model.ErrNotFound)
	require.NotContains(t, f.terminal(t), "No automatic session", "the background watcher is off")
}
