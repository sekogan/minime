package model

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
)

// ErrInvalidEvent is the error for an event that the model cannot apply.
var ErrInvalidEvent = errors.New("invalid event")

// SessionChanges is what one event or one stop changes. It holds the new
// value of each object that changes. An empty field changes nothing. All
// fields belong together. The references between the objects are valid only
// after the whole change.
type SessionChanges struct {
	// Ticket is new or replaces the ticket with the same ID.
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

// ApplyEvent returns the changes by one event from the log of the
// instance. sessions are all sessions of the instance.
//
// An event changes only the session that it names. A start by "/clear",
// "/resume" or "/branch" stops the foreground session and puts another
// session in its place. The source of a start by "/branch" is "fork". A new
// session after "/clear" or "/branch" gets the ticket, the directory and
// the priority of the stopped one. After "/resume" or "/branch" a session
// that is already stored keeps its own data. The other sessions of the
// instance stay. If the instance has no foreground session, no session
// stops. An event about a session outside the instance changes nothing,
// except such a start. This happens after "/resume" in another instance
// took the session away.
//
// An instance without a session gets a stopped session back when it
// reports an event of it. The session becomes its foreground session and
// the event applies. Any other start in such an instance changes nothing.
// No stored session then tells the directory for a new session.
//
// A tie replaces the stored data of its ticket. An end without a
// transcript removes the session, because Claude Code cannot resume it. An
// end of a turn replaces the transcript tail of the session. A closed
// dialog gives the session back the state it had before the dialog. It
// changes nothing if another event changed the state in between.
//
// ApplyEvent calls sessionByID for a session that is not in the instance.
// It calls instanceByID for the instance that such a session leaves. Both
// return an error that wraps ErrNotFound for an unknown ID.
func ApplyEvent(
	instance Instance,
	sessions []Session,
	event SessionEvent,
	sessionByID func(SessionID) (Session, error),
	instanceByID func(InstanceID) (Instance, error),
) (SessionChanges, error) {
	err := checkEvent(event)
	if err != nil {
		return SessionChanges{}, err
	}
	session, found := findSession(sessions, event.header().SessionID)
	if found {
		return changeSession(instance, session, event), nil
	}
	if len(sessions) == 0 {
		session, found, err := returningSession(instance.ID, event, sessionByID)
		if err != nil || !found {
			return SessionChanges{}, err
		}
		changes := changeSession(instance, session, event)
		if _, isEnd := event.(SessionEndedEvent); !isEnd {
			changes.setForeground(instance, session.ID)
		}
		return changes, nil
	}
	start, ok := event.(SessionStartedEvent)
	if !ok {
		return SessionChanges{}, nil
	}
	return switchSession(instance, sessions, start, sessionByID, instanceByID)
}

// ReturnLastSession returns the changes that give the session of the last
// applied event back to an instance without a session. sessions are all
// sessions of the instance. Nothing changes if the event is an end or if
// the session is not stopped.
//
// The session gets the state that the event tells and the time of the
// event. So an answer that the user has not seen is unread. The event does
// not apply again. ReturnLastSession calls sessionByID as ApplyEvent does.
func ReturnLastSession(
	instance Instance,
	sessions []Session,
	last SessionEvent,
	sessionByID func(SessionID) (Session, error),
) (SessionChanges, error) {
	_, isEnd := last.(SessionEndedEvent)
	if isEnd || len(sessions) > 0 {
		return SessionChanges{}, nil
	}
	session, found, err := returningSession(instance.ID, last, sessionByID)
	if err != nil || !found {
		return SessionChanges{}, err
	}
	session.applyState(last)
	changes := SessionChanges{Sessions: []Session{session}}
	changes.setForeground(instance, session.ID)
	return changes, nil
}

// StopInstance returns the changes when the window of the instance is
// gone. All its sessions stop. A session that was working records that it
// stopped during a turn.
func StopInstance(instance Instance, sessions []Session, now time.Time) SessionChanges {
	changes := SessionChanges{RemovedInstanceID: instance.ID}
	for _, session := range sessions {
		wasWorking := session.State == StateWorking
		session.stop(now)
		session.HasStoppedDuringTurn = wasWorking
		changes.Sessions = append(changes.Sessions, session)
	}
	return changes
}

func checkEvent(event SessionEvent) error {
	if event == nil {
		return fmt.Errorf("%w: no event", ErrInvalidEvent)
	}
	if event.header().SessionID == "" {
		return fmt.Errorf("%w: session ID", ErrMissingInput)
	}
	switch typed := event.(type) {
	case SessionStartedEvent, WorkStartedEvent, DialogOpenedEvent, DialogClosedEvent, TurnEndedEvent, TicketUntiedEvent, SessionEndedEvent:
		return nil
	case TicketTiedEvent:
		return typed.Ticket.Validate()
	case PrioritySetEvent:
		if err := typed.Priority.Validate(); err != nil || typed.Priority == NoPriority {
			return fmt.Errorf("%w: unknown priority %q", ErrInvalidEvent, typed.Priority)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown type %T", ErrInvalidEvent, event)
	}
}

func changeSession(instance Instance, session Session, event SessionEvent) SessionChanges {
	var changes SessionChanges
	session.applyState(event)
	switch typed := event.(type) {
	case SessionStartedEvent:
		session.setNameIfSet(typed.SessionName)
	case WorkStartedEvent:
		session.setNameIfSet(typed.SessionName)
		if session.PromptHead == "" && !isClaudeCodePrompt(typed.PromptHead) {
			session.PromptHead = typed.PromptHead
		}
	case TurnEndedEvent:
		changes.TranscriptTails = map[SessionID][]TranscriptMessage{session.ID: slices.Clone(typed.TranscriptTail)}
	case TicketTiedEvent:
		session.TicketID = typed.Ticket.ID
		changes.Ticket = &typed.Ticket
	case TicketUntiedEvent:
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

// returningSession returns the stopped session that the event names. The
// session runs in the instance again. It has the state before the event. A
// session that reports a tie or a priority is in a turn.
func returningSession(instanceID InstanceID, event SessionEvent, sessionByID func(SessionID) (Session, error)) (Session, bool, error) {
	header := event.header()
	session, err := sessionByID(header.SessionID)
	if errors.Is(err, ErrNotFound) {
		return Session{}, false, nil
	}
	if err != nil || session.IsLive() {
		return Session{}, false, err
	}
	session.attach(instanceID)
	session.setState(StateWorking, header.Time)
	if _, isStart := event.(SessionStartedEvent); isStart {
		session.setState(initialState(), header.Time)
		session.MarkSeen(header.Time)
	}
	return session, true, nil
}

func (s *Session) applyState(event SessionEvent) {
	switch typed := event.(type) {
	case WorkStartedEvent:
		s.setState(StateWorking, typed.Time)
	case DialogOpenedEvent:
		s.openDialog(typed.Time)
	case DialogClosedEvent:
		s.closeDialog(typed.Time)
	case TurnEndedEvent:
		s.setState(stateAtEndOfTurn(typed), typed.Time)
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
		// TODO(design): a start with a source other than "clear", "resume" or "fork" that names another session. It changes nothing for now.
		return SessionChanges{}, nil
	}
	next, err := sessionByID(event.SessionID)
	isNew := errors.Is(err, ErrNotFound)
	if err != nil && !isNew {
		return SessionChanges{}, err
	}
	if event.Source == StartSourceClear && !isNew {
		return SessionChanges{}, fmt.Errorf("session %q started by \"/clear\": %w", event.SessionID, ErrAlreadyExists)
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
		if event.Source != StartSourceResume {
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
	changes.setForeground(instance, next.ID)
	changes.Sessions = []Session{next}
	if hasForeground {
		previous.stop(event.Time)
		changes.Sessions = append(changes.Sessions, previous)
	}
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

func stateAtEndOfTurn(event TurnEndedEvent) SessionState {
	if strings.HasSuffix(strings.TrimRightFunc(event.ResponseTail, unicode.IsSpace), "?") {
		return StateAsking
	}
	if event.IsWaiting {
		return StateWaiting
	}
	return StateReady
}

// Apply changes the model by one event from the log of this instance.
// ApplyEvent says what an event changes. An event from an unknown instance
// changes nothing.
func (m *Model) Apply(instanceID InstanceID, event SessionEvent) error {
	if instanceID == "" {
		return fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	instance, ok := m.instances[instanceID]
	if !ok {
		return checkEvent(event)
	}
	changes, err := ApplyEvent(instance, m.sessionsByInstance(instanceID), event, m.sessionByID, m.instanceByID)
	if err != nil {
		return err
	}
	m.keep(changes)
	return nil
}

// ReturnLastSession gives the session of the last applied event back to an
// instance without a session. The function ReturnLastSession says when.
func (m *Model) ReturnLastSession(instanceID InstanceID, last SessionEvent) error {
	instance, ok := m.instances[instanceID]
	if !ok {
		return nil
	}
	changes, err := ReturnLastSession(instance, m.sessionsByInstance(instanceID), last, m.sessionByID)
	if err != nil {
		return err
	}
	m.keep(changes)
	return nil
}

func (m *Model) keep(changes SessionChanges) {
	if changes.Ticket != nil {
		m.tickets[changes.Ticket.ID] = *changes.Ticket
	}
	for _, session := range changes.Sessions {
		m.sessions[session.ID] = session
	}
	for _, instance := range changes.Instances {
		m.instances[instance.ID] = instance
	}
	maps.Copy(m.changedTails, changes.TranscriptTails)
	if changes.RemovedSessionID != "" {
		delete(m.sessions, changes.RemovedSessionID)
		m.changedTails[changes.RemovedSessionID] = nil
	}
	delete(m.instances, changes.RemovedInstanceID)
}

func (m *Model) sessionByID(id SessionID) (Session, error) {
	session, ok := m.sessions[id]
	if !ok {
		return Session{}, fmt.Errorf("session %q: %w", id, ErrNotFound)
	}
	return session, nil
}

func (m *Model) instanceByID(id InstanceID) (Instance, error) {
	instance, ok := m.instances[id]
	if !ok {
		return Instance{}, fmt.Errorf("instance %q: %w", id, ErrNotFound)
	}
	return instance, nil
}

func (m *Model) sessionsByInstance(id InstanceID) []Session {
	return m.sessionsWhere(func(s Session) bool { return s.InstanceID == id })
}
