package watch

import (
	"context"
	"errors"
	"time"

	"github.com/sekogan/minime/internal/model"
)

type SessionReader interface {
	// SessionSummaries returns all sessions with the priority and the
	// creation time of their tickets. The removed sessions are among them.
	SessionSummaries(ctx context.Context) ([]model.SessionSummary, error)
}

type Launcher interface {
	// StartPending returns an error that wraps model.ErrSessionLimit if
	// a limit allows no start. A removed session is an error that wraps
	// model.ErrNotFound.
	StartPending(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error)
}

type Starter struct {
	sessions SessionReader
	launcher Launcher
}

func NewStarter(sessions SessionReader, launcher Launcher) *Starter {
	return &Starter{sessions: sessions, launcher: launcher}
}

// Start starts pending sessions until a limit allows no more. A session whose
// last start failed may have to wait. It holds up no other session. A limit is
// no error. A failed start does not stop the next one.
func (s *Starter) Start(ctx context.Context, now time.Time) error {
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
