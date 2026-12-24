package watch

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/sekogan/minime/internal/match"
	"github.com/sekogan/minime/internal/model"
)

const (
	ticketWatcherName = "jira"
	// syncMargin covers the time until Jira finds an updated ticket and a
	// difference of the clocks.
	syncMargin       = 30 * time.Minute
	firstSyncPeriod  = 24 * time.Hour
	startAction      = "start"
	addAction        = "add"
	skipAction       = "skip"
	startPromptParam = "prompt"
)

// DirectoryParam is the parameter of the action "start" that holds the
// directory of the session.
const DirectoryParam = "directory"

var (
	errRelativeDir   = errors.New("the directory is not an absolute path")
	errUnknownAction = errors.New("unknown action")
)

// TicketActions are the actions for a new ticket. "start" adds the ticket
// with a pending session. "add" adds only the ticket. "skip" adds
// nothing. A ticket that matches no rule is skipped too.
var TicketActions = []match.Action{
	{Name: startAction, Params: []match.ActionParam{
		{Name: DirectoryParam, Required: true},
		{Name: startPromptParam},
	}},
	{Name: addAction},
	{Name: skipAction},
}

// Candidate is a ticket of the user with a recent update.
type Candidate struct {
	Ticket        model.Ticket
	CreatedByUser bool
	Done          bool
	Fields        match.Subject
}

type TicketFetcher interface {
	// UpdatedSince returns the tickets that are assigned to the user and
	// were updated at the given time or later.
	UpdatedSince(ctx context.Context, since time.Time) ([]Candidate, error)
	// IsCurrent reports whether the ticket is still assigned to the user
	// and not done.
	IsCurrent(ctx context.Context, ticketID model.TicketID) (bool, error)
}

type Directories interface {
	// Resolve returns the path of a directory without symbolic links. A
	// path that is not a directory is an error.
	Resolve(path string) (string, error)
}

// NewSessionFunc returns a pending session for a new ticket.
type NewSessionFunc func(ticket model.Ticket, workDir, prompt string, now time.Time) (model.Session, error)

// TicketStore keeps the tickets, their sessions and the time of the last
// sync. An unknown ID is an error that wraps model.ErrNotFound.
type TicketStore interface {
	SessionReader
	// Update runs change in one write transaction. If change returns an
	// error, nothing is written.
	Update(ctx context.Context, change func() error) error

	SessionByID(ctx context.Context, sessionID model.SessionID) (model.Session, error)
	AddSession(ctx context.Context, session model.Session) error
	RemoveSession(ctx context.Context, sessionID model.SessionID) error
	// AddTicket returns an error that wraps model.ErrAlreadyExists for a
	// stored ID.
	AddTicket(ctx context.Context, ticket model.Ticket) error
	UpdateTicket(ctx context.Context, ticket model.Ticket) error
	TicketWithSessions(ctx context.Context, ticketID model.TicketID) (model.Ticket, []model.Session, error)
	RemoveTicket(ctx context.Context, ticketID model.TicketID) error

	// SyncedAt returns an error that wraps model.ErrNotFound for a watcher
	// without a successful sync.
	SyncedAt(ctx context.Context, watcherName string) (time.Time, error)
	SetSyncedAt(ctx context.Context, watcherName string, syncedAt time.Time) error
}

// TicketWatcher brings the tickets of the user up to date from Jira.
type TicketWatcher struct {
	parts TicketWatcherParts
}

// TicketWatcherParts are the parts of a ticket watcher. All are required.
type TicketWatcherParts struct {
	Store   TicketStore
	Fetcher TicketFetcher
	// Matcher picks one of TicketActions for a new ticket.
	Matcher     *match.Matcher
	Directories Directories
	NewSession  NewSessionFunc
}

func NewTicketWatcher(parts TicketWatcherParts) *TicketWatcher {
	return &TicketWatcher{parts: parts}
}

func (w *TicketWatcher) Name() string {
	return ticketWatcherName
}

// Watch removes the pending sessions whose tickets are done or have
// another assignee. It removes such a ticket too if it has no other
// session. Then it reads the tickets with an update since the last sync.
// It updates a stored ticket. The rules decide about any other ticket,
// unless the user created it or it is done.
//
// If the rules give no valid session for a ticket, Watch adds the ticket
// alone and returns the error. The next call does not return the error
// again. After a failed search or a failed write of the store the next
// call reads the same tickets again.
//
// A ticket that is deleted or that the user may not see keeps its pending
// session. Watch returns an error for it.
func (w *TicketWatcher) Watch(ctx context.Context, now time.Time) error {
	checkErrs, err := w.removeOutdatedSessions(ctx)
	ruleErrs, syncErr := w.sync(ctx, now)
	err = errors.Join(err, syncErr)
	if err == nil {
		err = w.parts.Store.SetSyncedAt(ctx, w.Name(), now)
	}
	return errors.Join(err, errors.Join(checkErrs...), errors.Join(ruleErrs...))
}

// removeOutdatedSessions removes the pending sessions of tickets that are
// not current. checkErrs holds the errors of the tickets that Jira could
// not check. err is a failure of the store.
func (w *TicketWatcher) removeOutdatedSessions(ctx context.Context) (checkErrs []error, err error) {
	summaries, err := w.parts.Store.SessionSummaries(ctx)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, pending := range model.PendingSessions(summaries) {
		if pending.Session.IsFree() {
			continue
		}
		isCurrent, err := w.parts.Fetcher.IsCurrent(ctx, pending.Session.TicketID)
		if err != nil {
			checkErrs = append(checkErrs, fmt.Errorf("check the ticket of a pending session: %w", err))
			continue
		}
		if isCurrent {
			continue
		}
		err = w.removePendingSession(ctx, pending.Session.ID)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return checkErrs, errors.Join(errs...)
}

// removePendingSession removes the session. It removes the ticket too if
// no other session is tied to it. It changes nothing if the session is
// not pending any more. It never removes a ticket that the user added. Only
// the watcher adds pending sessions, always together with their ticket.
func (w *TicketWatcher) removePendingSession(ctx context.Context, sessionID model.SessionID) error {
	return w.parts.Store.Update(ctx, func() error {
		session, err := w.parts.Store.SessionByID(ctx, sessionID)
		if errors.Is(err, model.ErrNotFound) {
			return nil
		}
		if err != nil || session.State != model.StatePending {
			return err
		}
		err = w.parts.Store.RemoveSession(ctx, sessionID)
		if err != nil {
			return err
		}
		_, others, err := w.parts.Store.TicketWithSessions(ctx, session.TicketID)
		if err != nil || len(others) > 0 {
			return err
		}
		return w.parts.Store.RemoveTicket(ctx, session.TicketID)
	})
}

// sync stores the updated tickets. ruleErrs holds the errors of the
// tickets whose rules gave no valid session. err is a failure of Jira or of
// the store.
func (w *TicketWatcher) sync(ctx context.Context, now time.Time) (ruleErrs []error, err error) {
	since, err := w.syncStart(ctx, now)
	if err != nil {
		return nil, err
	}
	candidates, err := w.parts.Fetcher.UpdatedSince(ctx, since)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, candidate := range candidates {
		err = w.parts.Store.UpdateTicket(ctx, candidate.Ticket)
		if errors.Is(err, model.ErrNotFound) {
			var ruleErr error
			ruleErr, err = w.addCandidate(ctx, candidate, now)
			if ruleErr != nil {
				ruleErrs = append(ruleErrs, ruleErr)
			}
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return ruleErrs, errors.Join(errs...)
}

func (w *TicketWatcher) syncStart(ctx context.Context, now time.Time) (time.Time, error) {
	syncedAt, err := w.parts.Store.SyncedAt(ctx, w.Name())
	if errors.Is(err, model.ErrNotFound) {
		return now.Add(-firstSyncPeriod), nil
	}
	return syncedAt.Add(-syncMargin), err
}

// addCandidate adds a ticket that the store lacks. ruleErr tells why the
// ticket got no session. err is a failure of the store.
func (w *TicketWatcher) addCandidate(ctx context.Context, candidate Candidate, now time.Time) (ruleErr, err error) {
	if candidate.CreatedByUser || candidate.Done {
		return nil, nil
	}
	result, ok := w.parts.Matcher.Match(candidate.Fields)
	if !ok {
		return nil, nil
	}
	switch result.Action {
	case skipAction:
		return nil, nil
	case addAction:
		return nil, w.addTicket(ctx, candidate.Ticket)
	case startAction:
		session, ruleErr := w.newSession(candidate.Ticket, result, now)
		if ruleErr != nil {
			ruleErr = fmt.Errorf("no session for %s from rules[%d]: %w", candidate.Ticket.ID, result.RuleIndex, ruleErr)
			return ruleErr, w.addTicket(ctx, candidate.Ticket)
		}
		return nil, w.addTicket(ctx, candidate.Ticket, session)
	default:
		return nil, fmt.Errorf("%w %q", errUnknownAction, result.Action)
	}
}

func (w *TicketWatcher) newSession(ticket model.Ticket, result match.Result, now time.Time) (model.Session, error) {
	params, err := result.Expand()
	if err != nil {
		return model.Session{}, err
	}
	dir := params[DirectoryParam]
	if !filepath.IsAbs(dir) {
		return model.Session{}, fmt.Errorf("%w: %q", errRelativeDir, dir)
	}
	workDir, err := w.parts.Directories.Resolve(dir)
	if err != nil {
		return model.Session{}, err
	}
	return w.parts.NewSession(ticket, workDir, params[startPromptParam], now)
}

// addTicket adds the ticket and its sessions. It adds nothing if the
// ticket is already stored.
func (w *TicketWatcher) addTicket(ctx context.Context, ticket model.Ticket, sessions ...model.Session) error {
	return w.parts.Store.Update(ctx, func() error {
		err := w.parts.Store.AddTicket(ctx, ticket)
		if errors.Is(err, model.ErrAlreadyExists) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, session := range sessions {
			err = w.parts.Store.AddSession(ctx, session)
			if err != nil {
				return err
			}
		}
		return nil
	})
}
