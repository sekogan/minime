package model

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// maxGoToSessionAge is short because the user moves on after a longer time.
const maxGoToSessionAge = 5 * time.Second

// CheckGoToSessionRequest checks everything about the event that needs only
// the sessions. sessions must hold all sessions of the instance that owns the
// log. The session of the event must be one of them. The rule about the time is
// the same as in CheckSessionRequest. An old request is valid. Each error wraps
// ErrInvalidEvent.
func CheckGoToSessionRequest(event GoToSessionRequestedEvent, sessions []Session, now time.Time) error {
	_, err := ParseTicketID(string(event.TicketID))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidEvent, err)
	}
	return checkRequester(event, sessions, now)
}

// IsRecent reports whether the request is new enough to be followed. A time too
// far after now is not recent either.
func (e GoToSessionRequestedEvent) IsRecent(now time.Time) bool {
	return now.Sub(e.Time).Abs() <= maxGoToSessionAge
}

// MostRecentlyUsedSession returns the session with the latest change of its
// state. The result does not depend on the order of the sessions. The excluded
// session, the pending and the removed sessions do not count. It returns false
// if no session is left.
func MostRecentlyUsedSession(sessions []Session, excludedID SessionID) (Session, bool) {
	candidates := slices.DeleteFunc(slices.Clone(sessions), func(session Session) bool {
		return session.ID == excludedID || session.State == StatePending || session.IsRemoved()
	})
	if len(candidates) == 0 {
		return Session{}, false
	}
	return slices.MinFunc(candidates, func(a, b Session) int {
		return cmp.Or(
			b.StateSince.Compare(a.StateSince),
			b.LastSeenAt.Compare(a.LastSeenAt),
			cmp.Compare(a.ID, b.ID),
		)
	}), true
}
