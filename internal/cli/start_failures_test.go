package cli

import (
	"context"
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
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/watch"
)

var failingCommand = []string{"sh", "-c", "exit 3"}

// runPassAt uses a store connection of its own, as a new process does.
func (f launchFixture) runPassAt(t *testing.T, ctx context.Context, command []string, limits *model.StartLimits, now time.Time) {
	t.Helper()
	modelStore, err := f.store.Clone(ctx)
	require.NoError(t, err)
	defer func() { require.NoError(t, modelStore.Close()) }()
	refresher := deadlineRefresher{tracker: newTracker(modelStore, f.dataDir, nil, defaultMaxPending, f.server, droppingNavigator{}, errorlog.New(modelStore, noStatusLine{}))}
	starter := watch.NewStarter(modelStore, deadlineLauncher{launcher: f.launcherOf(t, modelStore, command), limits: limits})
	cleaner := watch.NewCleaner(modelStore, testRetention)
	require.NoError(t, watch.Run(ctx, refresher, starter, cleaner, func() time.Time { return now }))
}

func (f launchFixture) waitForNoLivePane(t *testing.T, ctx context.Context) {
	t.Helper()
	require.Eventually(t, func() bool {
		live, err := f.server.LiveInstances(ctx)
		require.NoError(t, err)
		return len(live) == 0
	}, tmuxTimeout, recordWaitPeriod)
}

func TestBrokenProgramLosesNoSession(t *testing.T) {
	t.Parallel()
	const count, maxInstances = 20, 5
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*recordWaitTimeout)
	defer cancel()
	begin := time.Now()
	workDir := t.TempDir()
	for i := range count {
		addPendingSession(t, ctx, f, launch.SessionIDFromKey(fmt.Sprint(i)), model.NoTicket, workDir)
	}
	limits := limitsOf(maxInstances)
	countSessions := func() (live, failed int) {
		summaries, err := f.store.SessionSummaries(ctx)
		require.NoError(t, err)
		require.Len(t, summaries, count)
		for _, summary := range summaries {
			switch {
			case summary.Session.IsLive():
				live++
			case !summary.Session.StartFailedAt.IsZero():
				failed++
			}
			require.NotEqual(t, model.StateStopped, summary.Session.State)
		}
		return live, failed
	}
	for _, step := range []struct {
		at         time.Duration
		wantFailed int
	}{
		{time.Second, maxInstances},
		{2 * time.Second, maxInstances},
		{61 * time.Minute, maxInstances + 1},
		{90 * time.Minute, maxInstances + 1},
		{122 * time.Minute, maxInstances + 2},
	} {
		for range 2 {
			f.runPassAt(t, ctx, failingCommand, limits, begin.Add(step.at))
			f.waitForNoLivePane(t, ctx)
		}
		live, failed := countSessions()
		require.Zero(t, live, step.at)
		require.Equal(t, step.wantFailed, failed, step.at)
		failures, err := f.store.StartFailures(ctx)
		require.NoError(t, err)
		require.Equal(t, step.wantFailed, failures.Count, step.at)
	}

	repairedAt := begin.Add(4 * time.Hour)
	limits = limitsOf(count)
	f.runPassAt(t, ctx, f.standIn, limits, repairedAt)
	live, _ := countSessions()
	require.Equal(t, 1, live, "the trial")
	trial, err := f.store.LiveSessions(ctx)
	require.NoError(t, err)
	require.Zero(t, trial[0].StartFailedAt, "a session that never failed goes first")
	f.waitForRecord(t, trial[0].InstanceID)
	f.runPassAt(t, ctx, f.standIn, limits, repairedAt.Add(time.Second))
	live, _ = countSessions()
	require.Equal(t, count, live)
	panes, err := f.server.LiveInstances(ctx)
	require.NoError(t, err)
	require.Len(t, panes, count)
	tags := runTmux(t, f.socketPath, "list-panes", "-a", "-f", "#{@minime-instance}", "-F", "x")
	require.Len(t, tags, 2*count, "each session has one window")
	for instanceID := range panes {
		f.waitForRecord(t, instanceID)
	}
}

func TestSessionThatChangedItsTicketStartsAgainInTheRightTmuxSession(t *testing.T) {
	t.Parallel()
	const sessionID = model.SessionID("5b0d1c2e-0000-4000-8000-000000000001")
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	for _, ticketID := range []model.TicketID{"PROJ-1", "PROJ-2"} {
		require.NoError(t, f.store.AddTicket(ctx, model.Ticket{ID: ticketID}))
	}
	addPendingSession(t, ctx, f, sessionID, "PROJ-1", t.TempDir())
	now := time.Now()
	instanceID, err := f.launcherOf(t, f.store, failingCommand).StartPending(ctx, sessionID, nil, now)
	require.NoError(t, err)
	f.waitForNoLivePane(t, ctx)
	require.NoError(t, f.tracker.Refresh(ctx, now))
	findPane := func() tmux.Pane {
		pane, found, err := f.server.FindPane(ctx, instanceID)
		require.NoError(t, err)
		require.True(t, found)
		return pane
	}
	dead := findPane()
	require.True(t, dead.IsDead)
	require.Equal(t, "mm-PROJ-1", dead.SessionName)

	session := f.loadSession(t, ctx, sessionID)
	require.Equal(t, model.StatePending, session.State)
	session.TicketID = "PROJ-2"
	require.NoError(t, f.store.UpdateSession(ctx, session))
	_, err = f.launcher.StartPending(ctx, sessionID, nil, now)
	require.NoError(t, err)
	f.waitForRecord(t, instanceID)
	require.Equal(t, "mm-PROJ-1", findPane().SessionName, "only the refresh moves a window")
	require.NoError(t, f.tracker.Refresh(ctx, now))
	require.True(t, f.loadSession(t, ctx, sessionID).IsLive())
	moved := findPane()
	require.Equal(t, dead.ID, moved.ID)
	require.Equal(t, "mm-PROJ-2", moved.SessionName)
	require.Equal(t, model.TicketID("PROJ-2"), moved.TicketID)
}

// failWindows ends the program of each window before its first line.
func (f pendingFixture) failWindows(t *testing.T, now time.Time) {
	t.Helper()
	for instanceID := range f.windows.live {
		f.windows.dead[instanceID] = true
	}
	clear(f.windows.live)
	f.refreshInNewProcess(t, now)
}

func (f pendingFixture) refreshInNewProcess(t *testing.T, now time.Time) {
	t.Helper()
	modelStore, err := f.store.Clone(context.Background())
	require.NoError(t, err)
	defer func() { require.NoError(t, modelStore.Close()) }()
	require.NoError(t, newTracker(modelStore, filepath.Dir(f.bridgesDir), nil, defaultMaxPending, f.windows, droppingNavigator{}, errorlog.New(modelStore, noStatusLine{})).Refresh(context.Background(), now))
}

func TestWatcherRestartKeepsThePause(t *testing.T) {
	t.Parallel()
	const maxInstances = 3
	f := newPendingFixture(t, 9)
	now := time.Now()
	f.startWithin(t, limitsOf(maxInstances), now)
	f.failWindows(t, now)
	for minute := range 60 {
		f.startWithin(t, limitsOf(maxInstances), now.Add(time.Duration(minute)*time.Minute))
	}
	require.Equal(t, maxInstances, f.windows.opened)
	for hour := 1; hour < 4; hour++ {
		trialAt := now.Add(time.Duration(hour) * time.Hour)
		f.startWithin(t, limitsOf(maxInstances), trialAt)
		f.startWithin(t, limitsOf(maxInstances), trialAt)
		require.Equal(t, maxInstances+hour, f.windows.opened)
		if hour < 3 {
			f.failWindows(t, trialAt)
		}
	}
	for _, session := range f.liveSessions(t) {
		f.appendStart(t, session, now)
	}
	f.refreshInNewProcess(t, now.Add(3*time.Hour))
	f.startWithin(t, limitsOf(maxInstances), now.Add(3*time.Hour))
	require.Equal(t, maxInstances+3+2, f.windows.opened, "the good trial ends the pause")
}

func TestCutLogDoesNotStartASessionAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newPendingFixture(t, 1)
	now := time.Now()
	f.startWithin(t, limitsOf(1), now)
	started := f.liveSessions(t)[0]
	f.appendStart(t, started, now)
	require.NoError(t, f.tracker.Refresh(ctx, now))
	require.NoError(t, os.Truncate(filepath.Join(f.bridgesDir, string(started.InstanceID), bridge.LogFileName), 0))
	f.windows.dead[started.InstanceID] = true
	clear(f.windows.live)
	require.Error(t, f.tracker.Refresh(ctx, now), "the log is shorter than its offset")
	require.Equal(t, map[model.SessionState]int{model.StateStopped: 1}, f.countByState(t, ctx))
	f.startWithin(t, limitsOf(1), now.Add(2*time.Hour))
	require.Equal(t, 1, f.windows.opened)
}

func TestSessionWithAClosedWindowDoesNotStartAgainAtOnce(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, 1)
	now := time.Now()
	for minute := range 60 {
		passTime := now.Add(time.Duration(minute) * time.Minute)
		clear(f.windows.live)
		require.NoError(t, f.tracker.Refresh(context.Background(), passTime))
		f.startWithin(t, limitsOf(1), passTime)
	}
	require.Equal(t, 1, f.windows.opened)
	failures, err := f.store.StartFailures(context.Background())
	require.NoError(t, err)
	require.Zero(t, failures)
	f.startWithin(t, limitsOf(1), now.Add(62*time.Minute))
	require.Equal(t, 2, f.windows.opened)
}
