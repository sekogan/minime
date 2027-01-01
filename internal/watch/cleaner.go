package watch

import (
	"context"
	"errors"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// RetentionStore keeps the sessions and the tickets. An unknown ID is an error
// that wraps model.ErrNotFound.
type RetentionStore interface {
	SessionReader
	// Update runs change in one write transaction. If change returns an
	// error, nothing is written.
	Update(ctx context.Context, change func() error) error

	TicketSummaries(ctx context.Context) ([]model.TicketSummary, error)
	SessionByID(ctx context.Context, sessionID model.SessionID) (model.Session, error)
	TicketByID(ctx context.Context, ticketID model.TicketID) (model.Ticket, error)
	// TicketWithSessions also returns the removed sessions.
	TicketWithSessions(ctx context.Context, ticketID model.TicketID) (model.Ticket, []model.Session, error)

	UpdateSession(ctx context.Context, session model.Session) error
	DeleteSession(ctx context.Context, sessionID model.SessionID) error
	// UpdateTicket follows the rule of model.Ticket.Update for the data of the
	// tracker. It stores the ActivityAt, the ExpiredAt and the RemovedAt of the
	// ticket as they are. So the caller must change a ticket that it loaded in
	// the same Update.
	UpdateTicket(ctx context.Context, ticket model.Ticket) error
	DeleteTicket(ctx context.Context, ticketID model.TicketID) error
}

// Cleaner deletes old sessions and tickets from the store.
type Cleaner struct {
	store   RetentionStore
	periods model.RetentionPeriods
}

func NewCleaner(store RetentionStore, periods model.RetentionPeriods) *Cleaner {
	return &Cleaner{store: store, periods: periods}
}

// Clean deletes each session and each ticket that must be deleted at now. It also
// starts and ends their grace periods. The rules are those of the two methods
// CheckRetention of the model. Clean never deletes a ticket together with its
// last session. It writes nothing if nothing changes. An error changes nothing.
func (c *Cleaner) Clean(ctx context.Context, now time.Time) error {
	sessionIDs, err := c.findSessions(ctx, now)
	if err != nil {
		return err
	}
	ticketIDs, err := c.findTickets(ctx, now)
	if err != nil || len(sessionIDs) == 0 && len(ticketIDs) == 0 {
		return err
	}
	return c.store.Update(ctx, func() error {
		for _, id := range sessionIDs {
			err := c.checkSession(ctx, id, now)
			if err != nil {
				return err
			}
		}
		for _, id := range ticketIDs {
			err := c.checkTicket(ctx, id, now)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// findSessions returns the sessions that checkSession would change or delete.
// Another process can change them at any time.
func (c *Cleaner) findSessions(ctx context.Context, now time.Time) ([]model.SessionID, error) {
	summaries, err := c.store.SessionSummaries(ctx)
	if err != nil {
		return nil, err
	}
	var ids []model.SessionID
	for _, summary := range summaries {
		if summary.Session.CheckRetention(c.periods.Sessions, now) != model.RetentionActionNone {
			ids = append(ids, summary.Session.ID)
		}
	}
	return ids, nil
}

// findTickets returns the tickets that checkTicket would change or delete.
// Another process can change them at any time.
func (c *Cleaner) findTickets(ctx context.Context, now time.Time) ([]model.TicketID, error) {
	summaries, err := c.store.TicketSummaries(ctx)
	if err != nil {
		return nil, err
	}
	var ids []model.TicketID
	for _, summary := range summaries {
		sessionCount := summary.SessionCount + summary.RemovedSessionCount
		if summary.Ticket.CheckRetention(sessionCount, c.periods.Tickets, now) != model.RetentionActionNone {
			ids = append(ids, summary.Ticket.ID)
		}
	}
	return ids, nil
}

// checkSession deletes the session or stores the change of its grace period. It
// must run inside Update of the store. An unknown session is no error.
func (c *Cleaner) checkSession(ctx context.Context, id model.SessionID, now time.Time) error {
	session, err := c.store.SessionByID(ctx, id)
	if errors.Is(err, model.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	switch session.CheckRetention(c.periods.Sessions, now) {
	case model.RetentionActionUpdate:
		return c.store.UpdateSession(ctx, session)
	case model.RetentionActionDelete:
		return c.deleteSession(ctx, session)
	}
	return nil
}

func (c *Cleaner) deleteSession(ctx context.Context, session model.Session) error {
	if !session.IsFree() {
		ticket, err := c.store.TicketByID(ctx, session.TicketID)
		if err != nil {
			return err
		}
		ticket.ReleaseSession(session)
		err = c.store.UpdateTicket(ctx, ticket)
		if err != nil {
			return err
		}
	}
	return c.store.DeleteSession(ctx, session.ID)
}

// checkTicket deletes the ticket or stores the change of its grace period. It
// must run inside Update of the store. An unknown ticket is no error.
func (c *Cleaner) checkTicket(ctx context.Context, id model.TicketID, now time.Time) error {
	ticket, sessions, err := c.store.TicketWithSessions(ctx, id)
	if errors.Is(err, model.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	switch ticket.CheckRetention(len(sessions), c.periods.Tickets, now) {
	case model.RetentionActionUpdate:
		return c.store.UpdateTicket(ctx, ticket)
	case model.RetentionActionDelete:
		return c.store.DeleteTicket(ctx, id)
	}
	return nil
}
