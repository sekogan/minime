package model

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"time"
)

// memory keeps the sessions, the tickets and the instances of a test. It
// checks all values and the references as the database does. It does so for
// the first values of a test and after each change.
type memory struct {
	tickets   map[TicketID]Ticket
	instances map[InstanceID]Instance
	sessions  map[SessionID]Session
	tails     map[SessionID][]TranscriptMessage
}

func newMemory(tickets []Ticket, instances []Instance, sessions []Session) (*memory, error) {
	m := &memory{tickets: map[TicketID]Ticket{}, instances: map[InstanceID]Instance{}, sessions: map[SessionID]Session{}, tails: map[SessionID][]TranscriptMessage{}}
	for _, ticket := range tickets {
		m.tickets[ticket.ID] = ticket
	}
	for _, instance := range instances {
		m.instances[instance.ID] = instance
	}
	for _, session := range sessions {
		m.sessions[session.ID] = session
	}
	return m, m.check()
}

func (m *memory) check() error {
	for _, ticket := range m.tickets {
		if err := ticket.Validate(); err != nil {
			return err
		}
	}
	for _, session := range m.sessions {
		if err := session.Validate(); err != nil {
			return err
		}
		if _, ok := m.tickets[session.TicketID]; !ok && !session.IsFree() {
			return fmt.Errorf("ticket of session %q: %w", session.ID, ErrNotFound)
		}
		if _, ok := m.instances[session.InstanceID]; !ok && session.IsLive() {
			return fmt.Errorf("instance of session %q: %w", session.ID, ErrNotFound)
		}
	}
	for id, instance := range m.instances {
		if err := instance.Validate(); err != nil {
			return err
		}
		foregroundID := instance.ForegroundSessionID
		if foregroundID != "" && m.sessions[foregroundID].InstanceID != id {
			return fmt.Errorf("foreground session of instance %q: %w", id, ErrNotFound)
		}
	}
	return nil
}

func (m *memory) sessionByID(id SessionID) (Session, error) {
	session, ok := m.sessions[id]
	if !ok {
		return Session{}, fmt.Errorf("session %q: %w", id, ErrNotFound)
	}
	return session, nil
}

func (m *memory) instanceByID(id InstanceID) (Instance, error) {
	instance, ok := m.instances[id]
	if !ok {
		return Instance{}, fmt.Errorf("instance %q: %w", id, ErrNotFound)
	}
	return instance, nil
}

func (m *memory) ticketByID(id TicketID) (Ticket, error) {
	ticket, ok := m.tickets[id]
	if !ok {
		return Ticket{}, fmt.Errorf("ticket %q: %w", id, ErrNotFound)
	}
	return ticket, nil
}

func (m *memory) sessionsByInstance(id InstanceID) []Session {
	return m.sessionsWhere(func(s Session) bool { return s.IsLive() && s.InstanceID == id })
}

func (m *memory) Apply(instanceID InstanceID, event SessionEvent) error {
	changes, err := ApplyEvent(m.instances[instanceID], m.sessionsByInstance(instanceID), event, m.sessionByID, m.instanceByID, m.ticketByID, at(60))
	if err != nil {
		return err
	}
	return m.save(changes)
}

func (m *memory) returnLastSession(instanceID InstanceID, events ...SessionEvent) error {
	changes, err := ReturnLastSession(m.instances[instanceID], m.sessionsByInstance(instanceID), events, m.sessionByID)
	if err != nil {
		return err
	}
	return m.save(changes)
}

func (m *memory) save(changes SessionChanges) error {
	if changes.Ticket != nil {
		m.tickets[changes.Ticket.ID] = m.tickets[changes.Ticket.ID].Update(*changes.Ticket)
	}
	for _, session := range changes.Sessions {
		m.sessions[session.ID] = session
	}
	for _, instance := range changes.Instances {
		m.instances[instance.ID] = instance
	}
	maps.Copy(m.tails, changes.TranscriptTails)
	delete(m.sessions, changes.DeletedSessionID)
	delete(m.tails, changes.DeletedSessionID)
	delete(m.instances, changes.RemovedInstanceID)
	return m.check()
}

func (m *memory) StartSession(id SessionID, workDir string, ticketID TicketID, name string, instanceID InstanceID, now time.Time) error {
	session, instance, err := NewSession(id, workDir, ticketID, name, instanceID, now)
	if err != nil {
		return err
	}
	return m.saveStart(session, instance)
}

func (m *memory) ResumeSession(id SessionID, instanceID InstanceID, now time.Time) error {
	session := m.sessions[id]
	instance, err := session.Resume(instanceID, now)
	if err != nil {
		return err
	}
	return m.saveStart(session, instance)
}

func (m *memory) saveStart(session Session, instance Instance) error {
	if _, ok := m.instances[instance.ID]; ok {
		return fmt.Errorf("instance %q: %w", instance.ID, ErrAlreadyExists)
	}
	m.sessions[session.ID] = session
	m.instances[instance.ID] = instance
	return m.check()
}

func (m *memory) StopSessionsNotIn(live []InstanceID, now time.Time) {
	m.stopSessionsNotIn(live, nil, now)
}

func (m *memory) stopSessionsNotIn(live []InstanceID, events []SessionEvent, now time.Time) {
	for _, id := range slices.Sorted(maps.Keys(m.instances)) {
		if slices.Contains(live, id) {
			continue
		}
		if err := m.save(StopInstance(m.instances[id], m.sessionsByInstance(id), events, now)); err != nil {
			panic(err)
		}
	}
}

func (m *memory) AdvanceLog(id InstanceID, next LogOffset) error {
	instance := m.instances[id]
	err := instance.AdvanceLog(next)
	m.instances[id] = instance
	return err
}

func (m *memory) AddTicket(ticket Ticket) error {
	return m.save(SessionChanges{Ticket: &ticket})
}

func (m *memory) EffectivePriority(session Session) Priority {
	return SessionSummary{Session: session, TicketPriority: m.tickets[session.TicketID].Priority}.EffectivePriority()
}

func (m *memory) MarkSeen(id SessionID, now time.Time) error {
	session, err := m.sessionByID(id)
	session.MarkSeen(now)
	m.sessions[id] = session
	return err
}

func (m *memory) Session(id SessionID) (Session, bool) {
	session, ok := m.sessions[id]
	return session, ok
}

func (m *memory) Instance(id InstanceID) (Instance, bool) {
	instance, ok := m.instances[id]
	return instance, ok
}

func (m *memory) Ticket(id TicketID) (Ticket, bool) {
	ticket, ok := m.tickets[id]
	return ticket, ok
}

func (m *memory) ForegroundSession(id InstanceID) (Session, bool) {
	session, ok := m.sessions[m.instances[id].ForegroundSessionID]
	return session, ok
}

func (m *memory) Instances() []Instance {
	return slices.SortedFunc(maps.Values(m.instances), func(a, b Instance) int { return cmp.Compare(a.ID, b.ID) })
}

func (m *memory) Sessions() []Session {
	return m.sessionsWhere(func(Session) bool { return true })
}

func (m *memory) LiveSessions() []Session {
	return m.sessionsWhere(Session.IsLive)
}

func (m *memory) AttentionCounts(excluded ...InstanceID) AttentionCounts {
	var sessionIDs []SessionID
	for _, id := range excluded {
		sessionIDs = append(sessionIDs, m.instances[id].ForegroundSessionID)
	}
	return CountAttention(m.LiveSessions(), sessionIDs...)
}

func (m *memory) sessionsWhere(isWanted func(Session) bool) []Session {
	var found []Session
	for _, id := range slices.Sorted(maps.Keys(m.sessions)) {
		if isWanted(m.sessions[id]) {
			found = append(found, m.sessions[id])
		}
	}
	return found
}
