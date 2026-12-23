package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// ErrInvalidEvent is the error for an event that the model cannot apply.
var ErrInvalidEvent = errors.New("invalid event")

// Apply changes the model by one event from the log of this instance. An
// event changes only the session that it names. A start by "/clear",
// "/resume" or "/branch" stops the foreground session and puts another
// session in its place. The source of a start by "/branch" is "fork". A
// new session after "/clear" or "/branch" gets the ticket, the directory
// and the priority of the stopped one. After "/resume" or "/branch" a
// session that the model already holds keeps its own data. The other
// sessions of the instance stay. If the instance has no foreground
// session, no session stops. An event about a session outside the
// instance changes nothing, except such a start. This happens after
// "/resume" in another instance took the session away. An event from an
// unknown instance changes nothing too.
//
// An instance without a session gets a stopped session back when it
// reports an event of it. The session becomes its foreground session and
// the event applies. Any other start in such an instance changes nothing.
// The model then knows no directory for a new session.
//
// A tie replaces the stored data of its ticket. An end without a
// transcript removes the session, because Claude Code cannot resume it. An
// end of a turn replaces the transcript tail of the session.
// ChangedTranscriptTails returns it. A closed dialog gives the session back
// the state it had before the dialog. It changes nothing if another event
// changed the state in between.
func (m *Model) Apply(instanceID InstanceID, event SessionEvent) error {
	if instanceID == "" {
		return fmt.Errorf("%w: instance ID", ErrMissingInput)
	}
	if event == nil {
		return fmt.Errorf("%w: no event", ErrInvalidEvent)
	}
	header := event.header()
	if header.SessionID == "" {
		return fmt.Errorf("%w: session ID", ErrMissingInput)
	}
	m.returnSession(instanceID, event)
	switch typed := event.(type) {
	case SessionStartedEvent:
		return m.applySessionStarted(instanceID, typed)
	case WorkStartedEvent:
		m.changeSession(instanceID, header, func(session *Session) {
			session.setNameIfSet(typed.SessionName)
			if session.PromptHead == "" && !isClaudeCodePrompt(typed.PromptHead) {
				session.PromptHead = typed.PromptHead
			}
			session.applyState(typed)
		})
	case DialogOpenedEvent, DialogClosedEvent:
		m.changeSession(instanceID, header, func(session *Session) {
			session.applyState(event)
		})
	case TurnEndedEvent:
		m.changeSession(instanceID, header, func(session *Session) {
			session.applyState(typed)
			m.changedTails[session.ID] = slices.Clone(typed.TranscriptTail)
		})
	case TicketTiedEvent:
		return m.applyTicketTied(instanceID, typed)
	case TicketUntiedEvent:
		m.changeSession(instanceID, header, func(session *Session) {
			session.TicketID = NoTicket
		})
	case PrioritySetEvent:
		if err := typed.Priority.Validate(); err != nil || typed.Priority == NoPriority {
			return fmt.Errorf("%w: unknown priority %q", ErrInvalidEvent, typed.Priority)
		}
		m.changeSession(instanceID, header, func(session *Session) {
			session.Priority = typed.Priority
		})
	case SessionEndedEvent:
		session, found := m.sessionInInstance(header.SessionID, instanceID)
		if !found {
			return nil
		}
		if typed.HasNoTranscript {
			delete(m.sessions, session.ID)
			m.changedTails[session.ID] = nil
		} else {
			session.setNameIfSet(typed.SessionName)
			session.stop(typed.Time)
			m.sessions[session.ID] = session
		}
		m.clearLeftForegrounds()
	default:
		return fmt.Errorf("%w: unknown type %T", ErrInvalidEvent, event)
	}
	return nil
}

// ReturnLastSession gives the session of the last applied event back to an
// instance without a session. It changes nothing if the event is an end or
// if the session is not stopped. The session gets the state that the event
// tells and the time of the event. So an answer that the user has not seen
// is unread. ReturnLastSession does not apply the event again.
func (m *Model) ReturnLastSession(instanceID InstanceID, last SessionEvent) {
	if _, isEnd := last.(SessionEndedEvent); !isEnd {
		m.returnSession(instanceID, last)
	}
}

// returnSession gives the stopped session of the event back to an instance
// without a session. The session gets the state that the event tells. A
// session that reports a tie or a priority is in a turn.
func (m *Model) returnSession(instanceID InstanceID, event SessionEvent) {
	header := event.header()
	instance, ok := m.instances[instanceID]
	session, found := m.sessions[header.SessionID]
	if !ok || !found || session.IsLive() || len(m.sessionsByInstance(instanceID)) > 0 {
		return
	}
	session.attach(instanceID)
	session.setState(StateWorking, header.Time)
	if _, isStart := event.(SessionStartedEvent); isStart {
		session.setState(initialState(), header.Time)
		session.markSeen(header.Time)
	}
	session.applyState(event)
	m.sessions[session.ID] = session
	instance.ForegroundSessionID = session.ID
	m.instances[instanceID] = instance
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

func (m *Model) changeSession(instanceID InstanceID, header EventHeader, change func(*Session)) {
	session, found := m.sessionInInstance(header.SessionID, instanceID)
	if !found {
		return
	}
	change(&session)
	m.sessions[session.ID] = session
}

func (m *Model) sessionInInstance(id SessionID, instanceID InstanceID) (Session, bool) {
	session, ok := m.sessions[id]
	return session, ok && session.InstanceID == instanceID
}

func (m *Model) sessionsByInstance(id InstanceID) []Session {
	return m.sessionsWhere(func(s Session) bool { return s.InstanceID == id })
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

func (m *Model) applyTicketTied(instanceID InstanceID, event TicketTiedEvent) error {
	if event.Ticket.ID == NoTicket {
		return fmt.Errorf("%w: ticket ID", ErrMissingInput)
	}
	session, found := m.sessionInInstance(event.SessionID, instanceID)
	if !found {
		return nil
	}
	if err := m.AddTicket(event.Ticket); err != nil {
		return err
	}
	session.TicketID = event.Ticket.ID
	m.sessions[session.ID] = session
	return nil
}

func (m *Model) applySessionStarted(instanceID InstanceID, event SessionStartedEvent) error {
	session, found := m.sessionInInstance(event.SessionID, instanceID)
	if found {
		session.setNameIfSet(event.SessionName)
		m.sessions[session.ID] = session
		return nil
	}
	others := m.sessionsByInstance(instanceID)
	if len(others) == 0 {
		return nil
	}
	previous, hasForeground := m.ForegroundSession(instanceID)
	if !hasForeground {
		previous = others[0]
	}
	successor := Session{ID: event.SessionID, TicketID: previous.TicketID, WorkDir: previous.WorkDir, Priority: previous.Priority}
	next, ok := m.sessions[event.SessionID]
	switch event.Source {
	case StartSourceClear:
		if ok {
			return fmt.Errorf("%w: %q started by \"/clear\" is not new", ErrSessionExists, event.SessionID)
		}
		next = successor
	case StartSourceFork:
		if !ok {
			next = successor
		}
	case StartSourceResume:
		if !ok {
			next = Session{ID: event.SessionID, TicketID: NoTicket, WorkDir: previous.WorkDir}
		}
	default:
		// TODO(design): a start with a source other than "clear", "resume" or "fork" that names another session. It changes nothing for now.
		return nil
	}
	next.attach(instanceID)
	next.markSeen(event.Time)
	next.setNameIfSet(event.SessionName)
	next.setState(initialState(), event.Time)
	if hasForeground {
		previous.stop(event.Time)
		m.sessions[previous.ID] = previous
	}
	m.sessions[next.ID] = next
	instance := m.instances[instanceID]
	instance.ForegroundSessionID = next.ID
	m.instances[instanceID] = instance
	m.clearLeftForegrounds()
	return nil
}

func (s *Session) setNameIfSet(name string) {
	if name != "" {
		s.Name = name
	}
}
