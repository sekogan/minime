package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrInvalidEvent is the error for an event that the model cannot apply.
var ErrInvalidEvent = errors.New("invalid event")

// SessionChanges holds the new value of each object that one event or one
// stop changes. An empty field changes nothing. The references between the
// objects are valid only after the whole change.
type SessionChanges struct {
	// Ticket is new or updates the ticket with the same ID by
	// Ticket.Update. So its ActivityAt counts only for a new ticket.
	Ticket *Ticket
	// Sessions are new or replace the sessions with the same ID.
	Sessions []Session
	// Instances replace the instances with the same ID.
	Instances []Instance
	// TranscriptTails replace the transcript tails of these sessions. An
	// empty tail does so too.
	TranscriptTails map[SessionID][]TranscriptMessage
	// RemovedSessionID names a session that Claude Code cannot resume.
	RemovedSessionID SessionID
	// RemovedInstanceID names an instance whose window is gone.
	RemovedInstanceID InstanceID
}

// ApplyEvent returns the changes by one event from the log of the instance.
// sessions must hold all sessions of the instance. An event can name a session
// that another instance took away by "/resume". It then changes no session. A
// TicketLinkedEvent, a TicketUnlinkedEvent and a PrioritySetEvent must change a
// session. Otherwise the error wraps ErrInvalidEvent and ErrForeignSession. An
// event with a state gives a stopped session back to an instance without a
// session. A TicketSyncedEvent changes its ticket for any session, also for one
// that the model does not know. An event that the model cannot apply is an
// error that wraps ErrInvalidEvent. So is an event whose ticket has a time that
// ValidateReportedTime rejects. So is a TicketLinkedEvent that would link a
// session to an unknown ticket. So is a SessionRequestedEvent. So is a
// GoToSessionRequestedEvent.
//
// A start can name a session that an instance with sessions does not hold.
// Its source must then be "clear", "resume" or "fork". Any other source is an
// error that wraps ErrInvalidEvent and ErrUnknownStartSource. A new start by
// "clear" of a known session wraps ErrInvalidEvent and ErrAlreadyExists.
//
// Such a start stops the foreground session of the instance. If Previous has
// the ID of this session, the session also gets the name in Previous. It is
// removed instead if Previous says that it has no transcript.
//
// A session that is new to the model gets the directory of the foreground
// session. Only a start by "fork" also gives it the ticket and the priority.
// Without a foreground session the values come from the session with the
// lowest ID.
//
// sessionByID, instanceByID and ticketByID must return an error that wraps
// ErrNotFound for an unknown ID. ApplyEvent returns any other error of them
// as it is.
func ApplyEvent(
	instance Instance,
	sessions []Session,
	event SessionEvent,
	sessionByID func(SessionID) (Session, error),
	instanceByID func(InstanceID) (Instance, error),
	ticketByID func(TicketID) (Ticket, error),
	now time.Time,
) (SessionChanges, error) {
	err := checkEvent(event, now)
	if err != nil {
		return SessionChanges{}, err
	}
	changes, err := changeSessions(instance, sessions, event, sessionByID, instanceByID)
	if err != nil {
		return SessionChanges{}, err
	}
	if IsForOwnSession(event) && len(changes.Sessions) == 0 {
		return SessionChanges{}, foreignSession(event.header().SessionID)
	}
	switch typed := event.(type) {
	case TicketSyncedEvent:
		ticket := typed.Ticket
		ticket.ActivityAt = now
		changes.Ticket = &ticket
	case TicketLinkedEvent:
		err = checkTicketIsKnown(typed.TicketID, ticketByID)
		if err != nil {
			return SessionChanges{}, err
		}
	}
	return changes, nil
}

func checkTicketIsKnown(ticketID TicketID, ticketByID func(TicketID) (Ticket, error)) error {
	_, err := ticketByID(ticketID)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%w: link to ticket %q: %w", ErrInvalidEvent, ticketID, err)
	}
	return err
}

func changeSessions(
	instance Instance,
	sessions []Session,
	event SessionEvent,
	sessionByID func(SessionID) (Session, error),
	instanceByID func(InstanceID) (Instance, error),
) (SessionChanges, error) {
	session, found := findSession(sessions, event.header().SessionID)
	if found {
		return changeSession(instance, session, event), nil
	}
	if len(sessions) == 0 {
		session, found, err := findStoppedSession(event.header().SessionID, sessionByID)
		if err != nil || !found {
			return SessionChanges{}, err
		}
		if event.header().State == "" {
			return changeSession(instance, session, event), nil
		}
		session.attach(instance.ID)
		changes := changeSession(instance, session, event)
		changes.setForeground(instance, session.ID)
		return changes, nil
	}
	start, ok := event.(SessionStartedEvent)
	if !ok {
		return SessionChanges{}, nil
	}
	return switchSession(instance, sessions, start, sessionByID, instanceByID)
}

// ReturnLastSession returns the changes that give an instance without a
// session its last session back. events must hold all events of its log,
// also the ones that ApplyEvent rejected. sessions must hold all sessions of
// the instance.
//
// The last event with a state names the session and its state. No session
// comes back if a session ended after this event. StateSince is the time
// when the state began. The state begins anew when the user leaves the
// session and enters it again. sessionByID is the same as in ApplyEvent.
func ReturnLastSession(
	instance Instance,
	sessions []Session,
	events []SessionEvent,
	sessionByID func(SessionID) (Session, error),
) (SessionChanges, error) {
	last := lastStateOrEnd(events)
	if last < 0 || events[last].header().State == "" || len(sessions) > 0 {
		return SessionChanges{}, nil
	}
	session, found, err := findStoppedSession(events[last].header().SessionID, sessionByID)
	if err != nil || !found {
		return SessionChanges{}, err
	}
	session.attach(instance.ID)
	for _, event := range events[:last+1] {
		_, isStart := event.(SessionStartedEvent)
		_, isEnd := event.(SessionEndedEvent)
		isOwn := event.header().SessionID == session.ID
		switch {
		case isOwn && isEnd, !isOwn && isStart:
			session.setState(StateStopped, event.header().Time)
		case isOwn:
			session.applyState(event)
		}
	}
	changes := SessionChanges{Sessions: []Session{session}}
	changes.setForeground(instance, session.ID)
	return changes, nil
}

func lastStateOrEnd(events []SessionEvent) int {
	for i, event := range slices.Backward(events) {
		if _, isEnd := event.(SessionEndedEvent); isEnd || event.header().State != "" {
			return i
		}
	}
	return -1
}

// StopInstance returns the changes when the window of the instance is
// gone. sessions must hold all sessions of the instance. events must hold
// all events of its log. It is empty if the log cannot be read. Only a
// working session then counts as stopped during a turn.
func StopInstance(instance Instance, sessions []Session, events []SessionEvent, now time.Time) SessionChanges {
	changes := SessionChanges{RemovedInstanceID: instance.ID}
	for _, session := range sessions {
		wasInTurn := isInTurn(session, events)
		session.stop(now)
		session.HasStoppedDuringTurn = wasInTurn
		changes.Sessions = append(changes.Sessions, session)
	}
	return changes
}

// FailStart returns the changes when the first instance of a pending session
// is gone and its program never started. The session waits again and keeps its
// data. sessions must hold all sessions of the instance.
func FailStart(instance Instance, sessions []Session, now time.Time) SessionChanges {
	changes := SessionChanges{RemovedInstanceID: instance.ID}
	for _, session := range sessions {
		session.InstanceID = ""
		session.StartFailedAt = now
		session.setState(StatePending, now)
		changes.Sessions = append(changes.Sessions, session)
	}
	return changes
}

// HasReported reports whether an event has a state. Claude Code then runs in
// the instance.
func HasReported(events []SessionEvent) bool {
	return slices.ContainsFunc(events, func(event SessionEvent) bool { return event.header().State != "" })
}

func isInTurn(session Session, events []SessionEvent) bool {
	for _, event := range slices.Backward(events) {
		header := event.header()
		if header.SessionID == session.ID && header.State != "" {
			return header.IsInTurn
		}
	}
	return session.State == StateWorking
}

func checkEvent(event SessionEvent, now time.Time) error {
	if event == nil {
		return fmt.Errorf("%w: no event", ErrInvalidEvent)
	}
	if event.header().SessionID == "" {
		return fmt.Errorf("%w: %w: session ID", ErrInvalidEvent, ErrMissingInput)
	}
	state := event.header().State
	switch {
	case !needsState(event) && state != "":
		return fmt.Errorf("%w: a state in %T", ErrInvalidEvent, event)
	case needsState(event) && !slices.Contains(LiveStates, state):
		return fmt.Errorf("%w: state %q in %T", ErrInvalidEvent, state, event)
	}
	switch typed := event.(type) {
	case SessionStartedEvent, PromptSubmittedEvent, StateChangedEvent, TurnEndedEvent, TicketUnlinkedEvent, SessionEndedEvent:
		return nil
	case TicketLinkedEvent:
		if typed.TicketID == NoTicket {
			return fmt.Errorf("%w: %w", ErrInvalidEvent, &FieldError{FieldTicketID, ProblemMissing, fmt.Errorf("%w: ticket ID", ErrMissingInput)})
		}
		return nil
	case TicketSyncedEvent:
		return checkSyncedTicket(typed.Ticket, now)
	case PrioritySetEvent:
		if typed.Priority == NoPriority {
			return fmt.Errorf("%w: %w", ErrInvalidEvent, &FieldError{FieldPriority, ProblemMissing, fmt.Errorf("%w: priority", ErrMissingInput)})
		}
		if err := typed.Priority.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidEvent, err)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown type %T", ErrInvalidEvent, event)
	}
}

func needsState(event SessionEvent) bool {
	switch event.(type) {
	case SessionStartedEvent, PromptSubmittedEvent, StateChangedEvent, TurnEndedEvent:
		return true
	default:
		return false
	}
}

func checkSyncedTicket(ticket Ticket, now time.Time) error {
	err := ticket.ValidateComplete()
	if err == nil {
		err = ticket.validateTimes(now)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidEvent, err)
	}
	return nil
}

func changeSession(instance Instance, session Session, event SessionEvent) SessionChanges {
	var changes SessionChanges
	session.applyState(event)
	switch typed := event.(type) {
	case SessionStartedEvent:
		session.setNameIfSet(typed.SessionName)
	case PromptSubmittedEvent:
		session.setNameIfSet(typed.SessionName)
		if session.PromptHead == "" && !isClaudeCodePrompt(typed.PromptHead) {
			session.PromptHead = typed.PromptHead
		}
	case TurnEndedEvent:
		changes.TranscriptTails = map[SessionID][]TranscriptMessage{session.ID: slices.Clone(typed.TranscriptTail)}
	case TicketLinkedEvent:
		session.TicketID = typed.TicketID
	case TicketUnlinkedEvent:
		session.TicketID = NoTicket
	case PrioritySetEvent:
		session.Priority = typed.Priority
	case SessionEndedEvent:
		if instance.ForegroundSessionID == session.ID {
			changes.setForeground(instance, "")
		}
		if typed.HasNoTranscript {
			changes.RemovedSessionID = session.ID
			return changes
		}
		session.setNameIfSet(typed.SessionName)
		session.stop(typed.Time)
	}
	changes.Sessions = []Session{session}
	return changes
}

// findStoppedSession finds a session that no instance runs. It can be a
// pending session too.
func findStoppedSession(sessionID SessionID, sessionByID func(SessionID) (Session, error)) (Session, bool, error) {
	session, err := sessionByID(sessionID)
	if errors.Is(err, ErrNotFound) {
		return Session{}, false, nil
	}
	if err != nil || session.IsLive() {
		return Session{}, false, err
	}
	return session, true, nil
}

// applyState changes nothing if the event has no state. A start that changes
// the state also marks the session as seen.
func (s *Session) applyState(event SessionEvent) {
	header := event.header()
	if header.State == "" || header.State == s.State {
		return
	}
	s.setState(header.State, header.Time)
	if _, isStart := event.(SessionStartedEvent); isStart {
		s.MarkSeen(header.Time)
	}
}

func switchSession(
	instance Instance,
	sessions []Session,
	event SessionStartedEvent,
	sessionByID func(SessionID) (Session, error),
	instanceByID func(InstanceID) (Instance, error),
) (SessionChanges, error) {
	switch event.Source {
	case StartSourceClear, StartSourceResume, StartSourceFork:
	default:
		return SessionChanges{}, fmt.Errorf("%w: session %q: %w %q", ErrInvalidEvent, event.SessionID, ErrUnknownStartSource, event.Source)
	}
	next, err := sessionByID(event.SessionID)
	isNew := errors.Is(err, ErrNotFound)
	if err != nil && !isNew {
		return SessionChanges{}, err
	}
	if event.Source == StartSourceClear && !isNew {
		return SessionChanges{}, fmt.Errorf("%w: session %q started by \"/clear\": %w", ErrInvalidEvent, event.SessionID, ErrAlreadyExists)
	}
	var changes SessionChanges
	previous, hasForeground := findSession(sessions, instance.ForegroundSessionID)
	if !hasForeground {
		previous = slices.MinFunc(sessions, func(a, b Session) int {
			return strings.Compare(string(a.ID), string(b.ID))
		})
	}
	if isNew {
		next = Session{ID: event.SessionID, WorkDir: previous.WorkDir}
		if event.Source == StartSourceFork {
			next.TicketID = previous.TicketID
			next.Priority = previous.Priority
		}
	}
	if next.IsLive() {
		left, err := instanceByID(next.InstanceID)
		if err != nil {
			return SessionChanges{}, err
		}
		if left.ForegroundSessionID == next.ID {
			changes.setForeground(left, "")
		}
	}
	next.attach(instance.ID)
	next.MarkSeen(event.Time)
	next.setNameIfSet(event.SessionName)
	next.setState(initialState(), event.Time)
	next.applyState(event)
	changes.setForeground(instance, next.ID)
	changes.Sessions = []Session{next}
	if !hasForeground {
		return changes, nil
	}
	if event.Previous.ID == previous.ID {
		if event.Previous.HasNoTranscript {
			changes.RemovedSessionID = previous.ID
			return changes, nil
		}
		previous.setNameIfSet(event.Previous.Name)
	}
	previous.stop(event.Time)
	changes.Sessions = append(changes.Sessions, previous)
	return changes, nil
}

func (c *SessionChanges) setForeground(instance Instance, sessionID SessionID) {
	instance.ForegroundSessionID = sessionID
	c.Instances = append(c.Instances, instance)
}

func findSession(sessions []Session, sessionID SessionID) (Session, bool) {
	index := slices.IndexFunc(sessions, func(session Session) bool { return session.ID == sessionID })
	if index < 0 {
		return Session{}, false
	}
	return sessions[index], true
}

var claudeCodePromptPrefixes = []string{"<task-notification>", "<agent-message from="}

func isClaudeCodePrompt(prompt string) bool {
	for _, prefix := range claudeCodePromptPrefixes {
		if strings.HasPrefix(prompt, prefix) {
			return true
		}
	}
	return false
}
