package watch

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var errInjected = errors.New("injected failure")

func at(minute int) time.Time {
	return time.Date(2026, 12, 11, 10, minute, 0, 0, time.UTC)
}

func pendingSession(id model.SessionID, ticketID model.TicketID, minute int) model.Session {
	return model.Session{ID: id, TicketID: ticketID, WorkDir: "/work", State: model.StatePending, StateSince: at(minute)}
}

type fakeWatcher struct {
	name  string
	err   error
	calls *[]string
}

func (w fakeWatcher) Name() string { return w.name }

func (w fakeWatcher) Watch(context.Context, time.Time) error {
	*w.calls = append(*w.calls, w.name)
	return w.err
}

type fakeSessions []model.SessionSummary

func (s fakeSessions) SessionSummaries(context.Context) ([]model.SessionSummary, error) {
	return s, nil
}

type fakeServer struct{ isRunning bool }

func (s fakeServer) IsRunning(context.Context) (bool, error) { return s.isRunning, nil }

type fakeLauncher struct {
	maxLive int
	failing model.SessionID
	calls   *[]string
	started []model.SessionID
}

func (l *fakeLauncher) StartPending(_ context.Context, sessionID model.SessionID, _ time.Time) (model.InstanceID, error) {
	*l.calls = append(*l.calls, "start "+string(sessionID))
	switch {
	case len(l.started) >= l.maxLive:
		return "", fmt.Errorf("start: %w", model.ErrSessionLimit)
	case sessionID == l.failing:
		return "", errInjected
	}
	l.started = append(l.started, sessionID)
	return "k3f9", nil
}

func newFakeStarter(calls *[]string, maxLive int, isRunning bool) (*Starter, *fakeLauncher) {
	launcher := &fakeLauncher{maxLive: maxLive, calls: calls}
	sessions := fakeSessions{
		{Session: pendingSession("young", "", 3)},
		{Session: pendingSession("old", "", 1)},
		{Session: pendingSession("urgent", "PROJ-1", 4), TicketPriority: model.PriorityBlocker},
		{Session: model.Session{ID: "stopped", State: model.StateStopped}},
	}
	return NewStarter(sessions, launcher, fakeServer{isRunning: isRunning}), launcher
}

func TestRunCallsTheRefresherThenTheWatchersThenTheStarter(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, _ := newFakeStarter(&calls, 9, true)
	watchers := []Watcher{fakeWatcher{name: "one", calls: &calls}, fakeWatcher{name: "two", calls: &calls}}
	err := Run(context.Background(), fakeWatcher{name: "refresh", calls: &calls}, watchers, starter, time.Now)
	require.NoError(t, err)
	require.Equal(t, []string{"refresh", "one", "two", "start urgent", "start old", "start young"}, calls)
}

func TestFailedWatcherStopsNeitherTheOthersNorTheStarter(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, launcher := newFakeStarter(&calls, 1, true)
	watchers := []Watcher{fakeWatcher{name: "one", err: errInjected, calls: &calls}, fakeWatcher{name: "two", calls: &calls}}
	err := Run(context.Background(), fakeWatcher{name: "refresh", calls: &calls}, watchers, starter, time.Now)
	require.ErrorIs(t, err, errInjected)
	require.ErrorContains(t, err, "one")
	require.Contains(t, calls, "two")
	require.Len(t, launcher.started, 1)
}

func TestFailedRefresherStopsOnlyTheStarter(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, _ := newFakeStarter(&calls, 9, true)
	watchers := []Watcher{fakeWatcher{name: "one", calls: &calls}}
	err := Run(context.Background(), fakeWatcher{name: "refresh", err: errInjected, calls: &calls}, watchers, starter, time.Now)
	require.ErrorIs(t, err, errInjected)
	require.Equal(t, []string{"refresh", "one"}, calls)
}

func TestRefresherRunsWithoutOtherWatchers(t *testing.T) {
	t.Parallel()
	var calls []string
	require.NoError(t, Run(context.Background(), fakeWatcher{name: "refresh", calls: &calls}, nil, nil, time.Now))
	require.Equal(t, []string{"refresh"}, calls)
}

func TestStarterStopsAtTheLimitWithoutAnError(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, launcher := newFakeStarter(&calls, 1, true)
	require.NoError(t, starter.Start(context.Background(), at(5)))
	require.Equal(t, []model.SessionID{"urgent"}, launcher.started)
	require.Equal(t, []string{"start urgent", "start old"}, calls)
}

func TestFailedStartDoesNotStopTheNextOne(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, launcher := newFakeStarter(&calls, 9, true)
	launcher.failing = "urgent"
	require.ErrorIs(t, starter.Start(context.Background(), at(5)), errInjected)
	require.Equal(t, []model.SessionID{"old", "young"}, launcher.started)
}

func TestStarterStartsNothingWithoutATmuxServer(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, _ := newFakeStarter(&calls, 9, false)
	require.NoError(t, starter.Start(context.Background(), at(5)))
	require.Empty(t, calls)
}
