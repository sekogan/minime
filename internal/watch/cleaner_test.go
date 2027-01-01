package watch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	grace         = 24 * time.Hour
	oldSessionID  = model.SessionID("old")
	emptyTicketID = model.TicketID("PROJ-1")
)

var (
	errUpdate   = errors.New("injected failure of an update")
	testPeriods = model.RetentionPeriods{Sessions: 10 * grace, Tickets: 50 * grace}
	sessionsOld = at(0).Add(testPeriods.Sessions + time.Second)
	ticketsOld  = at(0).Add(testPeriods.Tickets + time.Second)
)

// fakeStore keeps everything in memory. writes names the object of each write.
type fakeStore struct {
	tickets      map[model.TicketID]model.Ticket
	sessions     map[model.SessionID]model.Session
	writes       []string
	updates      int
	calls        *[]string
	updateErr    error
	beforeUpdate func()
}

func newFakeStore(tickets []model.Ticket, sessions ...model.Session) *fakeStore {
	s := &fakeStore{tickets: map[model.TicketID]model.Ticket{}, sessions: map[model.SessionID]model.Session{}, calls: new([]string)}
	for _, ticket := range tickets {
		s.tickets[ticket.ID] = ticket
	}
	for _, session := range sessions {
		s.sessions[session.ID] = session
	}
	return s
}

func (s *fakeStore) Update(_ context.Context, change func() error) error {
	s.updates++
	*s.calls = append(*s.calls, "update")
	if s.updateErr != nil {
		return s.updateErr
	}
	if s.beforeUpdate != nil {
		s.beforeUpdate()
	}
	return change()
}

func (s *fakeStore) SessionSummaries(context.Context) ([]model.SessionSummary, error) {
	var summaries []model.SessionSummary
	for _, id := range slices.Sorted(maps.Keys(s.sessions)) {
		summaries = append(summaries, model.SessionSummary{Session: s.sessions[id]})
	}
	return summaries, nil
}

func (s *fakeStore) TicketSummaries(ctx context.Context) ([]model.TicketSummary, error) {
	var summaries []model.TicketSummary
	for _, id := range slices.Sorted(maps.Keys(s.tickets)) {
		ticket, sessions, err := s.TicketWithSessions(ctx, id)
		if err != nil {
			return nil, err
		}
		summary := model.TicketSummary{Ticket: ticket}
		for _, session := range sessions {
			if session.IsRemoved() {
				summary.RemovedSessionCount++
			} else {
				summary.SessionCount++
			}
		}
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

func (s *fakeStore) SessionByID(_ context.Context, id model.SessionID) (model.Session, error) {
	session, ok := s.sessions[id]
	if !ok {
		return session, fmt.Errorf("session %q: %w", id, model.ErrNotFound)
	}
	return session, nil
}

func (s *fakeStore) TicketByID(_ context.Context, id model.TicketID) (model.Ticket, error) {
	ticket, ok := s.tickets[id]
	if !ok {
		return ticket, fmt.Errorf("ticket %q: %w", id, model.ErrNotFound)
	}
	return ticket, nil
}

func (s *fakeStore) TicketWithSessions(ctx context.Context, id model.TicketID) (model.Ticket, []model.Session, error) {
	ticket, err := s.TicketByID(ctx, id)
	var sessions []model.Session
	for _, session := range s.sessions {
		if session.TicketID == id {
			sessions = append(sessions, session)
		}
	}
	return ticket, sessions, err
}

func (s *fakeStore) UpdateSession(_ context.Context, session model.Session) error {
	s.writes = append(s.writes, "update "+string(session.ID))
	s.sessions[session.ID] = session
	return session.Validate()
}

func (s *fakeStore) DeleteSession(_ context.Context, id model.SessionID) error {
	s.writes = append(s.writes, "delete "+string(id))
	delete(s.sessions, id)
	return nil
}

func (s *fakeStore) UpdateTicket(_ context.Context, ticket model.Ticket) error {
	s.writes = append(s.writes, "update "+string(ticket.ID))
	s.tickets[ticket.ID] = ticket
	return nil
}

func (s *fakeStore) DeleteTicket(_ context.Context, id model.TicketID) error {
	s.writes = append(s.writes, "delete "+string(id))
	delete(s.tickets, id)
	return nil
}

func (s *fakeStore) clean(t *testing.T, now time.Time) {
	t.Helper()
	require.NoError(t, NewCleaner(s, testPeriods).Clean(context.Background(), now))
}

func stoppedSession(ticketID model.TicketID) model.Session {
	return model.Session{ID: oldSessionID, TicketID: ticketID, WorkDir: "/work", State: model.StateStopped, StateSince: at(0)}
}

func TestOldSessionIsDeletedAfterTheGracePeriod(t *testing.T) {
	t.Parallel()
	store := newFakeStore(nil, stoppedSession(model.NoTicket))
	store.clean(t, sessionsOld.Add(-time.Second))
	require.Zero(t, store.updates, "the age is not greater than the period")
	store.clean(t, sessionsOld)
	require.Equal(t, sessionsOld, store.sessions[oldSessionID].ExpiredAt)
	store.clean(t, sessionsOld.Add(grace-time.Millisecond))
	require.Equal(t, 1, store.updates, "a check without a change writes nothing")
	require.Contains(t, store.sessions, oldSessionID)
	store.clean(t, sessionsOld.Add(grace))
	require.Empty(t, store.sessions)
	require.Equal(t, []string{"update old", "delete old"}, store.writes)
}

func TestOldTicketIsDeletedAfterTheGracePeriod(t *testing.T) {
	t.Parallel()
	store := newFakeStore([]model.Ticket{{ID: emptyTicketID, ActivityAt: at(0)}})
	store.clean(t, ticketsOld.Add(-time.Second))
	require.Zero(t, store.updates)
	store.clean(t, ticketsOld)
	store.clean(t, ticketsOld.Add(grace-time.Millisecond))
	require.Equal(t, 1, store.updates)
	require.Equal(t, ticketsOld, store.tickets[emptyTicketID].ExpiredAt)
	store.clean(t, ticketsOld.Add(grace))
	require.Empty(t, store.tickets)
}

func TestTicketGetsItsOwnGracePeriodAfterItsLastSession(t *testing.T) {
	t.Parallel()
	session := stoppedSession(emptyTicketID)
	session.StateSince = at(5)
	ticket := model.Ticket{ID: emptyTicketID, ActivityAt: at(0), ExpiredAt: at(1)}
	store := newFakeStore([]model.Ticket{ticket}, session)
	started := ticketsOld.Add(time.Hour)
	store.clean(t, started)
	require.Zero(t, store.tickets[emptyTicketID].ExpiredAt, "a ticket with a session has no grace period")

	deleted := started.Add(grace)
	store.clean(t, deleted)
	require.Empty(t, store.sessions)
	require.Equal(t, model.Ticket{ID: emptyTicketID, ActivityAt: at(5)}, store.tickets[emptyTicketID])

	store.clean(t, deleted.Add(time.Minute))
	require.Equal(t, deleted.Add(time.Minute), store.tickets[emptyTicketID].ExpiredAt)
	store.clean(t, deleted.Add(grace))
	require.Contains(t, store.tickets, emptyTicketID)
	store.clean(t, deleted.Add(time.Minute+grace))
	require.Empty(t, store.tickets)
}

func TestDeletedSessionDoesNotMakeItsTicketOlder(t *testing.T) {
	t.Parallel()
	session := stoppedSession(emptyTicketID)
	session.ExpiredAt = sessionsOld
	store := newFakeStore([]model.Ticket{{ID: emptyTicketID, ActivityAt: at(7)}}, session)
	store.clean(t, sessionsOld.Add(grace))
	require.Empty(t, store.sessions)
	require.Equal(t, at(7), store.tickets[emptyTicketID].ActivityAt)
}

func TestRemovedPendingSessionIsDeletedAfterTheGracePeriod(t *testing.T) {
	t.Parallel()
	removed, kept := pendingSession("removed", "", 0), pendingSession("kept", "", 0)
	require.NoError(t, removed.Remove(at(1)))
	store := newFakeStore(nil, removed, kept)
	store.clean(t, sessionsOld)
	require.Equal(t, sessionsOld, store.sessions["removed"].ExpiredAt)
	store.clean(t, sessionsOld.Add(grace))
	require.Equal(t, []string{"update removed", "delete removed"}, store.writes)
	require.Contains(t, store.sessions, model.SessionID("kept"))
}

func TestRemovedTicketStaysUntilItsLastSessionIsDeleted(t *testing.T) {
	t.Parallel()
	ticket, session := model.Ticket{ID: emptyTicketID, ActivityAt: at(0)}, stoppedSession(emptyTicketID)
	changed, err := ticket.Remove([]model.Session{session}, at(1))
	require.NoError(t, err)
	store := newFakeStore([]model.Ticket{ticket}, changed...)
	store.clean(t, ticketsOld)
	require.Equal(t, []string{"update old"}, store.writes, "the ticket gets no grace period")
	store.clean(t, ticketsOld.Add(grace))
	require.Empty(t, store.sessions)
	require.True(t, store.tickets[emptyTicketID].IsRemoved())
	store.clean(t, ticketsOld.Add(2*grace))
	store.clean(t, ticketsOld.Add(3*grace))
	require.Empty(t, store.tickets)
}

func TestLongerPeriodEndsTheGracePeriod(t *testing.T) {
	t.Parallel()
	store := newFakeStore([]model.Ticket{{ID: emptyTicketID, ActivityAt: at(0)}}, stoppedSession(model.NoTicket))
	store.clean(t, ticketsOld)
	longer := model.RetentionPeriods{Sessions: 100 * grace, Tickets: 100 * grace}
	require.NoError(t, NewCleaner(store, longer).Clean(context.Background(), ticketsOld.Add(grace)))
	require.Zero(t, store.sessions[oldSessionID].ExpiredAt)
	require.Zero(t, store.tickets[emptyTicketID].ExpiredAt)
}

func TestCleanDecidesOnTheDataInsideTheTransaction(t *testing.T) {
	t.Parallel()
	now := ticketsOld.Add(grace)
	for name, test := range map[string]struct {
		change       func(*fakeStore)
		wantSessions int
		wantTickets  int
		wantWrites   []string
	}{
		"resume": {func(s *fakeStore) {
			session := s.sessions[oldSessionID]
			_, err := session.Resume("k3f9", now)
			require.NoError(t, err)
			s.sessions[oldSessionID] = session
		}, 1, 0, []string{"delete PROJ-1"}},
		"link": {func(s *fakeStore) {
			s.sessions["new"] = model.Session{ID: "new", TicketID: emptyTicketID, State: model.StateReady, InstanceID: "k3f9", StateSince: now}
		}, 1, 1, []string{"delete old", "update PROJ-1"}},
		"deletion of both": {func(s *fakeStore) {
			clear(s.sessions)
			clear(s.tickets)
		}, 0, 0, nil},
	} {
		session := stoppedSession(model.NoTicket)
		session.ExpiredAt = ticketsOld
		store := newFakeStore([]model.Ticket{{ID: emptyTicketID, ActivityAt: at(0), ExpiredAt: ticketsOld}}, session)
		store.beforeUpdate = func() { test.change(store) }
		store.clean(t, now)
		require.Len(t, store.sessions, test.wantSessions, name)
		require.Len(t, store.tickets, test.wantTickets, name)
		require.Equal(t, test.wantWrites, store.writes, name)
	}
}
