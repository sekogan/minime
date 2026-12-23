package model

import (
	"fmt"
	"time"
)

// NewSession returns a new session and the new instance that runs it. The
// session is the foreground session of the instance. The user sees the
// session from now on. The name can be empty.
func NewSession(sessionID SessionID, workDir string, ticketID TicketID, name string, instanceID InstanceID, now time.Time) (Session, Instance, error) {
	switch {
	case sessionID == "":
		return Session{}, Instance{}, fmt.Errorf("%w: session ID", ErrMissingInput)
	case workDir == "":
		return Session{}, Instance{}, fmt.Errorf("%w: work directory", ErrMissingInput)
	case instanceID == "":
		return Session{}, Instance{}, fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	session := Session{ID: sessionID, TicketID: ticketID, WorkDir: workDir, Name: name}
	instance := session.start(instanceID, now)
	return session, instance, nil
}

// Resume runs the stopped session in a new instance and returns the
// instance. The session is its foreground session. The user sees the
// session from now on. A session that has an instance is an error that
// wraps ErrInUse.
func (s *Session) Resume(instanceID InstanceID, now time.Time) (Instance, error) {
	if instanceID == "" {
		return Instance{}, fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	if s.IsLive() {
		return Instance{}, fmt.Errorf("session %q: %w: instance %q runs it", s.ID, ErrInUse, s.InstanceID)
	}
	return s.start(instanceID, now), nil
}

func (s *Session) start(instanceID InstanceID, now time.Time) Instance {
	s.attach(instanceID)
	s.LastSeenAt = now
	s.setState(initialState(), now)
	return Instance{ID: instanceID, ForegroundSessionID: s.ID}
}

// MarkSeen records that the user sees the session now. An earlier time
// changes nothing.
func (s *Session) MarkSeen(now time.Time) {
	if now.After(s.LastSeenAt) {
		s.LastSeenAt = now
	}
}

// AdvanceLog records that the log of the instance is applied up to next.
// An offset before the present one is an error that wraps
// ErrInvalidInstance. It changes nothing.
func (i *Instance) AdvanceLog(next LogOffset) error {
	if next < i.LogOffset {
		return fmt.Errorf("%w %q: log offset %d after %d", ErrInvalidInstance, i.ID, next, i.LogOffset)
	}
	i.LogOffset = next
	return nil
}

func initialState() SessionState {
	return StateReady
}

func (s *Session) setNameIfSet(name string) {
	if name != "" {
		s.Name = name
	}
}

func (s *Session) setState(state SessionState, now time.Time) {
	s.StateBeforeDialog = ""
	if s.State == state {
		return
	}
	s.State = state
	s.StateSince = now
}

func (s *Session) openDialog(now time.Time) {
	before := s.State
	if before == StateAsking {
		before = s.StateBeforeDialog
	}
	s.setState(StateAsking, now)
	s.StateBeforeDialog = before
}

func (s *Session) closeDialog(now time.Time) {
	if s.StateBeforeDialog == "" {
		return
	}
	s.setState(s.StateBeforeDialog, now)
}

func (s *Session) attach(instanceID InstanceID) {
	s.InstanceID = instanceID
	s.HasStoppedDuringTurn = false
}

func (s *Session) stop(now time.Time) {
	s.InstanceID = ""
	s.HasStoppedDuringTurn = false
	s.setState(StateStopped, now)
}
