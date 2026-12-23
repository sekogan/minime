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
// event changes only the session that the instance holds. A start by
// "/clear" or "/resume" gives the instance to another session. An event
// from an instance that holds no session changes nothing. An event about
// another session changes nothing too. Both happen after "/resume" in
// another instance took the session away. A tie replaces the stored data
// of its ticket. An end without a transcript removes the session, because
// Claude Code cannot resume it. An end of a turn replaces the transcript
// tail of the session. NewTranscriptTails returns it. A closed dialog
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
		m.changeHolder(instanceID, header, func(session *Session) {
			session.setNameIfSet(typed.SessionName)
			if session.PromptHead == "" && !isPromptOfClaudeCode(typed.PromptHead) {
				session.PromptHead = typed.PromptHead
			}
			session.setState(StateWorking, typed.Time)
		})
	case DialogOpenedEvent:
		m.changeHolder(instanceID, header, func(session *Session) {
			session.openDialog(typed.Time)
		})
	case DialogClosedEvent:
		m.changeHolder(instanceID, header, func(session *Session) {
			session.closeDialog(typed.Time)
		})
	case TurnEndedEvent:
		m.changeHolder(instanceID, header, func(session *Session) {
			session.setState(stateAtEndOfTurn(typed), typed.Time)
			m.newTails[session.ID] = slices.Clone(typed.TranscriptTail)
		})
	case TicketTiedEvent:
		return m.applyTicketTied(instanceID, typed)
	case TicketUntiedEvent:
		m.changeHolder(instanceID, header, func(session *Session) {
			session.TicketID = NoTicket
		})
	case PrioritySetEvent:
		if _, err := RecordedPriority(typed.Priority); err != nil || typed.Priority == NoPriority {
			return fmt.Errorf("%w: unknown priority %q", ErrInvalidEvent, typed.Priority)
		}
		m.changeHolder(instanceID, header, func(session *Session) {
			session.Priority = typed.Priority
		})
	case SessionEndedEvent:
		holder, found := m.heldSession(instanceID, header)
		if !found {
			return nil
		}
		if typed.HasNoTranscript {
			delete(m.sessions, holder.ID)
			m.newTails[holder.ID] = nil
			return nil
		}
		holder.setNameIfSet(typed.SessionName)
		holder.stop(typed.Time)
		m.sessions[holder.ID] = holder
	default:
		return fmt.Errorf("%w: unknown type %T", ErrInvalidEvent, event)
	}
	return nil
}

func (m *Model) changeHolder(instanceID InstanceID, header EventHeader, change func(*Session)) {
	holder, found := m.heldSession(instanceID, header)
	if !found {
		return
	}
	change(&holder)
	m.sessions[holder.ID] = holder
}

func (m *Model) heldSession(instanceID InstanceID, header EventHeader) (Session, bool) {
	holder, found := m.SessionOfInstance(instanceID)
	return holder, found && holder.ID == header.SessionID
}

var claudeCodePromptPrefixes = []string{"<task-notification>", "<agent-message from="}

func isPromptOfClaudeCode(prompt string) bool {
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
	holder, found := m.SessionOfInstance(instanceID)
	if !found || holder.ID != event.SessionID {
		return nil
	}
	if err := m.AddTicket(event.Ticket); err != nil {
		return err
	}
	holder.TicketID = event.Ticket.ID
	m.sessions[holder.ID] = holder
	return nil
}

func (m *Model) applySessionStarted(instanceID InstanceID, event SessionStartedEvent) error {
	holder, found := m.SessionOfInstance(instanceID)
	if !found {
		return nil
	}
	if holder.ID == event.SessionID {
		holder.setNameIfSet(event.SessionName)
		m.sessions[holder.ID] = holder
		return nil
	}
	next, ok := m.sessions[event.SessionID]
	switch event.Source {
	case StartSourceClear:
		if ok {
			return fmt.Errorf("%w: %q started by \"/clear\" is not new", ErrSessionExists, event.SessionID)
		}
		next = Session{ID: event.SessionID, TicketID: holder.TicketID, WorkDir: holder.WorkDir, Priority: holder.Priority}
	case StartSourceResume:
		if !ok {
			next = Session{ID: event.SessionID, TicketID: NoTicket, WorkDir: holder.WorkDir}
		}
	default:
		// TODO(design): a start with a source other than "clear" or "resume" that names another session. It changes nothing for now.
		return nil
	}
	next.attach(instanceID, holder.LogOffset)
	if event.Time.After(next.LastSeenAt) {
		next.LastSeenAt = event.Time
	}
	next.setNameIfSet(event.SessionName)
	next.setState(initialState(), event.Time)
	holder.stop(event.Time)
	m.sessions[holder.ID] = holder
	m.sessions[next.ID] = next
	return nil
}

func (s *Session) setNameIfSet(name string) {
	if name != "" {
		s.Name = name
	}
}
