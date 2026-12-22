package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	selectTickets = `SELECT id, title, type, kind, coalesce(priority, 0) FROM tickets`

	selectSessions = `SELECT id, coalesce(ticket_id, ''), work_dir, name, prompt_head, state, state_since,
  coalesce(state_before_dialog, ''), last_seen_at, coalesce(instance_id, ''), log_offset,
  transcript_tail, has_stopped_during_turn, coalesce(priority, 0)
FROM sessions`

	writeTicket = `INSERT INTO tickets (id, title, type, kind, priority)
VALUES (?, ?, ?, ?, nullif(?, 0))
ON CONFLICT (id) DO UPDATE SET
  title = excluded.title, type = excluded.type, kind = excluded.kind, priority = excluded.priority`

	insertSession = `INSERT INTO sessions (id, ticket_id, work_dir, name, prompt_head, state, state_since,
  state_before_dialog, last_seen_at, instance_id, log_offset,
  transcript_tail, has_stopped_during_turn, priority)
VALUES (?, nullif(?, ''), ?, ?, ?, ?, ?, nullif(?, ''), ?, nullif(?, ''), ?, ?, ?, nullif(?, 0))`

	deleteSession = `DELETE FROM sessions WHERE id = ?`
	deleteTicket  = `DELETE FROM tickets WHERE id = ?`
)

// priorityNumbers holds the number of each priority in the database. A
// higher priority has a higher number. The number of NoPriority stands
// for NULL.
var priorityNumbers = map[model.Priority]int64{
	model.NoPriority:       0,
	model.PriorityMinor:    10,
	model.PriorityMajor:    20,
	model.PriorityCritical: 30,
	model.PriorityBlocker:  40,
}

// ticketRow is a row of the table "tickets". The priority 0 stands for
// NULL.
type ticketRow struct {
	id, title, ticketType, kind string
	priority                    int64
}

// sessionRow is a row of the table "sessions". An empty ticketID,
// stateBeforeDialog or instanceID stands for NULL. So does the priority 0.
type sessionRow struct {
	id, ticketID, workDir, name, promptHead string
	state                                   string
	stateSince                              int64
	stateBeforeDialog                       string
	lastSeenAt                              int64
	instanceID                              string
	logOffset                               int64
	transcriptTail                          string
	hasStoppedDuringTurn                    bool
	priority                                int64
}

// messageRecord is an item of the JSON list in the column
// "transcript_tail".
type messageRecord struct {
	Role model.MessageRole `json:"role"`
	Text string            `json:"text"`
}

// rows holds the rows of both tables by their ID.
type rows struct {
	tickets  map[string]ticketRow
	sessions map[string]sessionRow
}

// statement is one SQL statement with its arguments. A statement without
// arguments may hold several SQL statements.
type statement struct {
	query string
	args  []any
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func execute(ctx context.Context, target executor, statements []statement) error {
	for _, statement := range statements {
		_, err := target.ExecContext(ctx, statement.query, statement.args...)
		if err != nil {
			return err
		}
	}
	return nil
}

func readRows(ctx context.Context, source querier) (rows, error) {
	read := rows{tickets: map[string]ticketRow{}, sessions: map[string]sessionRow{}}
	err := readEach(ctx, source, selectTickets, func(result *sql.Rows) error {
		var row ticketRow
		err := result.Scan(row.columns()...)
		read.tickets[row.id] = row
		return err
	})
	if err != nil {
		return rows{}, err
	}
	err = readEach(ctx, source, selectSessions, func(result *sql.Rows) error {
		var row sessionRow
		err := result.Scan(row.columns()...)
		read.sessions[row.id] = row
		return err
	})
	if err != nil {
		return rows{}, err
	}
	return read, nil
}

func readEach(ctx context.Context, source querier, query string, scan func(*sql.Rows) error) error {
	result, err := source.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { _ = result.Close() }()
	for result.Next() {
		err = scan(result)
		if err != nil {
			return err
		}
	}
	return result.Err()
}

func (r rows) toModel() (*model.Model, error) {
	tickets := make([]model.Ticket, 0, len(r.tickets))
	for _, row := range r.tickets {
		ticket, err := row.toTicket()
		if err != nil {
			return nil, fmt.Errorf("ticket %q: %w", row.id, err)
		}
		tickets = append(tickets, ticket)
	}
	sessions := make([]model.Session, 0, len(r.sessions))
	for _, row := range r.sessions {
		session, err := row.toSession()
		if err != nil {
			return nil, fmt.Errorf("session %q: %w", row.id, err)
		}
		sessions = append(sessions, session)
	}
	return model.New(tickets, sessions)
}

func rowsOfModel(m *model.Model) (rows, error) {
	converted := rows{tickets: map[string]ticketRow{}, sessions: map[string]sessionRow{}}
	for _, ticket := range m.Tickets() {
		row, err := rowOfTicket(ticket)
		if err != nil {
			return rows{}, fmt.Errorf("ticket %q: %w", ticket.ID, err)
		}
		converted.tickets[row.id] = row
	}
	for _, session := range m.Sessions() {
		row, err := rowOfSession(session)
		if err != nil {
			return rows{}, fmt.Errorf("session %q: %w", session.ID, err)
		}
		converted.sessions[row.id] = row
	}
	return converted, nil
}

// difference returns the statements that turn the stored rows into the
// wanted rows. It returns none if the rows are equal.
//
// SQLite checks a unique column after each statement. An instance can move
// from one session to another in one change. So every changed session is
// deleted before any is inserted. A ticket is written before its sessions
// and deleted after them. This fits the foreign key.
func difference(stored, wanted rows) []statement {
	var statements []statement
	for _, id := range slices.Sorted(maps.Keys(wanted.tickets)) {
		row := wanted.tickets[id]
		if stored.tickets[id] != row {
			statements = append(statements, statement{query: writeTicket, args: row.columns()})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(stored.sessions)) {
		if wanted.sessions[id] != stored.sessions[id] {
			statements = append(statements, statement{query: deleteSession, args: []any{id}})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(wanted.sessions)) {
		row := wanted.sessions[id]
		if stored.sessions[id] != row {
			statements = append(statements, statement{query: insertSession, args: row.columns()})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(stored.tickets)) {
		if _, isWanted := wanted.tickets[id]; !isWanted {
			statements = append(statements, statement{query: deleteTicket, args: []any{id}})
		}
	}
	return statements
}

// columns returns pointers to the fields in the order of the columns in
// selectTickets and writeTicket.
func (r *ticketRow) columns() []any {
	return []any{&r.id, &r.title, &r.ticketType, &r.kind, &r.priority}
}

func (r ticketRow) toTicket() (model.Ticket, error) {
	kind, err := model.RecordedTicketKind(model.TicketKind(r.kind))
	if err != nil {
		return model.Ticket{}, err
	}
	priority, err := priorityOfNumber(r.priority)
	if err != nil {
		return model.Ticket{}, err
	}
	return model.Ticket{
		ID:       model.TicketID(r.id),
		Title:    r.title,
		Type:     model.TicketType(r.ticketType),
		Kind:     kind,
		Priority: priority,
	}, nil
}

func rowOfTicket(ticket model.Ticket) (ticketRow, error) {
	priority, err := numberOfPriority(ticket.Priority)
	if err != nil {
		return ticketRow{}, err
	}
	return ticketRow{
		id:         string(ticket.ID),
		title:      ticket.Title,
		ticketType: string(ticket.Type),
		kind:       string(ticket.Kind),
		priority:   priority,
	}, nil
}

// columns returns pointers to the fields in the order of the columns in
// selectSessions and insertSession.
func (r *sessionRow) columns() []any {
	return []any{
		&r.id, &r.ticketID, &r.workDir, &r.name, &r.promptHead, &r.state, &r.stateSince,
		&r.stateBeforeDialog, &r.lastSeenAt, &r.instanceID, &r.logOffset,
		&r.transcriptTail, &r.hasStoppedDuringTurn, &r.priority,
	}
}

func (r sessionRow) toSession() (model.Session, error) {
	priority, err := priorityOfNumber(r.priority)
	if err != nil {
		return model.Session{}, err
	}
	var records []messageRecord
	err = json.Unmarshal([]byte(r.transcriptTail), &records)
	if err != nil {
		return model.Session{}, fmt.Errorf("transcript tail: %w", err)
	}
	var tail []model.TranscriptMessage
	for _, record := range records {
		tail = append(tail, model.TranscriptMessage(record))
	}
	return model.Session{
		ID:                   model.SessionID(r.id),
		TicketID:             model.TicketID(r.ticketID),
		WorkDir:              r.workDir,
		Name:                 r.name,
		PromptHead:           r.promptHead,
		State:                model.SessionState(r.state),
		StateSince:           timeOfMilliseconds(r.stateSince),
		StateBeforeDialog:    model.SessionState(r.stateBeforeDialog),
		LastSeenAt:           timeOfMilliseconds(r.lastSeenAt),
		InstanceID:           model.InstanceID(r.instanceID),
		LogOffset:            model.LogOffset(r.logOffset),
		TranscriptTail:       tail,
		HasStoppedDuringTurn: r.hasStoppedDuringTurn,
		Priority:             priority,
	}, nil
}

func rowOfSession(session model.Session) (sessionRow, error) {
	priority, err := numberOfPriority(session.Priority)
	if err != nil {
		return sessionRow{}, err
	}
	records := make([]messageRecord, 0, len(session.TranscriptTail))
	for _, message := range session.TranscriptTail {
		records = append(records, messageRecord(message))
	}
	tail, err := json.Marshal(records)
	if err != nil {
		return sessionRow{}, err
	}
	return sessionRow{
		id:                   string(session.ID),
		ticketID:             string(session.TicketID),
		workDir:              session.WorkDir,
		name:                 session.Name,
		promptHead:           session.PromptHead,
		state:                string(session.State),
		stateSince:           session.StateSince.UnixMilli(),
		stateBeforeDialog:    string(session.StateBeforeDialog),
		lastSeenAt:           session.LastSeenAt.UnixMilli(),
		instanceID:           string(session.InstanceID),
		logOffset:            int64(session.LogOffset),
		transcriptTail:       string(tail),
		hasStoppedDuringTurn: session.HasStoppedDuringTurn,
		priority:             priority,
	}, nil
}

func timeOfMilliseconds(milliseconds int64) time.Time {
	return time.UnixMilli(milliseconds).UTC()
}

func numberOfPriority(priority model.Priority) (int64, error) {
	number, isKnown := priorityNumbers[priority]
	if !isKnown {
		return 0, fmt.Errorf("%w %q", model.ErrUnknownPriority, priority)
	}
	return number, nil
}

func priorityOfNumber(number int64) (model.Priority, error) {
	for priority, known := range priorityNumbers {
		if known == number {
			return priority, nil
		}
	}
	return model.NoPriority, fmt.Errorf("%w: number %d", model.ErrUnknownPriority, number)
}
