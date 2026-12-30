package track

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sekogan/minime/internal/model"
)

// Navigator takes the user to another session. An implementation that does
// nothing and returns no error drops the requests of the sessions.
type Navigator interface {
	// Resume gives a stopped session a new instance and returns the instance.
	// If the session got an instance meanwhile, it returns that one. It changes
	// the store in an Update of its own.
	Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error)
	// SwitchClients switches each terminal that shows the window of the
	// instance from to the window of the instance to.
	SwitchClients(ctx context.Context, from, to model.InstanceID) error
	// ShowMessage shows the text for a short time in each terminal that shows
	// the window of the instance. The text can hold any visible character. It
	// must be printed as it is.
	ShowMessage(ctx context.Context, instanceID model.InstanceID, text string) error
}

// goToSessions follows the recent requests of the visible instances. An instance
// that only a switch of this call makes visible does not count. The call must
// come after the store wrote the model. The errors go to the error sink.
func (t *Tracker) goToSessions(ctx context.Context, requests map[model.InstanceID]model.GoToSessionRequestedEvent, now time.Time) {
	var visible []model.InstanceID
	for _, instanceID := range slices.Sorted(maps.Keys(requests)) {
		if !requests[instanceID].IsRecent(now) {
			continue
		}
		isVisible, err := t.panes.IsVisible(ctx, instanceID)
		if err != nil {
			t.reportGoToError(instanceID, err)
		} else if isVisible {
			visible = append(visible, instanceID)
		}
	}
	for _, instanceID := range visible {
		err := t.goToSession(ctx, instanceID, requests[instanceID], now)
		if err != nil {
			t.reportGoToError(instanceID, err)
		}
	}
}

func (t *Tracker) reportGoToError(instanceID model.InstanceID, err error) {
	t.errorSink.Report(fmt.Errorf("go to a session from instance %q: %w", instanceID, err))
}

func (t *Tracker) goToSession(ctx context.Context, from model.InstanceID, request model.GoToSessionRequestedEvent, now time.Time) error {
	session, found, err := t.mostRecentlyUsedSession(ctx, request)
	if err == nil && found {
		err = t.showSession(ctx, from, session, now)
		if err == nil {
			return nil
		}
	}
	text := fmt.Sprintf("No other session of ticket %s", request.TicketID)
	if err != nil {
		text = fmt.Sprintf("Cannot go to ticket %s: %s", request.TicketID, firstLine(err.Error()))
	}
	return errors.Join(err, t.navigator.ShowMessage(ctx, from, text))
}

func (t *Tracker) mostRecentlyUsedSession(ctx context.Context, request model.GoToSessionRequestedEvent) (model.Session, bool, error) {
	_, sessions, err := t.store.TicketWithSessions(ctx, request.TicketID)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return model.Session{}, false, err
	}
	session, found := model.MostRecentlyUsedSession(sessions, request.SessionID)
	return session, found, nil
}

func (t *Tracker) showSession(ctx context.Context, from model.InstanceID, session model.Session, now time.Time) error {
	to := session.InstanceID
	if !session.IsLive() {
		resumed, err := t.navigator.Resume(ctx, session.ID, now)
		if err != nil {
			return err
		}
		to = resumed
	}
	return t.navigator.SwitchClients(ctx, from, to)
}

// firstLine returns the first line that is not blank. Each white space character
// becomes a space. The other invisible characters are left out.
func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsGraphic(r):
			return r
		}
		return -1
	}, line)
}
