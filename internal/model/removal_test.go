package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func removedSession(t *testing.T, session Session, minutes int) Session {
	t.Helper()
	require.NoError(t, session.Remove(at(minutes)))
	require.NoError(t, session.Validate())
	return session
}

func inTicket(session Session, id SessionID) Session {
	session.ID, session.TicketID = id, ticketA
	return session
}

func TestRestoreUndoesARemoval(t *testing.T) {
	t.Parallel()
	for _, before := range []Session{newSession(sessionA, ""), newPendingSession(t, ticketA)} {
		session := removedSession(t, before, 5)
		require.True(t, session.IsRemoved())
		require.Equal(t, before.State, session.State)
		require.NoError(t, session.Remove(at(6)))
		require.Equal(t, at(5), session.RemovedAt, "a second removal changes nothing")
		session.Restore()
		require.Equal(t, before, session)
	}
}

func TestLiveSessionCannotBeRemoved(t *testing.T) {
	t.Parallel()
	before := newSession(sessionA, instanceA)
	session := before
	require.ErrorIs(t, session.Remove(at(1)), ErrInUse)
	require.Equal(t, before, session)
	session.RemovedAt = at(1)
	require.ErrorIs(t, session.Validate(), ErrInvalidSession)
}

func TestRemovalEndsThePark(t *testing.T) {
	t.Parallel()
	parked := newSession(sessionA, "")
	parked.Park(at(1))
	session := removedSession(t, parked, 2)
	require.False(t, session.IsParked())
	session.Restore()
	require.False(t, session.IsParked())
	session = removedSession(t, parked, 2)
	session.ParkedAt = at(3)
	require.ErrorIs(t, session.Validate(), ErrInvalidSession)
}

func TestOnlyTheRestoreOfAPendingSessionEndsTheGracePeriod(t *testing.T) {
	t.Parallel()
	expired := newSession(sessionA, "")
	expired.ExpiredAt = at(1)
	session := removedSession(t, expired, 2)
	require.Equal(t, at(1), session.ExpiredAt)
	session.Restore()
	require.Equal(t, expired, session)
	require.NoError(t, session.Validate())

	pending := removedSession(t, newPendingSession(t, NoTicket), 2)
	pending.ExpiredAt = at(3)
	require.NoError(t, pending.Validate())
	pending.Restore()
	require.Zero(t, pending.ExpiredAt)
	require.NoError(t, pending.Validate())
}

func TestRemovalsAndRestoresKeepTheTimeOfTheDeletion(t *testing.T) {
	t.Parallel()
	expiredAt := at(0).Add(2 * testPeriod)
	deletedAt := expiredAt.Add(gracePeriod)
	session, ticket := newSession(sessionA, ""), Ticket{ID: ticketA, ActivityAt: at(0)}
	require.Equal(t, RetentionActionUpdate, session.CheckRetention(testPeriod, expiredAt))
	require.Equal(t, RetentionActionUpdate, ticket.CheckRetention(0, testPeriod, expiredAt))

	requireDeletionTime := func(name string) {
		t.Helper()
		for _, check := range []struct {
			now  time.Time
			want RetentionAction
		}{{deletedAt.Add(-time.Millisecond), RetentionActionNone}, {deletedAt, RetentionActionDelete}} {
			checkedSession, checkedTicket := session, ticket
			require.Equal(t, check.want, checkedSession.CheckRetention(testPeriod, check.now), name)
			require.Equal(t, check.want, checkedTicket.CheckRetention(0, testPeriod, check.now), name)
		}
	}
	for round := range 3 {
		now := expiredAt.Add(time.Duration(round+1) * time.Hour)
		require.NoError(t, session.Remove(now))
		_, err := ticket.Remove(nil, now)
		require.NoError(t, err)
		requireDeletionTime("removed")
		session.Restore()
		ticket.Restore(nil)
		requireDeletionTime("restored")
	}
}

func TestRemovedPendingSessionDoesNotWait(t *testing.T) {
	t.Parallel()
	waiting := inTicket(newPendingSession(t, ticketA), sessionB)
	removed := removedSession(t, inTicket(newPendingSession(t, ticketA), sessionA), 2)
	require.True(t, waiting.IsWaiting())
	require.False(t, removed.IsWaiting())
	require.Equal(t, []SessionSummary{{Session: waiting}}, PendingSessions([]SessionSummary{{Session: removed}, {Session: waiting}}))
}

func TestSessionThatBecomesLiveIsRestoredWithoutAGracePeriod(t *testing.T) {
	t.Parallel()
	requireLive := func(session Session, name string) {
		t.Helper()
		require.True(t, session.IsLive(), name)
		require.False(t, session.IsRemoved(), name)
		require.Zero(t, session.ExpiredAt, name)
		require.NoError(t, session.Validate(), name)
	}
	resumed := removedSession(t, newSession(sessionA, ""), 1)
	resumed.ExpiredAt = at(1)
	_, err := resumed.Resume(instanceA, at(2))
	require.NoError(t, err)
	requireLive(resumed, "resume")

	started := removedSession(t, newPendingSession(t, NoTicket), 1)
	started.ExpiredAt = at(1)
	_, err = started.StartPending(instanceA, at(2))
	require.NoError(t, err)
	requireLive(started, "start")

	for _, removed := range []Session{newSession(sessionB, ""), inTicket(newPendingSession(t, NoTicket), sessionB)} {
		removed.TicketID = NoTicket
		removed = removedSession(t, removed, 1)
		removed.ExpiredAt = at(1)
		switched := newModelWithLiveSession(t, NoTicket)
		switched.sessions[sessionB] = removed
		event := SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), Source: StartSourceResume}
		apply(t, switched, instanceA, event)
		requireLive(requireSession(t, switched, sessionB), "switch inside an instance")

		empty, err := newMemory(nil, []Instance{{ID: instanceA}}, []Session{removed})
		require.NoError(t, err)
		apply(t, empty, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionB, 2)})
		requireLive(requireSession(t, empty, sessionB), "event in an instance without a session")

		returned, err := newMemory(nil, []Instance{{ID: instanceA}}, []Session{removed})
		require.NoError(t, err)
		require.NoError(t, returned.returnLastSession(instanceA, event))
		requireLive(requireSession(t, returned, sessionB), "last session of the log")
	}
}

func TestEventWithoutAStateKeepsASessionRemoved(t *testing.T) {
	t.Parallel()
	m, err := newMemory(nil, []Instance{{ID: instanceA}}, []Session{removedSession(t, newSession(sessionA, ""), 1)})
	require.NoError(t, err)
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionA, 2), Priority: PriorityMinor})
	require.True(t, requireSession(t, m, sessionA).IsRemoved())
}

func TestTicketIsRemovedAndRestoredWithAllItsSessions(t *testing.T) {
	t.Parallel()
	stopped := inTicket(newSession(sessionA, ""), sessionA)
	stopped.StateSince = at(7)
	pending := inTicket(newPendingSession(t, ticketA), sessionB)
	earlier := removedSession(t, inTicket(newSession(sessionC, ""), sessionC), 2)
	ticket := Ticket{ID: ticketA, ActivityAt: at(3)}

	changed, err := ticket.Remove([]Session{stopped, pending, earlier}, at(9))
	require.NoError(t, err)
	require.Equal(t, []Session{removedSession(t, stopped, 9), removedSession(t, pending, 9)}, changed)
	require.Equal(t, Ticket{ID: ticketA, ActivityAt: at(7), RemovedAt: at(9)}, ticket, "the ticket keeps the latest activity")

	ticket.ExpiredAt = at(10)
	earlierRestored := earlier
	earlierRestored.Restore()
	require.Equal(t, []Session{stopped, pending, earlierRestored}, ticket.Restore(append(changed, earlier)))
	require.Equal(t, Ticket{ID: ticketA, ActivityAt: at(7), ExpiredAt: at(10)}, ticket)
}

func TestTicketWithLiveSessionsCannotBeRemoved(t *testing.T) {
	t.Parallel()
	sessions := []Session{
		inTicket(newSession(sessionA, ""), sessionA),
		inTicket(newSession(sessionB, instanceA), sessionB),
		inTicket(newSession(sessionC, instanceB), sessionC),
	}
	before := Ticket{ID: ticketA, ActivityAt: at(1)}
	ticket := before
	changed, err := ticket.Remove(sessions, at(9))
	require.ErrorIs(t, err, ErrInUse)
	var liveErr *LiveSessionsError
	require.ErrorAs(t, err, &liveErr)
	require.Equal(t, LiveSessionsError{TicketID: ticketA, Count: 2}, *liveErr)
	require.Empty(t, changed)
	require.Equal(t, before, ticket)
}

func TestOnlyASessionThatIsNotRemovedRestoresItsTicket(t *testing.T) {
	t.Parallel()
	removed := Ticket{ID: ticketA, ActivityAt: at(1), ExpiredAt: at(3), RemovedAt: at(2)}
	session := inTicket(newSession(sessionA, ""), sessionA)

	ticket := removed
	require.False(t, ticket.RestoreFor(removedSession(t, session, 4)))
	require.Equal(t, removed, ticket)
	require.True(t, ticket.RestoreFor(session))
	restored := Ticket{ID: ticketA, ActivityAt: at(1), ExpiredAt: at(3)}
	require.Equal(t, restored, ticket)
	require.False(t, ticket.RestoreFor(session), "a ticket that is not removed")
	require.Equal(t, restored, ticket)
}

func TestTicketThatHasOnlyRemovedSessionsKeepsItsOwnActivity(t *testing.T) {
	t.Parallel()
	summary := TicketSummary{Ticket: Ticket{ID: ticketA, ActivityAt: at(4)}, RemovedSessionCount: 2}
	require.Equal(t, at(4), summary.ActivityAt())
	summary.SessionCount, summary.LastActivity = 1, at(2)
	require.Equal(t, at(2), summary.ActivityAt())
	require.Equal(t, time.Time{}, TicketSummary{}.ActivityAt())
}
