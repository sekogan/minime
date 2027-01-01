package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTrackerDataDoesNotChangeTheActivityOfATicket(t *testing.T) {
	t.Parallel()
	stored := Ticket{ID: ticketA, Title: "old", UpdatedAt: at(5), ActivityAt: at(1), ExpiredAt: at(2)}
	for name, next := range map[string]Ticket{
		"newer data":          {ID: ticketA, Title: "new", UpdatedAt: at(6)},
		"older data":          {ID: ticketA, Title: "new", UpdatedAt: at(4)},
		"data with the times": {ID: ticketA, Title: "new", UpdatedAt: at(6), ActivityAt: at(7), ExpiredAt: at(8)},
	} {
		updated := stored.Update(next)
		require.Equal(t, at(1), updated.ActivityAt, name)
		require.Equal(t, at(2), updated.ExpiredAt, name)
	}
}

func TestTicketKeepsTheLatestActivityOfTheSessionsThatLeaveIt(t *testing.T) {
	t.Parallel()
	ticket := Ticket{ID: ticketA, Title: "fix it", ActivityAt: at(5)}
	for _, step := range []struct{ stateSince, want int }{{4, 5}, {7, 7}, {6, 7}} {
		ticket.ExpiredAt = at(8)
		session := newSession(sessionA, "")
		session.StateSince = at(step.stateSince)
		ticket.ReleaseSession(session)
		require.Equal(t, Ticket{ID: ticketA, Title: "fix it", ActivityAt: at(step.want)}, ticket)
	}
}

func TestSyncGivesTheActivityTimeOfANewTicket(t *testing.T) {
	t.Parallel()
	event := TicketSyncedEvent{EventHeader: header(sessionA, 1), Ticket: Ticket{ID: ticketA, Title: "fix it", Type: "Bug", Kind: TicketKindBug, CreatedAt: at(0), UpdatedAt: at(1)}}
	m := newModelWithLiveSession(t, NoTicket)
	changes, err := ApplyEvent(m.instances[instanceA], m.sessionsByInstance(instanceA), event, m.sessionByID, m.instanceByID, m.ticketByID, at(3))
	require.NoError(t, err)
	require.Equal(t, at(3), changes.Ticket.ActivityAt)
}

func TestParkAndResumeEndTheGracePeriod(t *testing.T) {
	t.Parallel()
	stopped := newSession(sessionA, "")
	stopped.ExpiredAt = at(1)
	require.NoError(t, stopped.Validate())

	parked := stopped
	parked.Park(at(2))
	parked.Unpark()
	require.Zero(t, parked.ExpiredAt)

	resumed := stopped
	_, err := resumed.Resume(instanceA, at(2))
	require.NoError(t, err)
	require.Zero(t, resumed.ExpiredAt)
}

func TestOnlyAStoppedSessionThatIsNotParkedHasAGracePeriod(t *testing.T) {
	t.Parallel()
	parked := newSession(sessionA, "")
	parked.ParkedAt = at(1)
	for _, session := range []Session{newSession(sessionA, instanceA), newPendingSession(t, NoTicket), parked} {
		require.NoError(t, session.Validate())
		session.ExpiredAt = at(2)
		require.ErrorIs(t, session.Validate(), ErrInvalidSession, session.State)
	}
}

func TestStateFromTheLogEndsTheGracePeriod(t *testing.T) {
	t.Parallel()
	stopped := newSession(sessionB, "")
	stopped.ExpiredAt = at(1)
	m, err := newMemory(nil, []Instance{{ID: instanceA, ForegroundSessionID: sessionA}}, []Session{newSession(sessionA, instanceA), stopped})
	require.NoError(t, err)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), Source: StartSourceResume})
	require.Equal(t, time.Time{}, requireSession(t, m, sessionB).ExpiredAt)
}
