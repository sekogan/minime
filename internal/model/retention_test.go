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
