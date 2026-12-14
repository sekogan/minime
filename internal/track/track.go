// Package track brings the stored model up to date. It applies new lines
// of the bridge logs and the pane scan of tmux. Then it acts on the
// result.
package track

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

var errMissingBridge = errors.New("live session without a bridge directory")

// Store keeps the model.
type Store interface {
	// Load returns the stored model for reading. A change of it is never
	// written.
	Load(ctx context.Context) (*model.Model, error)
	// Update loads the model under the lock, runs change and writes the
	// changes. If change returns an error, nothing is written.
	Update(ctx context.Context, change func(*model.Model) error) error
}

// Logs reads the bridge logs of the instances.
type Logs interface {
	// Instances lists the instances that have a bridge directory.
	Instances() ([]model.InstanceID, error)
	// Events returns the events of the log of the instance from the
	// offset on, and the offset after them. A missing log in an existing
	// bridge directory is an error that wraps fs.ErrNotExist.
	Events(instance model.InstanceID, from model.LogOffset) ([]model.SessionEvent, model.LogOffset, error)
	// RemoveBridge removes the bridge directory of the instance.
	RemoveBridge(instance model.InstanceID) error
}

// Panes reads and moves the tmux panes of the instances.
type Panes interface {
	// LiveInstances returns the instances that have a pane that is not dead.
	LiveInstances(ctx context.Context) ([]model.InstanceID, error)
	// IsVisible reports whether an attached client shows the window of
	// the instance now.
	IsVisible(ctx context.Context, instance model.InstanceID) (bool, error)
	// MoveToTicket moves the window of the instance into the tmux
	// session of the ticket. It is safe to repeat.
	MoveToTicket(ctx context.Context, instance model.InstanceID, ticket model.TicketID) error
}

// Tracker brings the stored model up to date.
type Tracker struct {
	store Store
	logs  Logs
	panes Panes
}

// New returns a tracker that works on these parts.
func New(store Store, logs Logs, panes Panes) *Tracker {
	return &Tracker{store: store, logs: logs, panes: panes}
}

// Refresh applies the new lines of the bridge logs and the pane scan to
// the model. A session whose instance has no live pane becomes stopped.
// Then Refresh moves each live window into the tmux session that fits
// its session. It removes each bridge directory whose instance is not
// live. It reads only the logs of instances that hold a session.
//
// A bridge directory without a log has no events yet. Claude Code has
// not run a hook there yet. A live session whose instance has no bridge
// directory is an error. Refresh then writes nothing.
//
// A caller that starts an instance must create its bridge directory, its
// window and its session inside one Update of the store. Otherwise a
// refresh can run in between. It then removes the bridge directory of
// the new instance.
//
// A failed move or removal does not undo the changes of the model. The
// next call tries it again. Refresh then returns the error of the move
// or the removal. Refresh removes a bridge directory only after the
// store wrote the model.
func (t *Tracker) Refresh(ctx context.Context, now time.Time) error {
	var moveErr error
	var unusedBridges []model.InstanceID
	err := t.store.Update(ctx, func(m *model.Model) error {
		live, err := t.panes.LiveInstances(ctx)
		if err != nil {
			return err
		}
		bridges, err := t.logs.Instances()
		if err != nil {
			return err
		}
		err = t.applyLogs(m, bridges)
		if err != nil {
			return err
		}
		m.StopSessionsNotIn(live, now)
		moveErr = t.moveWindows(ctx, m)
		unusedBridges = instancesNotIn(bridges, live)
		return nil
	})
	if err != nil {
		return err
	}
	return errors.Join(moveErr, t.removeBridges(unusedBridges))
}

// PendingInstances returns the instances whose bridge logs hold events
// that the next Refresh applies. It reads the model and the logs as
// Refresh does. It changes nothing and does not look at tmux. A live
// session whose instance has no bridge directory is an error, as in
// Refresh.
func (t *Tracker) PendingInstances(ctx context.Context) ([]model.InstanceID, error) {
	m, err := t.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	bridges, err := t.logs.Instances()
	if err != nil {
		return nil, err
	}
	var pending []model.InstanceID
	err = t.readNewEvents(m, bridges, func(instance model.InstanceID, events []model.SessionEvent, _ model.LogOffset) error {
		if len(events) > 0 {
			pending = append(pending, instance)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return pending, nil
}

// MarkSeen records that the user sees the session of this instance now.
// It reports whether the session was unread before. It does nothing for
// an empty ID, for an instance that no attached client shows and for an
// instance without a session.
func (t *Tracker) MarkSeen(ctx context.Context, instance model.InstanceID, now time.Time) (bool, error) {
	if instance == "" {
		return false, nil
	}
	isVisible, err := t.panes.IsVisible(ctx, instance)
	if err != nil || !isVisible {
		return false, err
	}
	wasUnread := false
	err = t.store.Update(ctx, func(m *model.Model) error {
		session, isHeld := m.SessionOfInstance(instance)
		if !isHeld {
			return nil
		}
		wasUnread = session.IsUnread()
		return m.MarkSeen(session.ID, now)
	})
	if err != nil {
		return false, err
	}
	return wasUnread, nil
}

func (t *Tracker) applyLogs(m *model.Model, bridges []model.InstanceID) error {
	return t.readNewEvents(m, bridges, func(instance model.InstanceID, events []model.SessionEvent, next model.LogOffset) error {
		for _, event := range events {
			err := m.Apply(instance, event)
			if err != nil {
				return fmt.Errorf("log of instance %q: %w", instance, err)
			}
		}
		m.AdvanceLog(instance, next)
		return nil
	})
}

// readNewEvents calls visit for each instance that holds a live session
// of the model. visit gets the events of its log after the offset of the
// session and the offset after them. A missing log has no events.
func (t *Tracker) readNewEvents(m *model.Model, bridges []model.InstanceID, visit func(instance model.InstanceID, events []model.SessionEvent, next model.LogOffset) error) error {
	for _, live := range m.LiveSessions() {
		instance := live.InstanceID
		holder, isHeld := m.SessionOfInstance(instance)
		if !isHeld {
			continue
		}
		if !slices.Contains(bridges, instance) {
			return fmt.Errorf("%w: instance %q of session %q", errMissingBridge, instance, holder.ID)
		}
		events, next, err := t.logs.Events(instance, holder.LogOffset)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("log of instance %q: %w", instance, err)
		}
		err = visit(instance, events, next)
		if err != nil {
			return err
		}
	}
	return nil
}

func (t *Tracker) moveWindows(ctx context.Context, m *model.Model) error {
	var errs []error
	for _, session := range m.LiveSessions() {
		err := t.panes.MoveToTicket(ctx, session.InstanceID, session.TicketID)
		if err != nil {
			errs = append(errs, fmt.Errorf("move the window of instance %q: %w", session.InstanceID, err))
		}
	}
	return errors.Join(errs...)
}

func (t *Tracker) removeBridges(instances []model.InstanceID) error {
	var errs []error
	for _, instance := range instances {
		err := t.logs.RemoveBridge(instance)
		if err != nil {
			errs = append(errs, fmt.Errorf("remove the bridge of instance %q: %w", instance, err))
		}
	}
	return errors.Join(errs...)
}

func instancesNotIn(instances, excluded []model.InstanceID) []model.InstanceID {
	var found []model.InstanceID
	for _, instance := range instances {
		if !slices.Contains(excluded, instance) {
			found = append(found, instance)
		}
	}
	return found
}
