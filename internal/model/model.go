// Package model holds the sessions, the tickets, their states and the
// rules that change them. It does no I/O.
package model

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// SessionID is the ID of a Claude Code session.
type SessionID string

// TicketID is the ID of a ticket in its tracker.
type TicketID string

// ParseTicketID returns the ID that a user or an agent wrote. It removes the
// spaces at both ends. Blank text is an error that wraps ErrMissingInput. An
// invisible character is an error that wraps ErrInvalidTicketID. The Unicode
// classes Cc, Cf, Zl and Zp hold the invisible characters. Each error is a
// FieldError.
func ParseTicketID(text string) (TicketID, error) {
	id := strings.TrimSpace(text)
	if id == "" {
		return NoTicket, &FieldError{FieldTicketID, ProblemMissing, fmt.Errorf("%w: ticket ID", ErrMissingInput)}
	}
	if strings.ContainsFunc(id, isInvisible) {
		return NoTicket, &FieldError{FieldTicketID, ProblemCharacter, fmt.Errorf("%w %q: it holds an invisible character", ErrInvalidTicketID, id)}
	}
	return TicketID(id), nil
}

func isInvisible(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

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
//   - FailStart ends it when its program never started.
type Instance struct {
	ID InstanceID
	// LogOffset is the offset up to which the bridge log is applied.
	LogOffset LogOffset
	// ForegroundSessionID names the session that the window of the
	// instance shows. It is empty if the model does not know it.
	ForegroundSessionID SessionID
	// IsPendingStart is true for the first instance of a pending session.
	IsPendingStart bool
}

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

// LiveStates holds each state that a session can have in an instance.
var LiveStates = []SessionState{StateWorking, StateWaiting, StateReady, StateAsking}

// Session is one Claude Code session.
//
// Code outside this package reads the fields and does not set them. These
// functions create or change a session:
//   - NewSession starts a new session.
//   - NewPendingSession returns a session that waits for its first start.
//   - Session.StartPending runs a pending session in a new instance.
//   - Session.Resume runs a stopped session in a new instance.
//   - Session.MarkSeen records that the user sees the session.
//   - Session.Park parks it and Session.Unpark ends the park.
//   - Session.Remove removes it and Session.Restore ends the removal. So do
//     Ticket.Remove and Ticket.Restore for all sessions of the ticket.
//   - Session.CheckRetention starts and ends its grace period.
//   - ApplyEvent applies one event of the log of an instance.
//   - ReturnLastSession gives a session back to its instance.
//   - StopInstance stops it when the window of its instance is gone.
//   - FailStart makes it pending again when its program never started.
//
// Only the store builds a session from single values. Tests may do so too.
type Session struct {
	ID       SessionID
	TicketID TicketID
	WorkDir  string
	// Name can be empty.
	Name string
	// PromptHead is the start of the first prompt of the session.
	PromptHead string
	// InitialPrompt is the first message that a pending session gets at
	// its start. It stays after the start. It can be empty.
	InitialPrompt string
	State         SessionState
	StateSince    time.Time
	LastSeenAt    time.Time
	// InstanceID is empty for a stopped and for a pending session.
	InstanceID InstanceID
	// HasStoppedDuringTurn is true when the window vanished during a
	// turn, also while the session was asking. Its transcript tail can
	// then miss the end of the turn.
	HasStoppedDuringTurn bool
	// Priority is the session priority. NoPriority means that the user
	// set none.
	Priority Priority
	// CreatorSessionID names the session that asked for this one. It is
	// empty if no session did. The creator can be gone from the model.
	CreatorSessionID SessionID
	// CreatedAt is the time when the session was added as pending. It is
	// zero if it is not known. A session with a creator has it.
	CreatedAt time.Time
	// StartFailedAt is the time of the last failed start of the session as a
	// pending one. It is zero if none failed.
	StartFailedAt time.Time
	// ParkedAt is the time when the user parked the session. It is zero if
	// the session is not parked. A session in any state can be parked, but not
	// a removed one. Only Session.Unpark and Session.Remove end the park.
	ParkedAt time.Time
	// ExpiredAt is the time when a check found that the session is old. The
	// grace period before the deletion starts then. It is zero if no grace period
	// runs. A park or a change of the state clears it. So does the restore of a
	// pending session.
	ExpiredAt time.Time
	// RemovedAt is the time when the user removed the session. It is zero if the
	// session is not removed. A live or a parked session is never removed. A
	// start of the session in an instance clears it.
	RemovedAt time.Time
}

// IsFree reports whether the session is linked to no ticket.
func (s Session) IsFree() bool {
	return s.TicketID == NoTicket
}

// IsLive reports whether the session has an instance.
func (s Session) IsLive() bool {
	return s.InstanceID != ""
}

// IsWaiting reports whether the session waits for its first start. A removed
// session does not wait.
func (s Session) IsWaiting() bool {
	return s.State == StatePending && !s.IsRemoved()
}

func (s Session) IsParked() bool {
	return !s.ParkedAt.IsZero()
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

// TicketType is the issue type as the tracker names it, for example "Bug".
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

var TicketKinds = []TicketKind{
	TicketKindBug, TicketKindTask, TicketKindStory, TicketKindEpic, TicketKindSubtask, TicketKindOther,
}

// NormalizeTicketKind returns TicketKindOther for an empty kind. An
// unknown kind is a FieldError that wraps ErrUnknownTicketKind.
func NormalizeTicketKind(kind TicketKind) (TicketKind, error) {
	if kind == "" {
		return TicketKindOther, nil
	}
	if !slices.Contains(TicketKinds, kind) {
		return "", &FieldError{FieldKind, ProblemUnknown, fmt.Errorf("%w %q", ErrUnknownTicketKind, kind)}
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

// Validate accepts NoPriority. An unknown priority is a FieldError that wraps
// ErrUnknownPriority.
func (p Priority) Validate() error {
	if p == NoPriority {
		return nil
	}
	if !slices.Contains(Priorities, p) {
		return &FieldError{FieldPriority, ProblemUnknown, fmt.Errorf("%w %q", ErrUnknownPriority, p)}
	}
	return nil
}

// ComparePriorities returns a negative number if a is lower than b.
// NoPriority is the lowest.
func ComparePriorities(a, b Priority) int {
	return slices.Index(Priorities, a) - slices.Index(Priorities, b)
}

// Ticket holds what the tracker says about a ticket. ActivityAt, ExpiredAt and
// RemovedAt do not come from the tracker.
type Ticket struct {
	ID    TicketID
	Title string
	Type  TicketType
	// Kind is one of TicketKinds or empty. Empty means the same as
	// TicketKindOther.
	Kind TicketKind
	// Priority is the ticket priority. NoPriority means that the
	// tracker gave no priority with a mapping.
	Priority Priority
	// CreatedAt is the creation time in the tracker. It is zero if it is
	// not known.
	CreatedAt time.Time
	// UpdatedAt is the time of the last update in the tracker. It is zero
	// if it is not known.
	UpdatedAt time.Time
	// ActivityAt is the time of the last activity of the ticket in minime. It
	// starts when minime adds the ticket. It does not count the present
	// sessions of the ticket, except for the removed ones. It is zero if it is
	// not known.
	ActivityAt time.Time
	// ExpiredAt is the time when a check found that the ticket is old. The grace
	// period before the deletion starts then. It is zero if no grace period runs.
	ExpiredAt time.Time
	// RemovedAt is the time when the user removed the ticket. It is zero if the
	// ticket is not removed. All sessions of a removed ticket are removed.
	RemovedAt time.Time
}

// updatePrecision is the precision of the times that Ticket.Update
// compares. The store keeps no finer time. So a ticket is never newer than
// its own stored copy.
const updatePrecision = time.Millisecond

// Update returns the ticket with the data of next. If next has the older
// UpdatedAt, the ticket keeps its own data. Data with the same time applies.
// A zero time is older than any known time. A creation time does not change.
// So a ticket without one takes it from older data too, and data without one
// does not clear it. ActivityAt, ExpiredAt and RemovedAt do not change either.
// Both must have the same ID.
func (t Ticket) Update(next Ticket) Ticket {
	if next.UpdatedAt.Truncate(updatePrecision).Before(t.UpdatedAt.Truncate(updatePrecision)) {
		if t.CreatedAt.IsZero() {
			t.CreatedAt = next.CreatedAt
		}
		return t
	}
	if next.CreatedAt.IsZero() {
		next.CreatedAt = t.CreatedAt
	}
	next.ActivityAt, next.ExpiredAt, next.RemovedAt = t.ActivityAt, t.ExpiredAt, t.RemovedAt
	return next
}

// ReleaseSession records that the session leaves the ticket or the model. The
// removal of the session counts too. The ticket keeps the later one of its own
// ActivityAt and the StateSince of the session. The grace period of the ticket
// ends.
func (t *Ticket) ReleaseSession(session Session) {
	if session.StateSince.After(t.ActivityAt) {
		t.ActivityAt = session.StateSince
	}
	t.ExpiredAt = time.Time{}
}

// maxClockSkew is how far a stored or reported time may lie after now. A later
// update time would block every real update of a ticket.
const maxClockSkew = 5 * time.Minute

// ValidateReportedTime accepts a time from outside that is not after now.
// It allows a small clock difference. A later time is an error that wraps
// ErrFutureTime. A zero time is valid.
func ValidateReportedTime(reported, now time.Time) error {
	if reported.After(now.Add(maxClockSkew)) {
		return fmt.Errorf("%w: %s", ErrFutureTime, reported.Format(time.RFC3339Nano))
	}
	return nil
}

func (t Ticket) validateTimes(now time.Time) error {
	if err := ValidateReportedTime(t.CreatedAt, now); err != nil {
		return &FieldError{FieldCreatedAt, ProblemTime, fmt.Errorf("ticket %q: creation time: %w", t.ID, err)}
	}
	if err := ValidateReportedTime(t.UpdatedAt, now); err != nil {
		return &FieldError{FieldUpdatedAt, ProblemTime, fmt.Errorf("ticket %q: update time: %w", t.ID, err)}
	}
	return nil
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
	ErrInvalidTicketID   = errors.New("invalid ticket ID")
	ErrUnknownTicketKind = errors.New("unknown ticket kind")
	ErrUnknownPriority   = errors.New("unknown priority")
	ErrFutureTime        = errors.New("the time is in the future")
	ErrSessionLimit      = errors.New("session limit reached")
	// ErrForeignSession is the error for a request whose session does not
	// belong to the instance.
	ErrForeignSession = errors.New("the session is no session of the instance")
	// ErrUnknownStartSource is the error for a session that started in an
	// unknown way.
	ErrUnknownStartSource = errors.New("unknown start source")
)

// Validate also accepts an ID that ParseTicketID refuses or changes. An older
// version could store such an ID.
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

// ValidateComplete accepts a valid ticket that also has a title, a type, a
// kind and both times. Only the priority can be missing. Blank text counts
// as missing. Each error is a FieldError, except for an empty ID.
func (t Ticket) ValidateComplete() error {
	if err := t.Validate(); err != nil {
		return err
	}
	for _, field := range []struct {
		field     Field
		name      string
		isMissing bool
	}{
		{FieldTicketID, "ticket ID", isBlank(string(t.ID))},
		{FieldTitle, "title", isBlank(t.Title)},
		{FieldType, "type", isBlank(string(t.Type))},
		{FieldKind, "kind", t.Kind == ""},
		{FieldCreatedAt, "creation time", t.CreatedAt.IsZero()},
		{FieldUpdatedAt, "update time", t.UpdatedAt.IsZero()},
	} {
		if field.isMissing {
			return &FieldError{field.field, ProblemMissing, fmt.Errorf("ticket %q: %w: %s", t.ID, ErrMissingInput, field.name)}
		}
	}
	return nil
}

func isBlank(text string) bool {
	return strings.TrimSpace(text) == ""
}

func (s Session) Validate() error {
	if s.ID == "" {
		return fmt.Errorf("%w: session ID", ErrMissingInput)
	}
	if err := s.Priority.Validate(); err != nil {
		return fmt.Errorf("%w %q: %w", ErrInvalidSession, s.ID, err)
	}
	if s.CreatorSessionID != "" && s.CreatedAt.IsZero() {
		return fmt.Errorf("%w %q: creator %q without a creation time", ErrInvalidSession, s.ID, s.CreatorSessionID)
	}
	if s.IsRemoved() && (s.IsLive() || s.IsParked()) {
		return fmt.Errorf("%w %q: removed and also live or parked", ErrInvalidSession, s.ID)
	}
	if !s.ExpiredAt.IsZero() && !s.canBecomeOld() {
		return fmt.Errorf("%w %q: a grace period of a session that cannot become old", ErrInvalidSession, s.ID)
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
	return nil
}

// SessionSummary is a session with the priority and the creation time of
// its ticket. A free session has NoPriority and a zero time there.
type SessionSummary struct {
	Session         Session
	TicketPriority  Priority
	TicketCreatedAt time.Time
}

// EffectivePriority returns the priority that the picker sorts the session
// by. The ticket priority wins over the session priority.
func (s SessionSummary) EffectivePriority() Priority {
	if s.TicketPriority != NoPriority {
		return s.TicketPriority
	}
	if s.Session.Priority == NoPriority {
		return DefaultPriority
	}
	return s.Session.Priority
}

// PendingSessions returns the pending sessions in the order of their start. It
// leaves out the removed ones.
func PendingSessions(summaries []SessionSummary) []SessionSummary {
	var pending []SessionSummary
	for _, summary := range summaries {
		if summary.Session.IsWaiting() {
			pending = append(pending, summary)
		}
	}
	slices.SortStableFunc(pending, ComparePendingSessions)
	return pending
}

// ComparePendingSessions returns a negative number if the pending session a
// starts before b. A session whose last start failed comes after all others. The
// one with the oldest failure comes first among them. Then a higher effective
// priority comes first. Then an older ticket comes first. A removed session has
// the place that it gets after a restore.
func ComparePendingSessions(a, b SessionSummary) int {
	return cmp.Or(
		a.Session.StartFailedAt.Compare(b.Session.StartFailedAt),
		ComparePriorities(b.EffectivePriority(), a.EffectivePriority()),
		a.waitingSince().Compare(b.waitingSince()),
	)
}

func (s SessionSummary) waitingSince() time.Time {
	if s.TicketCreatedAt.IsZero() {
		return s.Session.StateSince
	}
	return s.TicketCreatedAt
}

// TicketSummary is a ticket with the number of its sessions and the time
// of the last change of their states. Both leave out the removed sessions. The
// time is zero without a session.
type TicketSummary struct {
	Ticket       Ticket
	SessionCount int
	LastActivity time.Time
	// RemovedSessionCount counts the sessions that SessionCount leaves out.
	RemovedSessionCount int
}

// ActivityAt returns the time of the last change of the states of the sessions.
// For a ticket that has at most removed sessions it returns the last activity of
// the ticket. It returns the zero time if that is not known.
func (s TicketSummary) ActivityAt() time.Time {
	if s.SessionCount == 0 {
		return s.Ticket.ActivityAt
	}
	return s.LastActivity
}

// WorkDirUse is a work directory of the sessions of one ticket and the
// time of the last change of their states. The removed sessions do not count.
// TicketID is NoTicket for free sessions.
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

// CountAttention counts the sessions that need the user. It leaves out the
// parked and the excluded sessions.
func CountAttention(sessions []Session, excluded ...SessionID) AttentionCounts {
	var counts AttentionCounts
	for _, session := range sessions {
		if session.IsParked() || slices.Contains(excluded, session.ID) {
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
