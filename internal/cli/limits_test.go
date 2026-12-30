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
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/track"
	"github.com/sekogan/minime/internal/watch"
)

// limitsOf returns limits whose bucket does not get empty in a test.
func limitsOf(maxInstances int) *model.StartLimits {
	return &model.StartLimits{MaxInstances: maxInstances, Rate: model.StartRate{Burst: 1000, PerHour: 1}}
}

// startWithin runs the starter on a connection of its own, as a new process
// does.
func (f pendingFixture) startWithin(t *testing.T, limits *model.StartLimits, now time.Time) {
	t.Helper()
	modelStore, err := f.store.Clone(context.Background())
	require.NoError(t, err)
	defer func() { require.NoError(t, modelStore.Close()) }()
	starter := watch.NewStarter(modelStore, deadlineLauncher{launcher: f.newLauncher(t, modelStore), limits: limits})
	require.NoError(t, starter.Start(context.Background(), now))
}

func (f pendingFixture) liveSessions(t *testing.T) []model.Session {
	t.Helper()
	live, err := f.store.LiveSessions(context.Background())
	require.NoError(t, err)
	return live
}

// appendEnd writes an "end" line as an agent can do it by hand.
func (f pendingFixture) appendEnd(t *testing.T, session model.Session, now time.Time) {
	t.Helper()
	f.appendLine(t, session, now, `"event":"end"`)
}

func (f pendingFixture) appendStart(t *testing.T, session model.Session, now time.Time) {
	t.Helper()
	f.appendLine(t, session, now, `"event":"start","state":"ready","in-turn":false,"source":"startup"`)
}

func (f pendingFixture) appendLine(t *testing.T, session model.Session, now time.Time, fields string) {
	t.Helper()
	log, err := os.OpenFile(filepath.Join(f.bridgesDir, string(session.InstanceID), bridge.LogFileName), os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = fmt.Fprintf(log, `{"time":%q,"session":%q,%s}`+"\n", now.Format(time.RFC3339Nano), session.ID, fields)
	require.NoError(t, err)
	require.NoError(t, log.Close())
}

func TestForgedEndOfASessionFreesNoPlace(t *testing.T) {
	t.Parallel()
	const maxInstances = 2
	ctx := context.Background()
	f := newPendingFixture(t, 5)
	now := time.Now()
	f.startWithin(t, limitsOf(maxInstances), now)
	started := f.liveSessions(t)
	require.Len(t, started, maxInstances)

	for _, session := range started {
		f.appendEnd(t, session, now)
	}
	require.NoError(t, f.tracker.Refresh(ctx, now))
	require.Empty(t, f.liveSessions(t))
	f.startWithin(t, limitsOf(maxInstances), now)
	require.Equal(t, maxInstances, f.windows.opened)

	delete(f.windows.live, started[0].InstanceID)
	require.NoError(t, f.tracker.Refresh(ctx, now))
	f.startWithin(t, limitsOf(maxInstances), now)
	require.Equal(t, maxInstances+1, f.windows.opened, "a closed window frees its place")
}

// closeWindows closes each window as the good end of a program that started
// does.
func (f pendingFixture) closeWindows(t *testing.T, now time.Time) {
	t.Helper()
	for _, session := range f.liveSessions(t) {
		f.appendStart(t, session, now)
	}
	clear(f.windows.live)
	require.NoError(t, f.tracker.Refresh(context.Background(), now))
}

func TestShortSessionsDoNotPassTheRateOfTheStarts(t *testing.T) {
	t.Parallel()
	const hours = 3
	limits := &model.StartLimits{MaxInstances: 2, Rate: model.StartRate{Burst: 4, PerHour: 2}}
	f := newPendingFixture(t, 20)
	now := time.Now()
	for minute := 0; minute < 60*hours; minute += 5 {
		passTime := now.Add(time.Duration(minute) * time.Minute)
		f.startWithin(t, limits, passTime)
		f.closeWindows(t, passTime)
	}
	require.Equal(t, limits.Rate.Burst+hours*limits.Rate.PerHour-1, f.windows.opened)

	pending := f.countByState(t, context.Background())[model.StatePending]
	opened := f.windows.opened
	f.startWithin(t, nil, now)
	require.Equal(t, opened+pending, f.windows.opened, "no limit stops the user")
}

func TestChainOfCreatorsDoesNotPassTheRateOfTheStarts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	limits := &model.StartLimits{MaxInstances: 5, Rate: model.StartRate{Burst: 3, PerHour: 1}}
	f := newPendingFixture(t, 1)
	workDir := t.TempDir()
	tracker := track.New(f.store, f.bridges, f.windows, newSessionRequests([]string{workDir}, defaultMaxPending), droppingNavigator{}, discardingSink{})
	now := time.Now()
	for link := range 6 {
		f.startWithin(t, limits, now)
		for _, session := range f.liveSessions(t) {
			reporter := bridge.NewReporter(filepath.Join(f.bridgesDir, string(session.InstanceID), bridge.LogFileName))
			require.NoError(t, reporter.AddSession(session.ID, model.SessionRequest{Key: fmt.Sprintf("link %d", link), WorkDir: workDir, InitialPrompt: "go on"}, now))
		}
		require.NoError(t, tracker.Refresh(ctx, now))
		f.closeWindows(t, now)
	}
	require.Equal(t, limits.Rate.Burst, f.windows.opened)
	require.Equal(t, 1, f.countByState(t, ctx)[model.StatePending], "the next link waits")
}

func TestStatusCommandKeepsToTheCapOfTheConfig(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	allowedDir := t.TempDir()
	config := fmt.Sprintf("%s  max-pending-sessions: 1\nallowed-directories: [%q]\n", minimalConfigText, allowedDir)
	require.NoError(t, os.WriteFile(filepath.Join(f.configHomeDir, relativeConfigPath), []byte(config), 0o600))
	reporter := bridge.NewReporter(filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID), bridge.LogFileName))
	for _, key := range []string{"first", "second", "third"} {
		require.NoError(t, reporter.AddSession(f.sessionID, model.SessionRequest{Key: key, WorkDir: allowedDir, InitialPrompt: key}, time.Now()))
	}
	_, errorText, err := f.runMM(t, ctx, "tmux", "status")
	require.NoError(t, err, errorText)
	pending, err := f.store.PendingByCreator(ctx)
	require.NoError(t, err)
	require.Equal(t, map[model.SessionID]int{f.sessionID: 1}, pending)
	refusals, err := f.store.RequestRefusals(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, refusals.Count)
	require.Equal(t, f.sessionID, refusals.LastCreatorID)
}
