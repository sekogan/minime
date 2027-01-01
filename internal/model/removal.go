package model

import (
	"fmt"
	"time"
)

// LiveSessionsError is the error for the removal of a ticket with live
// sessions. It wraps ErrInUse.
type LiveSessionsError struct {
	TicketID TicketID
	// Count is positive.
	Count int
}

func (e *LiveSessionsError) Error() string {
	return fmt.Sprintf("remove the ticket %q: %v: live sessions: %d", e.TicketID, ErrInUse, e.Count)
}

func (e *LiveSessionsError) Unwrap() error {
	return ErrInUse
}

// IsRemoved reports whether the user removed the session. Such a session takes
// part only in the retention until it is restored.
func (s Session) IsRemoved() bool {
	return !s.RemovedAt.IsZero()
}

// Remove removes the session until it is restored. It ends the park. A session
// that is already removed stays as it is. A live session is an error that wraps
// ErrInUse.
//
// The caller must also call Ticket.ReleaseSession in the same locked change.
func (s *Session) Remove(now time.Time) error {
	if s.IsLive() {
		return fmt.Errorf("remove the session %q: %w: instance %q runs it", s.ID, ErrInUse, s.InstanceID)
	}
	if s.IsRemoved() {
		return nil
	}
	s.RemovedAt = now
	s.Unpark()
	return nil
}

// Restore ends the removal. A running grace period goes on. It ends only for a
// session that can no longer become old, such as a pending one. Restore changes
// nothing if the session is not removed.
//
// The caller must also call Ticket.RestoreFor in the same locked change.
func (s *Session) Restore() {
	if !s.IsRemoved() {
		return
	}
	s.RemovedAt = time.Time{}
	if !s.canBecomeOld() {
		s.ExpiredAt = time.Time{}
	}
}

func (t Ticket) IsRemoved() bool {
	return !t.RemovedAt.IsZero()
}

// Remove removes the ticket and its sessions. sessions must hold all sessions of
// the ticket. Remove returns those that it changed. If sessions are live, the
// error is a *LiveSessionsError and nothing changes.
func (t *Ticket) Remove(sessions []Session, now time.Time) ([]Session, error) {
	liveCount := 0
	for _, session := range sessions {
		if session.IsLive() {
			liveCount++
		}
	}
	if liveCount > 0 {
		return nil, &LiveSessionsError{TicketID: t.ID, Count: liveCount}
	}
	var changed []Session
	for _, session := range sessions {
		if session.IsRemoved() {
			continue
		}
		err := session.Remove(now)
		if err != nil {
			return nil, err
		}
		t.ReleaseSession(session)
		changed = append(changed, session)
	}
	t.RemovedAt = now
	return changed, nil
}

// Restore restores the ticket and all its sessions. The grace period of the
// ticket does not change. Those of the sessions follow Session.Restore. sessions
// must hold all sessions of the ticket. Restore returns those that it changed.
func (t *Ticket) Restore(sessions []Session) []Session {
	t.RemovedAt = time.Time{}
	var changed []Session
	for _, session := range sessions {
		if session.IsRemoved() {
			session.Restore()
			changed = append(changed, session)
		}
	}
	return changed
}

// RestoreFor restores the ticket if the session is not removed. The other
// sessions and the grace period of the ticket do not change. It reports whether
// the ticket changed.
//
// It must be called in the same locked change that adds or links the session. The
// same holds for a start and a restore. session is the session after this change.
func (t *Ticket) RestoreFor(session Session) bool {
	if session.IsRemoved() || !t.IsRemoved() {
		return false
	}
	t.RemovedAt = time.Time{}
	return true
}
