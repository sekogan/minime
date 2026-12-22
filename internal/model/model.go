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
	// LogOffset is the offset up to which the bridge log of the instance is applied.
	LogOffset LogOffset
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

// RecordedTicketKind returns the kind that a stored ticket or a log line
// holds. A record written before tickets had a kind holds none. Such a
// ticket is of the kind TicketKindOther. A kind that is not in
// TicketKinds is an error that wraps ErrUnknownTicketKind.
func RecordedTicketKind(kind TicketKind) (TicketKind, error) {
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

// RecordedPriority returns the priority that a stored record or a log
// line holds. A record written before priorities existed holds none.
// It returns NoPriority then. A priority that is not in Priorities is
// an error that wraps ErrUnknownPriority.
func RecordedPriority(priority Priority) (Priority, error) {
	if priority == NoPriority {
		return NoPriority, nil
	}
	if !slices.Contains(Priorities, priority) {
		return NoPriority, fmt.Errorf("%w %q", ErrUnknownPriority, priority)
	}
	return priority, nil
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
	ErrMissingInput      = errors.New("missing input")
	ErrInvalidSession    = errors.New("invalid session")
	ErrDuplicateTicket   = errors.New("duplicate ticket")
	ErrDuplicateSession  = errors.New("duplicate session")
	ErrUnknownTicketKind = errors.New("unknown ticket kind")
	ErrUnknownPriority   = errors.New("unknown priority")
)

// Model holds the tickets and the sessions. A lookup returns a copy. Only
// the change methods change the model.
type Model struct {
	tickets  map[TicketID]Ticket
	sessions map[SessionID]Session
	newTails map[SessionID][]TranscriptMessage
}

// New builds a model. It rejects a duplicate ID, a session with an unknown
// ticket and a session whose state does not fit its instance. It also
// rejects two sessions in one instance, an unknown ticket kind and an
// unknown priority.
func New(tickets []Ticket, sessions []Session) (*Model, error) {
	m := &Model{
		tickets:  make(map[TicketID]Ticket, len(tickets)),
		sessions: make(map[SessionID]Session, len(sessions)),
		newTails: map[SessionID][]TranscriptMessage{},
	}
	for _, ticket := range tickets {
		if ticket.ID == NoTicket {
			return nil, fmt.Errorf("%w: ticket ID", ErrMissingInput)
		}
		if _, exists := m.tickets[ticket.ID]; exists {
			return nil, fmt.Errorf("%w %q", ErrDuplicateTicket, ticket.ID)
		}
		if err := checkTicket(ticket); err != nil {
			return nil, err
		}
		m.tickets[ticket.ID] = ticket
	}
	instances := make(map[InstanceID]SessionID)
	for _, session := range sessions {
		err := m.checkSession(session)
		if err != nil {
			return nil, err
		}
		if _, exists := m.sessions[session.ID]; exists {
			return nil, fmt.Errorf("%w %q", ErrDuplicateSession, session.ID)
		}
		if session.IsLive() {
			other, isHeld := instances[session.InstanceID]
			if isHeld {
				return nil, fmt.Errorf("%w: %q and %q are both in instance %q",
					ErrInstanceInUse, other, session.ID, session.InstanceID)
			}
			instances[session.InstanceID] = session.ID
		}
		m.sessions[session.ID] = session
	}
	return m, nil
}

func checkTicket(ticket Ticket) error {
	if _, err := RecordedTicketKind(ticket.Kind); err != nil {
		return fmt.Errorf("ticket %q: %w", ticket.ID, err)
	}
	if _, err := RecordedPriority(ticket.Priority); err != nil {
		return fmt.Errorf("ticket %q: %w", ticket.ID, err)
	}
	return nil
}

func (m *Model) checkSession(session Session) error {
	if session.ID == "" {
		return fmt.Errorf("%w: session ID", ErrMissingInput)
	}
	if !session.IsFree() {
		if _, exists := m.tickets[session.TicketID]; !exists {
			return fmt.Errorf("session %q: %w %q", session.ID, ErrUnknownTicket, session.TicketID)
		}
	}
	if _, err := RecordedPriority(session.Priority); err != nil {
		return fmt.Errorf("%w %q: %w", ErrInvalidSession, session.ID, err)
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
	ticket, isTied := m.tickets[session.TicketID]
	if isTied && ticket.Priority != NoPriority {
		return ticket.Priority
	}
	if session.Priority == NoPriority {
		return DefaultPriority
	}
	return session.Priority
}

// Ticket returns the ticket with this ID.
func (m *Model) Ticket(id TicketID) (Ticket, bool) {
	ticket, exists := m.tickets[id]
	return ticket, exists
}

// Session returns the session with this ID.
func (m *Model) Session(id SessionID) (Session, bool) {
	session, exists := m.sessions[id]
	return session, exists
}

// SessionOfInstance returns the session that the instance holds.
func (m *Model) SessionOfInstance(id InstanceID) (Session, bool) {
	if id == "" {
		return Session{}, false
	}
	for _, session := range m.sessions {
		if session.InstanceID == id {
			return session, true
		}
	}
	return Session{}, false
}

// NewTranscriptTails returns the transcript tails that changed since New.
// A tail holds the last messages of the transcript at the last end of a
// turn, oldest first. An empty tail also replaces the tail before it. The
// tail of a removed session is empty. The model does not know the tails
// that did not change.
func (m *Model) NewTranscriptTails() map[SessionID][]TranscriptMessage {
	tails := make(map[SessionID][]TranscriptMessage, len(m.newTails))
	for id, tail := range m.newTails {
		tails[id] = slices.Clone(tail)
	}
	return tails
}

// SetTranscriptTail gives the session a new transcript tail. It returns
// ErrUnknownSession for an ID that the model does not hold.
func (m *Model) SetTranscriptTail(id SessionID, tail []TranscriptMessage) error {
	if _, exists := m.sessions[id]; !exists {
		return fmt.Errorf("%w %q", ErrUnknownSession, id)
	}
	m.newTails[id] = slices.Clone(tail)
	return nil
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

// SessionsOfTicket returns the sessions tied to the ticket, ordered by ID.
func (m *Model) SessionsOfTicket(id TicketID) []Session {
	if id == NoTicket {
		return nil
	}
	return m.sessionsWhere(func(s Session) bool { return s.TicketID == id })
}

// CanRemoveTicket reports whether no session holds the ticket.
func (m *Model) CanRemoveTicket(id TicketID) bool {
	return len(m.SessionsOfTicket(id)) == 0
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
