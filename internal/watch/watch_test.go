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
	err   error
	calls *[]string
}

func (fakeWatcher) Name() string { return "refresh" }

func (w fakeWatcher) Watch(context.Context, time.Time) error {
	*w.calls = append(*w.calls, "refresh")
	return w.err
}

type fakeSessions []model.SessionSummary

func (s fakeSessions) SessionSummaries(context.Context) ([]model.SessionSummary, error) {
	return s, nil
}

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

func newFakeStarter(calls *[]string, maxLive int) (*Starter, *fakeLauncher) {
	launcher := &fakeLauncher{maxLive: maxLive, calls: calls}
	sessions := fakeSessions{
		{Session: pendingSession("young", "", 3)},
		{Session: pendingSession("old", "", 1)},
		{Session: pendingSession("urgent", "PROJ-1", 4), TicketPriority: model.PriorityBlocker},
		{Session: model.Session{ID: "stopped", State: model.StateStopped}},
	}
	return NewStarter(sessions, launcher), launcher
}

func TestRunCallsTheRefresherThenTheStarter(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, _ := newFakeStarter(&calls, 9)
	require.NoError(t, Run(context.Background(), fakeWatcher{calls: &calls}, starter, time.Now))
	require.Equal(t, []string{"refresh", "start urgent", "start old", "start young"}, calls)
}

func TestFailedRefresherStopsTheStarter(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, _ := newFakeStarter(&calls, 9)
	err := Run(context.Background(), fakeWatcher{err: errInjected, calls: &calls}, starter, time.Now)
	require.ErrorIs(t, err, errInjected)
	require.Equal(t, []string{"refresh"}, calls)
}

func TestStarterStopsAtTheLimitWithoutAnError(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, launcher := newFakeStarter(&calls, 1)
	require.NoError(t, starter.Start(context.Background(), at(5)))
	require.Equal(t, []model.SessionID{"urgent"}, launcher.started)
	require.Equal(t, []string{"start urgent", "start old"}, calls)
}

func TestFailedStartDoesNotStopTheNextOne(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, launcher := newFakeStarter(&calls, 9)
	launcher.failing = "urgent"
	require.ErrorIs(t, starter.Start(context.Background(), at(5)), errInjected)
	require.Equal(t, []model.SessionID{"old", "young"}, launcher.started)
}
