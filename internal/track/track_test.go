package track

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	firstInstance  = model.InstanceID("k3f9")
	secondInstance = model.InstanceID("m2x7")
	orphanInstance = model.InstanceID("q8z1")
	firstSession   = model.SessionID("2ab00538-0000-4000-8000-000000000001")
	secondSession  = model.SessionID("2ab00538-0000-4000-8000-000000000002")
	clearedSession = model.SessionID("2ab00538-0000-4000-8000-000000000003")
	testTicketID   = model.TicketID("PROJ-1234")
	workDir        = "/work"
)

var errInjected = errors.New("injected failure")

func at(minute int) time.Time {
	return time.Date(2026, 12, 11, 10, minute, 0, 0, time.UTC)
}

type fakeStore struct {
	tickets   []model.Ticket
	instances []model.Instance
	sessions  []model.Session
	updates   int
	writeErr  error
}

func (s *fakeStore) Load(context.Context) (*model.Model, error) {
	return model.New(s.tickets, s.instances, s.sessions)
}

func (s *fakeStore) UpdateModel(_ context.Context, change func(*model.Model) error) error {
	s.updates++
	loaded, err := model.New(s.tickets, s.instances, s.sessions)
	if err != nil {
		return err
	}
	err = change(loaded)
	if err != nil {
		return err
	}
	if s.writeErr != nil {
		return s.writeErr
	}
	s.tickets = loaded.Tickets()
	s.instances = loaded.Instances()
	s.sessions = loaded.Sessions()
	return nil
}

func (s *fakeStore) session(t *testing.T, id model.SessionID) model.Session {
	t.Helper()
	for _, session := range s.sessions {
		if session.ID == id {
			return session
		}
	}
	require.Failf(t, "no session", "%q", id)
	return model.Session{}
}

func (s *fakeStore) instance(t *testing.T, id model.InstanceID) model.Instance {
	t.Helper()
	for _, instance := range s.instances {
		if instance.ID == id {
			return instance
		}
	}
	require.Failf(t, "no instance", "%q", id)
	return model.Instance{}
}

type fakeLogs struct {
	bridges   map[model.InstanceID][]model.SessionEvent
	logless   map[model.InstanceID]bool
	badLog    map[model.InstanceID]bool
	reads     map[model.InstanceID][]model.LogOffset
	removed   []model.InstanceID
	removeErr error
}

func newFakeLogs() *fakeLogs {
	return &fakeLogs{
		bridges: map[model.InstanceID][]model.SessionEvent{},
		logless: map[model.InstanceID]bool{},
		badLog:  map[model.InstanceID]bool{},
		reads:   map[model.InstanceID][]model.LogOffset{},
	}
}

func (l *fakeLogs) append(instanceID model.InstanceID, events ...model.SessionEvent) {
	l.bridges[instanceID] = append(l.bridges[instanceID], events...)
}

func (l *fakeLogs) Instances() ([]model.InstanceID, error) {
	return slices.Sorted(maps.Keys(l.bridges)), nil
}

func (l *fakeLogs) Events(instanceID model.InstanceID, from model.LogOffset) ([]model.SessionEvent, model.LogOffset, error) {
	l.reads[instanceID] = append(l.reads[instanceID], from)
	events, ok := l.bridges[instanceID]
	if !ok || l.logless[instanceID] {
		return nil, from, fmt.Errorf("log of %q: %w", instanceID, fs.ErrNotExist)
	}
	if l.badLog[instanceID] {
		return nil, from, fmt.Errorf("line at offset %d: %w", from, errInjected)
	}
	return slices.Clone(events[from:]), model.LogOffset(len(events)), nil
}

func (l *fakeLogs) RemoveBridge(instanceID model.InstanceID) error {
	if l.removeErr != nil {
		return l.removeErr
	}
	delete(l.bridges, instanceID)
	l.removed = append(l.removed, instanceID)
	return nil
}

type fakePanes struct {
	ticketOf map[model.InstanceID]model.TicketID
	visible  map[model.InstanceID]bool
	calls    []string
	moveErr  error
	scanErr  error
}

func newFakePanes(live ...model.InstanceID) *fakePanes {
	panes := &fakePanes{ticketOf: map[model.InstanceID]model.TicketID{}, visible: map[model.InstanceID]bool{}}
	for _, instanceID := range live {
		panes.ticketOf[instanceID] = model.NoTicket
	}
	return panes
}

func (p *fakePanes) LiveInstances(context.Context) (map[model.InstanceID]model.TicketID, error) {
	p.calls = append(p.calls, "scan")
	if p.scanErr != nil {
		return nil, p.scanErr
	}
	return maps.Clone(p.ticketOf), nil
}

func (p *fakePanes) IsVisible(_ context.Context, instanceID model.InstanceID) (bool, error) {
	p.calls = append(p.calls, "is-visible "+string(instanceID))
	return p.visible[instanceID], nil
}

func (p *fakePanes) MoveToTicket(_ context.Context, instanceID model.InstanceID, ticketID model.TicketID) error {
	p.calls = append(p.calls, "move "+string(instanceID))
	if p.moveErr != nil {
		return p.moveErr
	}
	p.ticketOf[instanceID] = ticketID
	return nil
}

type fixture struct {
	store   *fakeStore
	logs    *fakeLogs
	panes   *fakePanes
	tracker *Tracker
}

func newFixture(t *testing.T, live ...model.InstanceID) fixture {
	t.Helper()
	f := fixture{store: &fakeStore{}, logs: newFakeLogs(), panes: newFakePanes(live...)}
	f.tracker = New(f.store, f.logs, f.panes)
	return f
}

func (f fixture) startSession(t *testing.T, id model.SessionID, instanceID model.InstanceID) {
	t.Helper()
	require.NoError(t, f.store.UpdateModel(context.Background(), func(m *model.Model) error {
		return m.StartSession(id, workDir, model.NoTicket, "", instanceID, at(0))
	}))
	f.logs.bridges[instanceID] = nil
}

func header(minute int, sessionID model.SessionID) model.EventHeader {
	return model.EventHeader{Time: at(minute), SessionID: sessionID}
}

func TestRefreshAppliesEachNewLineOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance,
		model.SessionStartedEvent{EventHeader: header(1, firstSession), Source: model.StartSourceStartup},
		model.SessionStartedEvent{EventHeader: header(2, clearedSession), Source: model.StartSourceClear},
	)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.NoError(t, f.tracker.Refresh(context.Background(), at(4)))
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, firstInstance, f.store.session(t, clearedSession).InstanceID)

	f.logs.append(firstInstance, model.WorkStartedEvent{EventHeader: header(5, clearedSession), PromptHead: "fix it"})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
	cleared := f.store.session(t, clearedSession)
	require.Equal(t, model.StateWorking, cleared.State)
	require.Equal(t, model.LogOffset(3), f.store.instance(t, firstInstance).LogOffset)
	require.Equal(t, []model.LogOffset{0, 2, 2}, f.logs.reads[firstInstance])
}

func TestLogOfAnInstanceThatLostItsSessionChangesNoLiveSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: header(1, secondSession), Source: model.StartSourceResume})
	f.logs.append(secondInstance, model.WorkStartedEvent{EventHeader: header(2, secondSession), PromptHead: "not applied"})

	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, model.Instance{ID: secondInstance, LogOffset: 1}, f.store.instance(t, secondInstance))
	moved := f.store.session(t, secondSession)
	require.Equal(t, firstInstance, moved.InstanceID)
	require.Empty(t, moved.PromptHead)
}

func TestSessionWithoutLiveInstanceBecomesStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(secondInstance, model.WorkStartedEvent{EventHeader: header(1, secondSession), PromptHead: "last words"})

	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	stopped := f.store.session(t, secondSession)
	require.Equal(t, model.StateStopped, stopped.State)
	require.False(t, stopped.IsLive())
	require.Equal(t, "last words", stopped.PromptHead)
	require.Equal(t, at(2), stopped.StateSince)
	require.True(t, f.store.session(t, firstSession).IsLive())
}

func TestSessionThatEndsWithoutTranscriptLeavesTheModel(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance, model.SessionEndedEvent{EventHeader: header(1, firstSession), HasNoTranscript: true})

	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Empty(t, f.store.sessions)
	require.Equal(t, []model.InstanceID{firstInstance}, f.logs.removed)
}

func TestRefreshMovesOnlyTheMisplacedWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(firstInstance, model.TicketTiedEvent{
		EventHeader: header(1, firstSession),
		Ticket:      model.Ticket{ID: testTicketID, Title: "Fix timeout", Type: "Bug"},
	})

	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Equal(t, testTicketID, f.panes.ticketOf[firstInstance])
	require.Equal(t, model.NoTicket, f.panes.ticketOf[secondInstance])
	require.Equal(t, []string{"scan", "move " + string(firstInstance)}, f.panes.calls)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, []string{"scan", "move " + string(firstInstance), "scan"}, f.panes.calls)
}

func TestWindowThatTheUserMovedAwayComesBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.panes.ticketOf[firstInstance] = "elsewhere"

	require.NoError(t, f.tracker.Refresh(context.Background(), at(1)))
	require.Equal(t, model.NoTicket, f.panes.ticketOf[firstInstance])
}

func TestUntiedWindowMovesBackToTheFreeTmuxSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance, model.TicketTiedEvent{
		EventHeader: header(1, firstSession),
		Ticket:      model.Ticket{ID: testTicketID},
	})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Equal(t, testTicketID, f.panes.ticketOf[firstInstance])

	f.logs.append(firstInstance, model.TicketUntiedEvent{EventHeader: header(3, firstSession)})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(4)))
	require.Equal(t, model.NoTicket, f.panes.ticketOf[firstInstance])
	require.True(t, f.store.session(t, firstSession).IsFree())
}

func TestBridgeWithoutLiveInstanceIsRemoved(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(orphanInstance, model.WorkStartedEvent{EventHeader: header(1, secondSession)})

	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.ElementsMatch(t, []model.InstanceID{secondInstance, orphanInstance}, f.logs.removed)
	require.Contains(t, f.logs.bridges, firstInstance)
	require.NotContains(t, f.logs.reads, orphanInstance)
}

func TestFailedActionKeepsTheModelAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(firstInstance, model.TicketTiedEvent{
		EventHeader: header(1, firstSession),
		Ticket:      model.Ticket{ID: testTicketID},
	})
	f.panes.moveErr = errInjected
	f.logs.removeErr = errInjected

	err := f.tracker.Refresh(context.Background(), at(2))
	require.ErrorIs(t, err, errInjected)
	require.ErrorContains(t, err, string(firstInstance))
	require.ErrorContains(t, err, string(secondInstance))
	require.Equal(t, testTicketID, f.store.session(t, firstSession).TicketID)
	require.Equal(t, model.StateStopped, f.store.session(t, secondSession).State)

	f.panes.moveErr = nil
	f.logs.removeErr = nil
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, testTicketID, f.panes.ticketOf[firstInstance])
	require.Equal(t, []model.InstanceID{secondInstance}, f.logs.removed)
}

func TestFailedReadWritesNothingAndDoesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(orphanInstance)
	before := slices.Clone(f.store.sessions)

	f.logs.badLog[firstInstance] = true
	err := f.tracker.Refresh(context.Background(), at(1))
	require.ErrorIs(t, err, errInjected)
	require.ErrorContains(t, err, string(firstInstance))
	require.Equal(t, before, f.store.sessions)
	require.Empty(t, f.logs.removed)

	f.logs.badLog[firstInstance] = false
	f.panes.scanErr = errInjected
	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(1)), errInjected)
	require.Equal(t, before, f.store.sessions)
	require.Empty(t, f.logs.removed)
}

func TestFailedWriteRemovesNoBridge(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(secondInstance, model.TicketTiedEvent{
		EventHeader: header(1, secondSession),
		Ticket:      model.Ticket{ID: testTicketID},
	})
	f.logs.append(orphanInstance)
	f.store.writeErr = errInjected

	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(2)), errInjected)
	require.Empty(t, f.logs.removed)
	require.Contains(t, f.logs.bridges, secondInstance)
	require.Contains(t, f.logs.bridges, orphanInstance)
}

func TestLiveInstanceWithoutLogStaysLive(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.logs.logless[firstInstance] = true

	require.NoError(t, f.tracker.Refresh(context.Background(), at(1)))
	session := f.store.session(t, firstSession)
	require.True(t, session.IsLive())
	require.Equal(t, model.LogOffset(0), f.store.instance(t, firstInstance).LogOffset)
	require.Empty(t, f.logs.removed)
}

func TestLiveSessionWithoutBridgeIsAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	delete(f.logs.bridges, firstInstance)
	before := slices.Clone(f.store.sessions)

	err := f.tracker.Refresh(context.Background(), at(1))
	require.ErrorIs(t, err, errMissingBridge)
	require.ErrorContains(t, err, string(firstInstance))
	require.Equal(t, before, f.store.sessions)
	require.Empty(t, f.logs.removed)
}

func TestSessionWithoutBridgeAndWithoutPaneStops(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	delete(f.logs.bridges, secondInstance)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(1)))
	require.Equal(t, model.StateStopped, f.store.session(t, secondSession).State)
	require.True(t, f.store.session(t, firstSession).IsLive())
}

func TestUnreadableLogWithoutPaneFailsOnlyOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, secondInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.badLog[firstInstance] = true
	f.logs.append(secondInstance, model.WorkStartedEvent{EventHeader: header(1, secondSession), PromptHead: "fix it"})

	err := f.tracker.Refresh(context.Background(), at(2))
	require.ErrorIs(t, err, errInjected)
	require.ErrorContains(t, err, string(firstInstance))
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, model.StateWorking, f.store.session(t, secondSession).State)
	require.Equal(t, []model.InstanceID{firstInstance}, f.logs.removed)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
}

func TestInvalidEventWithoutPaneWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance, model.TicketTiedEvent{EventHeader: header(1, firstSession)})
	before := slices.Clone(f.store.sessions)

	require.Error(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Equal(t, before, f.store.sessions)
	require.Empty(t, f.logs.removed)
}

func TestMarkSeenRecordsTheTimeOnlyForAVisibleSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.panes.visible[firstInstance] = true

	_, err := f.tracker.MarkSeen(context.Background(), firstInstance, at(5))
	require.NoError(t, err)
	_, err = f.tracker.MarkSeen(context.Background(), secondInstance, at(5))
	require.NoError(t, err)
	require.Equal(t, at(5), f.store.session(t, firstSession).LastSeenAt)
	require.Equal(t, at(0), f.store.session(t, secondSession).LastSeenAt)
}

func TestMarkSeenReportsWhetherTheSessionWasUnread(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.panes.visible[firstInstance] = true
	f.logs.append(firstInstance,
		model.WorkStartedEvent{EventHeader: header(1, firstSession), PromptHead: "fix it"},
		model.TurnEndedEvent{EventHeader: header(2, firstSession), ResponseTail: "Done."},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.True(t, f.store.session(t, firstSession).IsUnread())

	wasUnread, err := f.tracker.MarkSeen(context.Background(), firstInstance, at(4))
	require.NoError(t, err)
	require.True(t, wasUnread)

	wasUnread, err = f.tracker.MarkSeen(context.Background(), firstInstance, at(5))
	require.NoError(t, err)
	require.False(t, wasUnread)
}

func TestMarkSeenWithoutSessionDoesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.panes.visible[orphanInstance] = true
	before := slices.Clone(f.store.sessions)
	updates := f.store.updates

	wasUnread, err := f.tracker.MarkSeen(context.Background(), "", at(5))
	require.NoError(t, err)
	require.False(t, wasUnread)
	require.Equal(t, updates, f.store.updates)
	wasUnread, err = f.tracker.MarkSeen(context.Background(), orphanInstance, at(5))
	require.NoError(t, err)
	require.False(t, wasUnread)
	require.Equal(t, before, f.store.sessions)
}

func TestPendingInstancesNameTheLogsThatTheNextRefreshReads(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.logless[secondInstance] = true
	f.logs.bridges[orphanInstance] = []model.SessionEvent{
		model.WorkStartedEvent{EventHeader: header(1, firstSession), PromptHead: "not read"},
	}
	ctx := context.Background()

	pending, err := f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Empty(t, pending, "a log without new lines, a missing log and a bridge without a session")

	f.logs.append(firstInstance, model.WorkStartedEvent{EventHeader: header(2, firstSession), PromptHead: "fix it"})
	pending, err = f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{firstInstance}, pending)
	require.Equal(t, 2, f.store.updates, "the check writes nothing")

	require.NoError(t, f.tracker.Refresh(ctx, at(3)))
	pending, err = f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Empty(t, pending, "the refresh applied the new line")
}

func TestPendingInstancesFailOnAnUnreadableLog(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.logs.badLog[firstInstance] = true
	_, err := f.tracker.PendingInstances(context.Background())
	require.ErrorIs(t, err, errInjected)
}

func TestPendingInstancesNameAnInstanceWithoutBridge(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startSession(t, firstSession, firstInstance)
	delete(f.logs.bridges, firstInstance)

	pending, err := f.tracker.PendingInstances(context.Background())
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{firstInstance}, pending)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(1)))
	pending, err = f.tracker.PendingInstances(context.Background())
	require.NoError(t, err)
	require.Empty(t, pending)
}
