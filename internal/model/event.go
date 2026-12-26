package model

import "time"

// SessionEvent is one line of a bridge log, already parsed.
type SessionEvent interface {
	header() EventHeader
}

// EventHeader holds the fields that every session event has.
type EventHeader struct {
	Time      time.Time
	SessionID SessionID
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
}

// WorkStartedEvent says that the agent works. Either the user sent a
// prompt, or a turn goes on after a dialog. PromptHead is empty in the
// second case.
type WorkStartedEvent struct {
	EventHeader
	SessionName string
	PromptHead  string
}

// DialogOpenedEvent says that the agent opened a dialog for the user.
type DialogOpenedEvent struct {
	EventHeader
	// Tool is the tool that opened the dialog, as Claude Code names it.
	Tool string
	// AgentID names the subagent that asked, as Claude Code names it.
	// It is empty for the main agent.
	AgentID string
}

// DialogClosedEvent says that the user answered a dialog. The answer can
// be a yes or a no.
type DialogClosedEvent struct {
	EventHeader
	// AgentID names the subagent that asked, as Claude Code names it.
	// It is empty for the main agent.
	AgentID string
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

// TurnEndedEvent says that the turn of the agent ended.
type TurnEndedEvent struct {
	EventHeader
	// ResponseTail holds the last characters of the last response.
	ResponseTail string
	// IsWaiting is true when something is set to wake the agent.
	IsWaiting bool
	// TranscriptTail holds the last messages of the transcript, oldest
	// first. The oldest message can miss its start. It can be empty.
	TranscriptTail []TranscriptMessage
}

// TicketLinkedEvent says that the session got linked to a ticket. It carries
// the ticket as Jira described it.
type TicketLinkedEvent struct {
	EventHeader
	Ticket Ticket
}

// TicketSyncedEvent carries the data of a ticket as the agent read it in
// the tracker. The ticket must be complete as Ticket.ValidateComplete
// describes it. It can be any ticket. The event links no session.
type TicketSyncedEvent struct {
	EventHeader
	Ticket Ticket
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
