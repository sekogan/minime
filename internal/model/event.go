package model

import "time"

// SessionEvent is one line of a bridge log, already parsed.
type SessionEvent interface {
	header() EventHeader
}

// IsForOwnSession reports whether the event is a request that is valid only for
// a session of the instance that owns the log.
func IsForOwnSession(event SessionEvent) bool {
	switch event.(type) {
	case SessionRequestedEvent, GoToSessionRequestedEvent, TicketLinkedEvent, TicketUnlinkedEvent, PrioritySetEvent:
		return true
	default:
		return false
	}
}

// EventHeader holds the fields that every session event has.
type EventHeader struct {
	Time      time.Time
	SessionID SessionID
	// State is the state of the session after the event. It is one of
	// LiveStates. SessionStartedEvent, PromptSubmittedEvent,
	// StateChangedEvent and TurnEndedEvent must have it. It is empty in
	// every other event.
	State SessionState
	// IsInTurn is true if a turn runs after the event. An asking session
	// can be in a turn too. IsInTurn has a meaning only with a State.
	IsInTurn bool
}

func (h EventHeader) header() EventHeader {
	return h
}

// StartSource is the source of a session start as Claude Code names it.
type StartSource string

// The sources of a session start. A start by "/branch" has the source
// "fork".
const (
	StartSourceStartup StartSource = "startup"
	StartSourceClear   StartSource = "clear"
	StartSourceResume  StartSource = "resume"
	StartSourceFork    StartSource = "fork"
)

// SessionStartedEvent says that a session started in the instance.
type SessionStartedEvent struct {
	EventHeader
	Source      StartSource
	SessionName string
	// Previous is empty if the instance did not report the end of the
	// session before.
	Previous PreviousSession
}

// PreviousSession describes the session that left the window of its instance
// because another session started there.
type PreviousSession struct {
	ID SessionID
	// Name is the last name of the session. It can be empty.
	Name string
	// HasNoTranscript is the same as in SessionEndedEvent.
	HasNoTranscript bool
}

// PromptSubmittedEvent says that the session got a prompt. The user or
// Claude Code sent the prompt.
type PromptSubmittedEvent struct {
	EventHeader
	SessionName string
	PromptHead  string
}

// StateChangedEvent says only that the session has another state.
type StateChangedEvent struct {
	EventHeader
}

// MessageRole is the author of a transcript message.
type MessageRole string

// The authors of transcript messages.
const (
	MessageRoleUser      MessageRole = "user"
	MessageRoleAssistant MessageRole = "assistant"
)

var MessageRoles = []MessageRole{MessageRoleUser, MessageRoleAssistant}

// TranscriptMessage is one message of a transcript. Text is the text as
// Claude Code wrote it.
type TranscriptMessage struct {
	Role MessageRole
	Text string
}

// TurnEndedEvent says that a turn ended.
type TurnEndedEvent struct {
	EventHeader
	// TranscriptTail holds the last messages of the transcript, oldest
	// first. The oldest message can miss its start. It can be empty.
	TranscriptTail []TranscriptMessage
}

// TicketLinkedEvent says that the session got linked to a ticket. The model
// must hold the ticket already.
type TicketLinkedEvent struct {
	EventHeader
	TicketID TicketID
}

// TicketSyncedEvent carries the data of a ticket as the agent read it in
// the tracker. The ticket must be complete as Ticket.ValidateComplete
// describes it. It can be any ticket. The event links no session.
type TicketSyncedEvent struct {
	EventHeader
	Ticket Ticket
}

// SessionRequestedEvent asks for a new pending session. The session of the
// header is its creator. ApplyEvent does not accept this event.
// CheckSessionRequest checks it.
type SessionRequestedEvent struct {
	EventHeader
	Request SessionRequest
}

// GoToSessionRequestedEvent asks to show the most recently used session of the
// ticket in the terminals that show the session of the header. ApplyEvent does
// not accept this event. CheckGoToSessionRequest checks it.
type GoToSessionRequestedEvent struct {
	EventHeader
	TicketID TicketID
}

// TicketUnlinkedEvent says that the session got unlinked from its ticket.
type TicketUnlinkedEvent struct {
	EventHeader
}

// PrioritySetEvent says that the user set the session priority.
type PrioritySetEvent struct {
	EventHeader
	Priority Priority
}

// SessionEndedEvent says that the session left its instance.
type SessionEndedEvent struct {
	EventHeader
	SessionName string
	// HasNoTranscript is true when Claude Code has no transcript of the
	// session. Claude Code cannot resume such a session.
	HasNoTranscript bool
}

// UnreadableEvent stands for a line that names no usable event. It is never
// valid. The header holds what could be read.
type UnreadableEvent struct {
	EventHeader
}
