package model

import (
	"fmt"
	"strings"
	"time"
)

// MaxPromptHeadRunes is the most runes that PromptHead returns.
const MaxPromptHeadRunes = 80

// NewSession returns a new session and the new instance that runs it. The
// name can be empty.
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

// NewPendingSession returns a session that waits for its first start. The
// name, the initial prompt and the creator can be empty.
func NewPendingSession(sessionID SessionID, workDir string, ticketID TicketID, name, initialPrompt string, creatorID SessionID, now time.Time) (Session, error) {
	switch {
	case sessionID == "":
		return Session{}, fmt.Errorf("%w: session ID", ErrMissingInput)
	case workDir == "":
		return Session{}, fmt.Errorf("%w: work directory", ErrMissingInput)
	}
	session := Session{
		ID:               sessionID,
		TicketID:         ticketID,
		WorkDir:          workDir,
		Name:             name,
		PromptHead:       PromptHead(initialPrompt),
		InitialPrompt:    initialPrompt,
		CreatorSessionID: creatorID,
		CreatedAt:        now,
	}
	session.setState(StatePending, now)
	return session, nil
}

// PromptHead returns the start of the first line of the prompt that is not
// blank. It is empty for a blank prompt.
func PromptHead(prompt string) string {
	for promptLine := range strings.Lines(prompt) {
		trimmed := strings.TrimSpace(promptLine)
		if trimmed != "" {
			return firstRunes(trimmed, MaxPromptHeadRunes)
		}
	}
	return ""
}

func firstRunes(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[:count])
}

// StartPending runs the pending session in a new instance and returns the
// instance. It restores a removed session. A session in any other state is an
// error that wraps ErrInvalidSession.
func (s *Session) StartPending(instanceID InstanceID, now time.Time) (Instance, error) {
	if instanceID == "" {
		return Instance{}, fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	if s.State != StatePending {
		return Instance{}, fmt.Errorf("%w %q: %s and not pending", ErrInvalidSession, s.ID, s.State)
	}
	instance := s.start(instanceID, now)
	instance.IsPendingStart = true
	return instance, nil
}

// Resume runs the stopped session in a new instance and returns the
// instance. It restores a removed session. A live session is an error that wraps
// ErrInUse. A pending session is an error that wraps ErrInvalidSession.
func (s *Session) Resume(instanceID InstanceID, now time.Time) (Instance, error) {
	if instanceID == "" {
		return Instance{}, fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	if s.IsLive() {
		return Instance{}, fmt.Errorf("session %q: %w: instance %q runs it", s.ID, ErrInUse, s.InstanceID)
	}
	if s.State == StatePending {
		return Instance{}, fmt.Errorf("%w %q: a pending session cannot resume", ErrInvalidSession, s.ID)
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

// Park sets the time of the park to now, also for a session that is already
// parked. It ends the grace period. The session must not be removed.
func (s *Session) Park(now time.Time) {
	s.ParkedAt = now
	s.ExpiredAt = time.Time{}
}

// Unpark ends the park. It changes nothing if the session is not parked.
func (s *Session) Unpark() {
	s.ParkedAt = time.Time{}
}

// AdvanceLog records that the log of the instance is applied up to next.
// An earlier offset is an error that wraps ErrInvalidInstance.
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
	if s.State == state {
		return
	}
	s.State = state
	s.StateSince = now
	s.ExpiredAt = time.Time{}
}

// attach also restores the session, because a live session is never removed.
func (s *Session) attach(instanceID InstanceID) {
	s.Restore()
	s.InstanceID = instanceID
	s.HasStoppedDuringTurn = false
}

func (s *Session) stop(now time.Time) {
	s.InstanceID = ""
	s.HasStoppedDuringTurn = false
	s.setState(StateStopped, now)
}
