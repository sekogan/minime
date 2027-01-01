package store

import (
	"context"
	"errors"
	"fmt"

	"modernc.org/sqlite"

	"github.com/sekogan/minime/internal/model"
)

const (
	insertTicket = `INSERT INTO tickets (id, title, type, kind, priority, created_at, updated_at, activity_at,
  expired_at)
VALUES (?1, ?2, ?3, ?4, nullif(?5, 0), nullif(?6, 0), nullif(?7, 0), nullif(?8, 0), nullif(?9, 0))`
	updateTicket = `UPDATE tickets SET title = ?2, type = ?3, kind = ?4, priority = nullif(?5, 0),
  created_at = nullif(?6, 0), updated_at = nullif(?7, 0), activity_at = nullif(?8, 0),
  expired_at = nullif(?9, 0)
WHERE id = ?1`
	updateTicketActivity = `UPDATE tickets SET activity_at = nullif(?2, 0), expired_at = nullif(?3, 0) WHERE id = ?1`
	deleteTicket         = `DELETE FROM tickets WHERE id = ?`

	insertInstance = `INSERT INTO instances (id, log_offset, foreground_session_id, is_pending_start) VALUES (?1, ?2, nullif(?3, ''), ?4)`
	updateInstance = `UPDATE instances SET log_offset = ?2, foreground_session_id = nullif(?3, ''), is_pending_start = ?4 WHERE id = ?1`
	deleteInstance = `DELETE FROM instances WHERE id = ?`

	insertSession = `INSERT INTO sessions (id, ticket_id, work_dir, name, prompt_head, state, state_since,
  last_seen_at, instance_id, transcript_tail, has_stopped_during_turn, priority, initial_prompt,
  creator_session_id, created_at, start_failed_at, parked_at, expired_at)
VALUES (?1, nullif(?2, ''), ?3, ?4, ?5, ?6, ?7, ?8, nullif(?9, ''), '[]', ?10, nullif(?11, 0), nullif(?12, ''),
  nullif(?13, ''), nullif(?14, 0), nullif(?15, 0), nullif(?16, 0), nullif(?17, 0))`
	updateSession = `UPDATE sessions SET ticket_id = nullif(?2, ''), work_dir = ?3, name = ?4, prompt_head = ?5,
  state = ?6, state_since = ?7, last_seen_at = ?8, instance_id = nullif(?9, ''),
  has_stopped_during_turn = ?10, priority = nullif(?11, 0), initial_prompt = nullif(?12, ''),
  creator_session_id = nullif(?13, ''), created_at = nullif(?14, 0), start_failed_at = nullif(?15, 0),
  parked_at = nullif(?16, 0), expired_at = nullif(?17, 0)
WHERE id = ?1`
	updateTranscriptTail = `UPDATE sessions SET transcript_tail = ? WHERE id = ?`
	deleteSession        = `DELETE FROM sessions WHERE id = ?`
)

// The extended result codes of SQLite for a broken constraint.
const (
	constraintForeignKey = 787
	constraintPrimaryKey = 1555
	constraintUnique     = 2067
)

// AddInstance adds the instance. A stored ID is an error that wraps
// model.ErrAlreadyExists.
func (s *Store) AddInstance(ctx context.Context, instance model.Instance) error {
	row, err := newInstanceRow(instance)
	if err != nil {
		return err
	}
	return s.add(ctx, insertInstance, "instance", row.id, row.columns())
}

// UpdateInstance replaces the stored instance with the same ID. An unknown
// ID is an error that wraps model.ErrNotFound.
func (s *Store) UpdateInstance(ctx context.Context, instance model.Instance) error {
	row, err := newInstanceRow(instance)
	if err != nil {
		return err
	}
	found, err := s.write(ctx, updateInstance, row.columns()...)
	return requireFound(found, err, "instance", row.id)
}

// RemoveInstance removes the instance. An unknown ID is an error that
// wraps model.ErrNotFound. Outside Update an instance with a session is an
// error that wraps model.ErrInUse.
func (s *Store) RemoveInstance(ctx context.Context, instanceID model.InstanceID) error {
	return s.remove(ctx, deleteInstance, "instance", string(instanceID))
}

// AddSession adds the session with an empty transcript tail. A stored ID
// is an error that wraps model.ErrAlreadyExists.
func (s *Store) AddSession(ctx context.Context, session model.Session) error {
	row, err := newSessionRow(session)
	if err != nil {
		return err
	}
	return s.add(ctx, insertSession, "session", row.id, row.columns())
}

// UpdateSession replaces the stored session with the same ID. It keeps the
// transcript tail. An unknown ID is an error that wraps model.ErrNotFound.
func (s *Store) UpdateSession(ctx context.Context, session model.Session) error {
	row, err := newSessionRow(session)
	if err != nil {
		return err
	}
	found, err := s.write(ctx, updateSession, row.columns()...)
	return requireFound(found, err, "session", row.id)
}

// RemoveSession removes the session with its transcript tail. An unknown
// ID is an error that wraps model.ErrNotFound. Outside Update a foreground
// session is an error that wraps model.ErrInUse.
func (s *Store) RemoveSession(ctx context.Context, sessionID model.SessionID) error {
	return s.remove(ctx, deleteSession, "session", string(sessionID))
}

// UpdateTranscriptTail replaces the transcript tail of the session. An
// unknown ID is an error that wraps model.ErrNotFound.
func (s *Store) UpdateTranscriptTail(ctx context.Context, sessionID model.SessionID, tail []model.TranscriptMessage) error {
	encoded, err := encodeTranscriptTail(tail)
	if err != nil {
		return fmt.Errorf("transcript tail of session %q: %w", sessionID, err)
	}
	found, err := s.write(ctx, updateTranscriptTail, encoded, string(sessionID))
	return requireFound(found, err, "session", string(sessionID))
}

// AddTicket adds the ticket. A stored ID is an error that wraps
// model.ErrAlreadyExists.
func (s *Store) AddTicket(ctx context.Context, ticket model.Ticket) error {
	row, err := newTicketRow(ticket)
	if err != nil {
		return err
	}
	return s.add(ctx, insertTicket, "ticket", row.id, row.columns())
}

// UpdateTicket updates the stored ticket with the same ID by the rule of
// model.Ticket.Update. Older data is not an error. The ActivityAt and the
// ExpiredAt stay. The sessions of the ticket stay linked to it. An unknown
// ID is an error that wraps model.ErrNotFound.
func (s *Store) UpdateTicket(ctx context.Context, ticket model.Ticket) error {
	if !s.isUpdating {
		return s.Update(ctx, func() error { return s.UpdateTicket(ctx, ticket) })
	}
	err := ticket.Validate()
	if err != nil {
		return err
	}
	stored, err := s.TicketByID(ctx, ticket.ID)
	if err != nil {
		return err
	}
	row, err := newTicketRow(stored.Update(ticket))
	if err != nil {
		return err
	}
	found, err := s.write(ctx, updateTicket, row.columns()...)
	return requireFound(found, err, "ticket", row.id)
}

// UpdateTicketActivity stores the ActivityAt and the ExpiredAt of the
// ticket. It keeps all other stored data. An unknown ID is an error that wraps
// model.ErrNotFound.
func (s *Store) UpdateTicketActivity(ctx context.Context, ticket model.Ticket) error {
	row, err := newTicketRow(ticket)
	if err != nil {
		return err
	}
	found, err := s.write(ctx, updateTicketActivity, row.id, row.activityAt, row.expiredAt)
	return requireFound(found, err, "ticket", row.id)
}

// RemoveTicket removes the ticket. An unknown ID is an error that wraps
// model.ErrNotFound. Outside Update a ticket with a session is an error
// that wraps model.ErrInUse.
func (s *Store) RemoveTicket(ctx context.Context, ticketID model.TicketID) error {
	return s.remove(ctx, deleteTicket, "ticket", string(ticketID))
}

func (s *Store) add(ctx context.Context, query, kind, id string, columns []any) error {
	_, err := s.write(ctx, query, columns...)
	if isStoredID(err) {
		return fmt.Errorf("%s %q: %w", kind, id, model.ErrAlreadyExists)
	}
	return err
}

// remove returns model.ErrInUse only outside Update. Update checks the
// references at its end.
func (s *Store) remove(ctx context.Context, query, kind, id string) error {
	found, err := s.write(ctx, query, id)
	if errors.Is(err, errBrokenReference) {
		return fmt.Errorf("%s %q: %w", kind, id, model.ErrInUse)
	}
	return requireFound(found, err, kind, id)
}

// write runs one statement and reports whether it changed a row. Outside
// Update the statement is an Update of its own.
func (s *Store) write(ctx context.Context, query string, args ...any) (found bool, err error) {
	if !s.isUpdating {
		err = s.Update(ctx, func() error {
			found, err = s.write(ctx, query, args...)
			return err
		})
		return found, err
	}
	result, err := s.conn.ExecContext(ctx, query, args...)
	if err != nil {
		return false, s.withPath(err)
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

func requireFound(found bool, err error, kind, id string) error {
	if err == nil && !found {
		return fmt.Errorf("%s %q: %w", kind, id, model.ErrNotFound)
	}
	return err
}

// isStoredID accepts two codes. A stored session with the same instance
// breaks the index on both columns first.
func isStoredID(err error) bool {
	code := constraintCode(err)
	return code == constraintPrimaryKey || code == constraintUnique
}

func constraintCode(err error) int {
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		return sqliteErr.Code()
	}
	return 0
}
