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

type fakeRefresher struct {
	err   error
	calls *[]string
}

func (r fakeRefresher) Refresh(context.Context, time.Time) error {
	*r.calls = append(*r.calls, "refresh")
	return r.err
}

type fakeSessions []model.SessionSummary

func (s fakeSessions) SessionSummaries(context.Context) ([]model.SessionSummary, error) {
	return s, nil
}

type fakeLauncher struct {
	maxRunning int
	failing    model.SessionID
	calls      *[]string
	started    []model.SessionID
}

func (l *fakeLauncher) StartPending(_ context.Context, sessionID model.SessionID, _ time.Time) (model.InstanceID, error) {
	*l.calls = append(*l.calls, "start "+string(sessionID))
	switch {
	case len(l.started) >= l.maxRunning:
		return "", fmt.Errorf("start: %w", model.ErrSessionLimit)
	case sessionID == l.failing:
		return "", errInjected
	}
	l.started = append(l.started, sessionID)
	return "k3f9", nil
}

func newFakeStarter(calls *[]string, maxRunning int) (*Starter, *fakeLauncher) {
	launcher := &fakeLauncher{maxRunning: maxRunning, calls: calls}
	sessions := fakeSessions{
		{Session: pendingSession("young", "", 3)},
		{Session: pendingSession("old", "", 1)},
		{Session: pendingSession("urgent", "PROJ-1", 4), TicketPriority: model.PriorityBlocker},
		{Session: model.Session{ID: "stopped", State: model.StateStopped}},
	}
	return NewStarter(sessions, launcher), launcher
}

func TestRunCallsTheRefresherTheStarterAndThenTheCleaner(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, _ := newFakeStarter(&calls, 9)
	store := newFakeStore([]model.Ticket{{ID: "PROJ-1", ActivityAt: at(0)}})
	store.calls = &calls
	now := func() time.Time { return at(0).Add(2 * testPeriods.Tickets) }
	require.NoError(t, Run(context.Background(), fakeRefresher{calls: &calls}, starter, NewCleaner(store, testPeriods), now))
	require.Equal(t, []string{"refresh", "start urgent", "start old", "start young", "update"}, calls)
}

func TestFailedStarterAndFailedCleanerDoNotStopEachOther(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, launcher := newFakeStarter(&calls, 9)
	launcher.failing = "urgent"
	store := newFakeStore([]model.Ticket{{ID: "PROJ-1", ActivityAt: at(0)}})
	store.calls, store.updateErr = &calls, errUpdate
	now := func() time.Time { return at(0).Add(2 * testPeriods.Tickets) }
	err := Run(context.Background(), fakeRefresher{calls: &calls}, starter, NewCleaner(store, testPeriods), now)
	require.ErrorIs(t, err, errInjected)
	require.ErrorIs(t, err, errUpdate)
	require.Equal(t, []string{"refresh", "start urgent", "start old", "start young", "update"}, calls)
}

func TestFailedRefresherStopsTheStarterAndTheCleaner(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, _ := newFakeStarter(&calls, 9)
	store := newFakeStore([]model.Ticket{{ID: "PROJ-1", ActivityAt: at(0)}})
	store.calls = &calls
	now := func() time.Time { return at(0).Add(2 * testPeriods.Tickets) }
	err := Run(context.Background(), fakeRefresher{err: errInjected, calls: &calls}, starter, NewCleaner(store, testPeriods), now)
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

func TestStarterSkipsARemovedSession(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, _ := newFakeStarter(&calls, 9)
	sessions := starter.sessions.(fakeSessions)
	require.NoError(t, sessions[1].Session.Remove(at(5)))
	require.NoError(t, starter.Start(context.Background(), at(9)))
	require.Equal(t, []string{"start urgent", "start young"}, calls)
}

func TestStarterStartsParkedSessionsInTheSameOrder(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, launcher := newFakeStarter(&calls, 9)
	sessions := starter.sessions.(fakeSessions)
	for i := range sessions[:2] {
		sessions[i].Session.Park(at(4 + i))
	}
	require.NoError(t, starter.Start(context.Background(), at(9)))
	require.Equal(t, []model.SessionID{"urgent", "old", "young"}, launcher.started)
}

func TestFailedStartDoesNotStopTheNextOne(t *testing.T) {
	t.Parallel()
	var calls []string
	starter, launcher := newFakeStarter(&calls, 9)
	launcher.failing = "urgent"
	require.ErrorIs(t, starter.Start(context.Background(), at(5)), errInjected)
	require.Equal(t, []model.SessionID{"old", "young"}, launcher.started)
}
