// Package model holds the sessions, the tickets, their states and the
// rules that change them. It does no I/O.
package model

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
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

// Instance is one running Claude Code. It stays in the store until its
// window is gone, also without a session.
//
// Code outside this package reads the fields and does not set them. These
// functions create or change an instance:
//   - NewSession, Session.Resume and Session.StartPending return a new
//     instance.
//   - Instance.AdvanceLog moves the log offset.
//   - ApplyEvent applies one event of its log.
//   - ReturnLastSession gives the last session of its log back to it.
//   - StopInstance ends it when its window is gone.
type Instance struct {
	ID InstanceID
	// LogOffset is the offset up to which the bridge log is applied.
	LogOffset LogOffset
	// ForegroundSessionID names the session that the window of the
	// instance shows. It is empty if the model does not know it.
	ForegroundSessionID SessionID
}

// Validate checks that the instance has an ID and no negative offset.
func (i Instance) Validate() error {
	if i.ID == "" {
		return fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	if i.LogOffset < 0 {
		return fmt.Errorf("%w %q: log offset %d", ErrInvalidInstance, i.ID, i.LogOffset)
	}
	return nil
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
	// StatePending is the state of a session that waits for its first
	// start.
	StatePending SessionState = "pending"
)

// Session is one Claude Code session.
//
// Code outside this package reads the fields and does not set them. These
// functions create or change a session:
//   - NewSession starts a new session.
//   - NewPendingSession returns a session that waits for its first start.
//   - Session.StartPending runs a pending session in a new instance.
//   - Session.Resume runs a stopped session in a new instance.
//   - Session.MarkSeen records that the user sees the session.
//   - ApplyEvent applies one event of the log of an instance.
//   - ReturnLastSession gives a session back to its instance.
//   - StopInstance stops it when the window of its instance is gone.
//
// Only the store builds a session from single values. Tests may do so too.
type Session struct {
	ID       SessionID
	TicketID TicketID
	WorkDir  string
	// Name is the session name. NewSession and NewPendingSession set it. A
	// hook report with a non-empty name replaces it. It can be empty.
	Name string
	// PromptHead is the start of the first prompt of the session.
	PromptHead string
	// InitialPrompt is the first message that a pending session gets at its
	// start. It stays after the start. It can be empty. A session that was
	// never pending has none.
	InitialPrompt string
	State         SessionState
	StateSince    time.Time
	// StateBeforeDialog is the state that the session had when a dialog
	// made it asking. It is empty when the session is not asking because
	// of a dialog. It is also empty when the session was already asking
	// for another reason.
	StateBeforeDialog SessionState
	LastSeenAt        time.Time
	// InstanceID is empty for a stopped and for a pending session.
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
	// CreatedAt is the creation time in Jira. It is zero if it is not known.
	CreatedAt time.Time
}

// The errors of the model and the store. The text around an error names
// the kind and the ID of the object.
var (
	ErrNotFound          = errors.New("not found")
	ErrAlreadyExists     = errors.New("already exists")
	ErrInUse             = errors.New("in use")
	ErrMissingInput      = errors.New("missing input")
	ErrInvalidInstance   = errors.New("invalid instance")
	ErrInvalidSession    = errors.New("invalid session")
	ErrUnknownTicketKind = errors.New("unknown ticket kind")
	ErrUnknownPriority   = errors.New("unknown priority")
	ErrSessionLimit      = errors.New("session limit reached")
)

// Validate checks the ID, the kind and the priority of the ticket.
func (t Ticket) Validate() error {
	if t.ID == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	if _, err := NormalizeTicketKind(t.Kind); err != nil {
		return fmt.Errorf("ticket %q: %w", t.ID, err)
	}
	if err := t.Priority.Validate(); err != nil {
		return fmt.Errorf("ticket %q: %w", t.ID, err)
	}
	return nil
}

// Validate checks that the values of the session fit together.
func (s Session) Validate() error {
	if s.ID == "" {
		return fmt.Errorf("%w: session ID", ErrMissingInput)
	}
	if err := s.Priority.Validate(); err != nil {
		return fmt.Errorf("%w %q: %w", ErrInvalidSession, s.ID, err)
	}
	switch s.State {
	case StateStopped:
		if s.IsLive() {
			return fmt.Errorf("%w %q: stopped with instance %q", ErrInvalidSession, s.ID, s.InstanceID)
		}
	case StatePending:
		switch {
		case s.IsLive():
			return fmt.Errorf("%w %q: pending with instance %q", ErrInvalidSession, s.ID, s.InstanceID)
		case s.WorkDir == "":
			return fmt.Errorf("%w %q: pending without a work directory", ErrInvalidSession, s.ID)
		case s.HasStoppedDuringTurn:
			return fmt.Errorf("%w %q: pending with the mark of a stop during a turn", ErrInvalidSession, s.ID)
		}
	case StateWorking, StateWaiting, StateReady, StateAsking:
		if !s.IsLive() {
			return fmt.Errorf("%w %q: %s without an instance", ErrInvalidSession, s.ID, s.State)
		}
		if s.HasStoppedDuringTurn {
			return fmt.Errorf("%w %q: %s with the mark of a stop during a turn", ErrInvalidSession, s.ID, s.State)
		}
	default:
		return fmt.Errorf("%w %q: unknown state %q", ErrInvalidSession, s.ID, s.State)
	}
	switch s.StateBeforeDialog {
	case "":
		return nil
	case StateWorking, StateWaiting, StateReady:
		if s.State != StateAsking {
			return fmt.Errorf("%w %q: state before a dialog while %s", ErrInvalidSession, s.ID, s.State)
		}
		return nil
	default:
		return fmt.Errorf("%w %q: unknown state before a dialog %q", ErrInvalidSession, s.ID, s.StateBeforeDialog)
	}
}

// SessionSummary is a session with the priority and the creation time of
// its ticket. A free session has NoPriority and a zero time there.
type SessionSummary struct {
	Session         Session
	TicketPriority  Priority
	TicketCreatedAt time.Time
}

// EffectivePriority returns the priority that the picker sorts the
// session by. A tied session whose ticket has a priority gets the ticket
// priority. Any other session gets its session priority, or
// DefaultPriority if it has none.
func (s SessionSummary) EffectivePriority() Priority {
	if s.TicketPriority != NoPriority {
		return s.TicketPriority
	}
	if s.Session.Priority == NoPriority {
		return DefaultPriority
	}
	return s.Session.Priority
}

// PendingSessions returns the pending sessions in the order of their start.
// A higher effective priority comes first. Inside one priority the oldest
// ticket comes first. A session without the creation time of a ticket uses
// the time when it became pending.
func PendingSessions(summaries []SessionSummary) []SessionSummary {
	var pending []SessionSummary
	for _, summary := range summaries {
		if summary.Session.State == StatePending {
			pending = append(pending, summary)
		}
	}
	slices.SortStableFunc(pending, func(a, b SessionSummary) int {
		return cmp.Or(
			ComparePriorities(b.EffectivePriority(), a.EffectivePriority()),
			a.waitingSince().Compare(b.waitingSince()),
		)
	})
	return pending
}

func (s SessionSummary) waitingSince() time.Time {
	if s.TicketCreatedAt.IsZero() {
		return s.Session.StateSince
	}
	return s.TicketCreatedAt
}

// TicketSummary is a ticket with the number of its sessions and the time
// of the last change of their states. The time is zero without a session.
type TicketSummary struct {
	Ticket       Ticket
	SessionCount int
	LastActivity time.Time
}

// WorkDirUse is a work directory of the sessions of one ticket and the
// time of the last change of their states. TicketID is NoTicket for free
// sessions.
type WorkDirUse struct {
	WorkDir      string
	TicketID     TicketID
	LastActivity time.Time
}

// AttentionCounts holds the numbers of sessions that need the user.
type AttentionCounts struct {
	// Asking counts the asking sessions, read or not.
	Asking int
	// UnreadReady counts the ready sessions that are unread.
	UnreadReady int
}

// CountAttention counts the sessions that need the user. No other state
// counts. It leaves out the excluded sessions.
func CountAttention(sessions []Session, excluded ...SessionID) AttentionCounts {
	var counts AttentionCounts
	for _, session := range sessions {
		if slices.Contains(excluded, session.ID) {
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
