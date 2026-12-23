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
  coalesce(state_before_dialog, ''), last_seen_at, coalesce(instance_id, ''),
  has_stopped_during_turn, coalesce(priority, 0)
FROM sessions`

	writeTicket = `INSERT INTO tickets (id, title, type, kind, priority)
VALUES (?, ?, ?, ?, nullif(?, 0))
ON CONFLICT (id) DO UPDATE SET
  title = excluded.title, type = excluded.type, kind = excluded.kind, priority = excluded.priority`

	addInstance    = `INSERT INTO instances (id, log_offset) VALUES (?, 0)`
	updateInstance = `UPDATE instances SET log_offset = ?, foreground_session_id = nullif(?, '') WHERE id = ?`

	writeSession = `INSERT INTO sessions (id, ticket_id, work_dir, name, prompt_head, state, state_since,
  state_before_dialog, last_seen_at, instance_id,
  transcript_tail, has_stopped_during_turn, priority)
VALUES (?, nullif(?, ''), ?, ?, ?, ?, ?, nullif(?, ''), ?, nullif(?, ''), '[]', ?, nullif(?, 0))
ON CONFLICT (id) DO UPDATE SET
  ticket_id = excluded.ticket_id, work_dir = excluded.work_dir, name = excluded.name,
  prompt_head = excluded.prompt_head, state = excluded.state, state_since = excluded.state_since,
  state_before_dialog = excluded.state_before_dialog, last_seen_at = excluded.last_seen_at,
  instance_id = excluded.instance_id,
  has_stopped_during_turn = excluded.has_stopped_during_turn, priority = excluded.priority`

	writeTranscriptTail = `UPDATE sessions SET transcript_tail = ? WHERE id = ?`
	clearForeground     = `UPDATE instances SET foreground_session_id = NULL WHERE id = ?`

	deleteSession  = `DELETE FROM sessions WHERE id = ?`
	deleteInstance = `DELETE FROM instances WHERE id = ?`
	deleteTicket   = `DELETE FROM tickets WHERE id = ?`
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

// instanceRow is a row of the table "instances". An empty
// foregroundSessionID stands for NULL.
type instanceRow struct {
	id                  string
	logOffset           int64
	foregroundSessionID string
}

// sessionRow is a row of the table "sessions" without the column
// "transcript_tail". An empty ticketID, stateBeforeDialog or instanceID
// stands for NULL. So does the priority 0.
type sessionRow struct {
	id, ticketID, workDir, name, promptHead string
	state                                   string
	stateSince                              int64
	stateBeforeDialog                       string
	lastSeenAt                              int64
	instanceID                              string
	hasStoppedDuringTurn                    bool
	priority                                int64
}

// messageRecord is an item of the JSON list in the column
// "transcript_tail".
type messageRecord struct {
	Role model.MessageRole `json:"role"`
	Text string            `json:"text"`
}

// rows holds the rows of all tables by their ID. changedTails holds the new
// values of the column "transcript_tail" by the ID of the session. Rows
// that are read from the database have none.
type rows struct {
	tickets      map[string]ticketRow
	instances    map[string]instanceRow
	sessions     map[string]sessionRow
	changedTails map[string]string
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
	read := rows{tickets: map[string]ticketRow{}, instances: map[string]instanceRow{}, sessions: map[string]sessionRow{}}
	err := readEach(ctx, source, selectTickets, func(result *sql.Rows) error {
		var row ticketRow
		err := result.Scan(row.columns()...)
		read.tickets[row.id] = row
		return err
	})
	if err != nil {
		return rows{}, err
	}
	err = readEach(ctx, source, selectInstances, func(result *sql.Rows) error {
		var row instanceRow
		err := result.Scan(row.columns()...)
		read.instances[row.id] = row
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
			return nil, err
		}
		tickets = append(tickets, ticket)
	}
	instances := make([]model.Instance, 0, len(r.instances))
	for _, row := range r.instances {
		instance, err := row.toInstance()
		if err != nil {
			return nil, err
		}
		instances = append(instances, instance)
	}
	sessions := make([]model.Session, 0, len(r.sessions))
	for _, row := range r.sessions {
		session, err := row.toSession()
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return model.New(tickets, instances, sessions)
}

func rowsFromModel(m *model.Model) (rows, error) {
	converted := rows{tickets: map[string]ticketRow{}, instances: map[string]instanceRow{}, sessions: map[string]sessionRow{}, changedTails: map[string]string{}}
	for _, ticket := range m.Tickets() {
		row, err := newTicketRow(ticket)
		if err != nil {
			return rows{}, fmt.Errorf("ticket %q: %w", ticket.ID, err)
		}
		converted.tickets[row.id] = row
	}
	for _, instance := range m.Instances() {
		converted.instances[string(instance.ID)] = instanceRow{
			id:                  string(instance.ID),
			logOffset:           int64(instance.LogOffset),
			foregroundSessionID: string(instance.ForegroundSessionID),
		}
	}
	for _, session := range m.Sessions() {
		row, err := newSessionRow(session)
		if err != nil {
			return rows{}, fmt.Errorf("session %q: %w", session.ID, err)
		}
		converted.sessions[row.id] = row
	}
	for id, tail := range m.ChangedTranscriptTails() {
		encoded, err := encodeTranscriptTail(tail)
		if err != nil {
			return rows{}, fmt.Errorf("transcript tail of session %q: %w", id, err)
		}
		converted.changedTails[string(id)] = encoded
	}
	return converted, nil
}

// difference returns the statements that turn the stored rows into the
// wanted rows and write the new transcript tails. It returns none if the
// rows are equal and no tail is new.
//
// A changed session is updated in place. So it keeps its transcript tail.
// SQLite checks a foreign key after each statement. A ticket and an
// instance are written before their sessions and deleted after them. A
// foreground session must be in its instance. So a foreground that changes
// is cleared before any session is written and set after all of them. A
// tail is written after its session.
func difference(stored, wanted rows) []statement {
	var statements []statement
	for _, id := range slices.Sorted(maps.Keys(wanted.tickets)) {
		row := wanted.tickets[id]
		if stored.tickets[id] != row {
			statements = append(statements, statement{query: writeTicket, args: row.columns()})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(stored.instances)) {
		if wanted.instances[id].foregroundSessionID != stored.instances[id].foregroundSessionID {
			statements = append(statements, statement{query: clearForeground, args: []any{id}})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(wanted.instances)) {
		if _, ok := stored.instances[id]; !ok {
			statements = append(statements, statement{query: addInstance, args: []any{id}})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(stored.sessions)) {
		if _, ok := wanted.sessions[id]; !ok {
			statements = append(statements, statement{query: deleteSession, args: []any{id}})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(wanted.sessions)) {
		row := wanted.sessions[id]
		if stored.sessions[id] != row {
			statements = append(statements, statement{query: writeSession, args: row.columns()})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(wanted.instances)) {
		row := wanted.instances[id]
		if stored.instances[id] != row {
			statements = append(statements, statement{query: updateInstance, args: []any{row.logOffset, row.foregroundSessionID, id}})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(wanted.changedTails)) {
		statements = append(statements, statement{query: writeTranscriptTail, args: []any{wanted.changedTails[id], id}})
	}
	for _, id := range slices.Sorted(maps.Keys(stored.instances)) {
		if _, ok := wanted.instances[id]; !ok {
			statements = append(statements, statement{query: deleteInstance, args: []any{id}})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(stored.tickets)) {
		if _, ok := wanted.tickets[id]; !ok {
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
	priority, err := decodePriority(r.priority)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("ticket %q: %w", r.id, err)
	}
	ticket := model.Ticket{
		ID:       model.TicketID(r.id),
		Title:    r.title,
		Type:     model.TicketType(r.ticketType),
		Kind:     model.TicketKind(r.kind),
		Priority: priority,
	}
	return ticket, ticket.Validate()
}

func newTicketRow(ticket model.Ticket) (ticketRow, error) {
	priority, err := encodePriority(ticket.Priority)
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
// selectSessions and writeSession.
func (r *sessionRow) columns() []any {
	return []any{
		&r.id, &r.ticketID, &r.workDir, &r.name, &r.promptHead, &r.state, &r.stateSince,
		&r.stateBeforeDialog, &r.lastSeenAt, &r.instanceID,
		&r.hasStoppedDuringTurn, &r.priority,
	}
}

func (r sessionRow) toSession() (model.Session, error) {
	priority, err := decodePriority(r.priority)
	if err != nil {
		return model.Session{}, fmt.Errorf("session %q: %w", r.id, err)
	}
	session := model.Session{
		ID:                   model.SessionID(r.id),
		TicketID:             model.TicketID(r.ticketID),
		WorkDir:              r.workDir,
		Name:                 r.name,
		PromptHead:           r.promptHead,
		State:                model.SessionState(r.state),
		StateSince:           timeFromMillis(r.stateSince),
		StateBeforeDialog:    model.SessionState(r.stateBeforeDialog),
		LastSeenAt:           timeFromMillis(r.lastSeenAt),
		InstanceID:           model.InstanceID(r.instanceID),
		HasStoppedDuringTurn: r.hasStoppedDuringTurn,
		Priority:             priority,
	}
	return session, session.Validate()
}

func newSessionRow(session model.Session) (sessionRow, error) {
	priority, err := encodePriority(session.Priority)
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
		hasStoppedDuringTurn: session.HasStoppedDuringTurn,
		priority:             priority,
	}, nil
}

// columns returns pointers to the fields in the order of the columns in
// instanceColumns.
func (r *instanceRow) columns() []any {
	return []any{&r.id, &r.logOffset, &r.foregroundSessionID}
}

func (r instanceRow) toInstance() (model.Instance, error) {
	instance := model.Instance{
		ID:                  model.InstanceID(r.id),
		LogOffset:           model.LogOffset(r.logOffset),
		ForegroundSessionID: model.SessionID(r.foregroundSessionID),
	}
	return instance, instance.Validate()
}

func encodeTranscriptTail(tail []model.TranscriptMessage) (string, error) {
	records := make([]messageRecord, 0, len(tail))
	for _, message := range tail {
		records = append(records, messageRecord(message))
	}
	encoded, err := json.Marshal(records)
	return string(encoded), err
}

func decodeTranscriptTail(encoded string) ([]model.TranscriptMessage, error) {
	var records []messageRecord
	err := json.Unmarshal([]byte(encoded), &records)
	if err != nil {
		return nil, err
	}
	var tail []model.TranscriptMessage
	for _, record := range records {
		tail = append(tail, model.TranscriptMessage(record))
	}
	return tail, nil
}

func timeFromMillis(milliseconds int64) time.Time {
	return time.UnixMilli(milliseconds).UTC()
}

func encodePriority(priority model.Priority) (int64, error) {
	number, ok := priorityNumbers[priority]
	if !ok {
		return 0, fmt.Errorf("%w %q", model.ErrUnknownPriority, priority)
	}
	return number, nil
}

func decodePriority(number int64) (model.Priority, error) {
	for priority, known := range priorityNumbers {
		if known == number {
			return priority, nil
		}
	}
	return model.NoPriority, fmt.Errorf("%w: number %d", model.ErrUnknownPriority, number)
}
