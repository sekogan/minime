package watch

import (
	"context"
	"errors"
	"time"

	"github.com/sekogan/minime/internal/model"
)

type SessionReader interface {
	// SessionSummaries returns all sessions with the priority and the
	// creation time of their tickets.
	SessionSummaries(ctx context.Context) ([]model.SessionSummary, error)
}

type Launcher interface {
	// StartPending returns an error that wraps model.ErrSessionLimit if
	// the limit allows no start.
	StartPending(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error)
}

// Server is the tmux server.
type Server interface {
	IsRunning(ctx context.Context) (bool, error)
}

type Starter struct {
	sessions SessionReader
	launcher Launcher
	server   Server
}

func NewStarter(sessions SessionReader, launcher Launcher, server Server) *Starter {
	return &Starter{sessions: sessions, launcher: launcher, server: server}
}

// Start starts the pending sessions in the order of model.PendingSessions
// until the limit allows no more. The limit is no error. A failed start
// does not stop the next one. Start returns the errors of all failed
// starts. Without a tmux server it starts nothing.
func (s *Starter) Start(ctx context.Context, now time.Time) error {
	isRunning, err := s.server.IsRunning(ctx)
	if err != nil || !isRunning {
		return err
	}
	summaries, err := s.sessions.SessionSummaries(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, pending := range model.PendingSessions(summaries) {
		_, err = s.launcher.StartPending(ctx, pending.Session.ID, now)
		if errors.Is(err, model.ErrSessionLimit) {
			break
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
