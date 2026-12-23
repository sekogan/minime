// Package track brings the stored model up to date. It applies new lines
// of the bridge logs and the pane scan of tmux. Then it acts on the
// result.
package track

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

var errMissingBridge = errors.New("live instance without a bridge directory")

// Store keeps the model.
type Store interface {
	// Load returns the stored model for reading. A change of it is never
	// written.
	Load(ctx context.Context) (*model.Model, error)
	// UpdateModel loads the model under the lock, runs change and writes the
	// changes. If change returns an error, nothing is written.
	UpdateModel(ctx context.Context, change func(*model.Model) error) error
}

// Logs reads the bridge logs of the instances.
type Logs interface {
	// Instances lists the instances that have a bridge directory.
	Instances() ([]model.InstanceID, error)
	// Events returns the events of the log of the instance from the
	// offset on, and the offset after them. A missing log in an existing
	// bridge directory is an error that wraps fs.ErrNotExist.
	Events(instanceID model.InstanceID, from model.LogOffset) ([]model.SessionEvent, model.LogOffset, error)
	// RemoveBridge removes the bridge directory of the instance.
	RemoveBridge(instanceID model.InstanceID) error
}

// Panes reads and moves the tmux panes of the instances.
type Panes interface {
	// LiveInstances returns each instance that has a pane that is not
	// dead. The value is the ticket whose tmux session holds the window.
	// It is NoTicket for the tmux session of the free sessions. A window
	// in any other place has a value that fits no session.
	LiveInstances(ctx context.Context) (map[model.InstanceID]model.TicketID, error)
	// IsVisible reports whether an attached client shows the window of
	// the instance now.
	IsVisible(ctx context.Context, instanceID model.InstanceID) (bool, error)
	// MoveToTicket moves the window of the instance into the tmux
	// session of the ticket. It is safe to repeat.
	MoveToTicket(ctx context.Context, instanceID model.InstanceID, ticketID model.TicketID) error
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
// A live instance without a session gets the last session of its log back
// if that session is stopped. Then Refresh moves each live window that is
// not in the tmux session that fits its foreground session. It removes
// each instance without a live pane from the model and removes its bridge
// directory. It reads only the logs of instances that the model holds. An
// instance without a session is one of them.
//
// A bridge directory without a log has no events yet. Claude Code has
// not run a hook there yet.
//
// A missing bridge directory or a log that cannot be read is an error if
// the instance has a live pane. Refresh then writes nothing. Without a
// live pane the session stops. A log that cannot be read then loses its
// new events. Refresh returns its error once, after the store wrote the
// model.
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
	var skipped []error
	var moveErr error
	var unusedBridges []model.InstanceID
	err := t.store.UpdateModel(ctx, func(m *model.Model) error {
		live, err := t.panes.LiveInstances(ctx)
		if err != nil {
			return err
		}
		bridges, err := t.logs.Instances()
		if err != nil {
			return err
		}
		skipped, err = t.applyLogs(m, bridges, live)
		if err != nil {
			return err
		}
		m.StopSessionsNotIn(slices.Collect(maps.Keys(live)), now)
		err = t.returnLastSessions(m)
		if err != nil {
			return err
		}
		moveErr = t.moveMisplacedWindows(ctx, m, live)
		unusedBridges = bridgesWithoutPane(bridges, live)
		return nil
	})
	if err != nil {
		return err
	}
	return errors.Join(errors.Join(skipped...), moveErr, t.removeBridges(unusedBridges))
}

// PendingInstances returns the instances that the next Refresh has work
// for. The bridge log of such an instance holds new events. Or the model
// holds the instance, but it has no bridge directory. The next Refresh
// then removes the instance or returns an error. A log that cannot
// be read is an error. PendingInstances changes nothing and does not look
// at tmux.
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
	for _, instance := range m.Instances() {
		events, _, err := t.readNewEvents(instance, bridges)
		isBridgeMissing := errors.Is(err, errMissingBridge)
		if err != nil && !isBridgeMissing {
			return nil, err
		}
		if isBridgeMissing || len(events) > 0 {
			pending = append(pending, instance.ID)
		}
	}
	return pending, nil
}

// MarkSeen records that the user sees the foreground session of this
// instance now. It reports whether the session was unread before. It does
// nothing for an empty ID, for an instance that no attached client shows
// and for an instance without a foreground session.
func (t *Tracker) MarkSeen(ctx context.Context, instanceID model.InstanceID, now time.Time) (bool, error) {
	if instanceID == "" {
		return false, nil
	}
	isVisible, err := t.panes.IsVisible(ctx, instanceID)
	if err != nil || !isVisible {
		return false, err
	}
	wasUnread := false
	err = t.store.UpdateModel(ctx, func(m *model.Model) error {
		session, found := m.ForegroundSession(instanceID)
		if !found {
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

// applyLogs applies the new events of the logs to the model. A failed read
// is an error if the instance has a live pane. Otherwise applyLogs skips
// the log. skipped holds the errors of the skipped logs, without those
// of missing bridge directories. err must undo the whole change.
func (t *Tracker) applyLogs(m *model.Model, bridges []model.InstanceID, live map[model.InstanceID]model.TicketID) (skipped []error, err error) {
	for _, instance := range m.Instances() {
		instanceID := instance.ID
		events, next, err := t.readNewEvents(instance, bridges)
		if err != nil {
			if _, ok := live[instanceID]; ok {
				return nil, err
			}
			if !errors.Is(err, errMissingBridge) {
				skipped = append(skipped, err)
			}
			continue
		}
		for _, event := range events {
			err := m.Apply(instanceID, event)
			if err != nil {
				return nil, fmt.Errorf("log of instance %q: %w", instanceID, err)
			}
		}
		err = m.AdvanceLog(instanceID, next)
		if err != nil {
			return nil, err
		}
	}
	return skipped, nil
}

// returnLastSessions reads the whole log of each instance without a
// foreground session. It skips a log with lines that are not applied yet,
// because the next refresh applies them. It also skips a log that cannot
// be read. The session then comes back with its next event.
func (t *Tracker) returnLastSessions(m *model.Model) error {
	for _, instance := range m.Instances() {
		if instance.ForegroundSessionID != "" {
			continue
		}
		events, next, err := t.logs.Events(instance.ID, 0)
		if err != nil || next != instance.LogOffset || len(events) == 0 {
			continue
		}
		err = m.ReturnLastSession(instance.ID, events[len(events)-1])
		if err != nil {
			return err
		}
	}
	return nil
}

// readNewEvents returns the events of the log after the offset of the
// instance, and the offset after them. A missing log has no events. A
// missing bridge directory is an error that wraps errMissingBridge.
func (t *Tracker) readNewEvents(instance model.Instance, bridges []model.InstanceID) ([]model.SessionEvent, model.LogOffset, error) {
	if !slices.Contains(bridges, instance.ID) {
		return nil, 0, fmt.Errorf("%w: %q", errMissingBridge, instance.ID)
	}
	events, next, err := t.logs.Events(instance.ID, instance.LogOffset)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, instance.LogOffset, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("log of instance %q: %w", instance.ID, err)
	}
	return events, next, nil
}

func (t *Tracker) moveMisplacedWindows(ctx context.Context, m *model.Model, live map[model.InstanceID]model.TicketID) error {
	var errs []error
	for _, instance := range m.Instances() {
		session, found := m.ForegroundSession(instance.ID)
		if !found || live[instance.ID] == session.TicketID {
			continue
		}
		err := t.panes.MoveToTicket(ctx, instance.ID, session.TicketID)
		if err != nil {
			errs = append(errs, fmt.Errorf("move the window of instance %q: %w", instance.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (t *Tracker) removeBridges(instances []model.InstanceID) error {
	var errs []error
	for _, instanceID := range instances {
		err := t.logs.RemoveBridge(instanceID)
		if err != nil {
			errs = append(errs, fmt.Errorf("remove the bridge of instance %q: %w", instanceID, err))
		}
	}
	return errors.Join(errs...)
}

func bridgesWithoutPane(bridges []model.InstanceID, live map[model.InstanceID]model.TicketID) []model.InstanceID {
	var found []model.InstanceID
	for _, instanceID := range bridges {
		if _, ok := live[instanceID]; !ok {
			found = append(found, instanceID)
		}
	}
	return found
}
