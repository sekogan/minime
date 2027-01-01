package track

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// Navigator takes the user to another session. An implementation that does
// nothing and returns no error drops the requests of the sessions.
type Navigator interface {
	// Resume gives a stopped session a new instance and returns the instance.
	// If the session got an instance meanwhile, it returns that one. It changes
	// the store in an Update of its own. An unknown or removed session is an error
	// that wraps model.ErrNotFound. A missing program is a MissingProgramError. A
	// missing directory of the session is a MissingDirectoryError.
	Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error)
	// SwitchClients switches each terminal that shows the window of the
	// instance from to the window of the instance to. If the window of to is
	// gone, the error wraps ErrWindowGone.
	SwitchClients(ctx context.Context, from, to model.InstanceID) error
}

var (
	// ErrPickerOpen is the error of a Navigator that refuses each request
	// because the picker is open.
	ErrPickerOpen = errors.New("the picker is open")
	// ErrErrorListOpen is the error of a Navigator that refuses each request
	// because the list of errors is open.
	ErrErrorListOpen = errors.New("the list of errors is open")
	// ErrWindowGone is the error for an instance without a window.
	ErrWindowGone = errors.New("the window is gone")
)

var (
	errLateRequest    = errors.New("the request is too old")
	errEarlyRequest   = errors.New("the time of the request is in the future")
	errHiddenSession  = errors.New("no terminal shows the session")
	errNoVisibility   = errors.New("no answer whether a terminal shows the session")
	errNoOtherSession = errors.New("no other session")
	errSessionGone    = errors.New("the session is gone")
	errFailedResume   = errors.New("the session did not start")
	errFailedSwitch   = errors.New("the terminals did not switch")
	errUnreadModel    = errors.New("the sessions of the ticket cannot be read")
)

type goToRequest struct {
	event model.GoToSessionRequestedEvent
	line  model.LogLine
}

// newGoToRequest returns a request that shares no memory with the other lines of
// the log.
func newGoToRequest(event model.GoToSessionRequestedEvent, line model.LogLine) goToRequest {
	line.RawText = slices.Clone(line.RawText)
	return goToRequest{event: event, line: line}
}

// goToSessions follows the recent requests of the visible instances. An instance
// that only a switch of this call makes visible does not count. The call must
// come after the store wrote the model. failed gets the error of each request
// that it cannot follow. The returned error is a failure to read the store.
func (t *Tracker) goToSessions(ctx context.Context, requests map[model.InstanceID]goToRequest, failed *errorCollector, now time.Time) error {
	var visible []model.InstanceID
	for _, instanceID := range slices.Sorted(maps.Keys(requests)) {
		request := requests[instanceID]
		err := t.checkIsWanted(ctx, instanceID, request.event, now)
		if err != nil {
			failed.add(instanceID, request.event.SessionID, request.line, err)
			continue
		}
		visible = append(visible, instanceID)
	}
	var errs []error
	for _, instanceID := range visible {
		request := requests[instanceID]
		err := t.goToSession(ctx, instanceID, request.event, now)
		switch {
		case errors.Is(err, errUnreadModel):
			errs = append(errs, fmt.Errorf("go to a session from instance %q: %w", instanceID, err))
		case err != nil:
			failed.add(instanceID, request.event.SessionID, request.line, err)
		}
	}
	return errors.Join(errs...)
}

// checkIsWanted returns an error if the user may not expect the switch any more.
func (t *Tracker) checkIsWanted(ctx context.Context, instanceID model.InstanceID, request model.GoToSessionRequestedEvent, now time.Time) error {
	if !request.IsRecent(now) {
		if request.Time.After(now) {
			return errEarlyRequest
		}
		return errLateRequest
	}
	isVisible, err := t.panes.IsVisible(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("%w: %w", errNoVisibility, err)
	}
	if !isVisible {
		return errHiddenSession
	}
	return nil
}

func (t *Tracker) goToSession(ctx context.Context, from model.InstanceID, request model.GoToSessionRequestedEvent, now time.Time) error {
	_, sessions, err := t.store.TicketWithSessions(ctx, request.TicketID)
	if errors.Is(err, model.ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errUnreadModel, err)
	}
	session, found := model.MostRecentlyUsedSession(sessions, request.SessionID)
	if !found {
		return errNoOtherSession
	}
	to := session.InstanceID
	if !session.IsLive() {
		to, err = t.navigator.Resume(ctx, session.ID, now)
		if errors.Is(err, model.ErrNotFound) {
			return fmt.Errorf("%w: %w", errSessionGone, err)
		}
		if err != nil {
			return fmt.Errorf("%w: %w", errFailedResume, err)
		}
	}
	err = t.navigator.SwitchClients(ctx, from, to)
	if err != nil {
		return fmt.Errorf("%w: %w", errFailedSwitch, err)
	}
	return nil
}
