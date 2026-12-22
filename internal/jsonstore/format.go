package jsonstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/sekogan/minime/internal/model"
)

var errFileNameMismatch = errors.New("the file name does not match the ID")

// legacyReadyState is the old name of model.StateReady. Older files
// hold it. Such a file loads as ready. The next write stores the new
// name.
const legacyReadyState model.SessionState = "idle"

// ticketRecord is the content of a file in "tickets/". The sessions in it
// are tied to the ticket. They are ordered by ID.
type ticketRecord struct {
	ID       model.TicketID   `json:"id"`
	Title    string           `json:"title"`
	Type     model.TicketType `json:"type"`
	Kind     model.TicketKind `json:"kind"`
	Sessions []sessionRecord  `json:"sessions"`
	// Priority is missing in a file written before it existed. Such a
	// file loads as a ticket without a priority.
	Priority model.Priority `json:"priority,omitempty"`
}

// sessionRecord is one session. It is the content of a file in
// "sessions/" and an item of a ticket's file. It has no ticket ID. The
// file that holds it gives the ticket.
type sessionRecord struct {
	ID         model.SessionID    `json:"id"`
	WorkDir    string             `json:"work_dir"`
	Name       string             `json:"name"`
	PromptHead string             `json:"prompt_head"`
	State      model.SessionState `json:"state"`
	StateSince time.Time          `json:"state_since"`
	LastSeenAt time.Time          `json:"last_seen_at"`
	InstanceID model.InstanceID   `json:"instance_id"`
	LogOffset  model.LogOffset    `json:"log_offset"`
	// TranscriptTail, HasStoppedDuringTurn, Priority and
	// StateBeforeDialog are missing in a file written before they
	// existed. Such a file loads with an empty tail, without a stop
	// during a turn, without a session priority and without a state
	// before a dialog.
	TranscriptTail       []messageRecord    `json:"transcript_tail,omitempty"`
	HasStoppedDuringTurn bool               `json:"has_stopped_during_turn,omitempty"`
	Priority             model.Priority     `json:"priority,omitempty"`
	StateBeforeDialog    model.SessionState `json:"state_before_dialog,omitempty"`
}

// storedSession is a session of a file with its transcript tail.
type storedSession struct {
	session model.Session
	tail    []model.TranscriptMessage
}

// messageRecord is one message of the transcript tail of a session.
type messageRecord struct {
	Role model.MessageRole `json:"role"`
	Text string            `json:"text"`
}

func encodeModel(m *model.Model) (map[string][]byte, error) {
	files := make(map[string][]byte)
	tails := m.NewTranscriptTails()
	for _, ticket := range m.Tickets() {
		record := ticketRecord{
			ID:       ticket.ID,
			Title:    ticket.Title,
			Type:     ticket.Type,
			Kind:     ticket.Kind,
			Sessions: []sessionRecord{},
			Priority: ticket.Priority,
		}
		for _, session := range m.SessionsOfTicket(ticket.ID) {
			record.Sessions = append(record.Sessions, recordOfSession(session, tails[session.ID]))
		}
		err := addFile(files, ticketsDirectory, string(ticket.ID), record)
		if err != nil {
			return nil, err
		}
	}
	for _, session := range m.FreeSessions() {
		err := addFile(files, sessionsDirectory, string(session.ID), recordOfSession(session, tails[session.ID]))
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func addFile(files map[string][]byte, directory, id string, record any) error {
	name, err := fileNameOf(id)
	if err != nil {
		return err
	}
	content, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	files[filepath.Join(directory, name)] = append(content, '\n')
	return nil
}

func decodeTicketFile(name string, content []byte) (model.Ticket, []storedSession, error) {
	var record ticketRecord
	err := json.Unmarshal(content, &record)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	err = checkFileName(name, string(record.ID))
	if err != nil {
		return model.Ticket{}, nil, err
	}
	kind, err := model.RecordedTicketKind(record.Kind)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	priority, err := model.RecordedPriority(record.Priority)
	if err != nil {
		return model.Ticket{}, nil, fmt.Errorf("ticket %q: %w", record.ID, err)
	}
	ticket := model.Ticket{ID: record.ID, Title: record.Title, Type: record.Type, Kind: kind, Priority: priority}
	sessions := make([]storedSession, 0, len(record.Sessions))
	for _, sessionRecord := range record.Sessions {
		session, err := sessionOfRecord(sessionRecord, ticket.ID)
		if err != nil {
			return model.Ticket{}, nil, err
		}
		sessions = append(sessions, session)
	}
	return ticket, sessions, nil
}

func decodeSessionFile(name string, content []byte) (storedSession, error) {
	var record sessionRecord
	err := json.Unmarshal(content, &record)
	if err != nil {
		return storedSession{}, err
	}
	err = checkFileName(name, string(record.ID))
	if err != nil {
		return storedSession{}, err
	}
	return sessionOfRecord(record, model.NoTicket)
}

func checkFileName(name, id string) error {
	wanted, err := fileNameOf(id)
	if err != nil {
		return err
	}
	if name != wanted {
		return fmt.Errorf("%w %q", errFileNameMismatch, id)
	}
	return nil
}

func recordOfSession(session model.Session, tail []model.TranscriptMessage) sessionRecord {
	return sessionRecord{
		ID:                   session.ID,
		WorkDir:              session.WorkDir,
		Name:                 session.Name,
		PromptHead:           session.PromptHead,
		State:                session.State,
		StateSince:           session.StateSince,
		LastSeenAt:           session.LastSeenAt,
		InstanceID:           session.InstanceID,
		LogOffset:            session.LogOffset,
		TranscriptTail:       recordsOfMessages(tail),
		HasStoppedDuringTurn: session.HasStoppedDuringTurn,
		Priority:             session.Priority,
		StateBeforeDialog:    session.StateBeforeDialog,
	}
}

func recordsOfMessages(messages []model.TranscriptMessage) []messageRecord {
	var records []messageRecord
	for _, message := range messages {
		records = append(records, messageRecord(message))
	}
	return records
}

func messagesOfRecords(records []messageRecord) []model.TranscriptMessage {
	var messages []model.TranscriptMessage
	for _, record := range records {
		messages = append(messages, model.TranscriptMessage(record))
	}
	return messages
}

func sessionOfRecord(record sessionRecord, ticket model.TicketID) (storedSession, error) {
	priority, err := model.RecordedPriority(record.Priority)
	if err != nil {
		return storedSession{}, fmt.Errorf("session %q: %w", record.ID, err)
	}
	session := model.Session{
		ID:                   record.ID,
		TicketID:             ticket,
		WorkDir:              record.WorkDir,
		Name:                 record.Name,
		PromptHead:           record.PromptHead,
		State:                stateOfRecord(record.State),
		StateSince:           record.StateSince,
		LastSeenAt:           record.LastSeenAt,
		InstanceID:           record.InstanceID,
		LogOffset:            record.LogOffset,
		HasStoppedDuringTurn: record.HasStoppedDuringTurn,
		Priority:             priority,
		StateBeforeDialog:    record.StateBeforeDialog,
	}
	return storedSession{session: session, tail: messagesOfRecords(record.TranscriptTail)}, nil
}

func stateOfRecord(state model.SessionState) model.SessionState {
	if state == legacyReadyState {
		return model.StateReady
	}
	return state
}
