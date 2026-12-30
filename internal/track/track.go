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

// Store keeps the sessions, the tickets and the instances. An unknown ID
// is an error that wraps model.ErrNotFound.
type Store interface {
	// Update runs change in one write transaction. If change returns an
	// error, nothing is written.
	Update(ctx context.Context, change func() error) error

	Instances(ctx context.Context) ([]model.Instance, error)
	LiveSessions(ctx context.Context) ([]model.Session, error)
	// PendingByCreator counts the pending sessions of each creator. The empty
	// ID stands for the sessions without a creator.
	PendingByCreator(ctx context.Context) (map[model.SessionID]int, error)
	ForegroundSession(ctx context.Context, instanceID model.InstanceID) (model.Session, error)
	SessionByID(ctx context.Context, sessionID model.SessionID) (model.Session, error)
	InstanceByID(ctx context.Context, instanceID model.InstanceID) (model.Instance, error)
	TicketByID(ctx context.Context, ticketID model.TicketID) (model.Ticket, error)
	TicketWithSessions(ctx context.Context, ticketID model.TicketID) (model.Ticket, []model.Session, error)

	AddInstance(ctx context.Context, instance model.Instance) error
	UpdateInstance(ctx context.Context, instance model.Instance) error
	RemoveInstance(ctx context.Context, instanceID model.InstanceID) error
	AddSession(ctx context.Context, session model.Session) error
	UpdateSession(ctx context.Context, session model.Session) error
	RemoveSession(ctx context.Context, sessionID model.SessionID) error
	UpdateTranscriptTail(ctx context.Context, sessionID model.SessionID, tail []model.TranscriptMessage) error
	AddTicket(ctx context.Context, ticket model.Ticket) error
	// UpdateTicket follows the rule of model.Ticket.Update. Older data is
	// not an error.
	UpdateTicket(ctx context.Context, ticket model.Ticket) error
	RemoveTicket(ctx context.Context, ticketID model.TicketID) error

	RequestRefusals(ctx context.Context) (model.RequestRefusals, error)
	UpdateRequestRefusals(ctx context.Context, refusals model.RequestRefusals) error
	// StartFailures returns the failed starts in a row.
	StartFailures(ctx context.Context) (model.StartFailures, error)
	UpdateStartFailures(ctx context.Context, failures model.StartFailures) error
}

// Logs reads the bridge logs of the instances.
type Logs interface {
	// Instances lists the instances that have a bridge directory.
	Instances() ([]model.InstanceID, error)
	// Events returns the events of the log of the instance from the
	// offset on. badLines holds one error for each line that is not a valid
	// event. next is the offset after the last line, valid or not. A missing
	// log in an existing bridge directory is an error that wraps
	// fs.ErrNotExist.
	Events(instanceID model.InstanceID, from model.LogOffset) (events []model.SessionEvent, badLines []error, next model.LogOffset, err error)
	// RemoveBridge removes the bridge directory of the instance.
	RemoveBridge(instanceID model.InstanceID) error
}

// Panes reads and moves the tmux panes of the instances.
type Panes interface {
	// LiveInstances returns each instance that has a pane that is not
	// dead. The value is the ticket for which the window was opened or last
	// moved by MoveToTicket. It is NoTicket for a free session. A move by
	// the user does not change it.
	LiveInstances(ctx context.Context) (map[model.InstanceID]model.TicketID, error)
	// HasDeadPane reports whether the window of the instance is still open
	// after its program failed.
	HasDeadPane(ctx context.Context, instanceID model.InstanceID) (bool, error)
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

// ErrorSink takes the errors that do not stop a refresh.
type ErrorSink interface {
	Report(err error)
}

// Tracker brings the stored model up to date.
type Tracker struct {
	store     Store
	logs      Logs
	panes     Panes
	requests  SessionRequests
	navigator Navigator
	errorSink ErrorSink
}

func New(store Store, logs Logs, panes Panes, requests SessionRequests, navigator Navigator, errorSink ErrorSink) *Tracker {
	return &Tracker{store: store, logs: logs, panes: panes, requests: requests, navigator: navigator, errorSink: errorSink}
}

// Refresh applies the new lines of the bridge logs and the pane scan to
// the model. It moves a live window if the ticket of its foreground
// session changed. It removes the bridge directory of an instance without
// a live pane. It adds a pending session for each valid request of a
// session within the limits of the pending sessions. It counts the requests
// over a limit in the store.
//
// A session can ask to go to another session by a ticket. Refresh then switches
// the terminals that show the instance of this session to the most recently used
// other session of the ticket. It resumes a stopped session first. Without such a session it
// shows a message there. It also does so after a failure. It does nothing if the
// request is not recent or if no attached client shows the instance. Only the
// last valid request of each instance counts. Refresh reports a failure here to
// the error sink and does not return it. The next call does not try again.
//
// The start of a pending session failed if its first instance has no live pane
// and never wrote a line to its log. The session is then pending again. Refresh
// counts the failure if the window still shows it. The first state in the log
// of any instance clears the count. An unreadable log is no failed start, and
// neither is a missing bridge directory.
//
// Refresh skips a line that is not a valid event and an event that the
// model rejects. It reports each of them once to the error sink, after the
// store wrote the model.
//
// A log that cannot be read does not stop the refresh of the other
// instances. Refresh returns its error after the store wrote the model.
// With a live pane the sessions of the instance stay as they are. Each
// call returns the error until the log is readable or the pane is gone. A
// readable log then applies its new events. A missing bridge directory of
// such an instance counts as an unreadable log. Without a live pane the
// session stops and the log loses its new events. Refresh then returns the
// error once. A missing bridge directory is then no error.
//
// A caller that starts an instance must create its bridge directory, its
// window and its session inside one Update of the store. Otherwise a
// refresh in between removes the bridge directory of the new instance.
//
// A failed move or removal does not undo the changes of the model. Refresh
// returns the error and the next call tries again.
func (t *Tracker) Refresh(ctx context.Context, now time.Time) error {
	var unreadable, badLines []error
	var moveErr error
	var unusedBridges []model.InstanceID
	var goToRequests map[model.InstanceID]model.GoToSessionRequestedEvent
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
		unreadable, badLines, err = t.applyLogs(ctx, work, bridges, live, now)
		if err != nil {
			return err
		}
		err = t.stopInstancesWithoutPane(ctx, work, bridges, live, now)
		if err != nil {
			return err
		}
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
		goToRequests = work.goToRequests
		return nil
	})
	if err != nil {
		return err
	}
	for _, badLine := range badLines {
		t.errorSink.Report(badLine)
	}
	err = errors.Join(errors.Join(unreadable...), moveErr, t.removeBridges(ctx, unusedBridges))
	t.goToSessions(ctx, goToRequests, now)
	return err
}

// PendingInstances returns the instances that the next Refresh has work
// for. An instance without a bridge directory is one of them. So is an
// instance whose only new line is bad. PendingInstances changes nothing,
// reports no bad line and does not look at tmux.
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
		_, _, next, err := t.readNewEvents(instance, bridges)
		isBridgeMissing := errors.Is(err, errMissingBridge)
		if err != nil && !isBridgeMissing {
			return nil, err
		}
		if isBridgeMissing || next != instance.LogOffset {
			pending = append(pending, instance.ID)
		}
	}
	return pending, nil
}

// MarkSeen records that the user sees the foreground session of this
// instance now. It reports whether the session was unread before. It does
// nothing if no attached client shows the instance.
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

// applyLogs applies the new events of the logs to the model. It skips a log
// that it cannot read. unreadable holds the errors of these logs. A missing
// bridge directory is one of them only if the instance is live. badLines
// holds the errors of the lines that it skipped. err must undo the whole
// change.
func (t *Tracker) applyLogs(ctx context.Context, work *unitOfWork, bridges []model.InstanceID, live map[model.InstanceID]model.TicketID, now time.Time) (unreadable, badLines []error, err error) {
	for _, instance := range work.sortedInstances(func(model.Instance) bool { return true }) {
		events, undecoded, next, err := t.readNewEvents(instance, bridges)
		if err != nil {
			_, isLive := live[instance.ID]
			if isLive || !errors.Is(err, errMissingBridge) {
				unreadable = append(unreadable, err)
			}
			continue
		}
		rejected, err := t.applyEvents(ctx, work, instance.ID, events, next, now)
		if err != nil {
			return nil, nil, fmt.Errorf("log of instance %q: %w", instance.ID, err)
		}
		if instance.LogOffset == 0 && model.HasReported(events) {
			err = work.clearStartFailures(ctx)
			if err != nil {
				return nil, nil, err
			}
		}
		badLines = slices.Concat(badLines, undecoded, rejected)
	}
	return unreadable, badLines, nil
}

// applyEvents skips the events that are rejected. rejected holds their
// errors.
func (t *Tracker) applyEvents(ctx context.Context, work *unitOfWork, instanceID model.InstanceID, events []model.SessionEvent, next model.LogOffset, now time.Time) (rejected []error, err error) {
	sessionByID := func(id model.SessionID) (model.Session, error) { return work.sessions.Get(ctx, id) }
	instanceByID := func(id model.InstanceID) (model.Instance, error) { return work.instances.Get(ctx, id) }
	ticketByID := func(id model.TicketID) (model.Ticket, error) { return work.tickets.Get(ctx, id) }
	for _, event := range events {
		instance, err := instanceByID(instanceID)
		if err != nil {
			return nil, err
		}
		var changes model.SessionChanges
		switch typed := event.(type) {
		case model.SessionRequestedEvent:
			changes, err = t.applyRequest(ctx, work, instanceID, typed, now)
		case model.GoToSessionRequestedEvent:
			err = model.CheckGoToSessionRequest(typed, work.sessionsByInstance(instanceID), now)
			if err == nil {
				work.goToRequests[instanceID] = typed
			}
		default:
			changes, err = model.ApplyEvent(instance, work.sessionsByInstance(instanceID), event, sessionByID, instanceByID, ticketByID, now)
		}
		if errors.Is(err, model.ErrInvalidEvent) {
			rejected = append(rejected, fmt.Errorf("log of instance %q: %w", instanceID, err))
			continue
		}
		if err != nil {
			return nil, err
		}
		err = work.apply(ctx, changes)
		if err != nil {
			return nil, err
		}
	}
	instance, err := instanceByID(instanceID)
	if err != nil || instance.LogOffset == next {
		return rejected, err
	}
	return rejected, work.instances.Update(ctx, instanceID, func(instance *model.Instance) error { return instance.AdvanceLog(next) })
}

// stopInstancesWithoutPane does not report a log that it cannot read.
// applyLogs must run first and report it. The pane scan must be older than the
// read of the log here. Otherwise a program could write its first line and end
// in between.
func (t *Tracker) stopInstancesWithoutPane(ctx context.Context, work *unitOfWork, bridges []model.InstanceID, live map[model.InstanceID]model.TicketID, now time.Time) error {
	hasNoPane := func(instance model.Instance) bool {
		_, ok := live[instance.ID]
		return !ok
	}
	for _, instance := range work.sortedInstances(hasNoPane) {
		sessions := work.sessionsByInstance(instance.ID)
		events, _, next, err := t.logs.Events(instance.ID, 0)
		isLogEmpty := next == 0 && (err == nil || errors.Is(err, fs.ErrNotExist) && slices.Contains(bridges, instance.ID))
		if instance.IsPendingStart && instance.LogOffset == 0 && isLogEmpty {
			err = t.failStart(ctx, work, instance, sessions, now)
		} else {
			err = work.apply(ctx, model.StopInstance(instance, sessions, events, now))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// failStart counts no failure if the window is gone. The user may have closed
// it.
func (t *Tracker) failStart(ctx context.Context, work *unitOfWork, instance model.Instance, sessions []model.Session, now time.Time) error {
	err := work.apply(ctx, model.FailStart(instance, sessions, now))
	if err != nil {
		return err
	}
	hasDeadPane, err := t.panes.HasDeadPane(ctx, instance.ID)
	if err != nil || !hasDeadPane {
		return err
	}
	for _, session := range sessions {
		err = work.addStartFailure(ctx, session.ID, now)
		if err != nil {
			return err
		}
	}
	return nil
}

// returnLastSessions skips a log with lines that are not applied yet,
// because the next refresh applies them. It also skips a log that cannot
// be read. The session then comes back with its next event that has a
// state. It reports no bad line, because the refresh that moved the offset
// did so.
func (t *Tracker) returnLastSessions(ctx context.Context, work *unitOfWork) error {
	sessionByID := func(id model.SessionID) (model.Session, error) { return work.sessions.Get(ctx, id) }
	hasNoForeground := func(instance model.Instance) bool { return instance.ForegroundSessionID == "" }
	for _, instance := range work.sortedInstances(hasNoForeground) {
		events, _, next, err := t.logs.Events(instance.ID, 0)
		if err != nil || next != instance.LogOffset {
			continue
		}
		changes, err := model.ReturnLastSession(instance, work.sessionsByInstance(instance.ID), events, sessionByID)
		if err != nil {
			return err
		}
		err = work.apply(ctx, changes)
		if err != nil {
			return err
		}
	}
	return nil
}

// readNewEvents returns no events for a missing log, because Claude Code
// has not run a hook there yet. A missing bridge directory is an error
// that wraps errMissingBridge.
func (t *Tracker) readNewEvents(instance model.Instance, bridges []model.InstanceID) (events []model.SessionEvent, badLines []error, next model.LogOffset, err error) {
	if !slices.Contains(bridges, instance.ID) {
		return nil, nil, 0, fmt.Errorf("%w: %q", errMissingBridge, instance.ID)
	}
	events, badLines, next, err = t.logs.Events(instance.ID, instance.LogOffset)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, instance.LogOffset, nil
	}
	if err != nil {
		return nil, nil, 0, fmt.Errorf("log of instance %q: %w", instance.ID, err)
	}
	return events, badLines, next, nil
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
