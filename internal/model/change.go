package model

import (
	"fmt"
	"slices"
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

// AddTicket adds the ticket or replaces the stored ticket with the same
// ID. It rejects an unknown kind and an unknown priority.
func (m *Model) AddTicket(ticket Ticket) error {
	if err := ticket.Validate(); err != nil {
		return err
	}
	m.tickets[ticket.ID] = ticket
	return nil
}

// UpdateTicket replaces the stored ticket with the same ID. The sessions
// of the ticket stay tied to it. It returns ErrNotFound for an ID
// that the model does not hold. It rejects the same values as AddTicket.
func (m *Model) UpdateTicket(ticket Ticket) error {
	if ticket.ID == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	if _, ok := m.tickets[ticket.ID]; !ok {
		return fmt.Errorf("ticket %q: %w", ticket.ID, ErrNotFound)
	}
	return m.AddTicket(ticket)
}

// RemoveTicket removes the ticket. It returns ErrNotFound for an ID
// that the model does not hold and ErrInUse for a ticket that a
// session holds.
func (m *Model) RemoveTicket(id TicketID) error {
	if id == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	if _, ok := m.tickets[id]; !ok {
		return fmt.Errorf("ticket %q: %w", id, ErrNotFound)
	}
	if !m.CanRemoveTicket(id) {
		return fmt.Errorf("ticket %q: %w", id, ErrInUse)
	}
	delete(m.tickets, id)
	return nil
}

// StartSession adds a new session in a new instance as NewSession creates
// them.
func (m *Model) StartSession(id SessionID, workDir string, ticketID TicketID, name string, instanceID InstanceID, now time.Time) error {
	session, instance, err := NewSession(id, workDir, ticketID, name, instanceID, now)
	if err != nil {
		return err
	}
	if _, ok := m.sessions[id]; ok {
		return fmt.Errorf("session %q: %w", id, ErrAlreadyExists)
	}
	if _, ok := m.tickets[ticketID]; !ok && !session.IsFree() {
		return fmt.Errorf("ticket %q: %w", ticketID, ErrNotFound)
	}
	return m.addInstance(session, instance)
}

// ResumeSession gives a stopped session a new instance as Session.Resume
// does. It returns ErrNotFound for an ID that the model does not hold. It
// changes nothing for a session that has an instance.
func (m *Model) ResumeSession(id SessionID, instanceID InstanceID, now time.Time) error {
	session, err := m.sessionByID(id)
	if err != nil {
		return err
	}
	if session.IsLive() {
		return nil
	}
	instance, err := session.Resume(instanceID, now)
	if err != nil {
		return err
	}
	return m.addInstance(session, instance)
}

func (m *Model) addInstance(session Session, instance Instance) error {
	if _, ok := m.instances[instance.ID]; ok {
		return fmt.Errorf("instance %q: %w", instance.ID, ErrAlreadyExists)
	}
	m.sessions[session.ID] = session
	m.instances[instance.ID] = instance
	return nil
}

// MarkSeen records that the user sees the session now.
func (m *Model) MarkSeen(id SessionID, now time.Time) error {
	session, err := m.sessionByID(id)
	if err != nil {
		return err
	}
	session.MarkSeen(now)
	m.sessions[id] = session
	return nil
}

// AdvanceLog records that the log of this instance is applied up to next.
// An offset before the present one is an error. AdvanceLog changes nothing
// for an instance that the model does not hold.
func (m *Model) AdvanceLog(instanceID InstanceID, next LogOffset) error {
	instance, ok := m.instances[instanceID]
	if !ok {
		return nil
	}
	err := instance.AdvanceLog(next)
	if err != nil {
		return err
	}
	m.instances[instanceID] = instance
	return nil
}

// StopSessionsNotIn stops each instance that is not in the list as
// StopInstance does.
func (m *Model) StopSessionsNotIn(live []InstanceID, now time.Time) {
	for _, instance := range m.Instances() {
		if !slices.Contains(live, instance.ID) {
			m.keep(StopInstance(instance, m.sessionsByInstance(instance.ID), now))
		}
	}
}
