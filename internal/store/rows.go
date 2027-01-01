package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sekogan/minime/internal/model"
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

// ticketRow is a row of the table "tickets". The priority 0 stands for NULL.
// So does the 0 in each of the times.
type ticketRow struct {
	id, title, ticketType, kind string
	priority                    int64
	createdAt, updatedAt        int64
	activityAt, expiredAt       int64
	removedAt                   int64
}

// instanceRow is a row of the table "instances". An empty
// foregroundSessionID stands for NULL.
type instanceRow struct {
	id                  string
	logOffset           int64
	foregroundSessionID string
	isPendingStart      bool
}

// sessionRow is a row of the table "sessions" without the column
// "transcript_tail". In ticketID, instanceID, initialPrompt and
// creatorSessionID an empty text stands for NULL. In priority and createdAt
// a 0 stands for NULL. The same holds for startFailedAt and parkedAt. It also
// holds for expiredAt and removedAt.
type sessionRow struct {
	id, ticketID, workDir, name, promptHead string
	state                                   string
	stateSince                              int64
	lastSeenAt                              int64
	instanceID                              string
	hasStoppedDuringTurn                    bool
	priority                                int64
	initialPrompt                           string
	creatorSessionID                        string
	createdAt                               int64
	startFailedAt                           int64
	parkedAt                                int64
	expiredAt                               int64
	removedAt                               int64
}

// messageRecord is an item of the JSON list in the column
// "transcript_tail".
type messageRecord struct {
	Role model.MessageRole `json:"role"`
	Text string            `json:"text"`
}

// statement is one SQL statement with its arguments. A statement without
// arguments may hold several SQL statements.
type statement struct {
	query string
	args  []any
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

// columns returns pointers to the fields in the order of the columns in
// ticketColumns.
func (r *ticketRow) columns() []any {
	return []any{&r.id, &r.title, &r.ticketType, &r.kind, &r.priority, &r.createdAt, &r.updatedAt, &r.activityAt, &r.expiredAt, &r.removedAt}
}

func (r ticketRow) toTicket() (model.Ticket, error) {
	priority, err := decodePriority(r.priority)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("ticket %q: %w", r.id, err)
	}
	ticket := model.Ticket{
		ID:         model.TicketID(r.id),
		Title:      r.title,
		Type:       model.TicketType(r.ticketType),
		Kind:       model.TicketKind(r.kind),
		Priority:   priority,
		CreatedAt:  optionalTimeFromMillis(r.createdAt),
		UpdatedAt:  optionalTimeFromMillis(r.updatedAt),
		ActivityAt: optionalTimeFromMillis(r.activityAt),
		ExpiredAt:  optionalTimeFromMillis(r.expiredAt),
		RemovedAt:  optionalTimeFromMillis(r.removedAt),
	}
	return ticket, ticket.Validate()
}

func newTicketRow(ticket model.Ticket) (ticketRow, error) {
	err := ticket.Validate()
	if err != nil {
		return ticketRow{}, err
	}
	priority, err := encodePriority(ticket.Priority)
	if err != nil {
		return ticketRow{}, err
	}
	row := ticketRow{
		id:         string(ticket.ID),
		title:      ticket.Title,
		ticketType: string(ticket.Type),
		kind:       string(ticket.Kind),
		priority:   priority,
		createdAt:  optionalMillisFromTime(ticket.CreatedAt),
		updatedAt:  optionalMillisFromTime(ticket.UpdatedAt),
		activityAt: optionalMillisFromTime(ticket.ActivityAt),
		expiredAt:  optionalMillisFromTime(ticket.ExpiredAt),
		removedAt:  optionalMillisFromTime(ticket.RemovedAt),
	}
	return row, nil
}

// columns returns pointers to the fields in the order of the columns in
// sessionColumns.
func (r *sessionRow) columns() []any {
	return []any{
		&r.id, &r.ticketID, &r.workDir, &r.name, &r.promptHead, &r.state, &r.stateSince,
		&r.lastSeenAt, &r.instanceID,
		&r.hasStoppedDuringTurn, &r.priority, &r.initialPrompt,
		&r.creatorSessionID, &r.createdAt, &r.startFailedAt, &r.parkedAt, &r.expiredAt, &r.removedAt,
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
		LastSeenAt:           timeFromMillis(r.lastSeenAt),
		InstanceID:           model.InstanceID(r.instanceID),
		HasStoppedDuringTurn: r.hasStoppedDuringTurn,
		Priority:             priority,
		InitialPrompt:        r.initialPrompt,
		CreatorSessionID:     model.SessionID(r.creatorSessionID),
		CreatedAt:            optionalTimeFromMillis(r.createdAt),
		StartFailedAt:        optionalTimeFromMillis(r.startFailedAt),
		ParkedAt:             optionalTimeFromMillis(r.parkedAt),
		ExpiredAt:            optionalTimeFromMillis(r.expiredAt),
		RemovedAt:            optionalTimeFromMillis(r.removedAt),
	}
	return session, session.Validate()
}

func newSessionRow(session model.Session) (sessionRow, error) {
	err := session.Validate()
	if err != nil {
		return sessionRow{}, err
	}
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
		lastSeenAt:           session.LastSeenAt.UnixMilli(),
		instanceID:           string(session.InstanceID),
		hasStoppedDuringTurn: session.HasStoppedDuringTurn,
		priority:             priority,
		initialPrompt:        session.InitialPrompt,
		creatorSessionID:     string(session.CreatorSessionID),
		createdAt:            optionalMillisFromTime(session.CreatedAt),
		startFailedAt:        optionalMillisFromTime(session.StartFailedAt),
		parkedAt:             optionalMillisFromTime(session.ParkedAt),
		expiredAt:            optionalMillisFromTime(session.ExpiredAt),
		removedAt:            optionalMillisFromTime(session.RemovedAt),
	}, nil
}

// columns returns pointers to the fields in the order of the columns in
// instanceColumns.
func (r *instanceRow) columns() []any {
	return []any{&r.id, &r.logOffset, &r.foregroundSessionID, &r.isPendingStart}
}

func (r instanceRow) toInstance() (model.Instance, error) {
	instance := model.Instance{
		ID:                  model.InstanceID(r.id),
		LogOffset:           model.LogOffset(r.logOffset),
		ForegroundSessionID: model.SessionID(r.foregroundSessionID),
		IsPendingStart:      r.isPendingStart,
	}
	return instance, instance.Validate()
}

func newInstanceRow(instance model.Instance) (instanceRow, error) {
	err := instance.Validate()
	if err != nil {
		return instanceRow{}, err
	}
	return instanceRow{
		id:                  string(instance.ID),
		logOffset:           int64(instance.LogOffset),
		foregroundSessionID: string(instance.ForegroundSessionID),
		isPendingStart:      instance.IsPendingStart,
	}, nil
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

func optionalTimeFromMillis(milliseconds int64) time.Time {
	if milliseconds == 0 {
		return time.Time{}
	}
	return timeFromMillis(milliseconds)
}

func optionalMillisFromTime(moment time.Time) int64 {
	if moment.IsZero() {
		return 0
	}
	return moment.UnixMilli()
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
