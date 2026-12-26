// Package bridge carries session events from a container to the host.
//
// Each instance has a bridge directory with a file named "log". The
// container appends lines to it. The host only reads it. The directory
// also holds the settings that the host passes to the container.
//
// The format of the log:
//
//   - Each line is one JSON object and ends with a newline.
//   - Every line has "time" (RFC 3339), "session" (the session ID) and
//     "event" (the kind of the line).
//   - The lines "start" and "prompt" have "state" and "in-turn". So do the
//     lines "state" and "turn-end". No other line has them. "state" is the
//     state of the session after the line. It is one of "working",
//     "waiting", "ready" and "asking". "in-turn" is true while a turn runs.
//     An asking session can be in a turn too. An old line has neither of
//     them.
//   - "start" has "source" as Claude Code names it, and "name" if set.
//   - "prompt" says that the session got a prompt. It has "prompt" if set.
//     This is the start of the prompt. It has "name" if set. An old line
//     has the event "working" instead.
//   - "state" says only that the session has another state. The old events
//     "dialog" and "dialog-end" are not valid any more.
//   - "turn-end" says that a turn ended. It has "transcript-tail" when the
//     tail holds a message. It is a list of the last messages, oldest
//     first. Each message has "role" and "text". "role" is "user" or
//     "assistant". The text of all messages is at most 4 KiB of UTF-8. The
//     oldest message can miss its start. An old line can also have
//     "message", "waiting" and "waits-for". They have no effect.
//   - "link-ticket" links the session to a ticket. It has "ticket",
//     "title" and "type" as Jira names them. It has "kind", one of "bug",
//     "task", "story", "epic", "sub-task" and "other". A line without it
//     means "other". It has "priority" if Jira gave a priority with a
//     mapping. It is one of "minor", "major", "critical" and "blocker". It
//     has "updated" (RFC 3339, in UTC) if the time of the last update in
//     the tracker is known. An old line has no "updated". An old line can
//     have the event "ticket" instead.
//   - "sync-ticket" carries the data of any ticket. It does not link the
//     session. It has "ticket", "title" and "type" as the tracker names
//     them. It has "kind" as the "link-ticket" line. It has "created" and
//     "updated" (RFC 3339, in UTC), the times of the creation and of the
//     last update in the tracker. All these fields are required. It has
//     "priority" as the "link-ticket" line if the ticket has a priority.
//   - "unlink-ticket" has no other fields. It unlinks the session from
//     its ticket. An old line has the event "untie" instead.
//   - "priority" has "priority", one of "minor", "major", "critical" and
//     "blocker". It sets the priority of the session.
//   - "end" has "name" if set. It has "no-transcript" set to true if
//     Claude Code has no transcript of the session.
//
// Example:
//
//	{"time":"2026-12-10T10:31:07Z","session":"2ab00538-…","event":"start","state":"ready","in-turn":false,"source":"startup"}
//	{"time":"2026-12-10T10:38:41Z","session":"2ab00538-…","event":"state","state":"asking","in-turn":true}
//	{"time":"2026-12-10T10:38:55Z","session":"2ab00538-…","event":"turn-end","state":"waiting","in-turn":false,"transcript-tail":[{"role":"user","text":"triage the logs"},{"role":"assistant","text":"Started."}]}
package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	eventStart           = "start"
	eventPrompt          = "prompt"
	oldEventPrompt       = "working"
	eventState           = "state"
	eventTurnEnd         = "turn-end"
	eventLinkTicket      = "link-ticket"
	oldEventLinkTicket   = "ticket"
	eventSyncTicket      = "sync-ticket"
	eventUnlinkTicket    = "unlink-ticket"
	oldEventUnlinkTicket = "untie"
	eventPriority        = "priority"
	eventEnd             = "end"
	lineSeparator        = '\n'
)

var (
	errBadLine     = errors.New("bad log line")
	errMissingPath = errors.New("missing path")
)

type line struct {
	Time           time.Time           `json:"time"`
	Session        model.SessionID     `json:"session"`
	Event          string              `json:"event"`
	State          model.SessionState  `json:"state,omitempty"`
	InTurn         *bool               `json:"in-turn,omitempty"`
	Source         model.StartSource   `json:"source,omitempty"`
	Name           string              `json:"name,omitempty"`
	Prompt         string              `json:"prompt,omitempty"`
	OldMessage     json.RawMessage     `json:"message,omitempty"`
	OldWaiting     json.RawMessage     `json:"waiting,omitempty"`
	OldWaitsFor    json.RawMessage     `json:"waits-for,omitempty"`
	Ticket         model.TicketID      `json:"ticket,omitempty"`
	Title          string              `json:"title,omitempty"`
	Type           model.TicketType    `json:"type,omitempty"`
	Kind           model.TicketKind    `json:"kind,omitempty"`
	Priority       model.Priority      `json:"priority,omitempty"`
	Created        time.Time           `json:"created,omitzero"`
	Updated        time.Time           `json:"updated,omitzero"`
	NoTranscript   bool                `json:"no-transcript,omitempty"`
	TranscriptTail []transcriptMessage `json:"transcript-tail,omitempty"`
}

type transcriptMessage struct {
	Role model.MessageRole `json:"role"`
	Text string            `json:"text"`
}

func encodeLine(event model.SessionEvent) ([]byte, error) {
	encoded, err := lineFromEvent(event)
	if err != nil {
		return nil, err
	}
	text, err := json.Marshal(encoded)
	if err != nil {
		return nil, err
	}
	return append(text, lineSeparator), nil
}

func lineFromEvent(event model.SessionEvent) (line, error) {
	switch typed := event.(type) {
	case model.SessionStartedEvent:
		if typed.Source == "" {
			return line{}, fmt.Errorf("%w: start source", model.ErrMissingInput)
		}
		return newLine(typed.EventHeader, eventStart, func(encoded *line) {
			encoded.Source = typed.Source
			encoded.Name = typed.SessionName
		})
	case model.PromptSubmittedEvent:
		return newLine(typed.EventHeader, eventPrompt, func(encoded *line) {
			encoded.Name = typed.SessionName
			encoded.Prompt = typed.PromptHead
		})
	case model.StateChangedEvent:
		if typed.State == "" {
			return line{}, fmt.Errorf("%w: state", model.ErrMissingInput)
		}
		return newLine(typed.EventHeader, eventState, func(*line) {})
	case model.TurnEndedEvent:
		return newLine(typed.EventHeader, eventTurnEnd, func(encoded *line) {
			for _, tailMessage := range typed.TranscriptTail {
				encoded.TranscriptTail = append(encoded.TranscriptTail, transcriptMessage(tailMessage))
			}
		})
	case model.TicketLinkedEvent:
		if typed.Ticket.ID == model.NoTicket {
			return line{}, fmt.Errorf("%w: ticket ID", model.ErrMissingInput)
		}
		return newLine(typed.EventHeader, eventLinkTicket, func(encoded *line) {
			encoded.Ticket = typed.Ticket.ID
			encoded.Title = typed.Ticket.Title
			encoded.Type = typed.Ticket.Type
			encoded.Kind = typed.Ticket.Kind
			encoded.Priority = typed.Ticket.Priority
			encoded.Updated = typed.Ticket.UpdatedAt.UTC()
		})
	case model.TicketSyncedEvent:
		if err := typed.Ticket.ValidateComplete(); err != nil {
			return line{}, err
		}
		return newLine(typed.EventHeader, eventSyncTicket, func(encoded *line) {
			encoded.Ticket = typed.Ticket.ID
			encoded.Title = typed.Ticket.Title
			encoded.Type = typed.Ticket.Type
			encoded.Kind = typed.Ticket.Kind
			encoded.Priority = typed.Ticket.Priority
			encoded.Created = typed.Ticket.CreatedAt.UTC()
			encoded.Updated = typed.Ticket.UpdatedAt.UTC()
		})
	case model.TicketUnlinkedEvent:
		return newLine(typed.EventHeader, eventUnlinkTicket, func(*line) {})
	case model.PrioritySetEvent:
		if typed.Priority == model.NoPriority {
			return line{}, fmt.Errorf("%w: priority", model.ErrMissingInput)
		}
		return newLine(typed.EventHeader, eventPriority, func(encoded *line) {
			encoded.Priority = typed.Priority
		})
	case model.SessionEndedEvent:
		return newLine(typed.EventHeader, eventEnd, func(encoded *line) {
			encoded.Name = typed.SessionName
			encoded.NoTranscript = typed.HasNoTranscript
		})
	default:
		return line{}, fmt.Errorf("%w: unknown type %T", model.ErrInvalidEvent, event)
	}
}

func newLine(header model.EventHeader, event string, setFields func(*line)) (line, error) {
	if header.Time.IsZero() {
		return line{}, fmt.Errorf("%w: event time", model.ErrMissingInput)
	}
	if header.SessionID == "" {
		return line{}, fmt.Errorf("%w: session ID", model.ErrMissingInput)
	}
	encoded := line{Time: header.Time.UTC(), Session: header.SessionID, Event: event}
	if header.State != "" {
		encoded.State = header.State
		encoded.InTurn = &header.IsInTurn
	}
	setFields(&encoded)
	return encoded, nil
}

var eventsWithState = []string{eventStart, eventPrompt, eventState, eventTurnEnd}

func decodeLine(text []byte) (model.SessionEvent, error) {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	var decoded line
	err := decoder.Decode(&decoded)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBadLine, err)
	}
	if decoder.Decode(&json.RawMessage{}) != io.EOF {
		return nil, fmt.Errorf("%w: text after the JSON object", errBadLine)
	}
	if decoded.Time.IsZero() {
		return nil, fmt.Errorf("%w: no time", errBadLine)
	}
	if decoded.Session == "" {
		return nil, fmt.Errorf("%w: no session", errBadLine)
	}
	if (decoded.State == "") != (decoded.InTurn == nil) {
		return nil, fmt.Errorf("%w: only one of state and in-turn", errBadLine)
	}
	if decoded.State != "" && !slices.Contains(model.LiveStates, decoded.State) {
		return nil, fmt.Errorf("%w: state %q", errBadLine, decoded.State)
	}
	if decoded.State != "" && !slices.Contains(eventsWithState, decoded.Event) {
		return nil, fmt.Errorf("%w: a state in a %q line", errBadLine, decoded.Event)
	}
	return eventFromLine(decoded)
}

func eventFromLine(decoded line) (model.SessionEvent, error) {
	header := model.EventHeader{Time: decoded.Time, SessionID: decoded.Session, State: decoded.State}
	header.IsInTurn = decoded.InTurn != nil && *decoded.InTurn
	switch decoded.Event {
	case eventStart:
		if decoded.Source == "" {
			return nil, fmt.Errorf("%w: no source in a %q line", errBadLine, decoded.Event)
		}
		return model.SessionStartedEvent{EventHeader: header, Source: decoded.Source, SessionName: decoded.Name}, nil
	case eventPrompt, oldEventPrompt:
		return model.PromptSubmittedEvent{EventHeader: header, SessionName: decoded.Name, PromptHead: decoded.Prompt}, nil
	case eventState:
		if decoded.State == "" {
			return nil, fmt.Errorf("%w: no state in a %q line", errBadLine, decoded.Event)
		}
		return model.StateChangedEvent{EventHeader: header}, nil
	case eventTurnEnd:
		var transcriptTail []model.TranscriptMessage
		for _, tailMessage := range decoded.TranscriptTail {
			if !slices.Contains(model.MessageRoles, tailMessage.Role) {
				return nil, fmt.Errorf("%w: unknown transcript role %q", errBadLine, tailMessage.Role)
			}
			transcriptTail = append(transcriptTail, model.TranscriptMessage(tailMessage))
		}
		return model.TurnEndedEvent{EventHeader: header, TranscriptTail: transcriptTail}, nil
	case eventLinkTicket, oldEventLinkTicket:
		if decoded.Ticket == model.NoTicket {
			return nil, fmt.Errorf("%w: no ticket in a %q line", errBadLine, decoded.Event)
		}
		kind, err := model.NormalizeTicketKind(decoded.Kind)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errBadLine, err)
		}
		if err := decoded.Priority.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %w", errBadLine, err)
		}
		ticket := model.Ticket{
			ID:        decoded.Ticket,
			Title:     decoded.Title,
			Type:      decoded.Type,
			Kind:      kind,
			Priority:  decoded.Priority,
			UpdatedAt: decoded.Updated,
		}
		return model.TicketLinkedEvent{EventHeader: header, Ticket: ticket}, nil
	case eventSyncTicket:
		ticket := model.Ticket{
			ID:        decoded.Ticket,
			Title:     decoded.Title,
			Type:      decoded.Type,
			Kind:      decoded.Kind,
			Priority:  decoded.Priority,
			CreatedAt: decoded.Created,
			UpdatedAt: decoded.Updated,
		}
		if err := ticket.ValidateComplete(); err != nil {
			return nil, fmt.Errorf("%w: %w", errBadLine, err)
		}
		return model.TicketSyncedEvent{EventHeader: header, Ticket: ticket}, nil
	case eventUnlinkTicket, oldEventUnlinkTicket:
		return model.TicketUnlinkedEvent{EventHeader: header}, nil
	case eventPriority:
		if decoded.Priority == model.NoPriority {
			return nil, fmt.Errorf("%w: no priority in a %q line", errBadLine, decoded.Event)
		}
		if err := decoded.Priority.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %w", errBadLine, err)
		}
		return model.PrioritySetEvent{EventHeader: header, Priority: decoded.Priority}, nil
	case eventEnd:
		return model.SessionEndedEvent{EventHeader: header, SessionName: decoded.Name, HasNoTranscript: decoded.NoTranscript}, nil
	default:
		return nil, fmt.Errorf("%w: unknown event %q", errBadLine, decoded.Event)
	}
}
