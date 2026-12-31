// Package bridge carries session events from an instance to the host.
//
// Each instance has a bridge directory with a file named "log". The
// instance appends lines to it. The host only reads it.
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
//     An asking session can be in a turn too.
//   - "start" has "source" as Claude Code names it, and "name" if set. It
//     has "previous" if another session left the window for this one. This
//     is an object with "session", the ID of the other session. It has
//     "name" and "no-transcript" as the line "end" has them.
//   - "prompt" says that the session got a prompt. It has "prompt" if set.
//     This is the start of the prompt. It has "name" if set.
//   - "state" says only that the session has another state.
//   - "turn-end" says that a turn ended. It has "transcript-tail" when the
//     tail holds a message. It is a list of the last messages, oldest
//     first. Each message has "role" and "text". "role" is "user" or
//     "assistant". The text of all messages is at most 4 KiB of UTF-8. The
//     oldest message can miss its start.
//   - A ticket ID is any text that is not blank. The host removes the
//     spaces at both ends. The ID has no invisible character. The Unicode
//     classes Cc, Cf, Zl and Zp hold the invisible characters.
//   - "link-ticket" links the session to a ticket. It has "ticket", the
//     ticket ID. The host skips the line if it does not hold the ticket.
//     The lines "link-ticket", "unlink-ticket", "priority", "add-session" and
//     "goto-session" must name a session of the instance.
//   - "sync-ticket" carries the data of any ticket. It does not link the
//     session. It has "ticket", "title" and "type" as the tracker names
//     them. It has "kind", one of "bug", "task", "story", "epic",
//     "sub-task" and "other". It has "created" and "updated" (RFC 3339, in
//     UTC), the times of the creation and of the last update in the tracker.
//     All these fields are required. It has "priority" if the ticket has a
//     priority. It is one of "minor", "major", "critical" and "blocker".
//   - "add-session" asks for a new pending session. "session" is its
//     creator. It has "key", at most 200 bytes. A second line with the same
//     key adds no second session. It has "directory", an absolute path on
//     the host. It has "prompt", the whole first message of the new session,
//     at most 8 KiB. All these fields are required. A key has no control
//     or other invisible character. A prompt can hold the newline, the tab
//     and the joiners U+200C and U+200D. Some scripts and emoji need the
//     joiners. The line has "ticket" if the new session is for a ticket. The
//     host skips the line if it does not hold the ticket or does not allow
//     the directory. It also does so while too many sessions wait.
//   - "goto-session" asks to show another session in place of the session. It
//     has "ticket", the ticket ID. This field is required. It asks for the most
//     recently used session of the ticket. The host does not follow it if
//     it is more than 5 seconds old. It also does not if no terminal shows the
//     window of the instance.
//   - "unlink-ticket" has no other fields. It unlinks the session from
//     its ticket.
//   - "priority" has "priority", one of "minor", "major", "critical" and
//     "blocker". It sets the priority of the session.
//   - "end" has "name" if set. It has "no-transcript" set to true if
//     Claude Code has no transcript of the session.
//
// Example:
//
//	{"time":"2026-12-10T10:31:07Z","session":"2ab00538-…","event":"start","state":"ready","in-turn":false,"source":"startup"}
//	{"time":"2026-12-10T10:34:12Z","session":"7c1e94aa-…","event":"start","state":"ready","in-turn":false,"source":"clear","previous":{"session":"2ab00538-…","name":"build logs"}}
//	{"time":"2026-12-10T10:38:41Z","session":"2ab00538-…","event":"state","state":"asking","in-turn":true}
//	{"time":"2026-12-10T10:38:55Z","session":"2ab00538-…","event":"turn-end","state":"waiting","in-turn":false,"transcript-tail":[{"role":"user","text":"triage the logs"},{"role":"assistant","text":"Started."}]}
package bridge

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	eventStart        = "start"
	eventPrompt       = "prompt"
	eventState        = "state"
	eventTurnEnd      = "turn-end"
	eventLinkTicket   = "link-ticket"
	eventSyncTicket   = "sync-ticket"
	eventAddSession   = "add-session"
	eventGoToSession  = "goto-session"
	eventUnlinkTicket = "unlink-ticket"
	eventPriority     = "priority"
	eventEnd          = "end"
	lineSeparator     = '\n'
)

var (
	errBadLine         = errors.New("bad log line")
	errMissingPath     = errors.New("missing path")
	errUnknownState    = errors.New("unknown state")
	errUnexpectedState = errors.New("unexpected state")
	errUnknownRole     = errors.New("unknown transcript role")
)

type line struct {
	Time           time.Time           `json:"time"`
	Session        model.SessionID     `json:"session"`
	Event          string              `json:"event"`
	State          model.SessionState  `json:"state,omitempty"`
	InTurn         *bool               `json:"in-turn,omitempty"`
	Source         model.StartSource   `json:"source,omitempty"`
	Name           string              `json:"name,omitempty"`
	Previous       *previousSession    `json:"previous,omitempty"`
	Prompt         string              `json:"prompt,omitempty"`
	Key            string              `json:"key,omitempty"`
	Directory      string              `json:"directory,omitempty"`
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

type previousSession struct {
	Session      model.SessionID `json:"session"`
	Name         string          `json:"name,omitempty"`
	NoTranscript bool            `json:"no-transcript,omitempty"`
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
			if typed.Previous.ID != "" {
				encoded.Previous = &previousSession{Session: typed.Previous.ID, Name: typed.Previous.Name, NoTranscript: typed.Previous.HasNoTranscript}
			}
		})
	case model.PromptSubmittedEvent:
		return newLine(typed.EventHeader, eventPrompt, func(encoded *line) {
			encoded.Name = typed.SessionName
			encoded.Prompt = typed.PromptHead
		})
	case model.StateChangedEvent:
		return newLine(typed.EventHeader, eventState, func(*line) {})
	case model.TurnEndedEvent:
		return newLine(typed.EventHeader, eventTurnEnd, func(encoded *line) {
			for _, tailMessage := range typed.TranscriptTail {
				encoded.TranscriptTail = append(encoded.TranscriptTail, transcriptMessage(tailMessage))
			}
		})
	case model.TicketLinkedEvent:
		if typed.TicketID == model.NoTicket {
			return line{}, fmt.Errorf("%w: ticket ID", model.ErrMissingInput)
		}
		return newLine(typed.EventHeader, eventLinkTicket, func(encoded *line) {
			encoded.Ticket = typed.TicketID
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
	case model.SessionRequestedEvent:
		if err := typed.Request.Validate(); err != nil {
			return line{}, err
		}
		return newLine(typed.EventHeader, eventAddSession, func(encoded *line) {
			encoded.Key = typed.Request.Key
			encoded.Directory = typed.Request.WorkDir
			encoded.Prompt = typed.Request.InitialPrompt
			encoded.Ticket = typed.Request.TicketID
		})
	case model.GoToSessionRequestedEvent:
		if typed.TicketID == model.NoTicket {
			return line{}, fmt.Errorf("%w: ticket ID", model.ErrMissingInput)
		}
		return newLine(typed.EventHeader, eventGoToSession, func(encoded *line) {
			encoded.Ticket = typed.TicketID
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
	if header.State == "" && slices.Contains(eventsWithState, event) {
		return line{}, fmt.Errorf("%w: state", model.ErrMissingInput)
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

// decodeLine returns an event also for a bad line, as model.LogLine describes
// it. Each error wraps errBadLine.
func decodeLine(text []byte) (model.SessionEvent, error) {
	event, err := decodeEvent(text)
	if err != nil {
		return event, fmt.Errorf("%w: %w", errBadLine, err)
	}
	return event, nil
}

func decodeEvent(text []byte) (model.SessionEvent, error) {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	var decoded line
	err := decoder.Decode(&decoded)
	unreadable := model.UnreadableEvent{EventHeader: model.EventHeader{Time: decoded.Time, SessionID: decoded.Session}}
	if err != nil {
		return unreadable, fmt.Errorf("%w: %w", model.ErrDamagedLine, err)
	}
	if decoder.Decode(&json.RawMessage{}) != io.EOF {
		return unreadable, fmt.Errorf("%w: text after the JSON object", model.ErrDamagedLine)
	}
	switch {
	case decoded.Time.IsZero():
		return unreadable, fmt.Errorf("%w: no time", model.ErrIncompleteLine)
	case decoded.Session == "":
		return unreadable, fmt.Errorf("%w: no session", model.ErrIncompleteLine)
	case decoded.Event == "":
		return unreadable, fmt.Errorf("%w: no event", model.ErrIncompleteLine)
	}
	event, err := eventFromLine(decoded)
	if _, isUnreadable := event.(model.UnreadableEvent); isUnreadable {
		return event, err
	}
	stateErr := checkState(decoded)
	if errors.Is(stateErr, errUnexpectedState) {
		return unreadable, stateErr
	}
	return event, cmp.Or(stateErr, err)
}

func checkState(decoded line) error {
	if !slices.Contains(eventsWithState, decoded.Event) {
		if decoded.State != "" || decoded.InTurn != nil {
			return fmt.Errorf("%w in a %q line", errUnexpectedState, decoded.Event)
		}
		return nil
	}
	if decoded.State == "" || decoded.InTurn == nil {
		return fmt.Errorf("%w: no state or no in-turn in a %q line", model.ErrMissingInput, decoded.Event)
	}
	if !slices.Contains(model.LiveStates, decoded.State) {
		return fmt.Errorf("%w: %q", errUnknownState, decoded.State)
	}
	return nil
}

// eventFromLine returns an event also with an error, as decodeLine does.
func eventFromLine(decoded line) (model.SessionEvent, error) {
	header := model.EventHeader{Time: decoded.Time, SessionID: decoded.Session, State: decoded.State}
	header.IsInTurn = decoded.InTurn != nil && *decoded.InTurn
	switch decoded.Event {
	case eventStart:
		started := model.SessionStartedEvent{EventHeader: header, Source: decoded.Source, SessionName: decoded.Name}
		if decoded.Source == "" {
			return started, fmt.Errorf("%w: no source in a %q line", model.ErrMissingInput, decoded.Event)
		}
		if decoded.Previous != nil {
			if decoded.Previous.Session == "" {
				return started, fmt.Errorf("%w: no session in \"previous\" of a %q line", model.ErrMissingInput, decoded.Event)
			}
			started.Previous = model.PreviousSession{ID: decoded.Previous.Session, Name: decoded.Previous.Name, HasNoTranscript: decoded.Previous.NoTranscript}
		}
		return started, nil
	case eventPrompt:
		return model.PromptSubmittedEvent{EventHeader: header, SessionName: decoded.Name, PromptHead: decoded.Prompt}, nil
	case eventState:
		return model.StateChangedEvent{EventHeader: header}, nil
	case eventTurnEnd:
		ended := model.TurnEndedEvent{EventHeader: header}
		for _, tailMessage := range decoded.TranscriptTail {
			if !slices.Contains(model.MessageRoles, tailMessage.Role) {
				return ended, fmt.Errorf("%w %q", errUnknownRole, tailMessage.Role)
			}
			ended.TranscriptTail = append(ended.TranscriptTail, model.TranscriptMessage(tailMessage))
		}
		return ended, nil
	case eventLinkTicket:
		ticketID, err := model.ParseTicketID(string(decoded.Ticket))
		return model.TicketLinkedEvent{EventHeader: header, TicketID: ticketID}, err
	case eventSyncTicket:
		ticketID, err := model.ParseTicketID(string(decoded.Ticket))
		ticket := model.Ticket{
			ID:        ticketID,
			Title:     decoded.Title,
			Type:      decoded.Type,
			Kind:      decoded.Kind,
			Priority:  decoded.Priority,
			CreatedAt: decoded.Created,
			UpdatedAt: decoded.Updated,
		}
		if err == nil {
			err = ticket.ValidateComplete()
		}
		return model.TicketSyncedEvent{EventHeader: header, Ticket: ticket}, err
	case eventAddSession:
		request, err := requestFromLine(decoded)
		return model.SessionRequestedEvent{EventHeader: header, Request: request}, err
	case eventGoToSession:
		ticketID, err := model.ParseTicketID(string(decoded.Ticket))
		return model.GoToSessionRequestedEvent{EventHeader: header, TicketID: ticketID}, err
	case eventUnlinkTicket:
		return model.TicketUnlinkedEvent{EventHeader: header}, nil
	case eventPriority:
		event := model.PrioritySetEvent{EventHeader: header, Priority: decoded.Priority}
		if decoded.Priority == model.NoPriority {
			return event, &model.FieldError{
				Field:   model.FieldPriority,
				Problem: model.ProblemMissing,
				Err:     fmt.Errorf("%w: no priority in a %q line", model.ErrMissingInput, decoded.Event),
			}
		}
		return event, decoded.Priority.Validate()
	case eventEnd:
		return model.SessionEndedEvent{EventHeader: header, SessionName: decoded.Name, HasNoTranscript: decoded.NoTranscript}, nil
	default:
		return model.UnreadableEvent{EventHeader: header}, &model.UnknownEventError{Name: decoded.Event}
	}
}

func requestFromLine(decoded line) (model.SessionRequest, error) {
	request := model.SessionRequest{Key: decoded.Key, WorkDir: decoded.Directory, InitialPrompt: decoded.Prompt}
	if decoded.Ticket != model.NoTicket {
		ticketID, err := model.ParseTicketID(string(decoded.Ticket))
		if err != nil {
			return request, err
		}
		request.TicketID = ticketID
	}
	return request, request.Validate()
}
