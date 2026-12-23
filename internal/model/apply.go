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
// event changes only the foreground session of the instance. A start by
// "/clear" or "/resume" makes another session the foreground session. An
// event from an unknown instance changes nothing. An event about another
// session changes nothing too. Both happen after "/resume" in
// another instance took the session away. A tie replaces the stored data
// of its ticket. An end without a transcript removes the session, because
// Claude Code cannot resume it. An end of a turn replaces the transcript
// tail of the session. ChangedTranscriptTails returns it. A closed dialog
// gives the session back the state it had before the dialog. It changes
// nothing if another event changed the state in between.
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
	switch typed := event.(type) {
	case SessionStartedEvent:
		return m.applySessionStarted(instanceID, typed)
	case WorkStartedEvent:
		m.changeCurrentSession(instanceID, header, func(session *Session) {
			session.setNameIfSet(typed.SessionName)
			if session.PromptHead == "" && !isClaudeCodePrompt(typed.PromptHead) {
				session.PromptHead = typed.PromptHead
			}
			session.setState(StateWorking, typed.Time)
		})
	case DialogOpenedEvent:
		m.changeCurrentSession(instanceID, header, func(session *Session) {
			session.openDialog(typed.Time)
		})
	case DialogClosedEvent:
		m.changeCurrentSession(instanceID, header, func(session *Session) {
			session.closeDialog(typed.Time)
		})
	case TurnEndedEvent:
		m.changeCurrentSession(instanceID, header, func(session *Session) {
			session.setState(stateAtEndOfTurn(typed), typed.Time)
			m.changedTails[session.ID] = slices.Clone(typed.TranscriptTail)
		})
	case TicketTiedEvent:
		return m.applyTicketTied(instanceID, typed)
	case TicketUntiedEvent:
		m.changeCurrentSession(instanceID, header, func(session *Session) {
			session.TicketID = NoTicket
		})
	case PrioritySetEvent:
		if err := typed.Priority.Validate(); err != nil || typed.Priority == NoPriority {
			return fmt.Errorf("%w: unknown priority %q", ErrInvalidEvent, typed.Priority)
		}
		m.changeCurrentSession(instanceID, header, func(session *Session) {
			session.Priority = typed.Priority
		})
	case SessionEndedEvent:
		current, found := m.currentSession(instanceID, header)
		if !found {
			return nil
		}
		if typed.HasNoTranscript {
			delete(m.sessions, current.ID)
			m.changedTails[current.ID] = nil
		} else {
			current.setNameIfSet(typed.SessionName)
			current.stop(typed.Time)
			m.sessions[current.ID] = current
		}
		m.syncInstances()
	default:
		return fmt.Errorf("%w: unknown type %T", ErrInvalidEvent, event)
	}
	return nil
}

func (m *Model) changeCurrentSession(instanceID InstanceID, header EventHeader, change func(*Session)) {
	current, found := m.currentSession(instanceID, header)
	if !found {
		return
	}
	change(&current)
	m.sessions[current.ID] = current
}

func (m *Model) currentSession(instanceID InstanceID, header EventHeader) (Session, bool) {
	current, found := m.ForegroundSession(instanceID)
	return current, found && current.ID == header.SessionID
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
	current, found := m.ForegroundSession(instanceID)
	if !found || current.ID != event.SessionID {
		return nil
	}
	if err := m.AddTicket(event.Ticket); err != nil {
		return err
	}
	current.TicketID = event.Ticket.ID
	m.sessions[current.ID] = current
	return nil
}

func (m *Model) applySessionStarted(instanceID InstanceID, event SessionStartedEvent) error {
	current, found := m.ForegroundSession(instanceID)
	if !found {
		return nil
	}
	if current.ID == event.SessionID {
		current.setNameIfSet(event.SessionName)
		m.sessions[current.ID] = current
		return nil
	}
	next, ok := m.sessions[event.SessionID]
	switch event.Source {
	case StartSourceClear:
		if ok {
			return fmt.Errorf("%w: %q started by \"/clear\" is not new", ErrSessionExists, event.SessionID)
		}
		next = Session{ID: event.SessionID, TicketID: current.TicketID, WorkDir: current.WorkDir, Priority: current.Priority}
	case StartSourceResume:
		if !ok {
			next = Session{ID: event.SessionID, TicketID: NoTicket, WorkDir: current.WorkDir}
		}
	default:
		// TODO(design): a start with a source other than "clear" or "resume" that names another session. It changes nothing for now.
		return nil
	}
	next.attach(instanceID)
	if event.Time.After(next.LastSeenAt) {
		next.LastSeenAt = event.Time
	}
	next.setNameIfSet(event.SessionName)
	next.setState(initialState(), event.Time)
	current.stop(event.Time)
	m.sessions[current.ID] = current
	m.sessions[next.ID] = next
	instance := m.instances[instanceID]
	instance.ForegroundSessionID = next.ID
	m.instances[instanceID] = instance
	m.syncInstances()
	return nil
}

func (s *Session) setNameIfSet(name string) {
	if name != "" {
		s.Name = name
	}
}
