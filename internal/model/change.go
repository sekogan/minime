package model

import (
	"fmt"
	"time"
)

// AddTicket adds the ticket. It replaces the title, the type, the kind
// and the priority of the stored ticket if the model already holds this
// ID. The work directory of the ticket is not taken from the argument. A
// new ticket has none. A stored ticket keeps its own.
func (m *Model) AddTicket(ticket Ticket) error {
	if ticket.ID == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	ticket.WorkDir = m.tickets[ticket.ID].WorkDir
	if err := checkTicket(ticket); err != nil {
		return err
	}
	m.tickets[ticket.ID] = ticket
	return nil
}

// UpdateTicket replaces the title, the type, the kind and the priority of
// the stored ticket with this ID. The ticket keeps its work directory. The
// sessions of the ticket stay tied to it. It returns ErrUnknownTicket for
// an ID that the model does not hold.
func (m *Model) UpdateTicket(ticket Ticket) error {
	if ticket.ID == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	stored, exists := m.tickets[ticket.ID]
	if !exists {
		return fmt.Errorf("%w %q", ErrUnknownTicket, ticket.ID)
	}
	ticket.WorkDir = stored.WorkDir
	if err := checkTicket(ticket); err != nil {
		return err
	}
	m.tickets[ticket.ID] = ticket
	return nil
}

// SetTicketWorkDir sets the directory where a new session of the ticket
// starts. The directory must be an absolute path. It returns
// ErrUnknownTicket for an ID that the model does not hold.
func (m *Model) SetTicketWorkDir(id TicketID, workDir string) error {
	switch {
	case id == NoTicket:
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	case workDir == "":
		return fmt.Errorf("%w: work directory", ErrMissingInput)
	}
	ticket, exists := m.tickets[id]
	if !exists {
		return fmt.Errorf("%w %q", ErrUnknownTicket, id)
	}
	ticket.WorkDir = workDir
	if err := checkTicket(ticket); err != nil {
		return err
	}
	m.tickets[id] = ticket
	return nil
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
// session from now on.
func (m *Model) StartSession(id SessionID, workDir string, ticket TicketID, instance InstanceID, now time.Time) error {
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
	return StateIdle
}

func (s *Session) setState(state SessionState, now time.Time) {
	if s.State == state {
		return
	}
	s.State = state
	s.StateSince = now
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
