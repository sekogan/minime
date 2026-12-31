package track

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// maxCollectedErrors is the most errors that a refresh keeps in memory.
const maxCollectedErrors = 1000

// ErrorLog keeps the errors that the user must see. The errors are in the order
// in which they happened, oldest first.
type ErrorLog interface {
	// RecordInUpdate adds the errors as a part of the running Update of the
	// store.
	RecordInUpdate(ctx context.Context, userFacingErrors []model.UserFacingError, now time.Time) error
	// Record adds the errors in an Update of its own. Without errors it does
	// nothing.
	Record(ctx context.Context, userFacingErrors []model.UserFacingError, now time.Time) error
}

// StatusLine shows the user the number of errors.
type StatusLine interface {
	// Redraw brings the status line of every terminal up to date. The program that
	// calls it can end during the call. So the caller must finish its changes
	// first.
	Redraw(ctx context.Context) error
}

// ErrDirectoryNotAllowed is the error for a directory in which no agent can add
// a session.
var ErrDirectoryNotAllowed = errors.New("the directory is not allowed")

var errUnusableDirectory = errors.New("the directory cannot be used")

// MissingDirectoryError is the error for a path that is missing or is no
// directory. It has the text of Err and wraps it.
type MissingDirectoryError struct {
	Dir string
	Err error
}

func (e *MissingDirectoryError) Error() string {
	return e.Err.Error()
}

func (e *MissingDirectoryError) Unwrap() error {
	return e.Err
}

// MissingProgramError is the error for a start command whose program is missing.
// It has the text of Err and wraps it.
type MissingProgramError struct {
	// Program is the program as the start command names it.
	Program string
	Err     error
}

func (e *MissingProgramError) Error() string {
	return e.Err.Error()
}

func (e *MissingProgramError) Unwrap() error {
	return e.Err
}

// errorCollector collects the errors of one refresh. Their time is the time of
// the refresh and not the time in the line.
type errorCollector struct {
	now              time.Time
	userFacingErrors []model.UserFacingError
}

// addSkippedLine adds the error of a line that the refresh skips. sessions are
// the sessions of the instance now. The added error names no session if the line
// names another one.
func (c *errorCollector) addSkippedLine(instanceID model.InstanceID, sessions []model.Session, line model.LogLine, err error) {
	sessionID := line.SessionID()
	isOwn := slices.ContainsFunc(sessions, func(session model.Session) bool { return session.ID == sessionID })
	if !isOwn {
		sessionID = ""
	}
	isForged := !isOwn && len(sessions) > 0 && model.IsForOwnSession(line.Event)
	if isForged && !errors.Is(err, model.ErrForeignSession) {
		err = fmt.Errorf("%w: %w", model.ErrForeignSession, err)
	}
	c.add(instanceID, sessionID, line, err)
}

// add adds the error of a line. It can merge equal errors and drop the ones that
// model.AddUserFacingErrors would drop.
func (c *errorCollector) add(instanceID model.InstanceID, sessionID model.SessionID, line model.LogLine, err error) {
	text, cause := failureText(line.Event, err)
	c.userFacingErrors = append(c.userFacingErrors, model.NewUserFacingError(instanceID, sessionID, text, cause, string(line.RawText), c.now))
	if len(c.userFacingErrors) == maxCollectedErrors {
		c.userFacingErrors = model.AddUserFacingErrors(nil, c.userFacingErrors, c.now)
	}
}
