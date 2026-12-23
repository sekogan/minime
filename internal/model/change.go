package model

import (
	"fmt"
	"maps"
	"time"
)

// AddTicket adds the ticket or replaces the stored ticket with the same
// ID. It rejects an unknown kind and an unknown priority.
func (m *Model) AddTicket(ticket Ticket) error {
	if ticket.ID == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	if err := checkTicket(ticket); err != nil {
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

// StartSession adds a new session in a new instance. The user sees the
// session from now on. The name can be empty.
func (m *Model) StartSession(id SessionID, workDir string, ticketID TicketID, name string, instanceID InstanceID, now time.Time) error {
	switch {
	case id == "":
		return fmt.Errorf("%w: session ID", ErrMissingInput)
	case workDir == "":
		return fmt.Errorf("%w: work directory", ErrMissingInput)
	case instanceID == "":
		return fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	if _, ok := m.sessions[id]; ok {
		return fmt.Errorf("session %q: %w", id, ErrAlreadyExists)
	}
	if ticketID != NoTicket {
		if _, ok := m.tickets[ticketID]; !ok {
			return fmt.Errorf("ticket %q: %w", ticketID, ErrNotFound)
		}
	}
	err := m.checkInstanceIsFree(instanceID)
	if err != nil {
		return err
	}
	m.sessions[id] = Session{
		ID:         id,
		TicketID:   ticketID,
		WorkDir:    workDir,
		Name:       name,
		State:      initialState(),
		StateSince: now,
		LastSeenAt: now,
		InstanceID: instanceID,
	}
	m.instances[instanceID] = Instance{ID: instanceID, ForegroundSessionID: id}
	return nil
}

// ResumeSession gives a stopped session a new instance. The user sees the
// session from now on. It returns ErrNotFound for an ID that the
// model does not hold. It changes nothing for a session that has an
// instance.
func (m *Model) ResumeSession(id SessionID, instanceID InstanceID, now time.Time) error {
	if instanceID == "" {
		return fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	session, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session %q: %w", id, ErrNotFound)
	}
	if session.IsLive() {
		return nil
	}
	err := m.checkInstanceIsFree(instanceID)
	if err != nil {
		return err
	}
	m.instances[instanceID] = Instance{ID: instanceID, ForegroundSessionID: id}
	session.attach(instanceID)
	session.LastSeenAt = now
	session.setState(initialState(), now)
	m.sessions[id] = session
	return nil
}

// MarkSeen records that the user sees the session now.
func (m *Model) MarkSeen(id SessionID, now time.Time) error {
	session, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session %q: %w", id, ErrNotFound)
	}
	session.markSeen(now)
	m.sessions[id] = session
	return nil
}

// AdvanceLog records that the log of this instance is applied up to next.
// It changes nothing for an instance that the model does not hold.
func (m *Model) AdvanceLog(instanceID InstanceID, next LogOffset) {
	instance, ok := m.instances[instanceID]
	if !ok {
		return
	}
	instance.LogOffset = next
	m.instances[instanceID] = instance
}

// StopSessionsNotIn stops each session whose instance is not in the list
// and removes each such instance. A session that was working records that
// it stopped during a turn.
func (m *Model) StopSessionsNotIn(live []InstanceID, now time.Time) {
	isLive := make(map[InstanceID]bool, len(live))
	for _, instanceID := range live {
		isLive[instanceID] = true
	}
	for id, session := range m.sessions {
		if session.IsLive() && !isLive[session.InstanceID] {
			wasWorking := session.State == StateWorking
			session.stop(now)
			session.HasStoppedDuringTurn = wasWorking
			m.sessions[id] = session
		}
	}
	maps.DeleteFunc(m.instances, func(id InstanceID, _ Instance) bool { return !isLive[id] })
}

// clearLeftForegrounds clears each foreground session that left its
// instance.
func (m *Model) clearLeftForegrounds() {
	for id, instance := range m.instances {
		if _, found := m.sessionInInstance(instance.ForegroundSessionID, id); !found {
			instance.ForegroundSessionID = ""
			m.instances[id] = instance
		}
	}
}

func (m *Model) checkInstanceIsFree(instanceID InstanceID) error {
	if _, ok := m.instances[instanceID]; ok {
		return fmt.Errorf("instance %q: %w", instanceID, ErrAlreadyExists)
	}
	return nil
}

func initialState() SessionState {
	return StateReady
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

func (s *Session) markSeen(now time.Time) {
	if now.After(s.LastSeenAt) {
		s.LastSeenAt = now
	}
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
