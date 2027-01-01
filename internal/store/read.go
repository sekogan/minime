package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/sekogan/minime/internal/model"
)

const (
	ticketColumns = `t.id, t.title, t.type, t.kind, coalesce(t.priority, 0), coalesce(t.created_at, 0), coalesce(t.updated_at, 0),
  coalesce(t.activity_at, 0), coalesce(t.expired_at, 0), coalesce(t.removed_at, 0)`
	instanceColumns = `i.id, i.log_offset, coalesce(i.foreground_session_id, ''), i.is_pending_start`
	// sessionColumns hold no NULL. So they also fit a LEFT JOIN that finds
	// no session.
	sessionColumns = `coalesce(s.id, ''), coalesce(s.ticket_id, ''), coalesce(s.work_dir, ''), coalesce(s.name, ''),
  coalesce(s.prompt_head, ''), coalesce(s.state, ''), coalesce(s.state_since, 0),
  coalesce(s.last_seen_at, 0), coalesce(s.instance_id, ''),
  coalesce(s.has_stopped_during_turn, 0), coalesce(s.priority, 0), coalesce(s.initial_prompt, ''),
  coalesce(s.creator_session_id, ''), coalesce(s.created_at, 0), coalesce(s.start_failed_at, 0),
  coalesce(s.parked_at, 0), coalesce(s.expired_at, 0), coalesce(s.removed_at, 0)`

	selectSessionByID       = `SELECT ` + sessionColumns + ` FROM sessions s WHERE s.id = ?`
	selectForegroundSession = `SELECT ` + sessionColumns + `
FROM instances i JOIN sessions s ON s.id = i.foreground_session_id WHERE i.id = ?`
	selectLiveSessions     = `SELECT ` + sessionColumns + ` FROM sessions s WHERE s.instance_id IS NOT NULL ORDER BY s.id`
	selectPendingByCreator = `SELECT coalesce(creator_session_id, ''), count(*) FROM sessions
WHERE state = ? AND removed_at IS NULL GROUP BY creator_session_id`
	selectSummaries = `SELECT ` + sessionColumns + `, coalesce(t.priority, 0), coalesce(t.created_at, 0)
FROM sessions s LEFT JOIN tickets t ON t.id = s.ticket_id ORDER BY s.id`

	selectInstanceByID = `SELECT ` + instanceColumns + ` FROM instances i WHERE i.id = ?`
	selectInstances    = `SELECT ` + instanceColumns + ` FROM instances i ORDER BY i.id`

	selectTicketByID         = `SELECT ` + ticketColumns + ` FROM tickets t WHERE t.id = ?`
	selectTicketWithSessions = `SELECT ` + ticketColumns + `, s.id IS NOT NULL, ` + sessionColumns + `
FROM tickets t LEFT JOIN sessions s ON s.ticket_id = t.id WHERE t.id = ? ORDER BY s.id`
	selectTicketSummaries = `SELECT ` + ticketColumns + `, count(s.id) FILTER (WHERE s.removed_at IS NULL),
  max(s.state_since) FILTER (WHERE s.removed_at IS NULL), count(s.removed_at)
FROM tickets t LEFT JOIN sessions s ON s.ticket_id = t.id GROUP BY t.id ORDER BY t.id`

	selectWorkDirs = `SELECT work_dir, coalesce(ticket_id, ''), max(state_since)
FROM sessions WHERE removed_at IS NULL GROUP BY work_dir, ticket_id ORDER BY work_dir, ticket_id`
	selectTranscriptTail = `SELECT transcript_tail FROM sessions WHERE id = ?`
)

// SessionByID returns the session with this ID. An unknown ID is an error
// that wraps model.ErrNotFound.
func (s *Store) SessionByID(ctx context.Context, sessionID model.SessionID) (model.Session, error) {
	session, err := s.readSession(ctx, selectSessionByID, string(sessionID))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Session{}, fmt.Errorf("session %q: %w", sessionID, model.ErrNotFound)
	}
	return session, err
}

// ForegroundSession returns the session that the window of the instance
// shows. An unknown instance and an instance without a foreground session
// are errors that wrap model.ErrNotFound.
func (s *Store) ForegroundSession(ctx context.Context, instanceID model.InstanceID) (model.Session, error) {
	session, err := s.readSession(ctx, selectForegroundSession, string(instanceID))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Session{}, fmt.Errorf("foreground session of instance %q: %w", instanceID, model.ErrNotFound)
	}
	return session, err
}

// LiveSessions returns the sessions that have an instance, ordered by ID.
func (s *Store) LiveSessions(ctx context.Context) ([]model.Session, error) {
	var sessions []model.Session
	err := s.readEach(ctx, selectLiveSessions, nil, func(result *sql.Rows) error {
		var row sessionRow
		err := result.Scan(row.columns()...)
		if err != nil {
			return err
		}
		session, err := row.toSession()
		sessions = append(sessions, session)
		return err
	})
	return sessions, err
}

// PendingByCreator returns the number of pending sessions of each creator. It
// leaves out the removed ones. The empty ID stands for the sessions without a
// creator.
func (s *Store) PendingByCreator(ctx context.Context) (map[model.SessionID]int, error) {
	counts := map[model.SessionID]int{}
	err := s.readEach(ctx, selectPendingByCreator, []any{string(model.StatePending)}, func(result *sql.Rows) error {
		var creatorID string
		var count int
		err := result.Scan(&creatorID, &count)
		counts[model.SessionID(creatorID)] = count
		return err
	})
	return counts, err
}

// SessionSummaries returns all sessions ordered by ID. The removed ones are among
// them. Each has the priority and the creation time of its ticket.
func (s *Store) SessionSummaries(ctx context.Context) ([]model.SessionSummary, error) {
	var summaries []model.SessionSummary
	err := s.readEach(ctx, selectSummaries, nil, func(result *sql.Rows) error {
		var row sessionRow
		var ticketPriority, ticketCreatedAt int64
		err := result.Scan(append(row.columns(), &ticketPriority, &ticketCreatedAt)...)
		if err != nil {
			return err
		}
		session, err := row.toSession()
		if err != nil {
			return err
		}
		priority, err := decodePriority(ticketPriority)
		if err != nil {
			return fmt.Errorf("ticket %q: %w", row.ticketID, err)
		}
		summaries = append(summaries, model.SessionSummary{
			Session:         session,
			TicketPriority:  priority,
			TicketCreatedAt: optionalTimeFromMillis(ticketCreatedAt),
		})
		return nil
	})
	return summaries, err
}

// Instances returns all instances ordered by ID.
func (s *Store) Instances(ctx context.Context) ([]model.Instance, error) {
	var instances []model.Instance
	err := s.readEach(ctx, selectInstances, nil, func(result *sql.Rows) error {
		var row instanceRow
		err := result.Scan(row.columns()...)
		if err != nil {
			return err
		}
		instance, err := row.toInstance()
		instances = append(instances, instance)
		return err
	})
	return instances, err
}

// InstanceByID returns the instance with this ID. An unknown ID is an error
// that wraps model.ErrNotFound.
func (s *Store) InstanceByID(ctx context.Context, instanceID model.InstanceID) (model.Instance, error) {
	var row instanceRow
	err := s.conn.QueryRowContext(ctx, selectInstanceByID, string(instanceID)).Scan(row.columns()...)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Instance{}, fmt.Errorf("instance %q: %w", instanceID, model.ErrNotFound)
	}
	if err != nil {
		return model.Instance{}, s.withPath(err)
	}
	instance, err := row.toInstance()
	if err != nil {
		return model.Instance{}, s.withPath(err)
	}
	return instance, nil
}

// TicketByID returns the ticket with this ID. An unknown ID is an error
// that wraps model.ErrNotFound.
func (s *Store) TicketByID(ctx context.Context, ticketID model.TicketID) (model.Ticket, error) {
	var row ticketRow
	err := s.conn.QueryRowContext(ctx, selectTicketByID, string(ticketID)).Scan(row.columns()...)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Ticket{}, fmt.Errorf("ticket %q: %w", ticketID, model.ErrNotFound)
	}
	if err != nil {
		return model.Ticket{}, s.withPath(err)
	}
	ticket, err := row.toTicket()
	if err != nil {
		return model.Ticket{}, s.withPath(err)
	}
	return ticket, nil
}

// TicketWithSessions returns the ticket and its sessions ordered by ID. The
// removed sessions are among them. An unknown ID is an error that wraps
// model.ErrNotFound.
func (s *Store) TicketWithSessions(ctx context.Context, ticketID model.TicketID) (model.Ticket, []model.Session, error) {
	var storedTicket ticketRow
	var sessions []model.Session
	found := false
	err := s.readEach(ctx, selectTicketWithSessions, []any{string(ticketID)}, func(result *sql.Rows) error {
		found = true
		var hasSession bool
		var row sessionRow
		err := result.Scan(slices.Concat(storedTicket.columns(), []any{&hasSession}, row.columns())...)
		if err != nil || !hasSession {
			return err
		}
		session, err := row.toSession()
		sessions = append(sessions, session)
		return err
	})
	if err != nil {
		return model.Ticket{}, nil, err
	}
	if !found {
		return model.Ticket{}, nil, fmt.Errorf("ticket %q: %w", ticketID, model.ErrNotFound)
	}
	ticket, err := storedTicket.toTicket()
	if err != nil {
		return model.Ticket{}, nil, s.withPath(err)
	}
	return ticket, sessions, nil
}

// TicketSummaries returns all tickets ordered by ID. The removed ones are among
// them. Each has the numbers and the last activity of its sessions.
func (s *Store) TicketSummaries(ctx context.Context) ([]model.TicketSummary, error) {
	var summaries []model.TicketSummary
	err := s.readEach(ctx, selectTicketSummaries, nil, func(result *sql.Rows) error {
		var row ticketRow
		var summary model.TicketSummary
		var lastActivity sql.NullInt64
		err := result.Scan(append(row.columns(), &summary.SessionCount, &lastActivity, &summary.RemovedSessionCount)...)
		if err != nil {
			return err
		}
		summary.Ticket, err = row.toTicket()
		if lastActivity.Valid {
			summary.LastActivity = timeFromMillis(lastActivity.Int64)
		}
		summaries = append(summaries, summary)
		return err
	})
	return summaries, err
}

// WorkDirs returns the work directories of all sessions that are not removed. It
// returns one item for each pair of a directory and a ticket.
func (s *Store) WorkDirs(ctx context.Context) ([]model.WorkDirUse, error) {
	var uses []model.WorkDirUse
	err := s.readEach(ctx, selectWorkDirs, nil, func(result *sql.Rows) error {
		var workDir, ticketID string
		var lastActivity int64
		err := result.Scan(&workDir, &ticketID, &lastActivity)
		uses = append(uses, model.WorkDirUse{WorkDir: workDir, TicketID: model.TicketID(ticketID), LastActivity: timeFromMillis(lastActivity)})
		return err
	})
	return uses, err
}

// TranscriptTail returns the last messages of the transcript at the last
// end of a turn, oldest first. The tail is empty if the last end of a turn
// carried none or if no turn ended yet. An unknown session is an error
// that wraps model.ErrNotFound.
func (s *Store) TranscriptTail(ctx context.Context, sessionID model.SessionID) ([]model.TranscriptMessage, error) {
	var encoded string
	err := s.conn.QueryRowContext(ctx, selectTranscriptTail, string(sessionID)).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session %q: %w", sessionID, model.ErrNotFound)
	}
	if err != nil {
		return nil, s.withPath(err)
	}
	tail, err := decodeTranscriptTail(encoded)
	if err != nil {
		return nil, s.withPath(fmt.Errorf("transcript tail of session %q: %w", sessionID, err))
	}
	return tail, nil
}

func (s *Store) readSession(ctx context.Context, query, id string) (model.Session, error) {
	var row sessionRow
	err := s.conn.QueryRowContext(ctx, query, id).Scan(row.columns()...)
	if err != nil {
		return model.Session{}, s.withPath(err)
	}
	session, err := row.toSession()
	if err != nil {
		return model.Session{}, s.withPath(err)
	}
	return session, nil
}

func (s *Store) readEach(ctx context.Context, query string, args []any, scan func(*sql.Rows) error) error {
	result, err := s.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return s.withPath(err)
	}
	defer func() { _ = result.Close() }()
	for result.Next() {
		err = scan(result)
		if err != nil {
			return s.withPath(err)
		}
	}
	err = result.Err()
	if err != nil {
		return s.withPath(err)
	}
	return nil
}
