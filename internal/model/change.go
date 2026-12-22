package model

import (
	"fmt"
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
// of the ticket stay tied to it. It returns ErrUnknownTicket for an ID
// that the model does not hold. It rejects the same values as AddTicket.
func (m *Model) UpdateTicket(ticket Ticket) error {
	if ticket.ID == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	if _, exists := m.tickets[ticket.ID]; !exists {
		return fmt.Errorf("%w %q", ErrUnknownTicket, ticket.ID)
	}
	return m.AddTicket(ticket)
}

// RemoveTicket removes the ticket. It returns ErrUnknownTicket for an ID
// that the model does not hold and ErrTicketInUse for a ticket that a
// session holds.
func (m *Model) RemoveTicket(id TicketID) error {
	if id == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	if _, exists := m.tickets[id]; !exists {
		return fmt.Errorf("%w %q", ErrUnknownTicket, id)
	}
	if !m.CanRemoveTicket(id) {
		return fmt.Errorf("%w %q", ErrTicketInUse, id)
	}
	delete(m.tickets, id)
	return nil
}

// StartSession adds a new session in a new instance. The user sees the
// session from now on. The name can be empty.
func (m *Model) StartSession(id SessionID, workDir string, ticket TicketID, name string, instance InstanceID, now time.Time) error {
	switch {
	case id == "":
		return fmt.Errorf("%w: session ID", ErrMissingInput)
	case workDir == "":
		return fmt.Errorf("%w: work directory", ErrMissingInput)
	case instance == "":
		return fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	if _, exists := m.sessions[id]; exists {
		return fmt.Errorf("%w %q", ErrSessionExists, id)
	}
	if ticket != NoTicket {
		if _, exists := m.tickets[ticket]; !exists {
			return fmt.Errorf("%w %q", ErrUnknownTicket, ticket)
		}
	}
	err := m.checkInstanceIsFree(instance)
	if err != nil {
		return err
	}
	m.sessions[id] = Session{
		ID:         id,
		TicketID:   ticket,
		WorkDir:    workDir,
		Name:       name,
		State:      initialState(),
		StateSince: now,
		LastSeenAt: now,
		InstanceID: instance,
	}
	return nil
}

// ResumeSession gives a stopped session a new instance. The user sees the
// session from now on. It returns ErrUnknownSession for an ID that the
// model does not hold. It changes nothing for a session that has an
// instance.
func (m *Model) ResumeSession(id SessionID, instance InstanceID, now time.Time) error {
	if instance == "" {
		return fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	session, exists := m.sessions[id]
	if !exists {
		return fmt.Errorf("%w %q", ErrUnknownSession, id)
	}
	if session.IsLive() {
		return nil
	}
	err := m.checkInstanceIsFree(instance)
	if err != nil {
		return err
	}
	session.attach(instance, 0)
	session.LastSeenAt = now
	session.setState(initialState(), now)
	m.sessions[id] = session
	return nil
}

// MarkSeen records that the user sees the session now.
func (m *Model) MarkSeen(id SessionID, now time.Time) error {
	session, exists := m.sessions[id]
	if !exists {
		return fmt.Errorf("%w %q", ErrUnknownSession, id)
	}
	if now.After(session.LastSeenAt) {
		session.LastSeenAt = now
		m.sessions[id] = session
	}
	return nil
}

// AdvanceLog records that the log of this instance is applied up to next.
// It changes nothing if the instance holds no session.
func (m *Model) AdvanceLog(instance InstanceID, next LogOffset) {
	session, isHeld := m.SessionOfInstance(instance)
	if !isHeld {
		return
	}
	session.LogOffset = next
	m.sessions[session.ID] = session
}

// StopSessionsNotIn stops each session whose instance is not in the list.
// A session that was working records that it stopped during a turn.
func (m *Model) StopSessionsNotIn(live []InstanceID, now time.Time) {
	isLive := make(map[InstanceID]bool, len(live))
	for _, instance := range live {
		isLive[instance] = true
	}
	for id, session := range m.sessions {
		if session.IsLive() && !isLive[session.InstanceID] {
			wasWorking := session.State == StateWorking
			session.stop(now)
			session.HasStoppedDuringTurn = wasWorking
			m.sessions[id] = session
		}
	}
}

func (m *Model) checkInstanceIsFree(instance InstanceID) error {
	holder, isHeld := m.SessionOfInstance(instance)
	if isHeld {
		return fmt.Errorf("%w: %q holds %q", ErrInstanceInUse, instance, holder.ID)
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

func (s *Session) attach(instance InstanceID, offset LogOffset) {
	s.InstanceID = instance
	s.LogOffset = offset
	s.HasStoppedDuringTurn = false
}

func (s *Session) stop(now time.Time) {
	s.InstanceID = ""
	s.LogOffset = 0
	s.HasStoppedDuringTurn = false
	s.setState(StateStopped, now)
}
