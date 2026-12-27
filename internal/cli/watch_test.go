package cli

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/tmux"
)

func runBackgroundWork(ctx context.Context, f launchFixture, server *tmux.Server, maxLive int) error {
	settings := pickerSettings{dataDir: f.dataDir, pluginVersionsDir: filepath.Dir(f.config.PluginDir), launch: f.config, maxLiveSessions: maxLive}
	work, err := newBackgroundWork(f.store, settings, server)
	if err != nil {
		return err
	}
	return work.run(ctx)
}

func addPendingSession(t *testing.T, ctx context.Context, f launchFixture, id model.SessionID, ticketID model.TicketID, workDir string) {
	t.Helper()
	session, err := model.NewPendingSession(id, workDir, ticketID, "Login timeout", "do it", "", time.Now())
	require.NoError(t, err)
	require.NoError(t, f.store.AddSession(ctx, session))
}

func TestPendingSessionBecomesOneRunningWindow(t *testing.T) {
	t.Parallel()
	const (
		ticketID  = model.TicketID("PROJ-1234")
		sessionID = model.SessionID("5b0d1c2e-0000-4000-8000-000000000001")
		waitingID = model.SessionID("6b0d1c2e-0000-4000-8000-000000000002")
	)
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	workDir := t.TempDir()
	require.NoError(t, f.store.AddTicket(ctx, model.Ticket{ID: ticketID, Priority: model.PriorityBlocker}))
	addPendingSession(t, ctx, f, sessionID, ticketID, workDir)
	addPendingSession(t, ctx, f, waitingID, model.NoTicket, workDir)

	require.NoError(t, runBackgroundWork(ctx, f, f.server, 1))
	windows, err := f.server.LiveInstances(ctx)
	require.NoError(t, err)
	started := f.loadSession(t, ctx, sessionID)
	require.Equal(t, map[model.InstanceID]model.TicketID{started.InstanceID: ticketID}, windows)
	require.Equal(t, model.StatePending, f.loadSession(t, ctx, waitingID).State, "the limit allows one live session")
	record := f.waitForRecord(t, started.InstanceID)
	f.requireCommandLine(t, record, started.InstanceID, launch.SessionIDFlag, sessionID)
	require.Equal(t, "do it", record.Arguments[len(record.Arguments)-1])

	require.NoError(t, runBackgroundWork(ctx, f, f.server, 1))
	again, err := f.server.LiveInstances(ctx)
	require.NoError(t, err)
	require.Equal(t, windows, again)
	require.Equal(t, model.StateAsking, f.loadSession(t, ctx, sessionID).State)
	pending, err := f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Empty(t, pending, "the run applies every new log line")
}

func TestBackgroundWorkChangesNoSessionWhenTheServerDoesNotAnswer(t *testing.T) {
	t.Parallel()
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	server, err := tmux.NewOnSocket(filepath.Join(t.TempDir(), "no-server"))
	require.NoError(t, err)
	const liveID, pendingID = model.SessionID("live"), model.SessionID("pending")
	require.NoError(t, f.store.Update(ctx, func() error {
		require.NoError(t, f.store.AddInstance(ctx, model.Instance{ID: "k3f9", ForegroundSessionID: liveID}))
		return f.store.AddSession(ctx, model.Session{ID: liveID, InstanceID: "k3f9", WorkDir: "/work", State: model.StateReady, StateSince: time.Now()})
	}))
	addPendingSession(t, ctx, f, pendingID, model.NoTicket, "/work")
	require.ErrorIs(t, runBackgroundWork(ctx, f, server, 2), errNoAnswer)
	require.True(t, f.loadSession(t, ctx, liveID).IsLive())
	require.Equal(t, model.StatePending, f.loadSession(t, ctx, pendingID).State)
}

type silentWatcher struct{}

func (silentWatcher) Name() string { return "silent" }

func (silentWatcher) Watch(ctx context.Context, _ time.Time) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestWatcherEndsAtItsDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	watcher := deadlineWatcher{Watcher: silentWatcher{}, timeout: time.Millisecond}
	require.ErrorIs(t, watcher.Watch(ctx, time.Now()), context.DeadlineExceeded)
	require.NoError(t, ctx.Err())
}

func TestPendingSessionWaitsForAMissingInstanceProgram(t *testing.T) {
	t.Parallel()
	const sessionID = model.SessionID("5b0d1c2e-0000-4000-8000-000000000001")
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	addPendingSession(t, ctx, f, sessionID, model.NoTicket, t.TempDir())

	broken := f
	broken.config.InstanceCommand = []string{"no-such-program"}
	require.ErrorIs(t, runBackgroundWork(ctx, broken, f.server, 1), exec.ErrNotFound)
	require.Equal(t, model.StatePending, f.loadSession(t, ctx, sessionID).State)

	require.NoError(t, runBackgroundWork(ctx, f, f.server, 1))
	require.True(t, f.loadSession(t, ctx, sessionID).IsLive())
}
