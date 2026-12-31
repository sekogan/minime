// Package errorlog keeps the errors that the user must see. It drops the old
// ones and limits their number.
package errorlog

import (
	"context"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// Store keeps the user-facing errors.
type Store interface {
	// Update runs change in one write transaction. If change returns an
	// error, nothing is written. An Update inside change is an error.
	Update(ctx context.Context, change func() error) error

	// UserFacingErrors returns all errors in the order of their last
	// PutUserFacingError, oldest first.
	UserFacingErrors(ctx context.Context) ([]model.UserFacingError, error)
	// PutUserFacingError adds the error and makes it the last one. It
	// replaces a stored error with the same instance and the same text.
	PutUserFacingError(ctx context.Context, userFacingError model.UserFacingError) error
	RemoveUserFacingError(ctx context.Context, instanceID model.InstanceID, text string) error
}

// StatusLine shows the user the number of errors.
type StatusLine interface {
	// Redraw brings the status line of every terminal up to date. The program that
	// calls it can end during the call. So the caller must finish its changes
	// first.
	Redraw(ctx context.Context) error
}

// Log is the list of the user-facing errors.
type Log struct {
	store      Store
	statusLine StatusLine
}

func New(store Store, statusLine StatusLine) *Log {
	return &Log{store: store, statusLine: statusLine}
}

// Record adds the errors in an Update of its own. They are in the order in which
// they happened, oldest first. model.NewUserFacingError makes them. Record
// follows the rules of model.AddUserFacingErrors. Without errors it does nothing.
// Record does not redraw the status line.
func (l *Log) Record(ctx context.Context, userFacingErrors []model.UserFacingError, now time.Time) error {
	if len(userFacingErrors) == 0 {
		return nil
	}
	return l.store.Update(ctx, func() error { return l.RecordInUpdate(ctx, userFacingErrors, now) })
}

// RecordInUpdate is Record for a caller that already runs an Update of the
// store. The errors are stored only if this Update succeeds.
func (l *Log) RecordInUpdate(ctx context.Context, userFacingErrors []model.UserFacingError, now time.Time) error {
	if len(userFacingErrors) == 0 {
		return nil
	}
	return l.change(ctx, func(stored []model.UserFacingError) []model.UserFacingError {
		return model.AddUserFacingErrors(stored, userFacingErrors, now)
	})
}

// RedrawStatusLine shows the current number of errors in the status line. It must
// not run in an Update. The program can end during the call, so it must be the
// last step of the caller. A failure of the redraw is ignored.
func (l *Log) RedrawStatusLine(ctx context.Context) {
	_ = l.statusLine.Redraw(ctx)
}

// List returns the errors that are recent at now, the newest first.
func (l *Log) List(ctx context.Context, now time.Time) ([]model.UserFacingError, error) {
	stored, err := l.store.UserFacingErrors(ctx)
	if err != nil {
		return nil, err
	}
	recent := model.RecentUserFacingErrors(stored, now)
	slices.Reverse(recent)
	return recent, nil
}

// Count returns the number of errors in List. Equal errors count once.
func (l *Log) Count(ctx context.Context, now time.Time) (int, error) {
	recent, err := l.List(ctx, now)
	return len(recent), err
}

// Dismiss removes the errors that an earlier List returned. An error that
// happened again since then stays. An error that is gone already is no error.
// After a success Dismiss redraws the status line. The program can end during
// the redraw. A failure of the redraw is ignored.
func (l *Log) Dismiss(ctx context.Context, listed []model.UserFacingError, now time.Time) error {
	err := l.store.Update(ctx, func() error {
		return l.change(ctx, func(stored []model.UserFacingError) []model.UserFacingError {
			return model.DismissUserFacingErrors(stored, listed, now)
		})
	})
	if err != nil {
		return err
	}
	l.RedrawStatusLine(ctx)
	return nil
}

// change replaces the stored errors by the result of next. It must run in an
// Update of the store. The result must hold the unchanged errors first and in
// their old order. The new and the changed ones follow.
func (l *Log) change(ctx context.Context, next func(stored []model.UserFacingError) []model.UserFacingError) error {
	stored, err := l.store.UserFacingErrors(ctx)
	if err != nil {
		return err
	}
	kept := next(stored)
	for _, old := range stored {
		isKept := slices.ContainsFunc(kept, func(e model.UserFacingError) bool {
			return e.InstanceID == old.InstanceID && e.Text == old.Text
		})
		if isKept {
			continue
		}
		err = l.store.RemoveUserFacingError(ctx, old.InstanceID, old.Text)
		if err != nil {
			return err
		}
	}
	for _, userFacingError := range kept {
		if slices.Contains(stored, userFacingError) {
			continue
		}
		err = l.store.PutUserFacingError(ctx, userFacingError)
		if err != nil {
			return err
		}
	}
	return nil
}
