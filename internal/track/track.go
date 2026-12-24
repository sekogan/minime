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

const watcherName = "refresh"

var errMissingBridge = errors.New("live instance without a bridge directory")

// Store keeps the sessions, the tickets and the instances. An unknown ID
// is an error that wraps model.ErrNotFound.
type Store interface {
	// Update runs change in one write transaction. If change returns an
	// error, nothing is written.
	Update(ctx context.Context, change func() error) error

	Instances(ctx context.Context) ([]model.Instance, error)
	LiveSessions(ctx context.Context) ([]model.Session, error)
	ForegroundSession(ctx context.Context, instanceID model.InstanceID) (model.Session, error)
	SessionByID(ctx context.Context, sessionID model.SessionID) (model.Session, error)
	InstanceByID(ctx context.Context, instanceID model.InstanceID) (model.Instance, error)
	TicketByID(ctx context.Context, ticketID model.TicketID) (model.Ticket, error)

	AddInstance(ctx context.Context, instance model.Instance) error
	UpdateInstance(ctx context.Context, instance model.Instance) error
	RemoveInstance(ctx context.Context, instanceID model.InstanceID) error
	AddSession(ctx context.Context, session model.Session) error
	UpdateSession(ctx context.Context, session model.Session) error
	RemoveSession(ctx context.Context, sessionID model.SessionID) error
	UpdateTranscriptTail(ctx context.Context, sessionID model.SessionID, tail []model.TranscriptMessage) error
	AddTicket(ctx context.Context, ticket model.Ticket) error
	UpdateTicket(ctx context.Context, ticket model.Ticket) error
	RemoveTicket(ctx context.Context, ticketID model.TicketID) error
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
	// IsRunning reports whether the tmux server answers.
	IsRunning(ctx context.Context) (bool, error)
	// LiveInstances returns each instance that has a pane that is not
	// dead. The value is the ticket for which the window was opened or last
	// moved by MoveToTicket. It is NoTicket for a free session. A move by
	// the user does not change it.
	LiveInstances(ctx context.Context) (map[model.InstanceID]model.TicketID, error)
	// IsVisible reports whether an attached client shows the window of
	// the instance now.
	IsVisible(ctx context.Context, instanceID model.InstanceID) (bool, error)
	// MoveToTicket moves the window of the instance into the tmux
	// session of the ticket. NoTicket means a new tmux session of its own.
	// Each terminal that shows the window follows it.
	// MoveToTicket does nothing if LiveInstances returns this ticket for the
	// instance already. It is safe to repeat.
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

func (t *Tracker) Name() string {
	return watcherName
}

// Watch calls Refresh if a tmux server runs. Without one it does nothing.
func (t *Tracker) Watch(ctx context.Context, now time.Time) error {
	isRunning, err := t.panes.IsRunning(ctx)
	if err != nil || !isRunning {
		return err
	}
	return t.Refresh(ctx, now)
}

// Refresh applies the new lines of the bridge logs and the pane scan to
// the model. A session whose instance has no live pane becomes stopped.
// A live instance without a session gets the last session of its log back
// if that session is not live. Then Refresh moves each live window whose
// foreground session has another ticket than at the last move or at the
// start. A window that the user moved stays there until then. Refresh removes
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
// store wrote the model. It keeps the directory of an instance that
// started in between.
func (t *Tracker) Refresh(ctx context.Context, now time.Time) error {
	var skipped []error
	var moveErr error
	var unusedBridges []model.InstanceID
	err := t.store.Update(ctx, func() error {
		live, err := t.panes.LiveInstances(ctx)
		if err != nil {
			return err
		}
		bridges, err := t.logs.Instances()
		if err != nil {
			return err
		}
		work, err := newUnitOfWork(ctx, t.store)
		if err != nil {
			return err
		}
		skipped, err = t.applyLogs(ctx, work, bridges, live)
		if err != nil {
			return err
		}
		stopInstancesWithoutPane(work, live, now)
		err = t.returnLastSessions(ctx, work)
		if err != nil {
			return err
		}
		misplaced, err := misplacedWindows(ctx, work, live)
		if err != nil {
			return err
		}
		err = work.flush(ctx)
		if err != nil {
			return err
		}
		moveErr = t.moveWindows(ctx, misplaced)
		unusedBridges = bridgesWithoutPane(bridges, live)
		return nil
	})
	if err != nil {
		return err
	}
	return errors.Join(errors.Join(skipped...), moveErr, t.removeBridges(ctx, unusedBridges))
}

// PendingInstances returns the instances that the next Refresh has work
// for. The bridge log of such an instance holds new events. Or the model
// holds the instance, but it has no bridge directory. The next Refresh
// then removes the instance or returns an error. A log that cannot
// be read is an error. PendingInstances changes nothing and does not look
// at tmux.
func (t *Tracker) PendingInstances(ctx context.Context) ([]model.InstanceID, error) {
	instances, err := t.store.Instances(ctx)
	if err != nil {
		return nil, err
	}
	bridges, err := t.logs.Instances()
	if err != nil {
		return nil, err
	}
	var pending []model.InstanceID
	for _, instance := range instances {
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
	err = t.store.Update(ctx, func() error {
		session, err := t.store.ForegroundSession(ctx, instanceID)
		if errors.Is(err, model.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		wasUnread = session.IsUnread()
		session.MarkSeen(now)
		return t.store.UpdateSession(ctx, session)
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
func (t *Tracker) applyLogs(ctx context.Context, work *unitOfWork, bridges []model.InstanceID, live map[model.InstanceID]model.TicketID) (skipped []error, err error) {
	for _, instance := range work.sortedInstances(func(model.Instance) bool { return true }) {
		events, next, err := t.readNewEvents(instance, bridges)
		if err != nil {
			if _, ok := live[instance.ID]; ok {
				return nil, err
			}
			if !errors.Is(err, errMissingBridge) {
				skipped = append(skipped, err)
			}
			continue
		}
		err = applyEvents(ctx, work, instance.ID, events, next)
		if err != nil {
			return nil, fmt.Errorf("log of instance %q: %w", instance.ID, err)
		}
	}
	return skipped, nil
}

// applyEvents applies the events and advances the log offset to next.
func applyEvents(ctx context.Context, work *unitOfWork, instanceID model.InstanceID, events []model.SessionEvent, next model.LogOffset) error {
	sessionByID := func(id model.SessionID) (model.Session, error) { return work.sessions.Get(ctx, id) }
	instanceByID := func(id model.InstanceID) (model.Instance, error) { return work.instances.Get(ctx, id) }
	for _, event := range events {
		instance, err := instanceByID(instanceID)
		if err != nil {
			return err
		}
		changes, err := model.ApplyEvent(instance, work.sessionsByInstance(instanceID), event, sessionByID, instanceByID)
		if err != nil {
			return err
		}
		work.apply(changes)
	}
	instance, err := instanceByID(instanceID)
	if err != nil || instance.LogOffset == next {
		return err
	}
	return work.instances.Update(ctx, instanceID, func(instance *model.Instance) error { return instance.AdvanceLog(next) })
}

func stopInstancesWithoutPane(work *unitOfWork, live map[model.InstanceID]model.TicketID, now time.Time) {
	hasNoPane := func(instance model.Instance) bool {
		_, ok := live[instance.ID]
		return !ok
	}
	for _, instance := range work.instances.Select(hasNoPane) {
		work.apply(model.StopInstance(instance, work.sessionsByInstance(instance.ID), now))
	}
}

// returnLastSessions reads the whole log of each instance without a
// foreground session. It skips a log with lines that are not applied yet,
// because the next refresh applies them. It also skips a log that cannot
// be read. The session then comes back with its next event.
func (t *Tracker) returnLastSessions(ctx context.Context, work *unitOfWork) error {
	sessionByID := func(id model.SessionID) (model.Session, error) { return work.sessions.Get(ctx, id) }
	hasNoForeground := func(instance model.Instance) bool { return instance.ForegroundSessionID == "" }
	for _, instance := range work.sortedInstances(hasNoForeground) {
		events, next, err := t.logs.Events(instance.ID, 0)
		if err != nil || next != instance.LogOffset || len(events) == 0 {
			continue
		}
		changes, err := model.ReturnLastSession(instance, work.sessionsByInstance(instance.ID), events[len(events)-1], sessionByID)
		if err != nil {
			return err
		}
		work.apply(changes)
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

// misplacedWindows returns the instances whose window was placed for another
// ticket than the one of the foreground session. The value is the ticket of
// that session.
func misplacedWindows(ctx context.Context, work *unitOfWork, live map[model.InstanceID]model.TicketID) (map[model.InstanceID]model.TicketID, error) {
	misplaced := map[model.InstanceID]model.TicketID{}
	hasForeground := func(instance model.Instance) bool { return instance.ForegroundSessionID != "" }
	for _, instance := range work.instances.Select(hasForeground) {
		session, err := work.sessions.Get(ctx, instance.ForegroundSessionID)
		if err != nil {
			return nil, err
		}
		if live[instance.ID] != session.TicketID {
			misplaced[instance.ID] = session.TicketID
		}
	}
	return misplaced, nil
}

func (t *Tracker) moveWindows(ctx context.Context, tickets map[model.InstanceID]model.TicketID) error {
	var errs []error
	for _, instanceID := range slices.Sorted(maps.Keys(tickets)) {
		err := t.panes.MoveToTicket(ctx, instanceID, tickets[instanceID])
		if err != nil {
			errs = append(errs, fmt.Errorf("move the window of instance %q: %w", instanceID, err))
		}
	}
	return errors.Join(errs...)
}

// removeBridges keeps the directory of an instance that has a live pane
// by now.
func (t *Tracker) removeBridges(ctx context.Context, instances []model.InstanceID) error {
	if len(instances) == 0 {
		return nil
	}
	return t.store.Update(ctx, func() error {
		live, err := t.panes.LiveInstances(ctx)
		if err != nil {
			return err
		}
		var errs []error
		for _, instanceID := range bridgesWithoutPane(instances, live) {
			err = t.logs.RemoveBridge(instanceID)
			if err != nil {
				errs = append(errs, fmt.Errorf("remove the bridge of instance %q: %w", instanceID, err))
			}
		}
		return errors.Join(errs...)
	})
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
