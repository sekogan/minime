package model

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGoToSessionRequestNeedsASessionOfTheInstanceATicketAndARealTime(t *testing.T) {
	t.Parallel()
	sessions := []Session{newSession(sessionA, instanceA), newSession(sessionB, instanceA)}
	for name, test := range map[string]struct {
		header   EventHeader
		ticketID TicketID
		want     error
	}{
		"foreground session":  {header(sessionA, 1), ticketA, nil},
		"other session":       {header(sessionB, 1), ticketA, nil},
		"small clock skew":    {header(sessionA, 6), ticketA, nil},
		"old":                 {header(sessionA, -60), ticketA, nil},
		"tmux format":         {header(sessionA, 1), "#(id)", nil},
		"foreign session":     {header(sessionC, 1), ticketA, ErrInvalidEvent},
		"no session":          {header("", 1), ticketA, ErrInvalidEvent},
		"with a state":        {headerWithState(StateReady, sessionA, 1), ticketA, ErrInvalidEvent},
		"future":              {header(sessionA, 7), ticketA, ErrFutureTime},
		"no time":             {EventHeader{SessionID: sessionA}, ticketA, ErrInvalidRequest},
		"no ticket":           {header(sessionA, 1), NoTicket, ErrMissingInput},
		"blank ticket":        {header(sessionA, 1), " ", ErrMissingInput},
		"invisible character": {header(sessionA, 1), "PROJ\u200b-1", ErrInvalidTicketID},
	} {
		err := CheckGoToSessionRequest(GoToSessionRequestedEvent{EventHeader: test.header, TicketID: test.ticketID}, sessions, at(1))
		if test.want == nil {
			require.NoError(t, err, name)
			continue
		}
		require.ErrorIs(t, err, ErrInvalidEvent, name)
		require.ErrorIs(t, err, test.want, name)
	}
}

func TestGoToSessionRequestIsRecentForFiveSeconds(t *testing.T) {
	t.Parallel()
	event := GoToSessionRequestedEvent{EventHeader: header(sessionA, 1), TicketID: ticketA}
	for age, want := range map[time.Duration]bool{
		0:                                  true,
		5 * time.Second:                    true,
		5*time.Second + time.Millisecond:   false,
		-5 * time.Second:                   true,
		-(5*time.Second + time.Nanosecond): false,
	} {
		require.Equal(t, want, event.IsRecent(at(1).Add(age)), age)
	}
}

func TestMostRecentlyUsedSessionHasTheLatestStateThenTheLatestVisit(t *testing.T) {
	t.Parallel()
	candidate := func(id SessionID, stateSince, lastSeenAt int) Session {
		session := newSession(id, instanceA)
		session.StateSince, session.LastSeenAt = at(stateSince), at(lastSeenAt)
		return session
	}
	stopped := func(session Session) Session {
		session.State, session.InstanceID = StateStopped, ""
		return session
	}
	pending := func(session Session) Session {
		session.State, session.InstanceID = StatePending, ""
		return session
	}
	removed := func(session Session) Session {
		session.RemovedAt = at(1)
		return session
	}
	parked := func(session Session) Session {
		session.Park(at(1))
		return session
	}
	for name, test := range map[string]struct {
		sessions []Session
		want     SessionID
	}{
		"none":              {nil, ""},
		"only the caller":   {[]Session{candidate(sessionA, 9, 9)}, ""},
		"only pending":      {[]Session{pending(candidate(sessionB, 9, 9))}, ""},
		"only removed":      {[]Session{removed(stopped(candidate(sessionB, 9, 9)))}, ""},
		"newer removed":     {[]Session{removed(stopped(candidate(sessionB, 9, 9))), stopped(candidate(sessionC, 1, 1))}, sessionC},
		"latest state":      {[]Session{candidate(sessionB, 2, 9), candidate(sessionC, 3, 1)}, sessionC},
		"tie":               {[]Session{candidate(sessionB, 3, 4), candidate(sessionC, 3, 5)}, sessionC},
		"full tie":          {[]Session{candidate(sessionB, 3, 4), candidate(sessionC, 3, 4)}, sessionB},
		"caller is latest":  {[]Session{candidate(sessionA, 9, 9), candidate(sessionB, 1, 1)}, sessionB},
		"pending is latest": {[]Session{pending(candidate(sessionB, 9, 9)), candidate(sessionC, 1, 1)}, sessionC},
		"stopped is latest": {[]Session{candidate(sessionB, 1, 1), stopped(candidate(sessionC, 2, 0))}, sessionC},
		"parked is latest":  {[]Session{candidate(sessionB, 1, 1), parked(stopped(candidate(sessionC, 2, 0)))}, sessionC},
	} {
		for range 2 {
			before := slices.Clone(test.sessions)
			session, found := MostRecentlyUsedSession(test.sessions, sessionA)
			require.Equal(t, test.want, session.ID, name)
			require.Equal(t, test.want != "", found, name)
			require.Equal(t, before, test.sessions, name)
			slices.Reverse(test.sessions)
		}
	}
}
