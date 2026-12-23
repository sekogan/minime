// Package model holds the sessions, the tickets, their states and the
// rules that change them. It does no I/O.
package model

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// SessionID is the ID of a Claude Code session.
type SessionID string

// TicketID is the ID of a Jira ticket.
type TicketID string

// InstanceID names one running Claude Code and its window.
type InstanceID string

// LogOffset is a byte offset in the bridge log of an instance.
type LogOffset int64

// Instance is one running Claude Code. It is in the model as long as it
// has a session.
type Instance struct {
	ID InstanceID
	// LogOffset is the offset up to which the bridge log is applied.
	LogOffset LogOffset
	// ForegroundSessionID names the session that the window of the
	// instance shows. It is empty if the model does not know it.
	ForegroundSessionID SessionID
}

// NoTicket is the ticket ID of a free session.
const NoTicket TicketID = ""

// SessionState is the state of a session.
type SessionState string

// The states of a session.
const (
	StateStopped SessionState = "stopped"
	StateWorking SessionState = "working"
	StateWaiting SessionState = "waiting"
	StateReady   SessionState = "ready"
	StateAsking  SessionState = "asking"
)

// Session is one Claude Code session.
type Session struct {
	ID       SessionID
	TicketID TicketID
	WorkDir  string
	// Name is the session name. StartSession sets it. A hook report with
	// a non-empty name replaces it. It can be empty.
	Name string
	// PromptHead is the start of the first prompt of the session.
	PromptHead string
	State      SessionState
	StateSince time.Time
	// StateBeforeDialog is the state that the session had when a dialog
	// made it asking. It is empty when the session is not asking because
	// of a dialog. It is also empty when the session was already asking
	// for another reason.
	StateBeforeDialog SessionState
	LastSeenAt        time.Time
	// InstanceID is empty for a stopped session.
	InstanceID InstanceID
	// HasStoppedDuringTurn is true when the session stopped while it
	// was working. Its transcript tail can then miss the end of the turn.
	HasStoppedDuringTurn bool
	// Priority is the session priority. NoPriority means that the user
	// set none.
	Priority Priority
}

// IsFree reports whether the session is tied to no ticket.
func (s Session) IsFree() bool {
	return s.TicketID == NoTicket
}

// IsLive reports whether the session has an instance.
func (s Session) IsLive() bool {
	return s.InstanceID != ""
}

// IsUnread reports whether the session became asking or ready after the
// user last saw it.
func (s Session) IsUnread() bool {
	if s.State != StateAsking && s.State != StateReady {
		return false
	}
	return s.StateSince.After(s.LastSeenAt)
}

// DisplayName returns the session name. A session without a name returns the
// start of its first prompt.
func (s Session) DisplayName() string {
	if s.Name != "" {
		return s.Name
	}
	return s.PromptHead
}

// TicketType is the issue type as Jira names it, for example "Bug".
type TicketType string

// TicketKind is the group of issue types that a ticket belongs to.
type TicketKind string

// The kinds of tickets. TicketKindOther holds every issue type that no
// other kind holds.
const (
	TicketKindBug     TicketKind = "bug"
	TicketKindTask    TicketKind = "task"
	TicketKindStory   TicketKind = "story"
	TicketKindEpic    TicketKind = "epic"
	TicketKindSubtask TicketKind = "sub-task"
	TicketKindOther   TicketKind = "other"
)

// TicketKinds lists every kind of ticket.
var TicketKinds = []TicketKind{
	TicketKindBug, TicketKindTask, TicketKindStory, TicketKindEpic, TicketKindSubtask, TicketKindOther,
}

// NormalizeTicketKind returns the kind of a ticket. It returns
// TicketKindOther for an empty kind. A kind that is not in TicketKinds
// is an error that wraps ErrUnknownTicketKind.
func NormalizeTicketKind(kind TicketKind) (TicketKind, error) {
	if kind == "" {
		return TicketKindOther, nil
	}
	if !slices.Contains(TicketKinds, kind) {
		return "", fmt.Errorf("%w %q", ErrUnknownTicketKind, kind)
	}
	return kind, nil
}

// Priority is the priority of a session or a ticket.
type Priority string

// The priorities from low to high. NoPriority means that none is set.
const (
	NoPriority       Priority = ""
	PriorityMinor    Priority = "minor"
	PriorityMajor    Priority = "major"
	PriorityCritical Priority = "critical"
	PriorityBlocker  Priority = "blocker"
)

// Priorities lists every priority from low to high.
var Priorities = []Priority{PriorityMinor, PriorityMajor, PriorityCritical, PriorityBlocker}

// DefaultPriority is the effective priority of a session without a
// priority.
const DefaultPriority = PriorityMajor

// Validate returns an error that wraps ErrUnknownPriority for a priority
// that is not in Priorities. NoPriority is valid.
func (p Priority) Validate() error {
	if p == NoPriority {
		return nil
	}
	if !slices.Contains(Priorities, p) {
		return fmt.Errorf("%w %q", ErrUnknownPriority, p)
	}
	return nil
}

// ComparePriorities returns a negative number if a is lower than b, zero
// if they are equal and a positive number if a is higher. NoPriority is
// lower than every priority in Priorities.
func ComparePriorities(a, b Priority) int {
	return slices.Index(Priorities, a) - slices.Index(Priorities, b)
}

// Ticket holds what Jira says about a ticket.
type Ticket struct {
	ID    TicketID
	Title string
	Type  TicketType
	// Kind is one of TicketKinds or empty. Empty means the same as
	// TicketKindOther.
	Kind TicketKind
	// Priority is the ticket priority. NoPriority means that Jira gave
	// no priority with a mapping.
	Priority Priority
}

// The errors of the model.
var (
	ErrUnknownTicket     = errors.New("unknown ticket")
	ErrTicketInUse       = errors.New("ticket has sessions")
	ErrUnknownSession    = errors.New("unknown session")
	ErrSessionExists     = errors.New("session exists")
	ErrInstanceInUse     = errors.New("instance holds another session")
	ErrUnknownInstance   = errors.New("unknown instance")
	ErrDuplicateInstance = errors.New("duplicate instance")
	ErrInvalidInstance   = errors.New("invalid instance")
	ErrMissingInput      = errors.New("missing input")
	ErrInvalidSession    = errors.New("invalid session")
	ErrDuplicateTicket   = errors.New("duplicate ticket")
	ErrDuplicateSession  = errors.New("duplicate session")
	ErrUnknownTicketKind = errors.New("unknown ticket kind")
	ErrUnknownPriority   = errors.New("unknown priority")
)

// Model holds the tickets, the instances and the sessions. A lookup
// returns a copy. Only the change methods change the model.
type Model struct {
	tickets      map[TicketID]Ticket
	instances    map[InstanceID]Instance
	sessions     map[SessionID]Session
	changedTails map[SessionID][]TranscriptMessage
}

// New builds a model. It rejects a missing instance ID and a duplicate ID.
// It rejects a session with an unknown ticket or an unknown instance. It
// rejects a session whose state does not fit its instance. It also rejects
// two sessions in one instance and a foreground session that is not in its
// instance. An unknown ticket kind and an unknown priority are errors too.
func New(tickets []Ticket, instances []Instance, sessions []Session) (*Model, error) {
	m := &Model{
		tickets:      make(map[TicketID]Ticket, len(tickets)),
		instances:    make(map[InstanceID]Instance, len(instances)),
		sessions:     make(map[SessionID]Session, len(sessions)),
		changedTails: map[SessionID][]TranscriptMessage{},
	}
	for _, ticket := range tickets {
		if ticket.ID == NoTicket {
			return nil, fmt.Errorf("%w: ticket ID", ErrMissingInput)
		}
		if _, ok := m.tickets[ticket.ID]; ok {
			return nil, fmt.Errorf("%w %q", ErrDuplicateTicket, ticket.ID)
		}
		if err := checkTicket(ticket); err != nil {
			return nil, err
		}
		m.tickets[ticket.ID] = ticket
	}
	for _, instance := range instances {
		if instance.ID == "" {
			return nil, fmt.Errorf("%w: instance ID", ErrMissingInput)
		}
		if _, ok := m.instances[instance.ID]; ok {
			return nil, fmt.Errorf("%w %q", ErrDuplicateInstance, instance.ID)
		}
		m.instances[instance.ID] = instance
	}
	holders := make(map[InstanceID]SessionID)
	for _, session := range sessions {
		err := m.checkSession(session)
		if err != nil {
			return nil, err
		}
		if _, ok := m.sessions[session.ID]; ok {
			return nil, fmt.Errorf("%w %q", ErrDuplicateSession, session.ID)
		}
		if session.IsLive() {
			otherID, ok := holders[session.InstanceID]
			if ok {
				return nil, fmt.Errorf("%w: %q and %q are both in instance %q",
					ErrInstanceInUse, otherID, session.ID, session.InstanceID)
			}
			holders[session.InstanceID] = session.ID
		}
		m.sessions[session.ID] = session
	}
	for _, instance := range instances {
		if instance.ForegroundSessionID == "" {
			continue
		}
		if m.sessions[instance.ForegroundSessionID].InstanceID != instance.ID {
			return nil, fmt.Errorf("%w %q: foreground session %q is not in it", ErrInvalidInstance, instance.ID, instance.ForegroundSessionID)
		}
	}
	return m, nil
}

func checkTicket(ticket Ticket) error {
	if _, err := NormalizeTicketKind(ticket.Kind); err != nil {
		return fmt.Errorf("ticket %q: %w", ticket.ID, err)
	}
	if err := ticket.Priority.Validate(); err != nil {
		return fmt.Errorf("ticket %q: %w", ticket.ID, err)
	}
	return nil
}

func (m *Model) checkSession(session Session) error {
	if session.ID == "" {
		return fmt.Errorf("%w: session ID", ErrMissingInput)
	}
	if !session.IsFree() {
		if _, ok := m.tickets[session.TicketID]; !ok {
			return fmt.Errorf("session %q: %w %q", session.ID, ErrUnknownTicket, session.TicketID)
		}
	}
	if err := session.Priority.Validate(); err != nil {
		return fmt.Errorf("%w %q: %w", ErrInvalidSession, session.ID, err)
	}
	if session.IsLive() {
		if _, ok := m.instances[session.InstanceID]; !ok {
			return fmt.Errorf("session %q: %w %q", session.ID, ErrUnknownInstance, session.InstanceID)
		}
	}
	switch session.State {
	case StateStopped:
		if session.IsLive() {
			return fmt.Errorf("%w %q: stopped with instance %q", ErrInvalidSession, session.ID, session.InstanceID)
		}
	case StateWorking, StateWaiting, StateReady, StateAsking:
		if !session.IsLive() {
			return fmt.Errorf("%w %q: %s without an instance", ErrInvalidSession, session.ID, session.State)
		}
	default:
		return fmt.Errorf("%w %q: unknown state %q", ErrInvalidSession, session.ID, session.State)
	}
	return checkStateBeforeDialog(session)
}

func checkStateBeforeDialog(session Session) error {
	switch session.StateBeforeDialog {
	case "":
		return nil
	case StateWorking, StateWaiting, StateReady:
		if session.State != StateAsking {
			return fmt.Errorf("%w %q: state before a dialog while %s", ErrInvalidSession, session.ID, session.State)
		}
		return nil
	default:
		return fmt.Errorf("%w %q: unknown state before a dialog %q", ErrInvalidSession, session.ID, session.StateBeforeDialog)
	}
}

// EffectivePriority returns the priority that the picker sorts the
// session by. A tied session whose ticket has a priority gets the ticket
// priority. Any other session gets its session priority, or
// DefaultPriority if it has none.
func (m *Model) EffectivePriority(session Session) Priority {
	ticket, ok := m.tickets[session.TicketID]
	if ok && ticket.Priority != NoPriority {
		return ticket.Priority
	}
	if session.Priority == NoPriority {
		return DefaultPriority
	}
	return session.Priority
}

// Ticket returns the ticket with this ID.
func (m *Model) Ticket(id TicketID) (Ticket, bool) {
	ticket, ok := m.tickets[id]
	return ticket, ok
}

// Session returns the session with this ID.
func (m *Model) Session(id SessionID) (Session, bool) {
	session, ok := m.sessions[id]
	return session, ok
}

// Instance returns the instance with this ID.
func (m *Model) Instance(id InstanceID) (Instance, bool) {
	instance, ok := m.instances[id]
	return instance, ok
}

// Instances returns all instances ordered by ID.
func (m *Model) Instances() []Instance {
	return slices.SortedFunc(maps.Values(m.instances), func(a, b Instance) int {
		return strings.Compare(string(a.ID), string(b.ID))
	})
}

// ForegroundSession returns the session that the window of the instance
// shows. It returns false for an instance without a foreground session.
func (m *Model) ForegroundSession(id InstanceID) (Session, bool) {
	session, ok := m.sessions[m.instances[id].ForegroundSessionID]
	return session, ok
}

// ChangedTranscriptTails returns the transcript tails that changed since New.
// A tail holds the last messages of the transcript at the last end of a
// turn, oldest first. An empty tail also replaces the tail before it. The
// tail of a removed session is empty. The model does not know the tails
// that did not change.
func (m *Model) ChangedTranscriptTails() map[SessionID][]TranscriptMessage {
	tails := make(map[SessionID][]TranscriptMessage, len(m.changedTails))
	for id, tail := range m.changedTails {
		tails[id] = slices.Clone(tail)
	}
	return tails
}

// Tickets returns all tickets ordered by ID.
func (m *Model) Tickets() []Ticket {
	return slices.SortedFunc(maps.Values(m.tickets), func(a, b Ticket) int {
		return strings.Compare(string(a.ID), string(b.ID))
	})
}

// Sessions returns all sessions ordered by ID.
func (m *Model) Sessions() []Session {
	return m.sessionsWhere(func(Session) bool { return true })
}

// AttentionCounts holds the numbers of sessions that need the user.
type AttentionCounts struct {
	// Asking counts the asking sessions, read or not.
	Asking int
	// UnreadReady counts the ready sessions that are unread.
	UnreadReady int
}

// AttentionCounts counts the sessions that need the user. No other state
// counts. It leaves out the sessions of the excluded instances.
func (m *Model) AttentionCounts(excluded ...InstanceID) AttentionCounts {
	var counts AttentionCounts
	for _, session := range m.sessions {
		if slices.Contains(excluded, session.InstanceID) {
			continue
		}
		switch {
		case session.State == StateAsking:
			counts.Asking++
		case session.State == StateReady && session.IsUnread():
			counts.UnreadReady++
		}
	}
	return counts
}

// FreeSessions returns the sessions tied to no ticket, ordered by ID.
func (m *Model) FreeSessions() []Session {
	return m.sessionsWhere(Session.IsFree)
}

// SessionsByTicket returns the sessions tied to the ticket, ordered by ID.
func (m *Model) SessionsByTicket(id TicketID) []Session {
	if id == NoTicket {
		return nil
	}
	return m.sessionsWhere(func(s Session) bool { return s.TicketID == id })
}

// CanRemoveTicket reports whether no session holds the ticket.
func (m *Model) CanRemoveTicket(id TicketID) bool {
	return len(m.SessionsByTicket(id)) == 0
}

// LiveSessions returns the sessions that have an instance, ordered by ID.
func (m *Model) LiveSessions() []Session {
	return m.sessionsWhere(Session.IsLive)
}

func (m *Model) sessionsWhere(isWanted func(Session) bool) []Session {
	var found []Session
	for _, session := range m.sessions {
		if isWanted(session) {
			found = append(found, session)
		}
	}
	slices.SortFunc(found, func(a, b Session) int {
		return strings.Compare(string(a.ID), string(b.ID))
	})
	return found
}
