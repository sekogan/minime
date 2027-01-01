package track

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// Directories looks at the directories of the host.
type Directories interface {
	// ResolveAllowed returns the path of an existing directory without
	// symbolic links. A directory that the user does not allow is an error that
	// wraps ErrDirectoryNotAllowed. A path that is missing or no directory is a
	// MissingDirectoryError.
	ResolveAllowed(path string) (string, error)
}

// SessionRequests are the parts that turn a request into a pending session.
// All are required.
type SessionRequests struct {
	Directories Directories
	// MaxPending is the most sessions that can wait. One creator gets half of
	// them, rounded up.
	MaxPending int
	// SessionIDFromKey returns the same ID for the same key.
	SessionIDFromKey func(key string) model.SessionID
	// NewSession returns the pending session of the request with the ID of
	// SessionIDFromKey. workDir replaces the directory of the request.
	// ticketSessions are the present sessions of the ticket, also the removed
	// ones. The ticket has no ID if the request names none.
	NewSession func(event model.SessionRequestedEvent, workDir string, ticket model.Ticket, ticketSessions []model.Session) (model.Session, error)
}

// applyRequest returns the change that adds the requested session. The
// first request with a key wins. A later one changes nothing and is no
// error, also with other parameters. So a removed session stays removed. A
// request that is not valid is an error that wraps model.ErrInvalidEvent. A
// request over a limit of the pending sessions is a model.RequestRefusedError.
func (t *Tracker) applyRequest(ctx context.Context, work *unitOfWork, instanceID model.InstanceID, event model.SessionRequestedEvent, now time.Time) (model.SessionChanges, error) {
	err := model.CheckSessionRequest(event, work.sessionsByInstance(instanceID), now)
	if err != nil {
		return model.SessionChanges{}, err
	}
	_, err = work.sessions.Get(ctx, t.requests.SessionIDFromKey(event.Request.Key))
	if err == nil {
		return model.SessionChanges{}, nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		return model.SessionChanges{}, err
	}
	total, byCreator, err := work.countPending(ctx, event.SessionID)
	if err != nil {
		return model.SessionChanges{}, err
	}
	limit, isReached := model.ReachedPendingLimit(total, byCreator, t.requests.MaxPending)
	if isReached {
		return model.SessionChanges{}, &model.RequestRefusedError{Event: event, Limit: limit}
	}
	workDir, err := t.requests.Directories.ResolveAllowed(event.Request.WorkDir)
	if err != nil {
		return model.SessionChanges{}, rejectedRequest(event, fmt.Errorf("%w: %w", errUnusableDirectory, err))
	}
	var ticket model.Ticket
	var ticketSessions []model.Session
	if event.Request.TicketID != model.NoTicket {
		ticket, err = work.tickets.Get(ctx, event.Request.TicketID)
		if errors.Is(err, model.ErrNotFound) {
			return model.SessionChanges{}, rejectedRequest(event, err)
		}
		if err != nil {
			return model.SessionChanges{}, err
		}
		ticketSessions, err = work.sessionsByTicket(ctx, ticket.ID)
		if err != nil {
			return model.SessionChanges{}, err
		}
	}
	session, err := t.requests.NewSession(event, workDir, ticket, ticketSessions)
	if err != nil {
		return model.SessionChanges{}, rejectedRequest(event, err)
	}
	return model.SessionChanges{Sessions: []model.Session{session}}, nil
}

func rejectedRequest(event model.SessionRequestedEvent, err error) error {
	return fmt.Errorf("%w: session request with the key %q: %w", model.ErrInvalidEvent, event.Request.Key, err)
}
