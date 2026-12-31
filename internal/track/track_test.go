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

var (
	errInjected      = errors.New("injected failure")
	errBadLine       = fmt.Errorf("bad line: %w", model.ErrDamagedLine)
	errOutsideUpdate = errors.New("a record outside of an update")
	errWrongTime     = errors.New("an error with another time than the refresh")
)

// badLine stands for a line of a fake log that is not a valid event.
var badLine model.SessionEvent = model.UnreadableEvent{EventHeader: model.EventHeader{SessionID: firstSession}}

func at(minute int) time.Time {
	return time.Date(2026, 12, 11, 10, minute, 0, 0, time.UTC)
}

// fakeLogs keeps the lines of each log. The offset of a line is its index.
type fakeLogs struct {
	bridges   map[model.InstanceID][]model.SessionEvent
	logless   map[model.InstanceID]bool
	badLog    map[model.InstanceID]bool
	reads     map[model.InstanceID][]model.LogOffset
	next      map[model.InstanceID]model.LogOffset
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

func (l *fakeLogs) Lines(instanceID model.InstanceID, from model.LogOffset) (lines []model.LogLine, next model.LogOffset, err error) {
	l.reads[instanceID] = append(l.reads[instanceID], from)
	events, ok := l.bridges[instanceID]
	if !ok || l.logless[instanceID] {
		return nil, from, fmt.Errorf("log of %q: %w", instanceID, fs.ErrNotExist)
	}
	if l.badLog[instanceID] {
		return nil, from, fmt.Errorf("log of %q: %w", instanceID, errInjected)
	}
	next, ok = l.next[instanceID]
	if !ok {
		next = model.LogOffset(len(events))
	}
	for _, event := range events[from:] {
		line := model.LogLine{Event: event, RawText: fmt.Appendf(nil, "raw %v", event)}
		if event == badLine {
			line.Err = errBadLine
		}
		lines = append(lines, line)
	}
	return lines, next, nil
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
	ticketOf   map[model.InstanceID]model.TicketID
	visible    map[model.InstanceID]bool
	dead       map[model.InstanceID]bool
	calls      []string
	moveErr    error
	scanErr    error
	visibleErr error
}

func newFakePanes(live ...model.InstanceID) *fakePanes {
	panes := &fakePanes{ticketOf: map[model.InstanceID]model.TicketID{}, visible: map[model.InstanceID]bool{}, dead: map[model.InstanceID]bool{}}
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

func (p *fakePanes) HasDeadPane(_ context.Context, instanceID model.InstanceID) (bool, error) {
	p.calls = append(p.calls, "has-dead-pane "+string(instanceID))
	return p.dead[instanceID], nil
}

func (p *fakePanes) IsVisible(_ context.Context, instanceID model.InstanceID) (bool, error) {
	p.calls = append(p.calls, "is-visible "+string(instanceID))
	return p.visible[instanceID], p.visibleErr
}

func (p *fakePanes) MoveToTicket(_ context.Context, instanceID model.InstanceID, ticketID model.TicketID) error {
	p.calls = append(p.calls, "move "+string(instanceID))
	if p.moveErr != nil {
		return p.moveErr
	}
	p.ticketOf[instanceID] = ticketID
	return nil
}

// fakeErrorLog keeps the errors in the store. So an Update that fails undoes them.
// It records in an Update only while one runs.
type fakeErrorLog struct {
	store *fakeStore
	// err fails each call. recordErr fails only Record.
	err       error
	recordErr error
}

func (l *fakeErrorLog) RecordInUpdate(_ context.Context, userFacingErrors []model.UserFacingError, now time.Time) error {
	if !l.store.isUpdating {
		return errOutsideUpdate
	}
	return l.add(userFacingErrors, now)
}

func (l *fakeErrorLog) Record(ctx context.Context, userFacingErrors []model.UserFacingError, now time.Time) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(userFacingErrors) == 0 {
		return nil
	}
	if l.store.isUpdating {
		return errNestedUpdate
	}
	return errors.Join(l.recordErr, l.add(userFacingErrors, now))
}

func (l *fakeErrorLog) add(userFacingErrors []model.UserFacingError, now time.Time) error {
	if len(userFacingErrors) == 0 || l.err != nil {
		return l.err
	}
	for _, userFacingError := range userFacingErrors {
		if err := userFacingError.Validate(); err != nil {
			return err
		}
		if !userFacingError.LastAt.Equal(now) {
			return errWrongTime
		}
	}
	l.store.batches++
	l.store.userFacingErrors = slices.Concat(l.store.userFacingErrors, userFacingErrors)
	return nil
}

// fakeStatusLine records the number of saved errors at each redraw.
type fakeStatusLine struct {
	store   *fakeStore
	redraws []int
	err     error
}

func (l *fakeStatusLine) Redraw(context.Context) error {
	if l.store.isUpdating {
		return errNestedUpdate
	}
	l.redraws = append(l.redraws, len(l.store.userFacingErrors))
	return l.err
}

type fixture struct {
	store      *fakeStore
	logs       *fakeLogs
	panes      *fakePanes
	navigator  *fakeNavigator
	errorLog   *fakeErrorLog
	statusLine *fakeStatusLine
	tracker    *Tracker
}

func newFixture(t *testing.T, live ...model.InstanceID) fixture {
	t.Helper()
	f := fixture{store: newFakeStore(), logs: newFakeLogs(), panes: newFakePanes(live...), navigator: &fakeNavigator{}}
	f.navigator.store = f.store
	f.errorLog = &fakeErrorLog{store: f.store}
	f.statusLine = &fakeStatusLine{store: f.store}
	f.tracker = f.newTracker(f.logs)
	return f
}

func (f fixture) newTracker(logs Logs) *Tracker {
	return New(f.store, logs, f.panes, fakeRequests(), f.navigator, f.errorLog, f.statusLine)
}

// errorTexts returns the text of each recorded error, oldest first.
func (f fixture) errorTexts() []string {
	var texts []string
	for _, userFacingError := range f.store.userFacingErrors {
		texts = append(texts, userFacingError.Text)
	}
	return texts
}

func (f fixture) requireErrors(t *testing.T, texts ...string) {
	t.Helper()
	require.Equal(t, texts, f.errorTexts())
}

func (f fixture) startSession(t *testing.T, id model.SessionID, instanceID model.InstanceID) {
	t.Helper()
	f.store.put(t, model.Instance{ID: instanceID, ForegroundSessionID: id}, newSession(id, instanceID))
	f.logs.bridges[instanceID] = nil
}

func header(minute int, sessionID model.SessionID) model.EventHeader {
	return model.EventHeader{Time: at(minute), SessionID: sessionID}
}

func headerWithState(state model.SessionState, minute int, sessionID model.SessionID) model.EventHeader {
	stated := header(minute, sessionID)
	stated.State, stated.IsInTurn = state, state == model.StateWorking
	return stated
}

func completeTicket(title string, updatedMinute int) model.Ticket {
	return model.Ticket{ID: testTicketID, Title: title, Type: "Bug", Kind: model.TicketKindBug, CreatedAt: at(0), UpdatedAt: at(updatedMinute)}
}

func (f fixture) syncAndLink(instanceID model.InstanceID, sessionID model.SessionID, minute int, ticket model.Ticket) {
	f.logs.append(instanceID,
		model.TicketSyncedEvent{EventHeader: header(minute, sessionID), Ticket: ticket},
		model.TicketLinkedEvent{EventHeader: header(minute, sessionID), TicketID: ticket.ID},
	)
}

func TestRefreshAppliesEachNewLineOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance,
		model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 1, firstSession), Source: model.StartSourceStartup},
		model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 2, clearedSession), Source: model.StartSourceClear},
	)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.NoError(t, f.tracker.Refresh(context.Background(), at(4)))
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, firstInstance, f.store.session(t, clearedSession).InstanceID)

	f.logs.append(firstInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 5, clearedSession), PromptHead: "fix it"})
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
	f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 1, secondSession), Source: model.StartSourceResume})
	f.logs.append(secondInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 2, secondSession), PromptHead: "not applied"})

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
	f.logs.append(secondInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, secondSession), PromptHead: "last words"})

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
	f.syncAndLink(firstInstance, firstSession, 1, completeTicket("Fix timeout", 0))

	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Equal(t, testTicketID, f.panes.ticketOf[firstInstance])
	require.Equal(t, model.NoTicket, f.panes.ticketOf[secondInstance])
	require.Equal(t, []string{"scan", "move " + string(firstInstance)}, f.panes.calls)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, []string{"scan", "move " + string(firstInstance), "scan"}, f.panes.calls)
}

func TestOrderOfTheLogsDoesNotChangeTheTicket(t *testing.T) {
	t.Parallel()
	older, newer := completeTicket("older", 2), completeTicket("newer", 3)
	older.Priority = model.PriorityBlocker
	storedWithCreation := model.Ticket{ID: testTicketID, Title: "stored", CreatedAt: at(0), UpdatedAt: at(1)}
	storedWithoutCreation := storedWithCreation
	storedWithoutCreation.CreatedAt = time.Time{}
	for storedName, stored := range map[string][]model.Ticket{
		"unknown ticket":        nil,
		"stored ticket":         {storedWithCreation},
		"without creation time": {storedWithoutCreation},
	} {
		for _, inOneRefresh := range []bool{true, false} {
			for _, tickets := range [][]model.Ticket{{older, newer}, {newer, older}} {
				name := fmt.Sprintf("%s, one refresh %t, %s first", storedName, inOneRefresh, tickets[0].Title)
				f := newFixture(t, firstInstance, secondInstance)
				f.startSession(t, firstSession, firstInstance)
				f.startSession(t, secondSession, secondInstance)
				for _, ticket := range stored {
					f.store.tickets[testTicketID] = ticket
				}
				f.syncAndLink(firstInstance, firstSession, 4, tickets[0])
				if !inOneRefresh {
					require.NoError(t, f.tracker.Refresh(context.Background(), at(5)), name)
				}
				f.syncAndLink(secondInstance, secondSession, 4, tickets[1])
				require.NoError(t, f.tracker.Refresh(context.Background(), at(6)), name)

				require.Equal(t, newer, f.store.tickets[testTicketID], name)
				require.Equal(t, testTicketID, f.store.session(t, firstSession).TicketID, name)
				require.Equal(t, testTicketID, f.store.session(t, secondSession).TicketID, name)
			}
		}
	}
}

func TestSyncAndLinkInOneRefreshLinkTheSessionToTheNewTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	ticket := completeTicket("Fix timeout", 0)
	for minute := range 2 {
		f.syncAndLink(firstInstance, firstSession, minute+1, ticket)
		require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
		require.Equal(t, map[model.TicketID]model.Ticket{testTicketID: ticket}, f.store.tickets)
		require.Equal(t, testTicketID, f.store.session(t, firstSession).TicketID)
		require.Equal(t, testTicketID, f.panes.ticketOf[firstInstance])
		f.requireErrors(t)
	}
}

func TestLinkBeforeTheSyncOfItsTicketIsRejected(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance,
		model.TicketLinkedEvent{EventHeader: header(1, firstSession), TicketID: testTicketID},
		model.TicketSyncedEvent{EventHeader: header(2, firstSession), Ticket: completeTicket("Fix timeout", 0)},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.True(t, f.store.session(t, firstSession).IsFree())
	require.Contains(t, f.store.tickets, testTicketID)
	f.requireErrors(t, "Cannot link to ticket PROJ-1234: the ticket is unknown")
}

func TestSyncOfAnyTicketAddsItAndMovesNoWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	ticket := model.Ticket{ID: testTicketID, Title: "Fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityMinor, CreatedAt: at(0), UpdatedAt: at(1)}
	f.logs.append(firstInstance, model.TicketSyncedEvent{EventHeader: header(2, secondSession), Ticket: ticket})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, ticket, f.store.tickets[testTicketID])

	ticket.Priority, ticket.UpdatedAt = model.NoPriority, at(4)
	f.logs.append(firstInstance, model.TicketSyncedEvent{EventHeader: header(5, firstSession), Ticket: ticket})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
	require.Equal(t, ticket, f.store.tickets[testTicketID])
	require.True(t, f.store.session(t, firstSession).IsFree())
	require.Equal(t, []string{"scan", "scan"}, f.panes.calls)
}

func TestUnlinkedWindowMovesOutOfTheTmuxSessionOfTheTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.syncAndLink(firstInstance, firstSession, 1, completeTicket("Fix timeout", 0))
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Equal(t, testTicketID, f.panes.ticketOf[firstInstance])

	f.logs.append(firstInstance, model.TicketUnlinkedEvent{EventHeader: header(3, firstSession)})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(4)))
	require.Equal(t, model.NoTicket, f.panes.ticketOf[firstInstance])
	require.True(t, f.store.session(t, firstSession).IsFree())
}

func TestBridgeWithoutLiveInstanceIsRemoved(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(orphanInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, secondSession)})

	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.ElementsMatch(t, []model.InstanceID{secondInstance, orphanInstance}, f.logs.removed)
	require.Contains(t, f.logs.bridges, firstInstance)
	require.NotContains(t, f.logs.reads, orphanInstance)
}

func TestBridgeOfAnInstanceThatStartedInBetweenStays(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.logs.append(firstInstance)
	f.logs.append(orphanInstance)
	f.store.afterUpdate = func() {
		f.startSession(t, firstSession, firstInstance)
		f.panes.ticketOf[firstInstance] = model.NoTicket
	}

	require.NoError(t, f.tracker.Refresh(context.Background(), at(1)))
	require.Equal(t, []model.InstanceID{orphanInstance}, f.logs.removed)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.True(t, f.store.session(t, firstSession).IsLive())
}

func TestFailedWriteMovesNoWindowAndFailedCommitWritesNothing(t *testing.T) {
	t.Parallel()
	for _, isCommit := range []bool{false, true} {
		f := newFixture(t, firstInstance)
		f.startSession(t, firstSession, firstInstance)
		f.syncAndLink(firstInstance, firstSession, 1, completeTicket("Fix timeout", 0))
		if isCommit {
			f.store.commitErr = errInjected
		} else {
			f.store.writeErr = errInjected
		}
		require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(2)), errInjected)
		require.True(t, f.store.session(t, firstSession).IsFree())
		require.Empty(t, f.store.tickets)
		require.Equal(t, isCommit, f.panes.ticketOf[firstInstance] == testTicketID)

		f.store.commitErr, f.store.writeErr = nil, nil
		require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
		require.Equal(t, testTicketID, f.store.session(t, firstSession).TicketID)
	}
}

func TestFailedActionKeepsTheModelAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.syncAndLink(firstInstance, firstSession, 1, completeTicket("Fix timeout", 0))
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

func TestFailedPaneScanWritesNothingAndDoesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(orphanInstance)
	before := maps.Clone(f.store.sessions)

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
	f.syncAndLink(secondInstance, secondSession, 1, completeTicket("Fix timeout", 0))
	f.logs.append(orphanInstance)
	f.store.commitErr = errInjected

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

func TestUnreadableLogOfALiveInstanceDoesNotBlockTheOthers(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		breakLog func(*fakeLogs)
		want     error
	}{
		"unreadable log": {
			func(logs *fakeLogs) { logs.badLog[firstInstance] = true },
			errInjected,
		},
		"missing bridge directory": {
			func(logs *fakeLogs) { delete(logs.bridges, firstInstance) },
			errMissingBridge,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, firstInstance, secondInstance)
			f.startSession(t, firstSession, firstInstance)
			f.startSession(t, secondSession, secondInstance)
			f.logs.append(firstInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession)})
			require.NoError(t, f.tracker.Refresh(ctx, at(1)))
			sessionBefore, instanceBefore := f.store.session(t, firstSession), f.store.instance(t, firstInstance)

			f.logs.append(firstInstance, model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 2, firstSession)})
			lines := f.logs.bridges[firstInstance]
			test.breakLog(f.logs)
			f.logs.append(orphanInstance)
			for i, state := range []model.SessionState{model.StateWorking, model.StateReady} {
				f.logs.append(secondInstance, model.StateChangedEvent{EventHeader: headerWithState(state, 3+i, secondSession)})
				err := f.tracker.Refresh(ctx, at(3+i))
				require.ErrorIs(t, err, test.want)
				require.ErrorContains(t, err, string(firstInstance))
				require.Equal(t, state, f.store.session(t, secondSession).State)
				require.Equal(t, sessionBefore, f.store.session(t, firstSession))
				require.Equal(t, instanceBefore, f.store.instance(t, firstInstance))
				require.Equal(t, []model.InstanceID{orphanInstance}, f.logs.removed)
			}

			f.logs.badLog[firstInstance] = false
			f.logs.bridges[firstInstance] = lines
			f.logs.reads[firstInstance] = nil
			require.NoError(t, f.tracker.Refresh(ctx, at(5)))
			require.Equal(t, []model.LogOffset{instanceBefore.LogOffset}, f.logs.reads[firstInstance])
			require.Equal(t, model.StateReady, f.store.session(t, firstSession).State)
		})
	}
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
	f.logs.append(secondInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, secondSession), PromptHead: "fix it"})

	err := f.tracker.Refresh(context.Background(), at(2))
	require.ErrorIs(t, err, errInjected)
	require.ErrorContains(t, err, string(firstInstance))
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, model.StateWorking, f.store.session(t, secondSession).State)
	require.Equal(t, []model.InstanceID{firstInstance}, f.logs.removed)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
}

func TestWindowThatVanishesUnderADialogStopsTheSessionDuringItsTurn(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		isInTurn, isUnreadable, isApplied bool
		want                              bool
	}{
		"in a turn":                  {isInTurn: true, want: true},
		"in a turn, applied before":  {isInTurn: true, isApplied: true, want: true},
		"after a turn":               {},
		"in a turn, log is not read": {isInTurn: true, isApplied: true, isUnreadable: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, firstInstance)
			f.startSession(t, firstSession, firstInstance)
			asking := headerWithState(model.StateAsking, 1, firstSession)
			asking.IsInTurn = test.isInTurn
			f.logs.append(firstInstance,
				model.StateChangedEvent{EventHeader: asking},
				model.PrioritySetEvent{EventHeader: header(2, firstSession), Priority: model.PriorityMinor},
			)
			if test.isApplied {
				require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
				require.Equal(t, model.StateAsking, f.store.session(t, firstSession).State)
			}
			f.logs.badLog[firstInstance] = test.isUnreadable
			delete(f.panes.ticketOf, firstInstance)
			err := f.tracker.Refresh(context.Background(), at(3))
			require.Equal(t, test.isUnreadable, errors.Is(err, errInjected))
			require.Equal(t, test.want, f.store.session(t, firstSession).HasStoppedDuringTurn)
			require.Equal(t, []model.InstanceID{firstInstance}, f.logs.removed)
		})
	}
}

func TestBadLineIsRecordedOnceAndTheOtherLinesApply(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		line model.SessionEvent
		want string
	}{
		"not an event":   {badLine, "Cannot read a request: the data is damaged"},
		"rejected event": {model.TicketLinkedEvent{EventHeader: header(2, firstSession)}, "Cannot link to a ticket: the ticket ID is not valid"},
		"future ticket":  {model.TicketSyncedEvent{EventHeader: header(2, firstSession), Ticket: completeTicket("Fix timeout", 1000)}, "Cannot sync ticket PROJ-1234: the update time is wrong"},
	} {
		for _, isLive := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, live %t", name, isLive), func(t *testing.T) {
				t.Parallel()
				f := newFixture(t, secondInstance)
				if isLive {
					f.panes.ticketOf[firstInstance] = model.NoTicket
				}
				f.startSession(t, firstSession, firstInstance)
				f.startSession(t, secondSession, secondInstance)
				f.logs.append(firstInstance,
					model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession), PromptHead: "before"},
					test.line,
					model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 3, firstSession), SessionName: "after"},
				)
				f.logs.append(secondInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 4, secondSession), PromptHead: "other log"})

				require.NoError(t, f.tracker.Refresh(context.Background(), at(5)))
				require.Equal(t, "before", f.store.session(t, firstSession).PromptHead)
				require.Equal(t, "after", f.store.session(t, firstSession).Name)
				require.Equal(t, "other log", f.store.session(t, secondSession).PromptHead)
				require.True(t, f.store.session(t, firstSession).IsFree())
				require.Empty(t, f.store.tickets)
				f.requireErrors(t, test.want)
				require.Equal(t, firstInstance, f.store.userFacingErrors[0].InstanceID)
				require.Equal(t, fmt.Sprintf("raw %v", test.line), f.store.userFacingErrors[0].RawData)
				if isLive {
					require.Equal(t, model.LogOffset(3), f.store.instance(t, firstInstance).LogOffset)
				}

				require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
				f.requireErrors(t, test.want)
			})
		}
	}
}

func TestBadLineOfAnUndoneRefreshIsRecordedOnlyByTheNextOne(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(f fixture, err error){
		"commit": func(f fixture, err error) { f.store.commitErr = err },
		"record": func(f fixture, err error) { f.errorLog.err = err },
	} {
		f := newFixture(t, firstInstance)
		f.startSession(t, firstSession, firstInstance)
		f.logs.append(firstInstance, badLine)
		fail(f, errInjected)
		require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(1)), errInjected, name)
		f.requireErrors(t)
		require.Zero(t, f.store.instance(t, firstInstance).LogOffset, name)

		fail(f, nil)
		f.refresh(t, 2)
		f.requireErrors(t, "Cannot read a request: the data is damaged")
		require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset, name)
	}
}

func TestFailedLookupDuringAnEventUndoesTheRefresh(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		event model.SessionEvent
		fail  func(*fakeStore)
	}{
		"session": {
			model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 2, clearedSession), Source: model.StartSourceClear},
			func(store *fakeStore) { store.sessionErr = errInjected },
		},
		"ticket": {
			model.TicketLinkedEvent{EventHeader: header(2, firstSession), TicketID: testTicketID},
			func(store *fakeStore) { store.ticketErr = errInjected },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, firstInstance)
			f.startSession(t, firstSession, firstInstance)
			f.logs.append(firstInstance,
				model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession), PromptHead: "fix it"},
				test.event,
			)
			test.fail(f.store)
			before := maps.Clone(f.store.sessions)

			require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(3)), errInjected)
			require.Equal(t, before, f.store.sessions)
			require.Zero(t, f.store.instance(t, firstInstance).LogOffset)
			f.requireErrors(t)
		})
	}
}

func TestReturnOfTheLastSessionReportsNoBadLineAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.store.put(t, model.Instance{ID: firstInstance, LogOffset: 2}, newSession(firstSession, ""))
	f.logs.append(firstInstance, model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 1, firstSession)}, badLine)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, firstInstance, f.store.session(t, firstSession).InstanceID)
	require.Contains(t, f.logs.reads[firstInstance], model.LogOffset(0))
	f.requireErrors(t)
}

func TestRealUpdateAppliesAfterATicketFromTheFuture(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	ticket := completeTicket("stored", 1)
	f.store.tickets[testTicketID] = ticket
	f.logs.append(firstInstance, model.TicketSyncedEvent{EventHeader: header(2, firstSession), Ticket: completeTicket("forged", 1000)})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, ticket, f.store.tickets[testTicketID])
	require.True(t, f.store.session(t, firstSession).IsFree())

	ticket = completeTicket("real", 4)
	f.logs.append(firstInstance, model.TicketSyncedEvent{EventHeader: header(5, firstSession), Ticket: ticket})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(1001)))
	require.Equal(t, ticket, f.store.tickets[testTicketID])
	require.Len(t, f.store.userFacingErrors, 1)
}

func TestTicketFromTheFutureStaysRejectedWhenItsTimeHasPassed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.logs.append(firstInstance,
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession)},
		model.TicketSyncedEvent{EventHeader: header(1, firstSession), Ticket: completeTicket("forged", 1000)},
	)
	for _, refresh := range []struct {
		offset model.LogOffset
		now    time.Time
	}{{0, at(2)}, {2, at(1001)}} {
		f.store.put(t, model.Instance{ID: firstInstance, LogOffset: refresh.offset}, newSession(firstSession, ""))
		require.NoError(t, f.tracker.Refresh(context.Background(), refresh.now))
		session := f.store.session(t, firstSession)
		require.Equal(t, firstInstance, session.InstanceID)
		require.True(t, session.IsFree())
		require.NotContains(t, f.store.tickets, testTicketID)
		require.Len(t, f.store.userFacingErrors, 1)
	}
}

func TestBadLineIsWorkForTheNextRefresh(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance, badLine)

	pending, err := f.tracker.PendingInstances(context.Background())
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{firstInstance}, pending)
	f.requireErrors(t)

	require.NoError(t, f.tracker.Refresh(context.Background(), at(1)))
	pending, err = f.tracker.PendingInstances(context.Background())
	require.NoError(t, err)
	require.Empty(t, pending)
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
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession), PromptHead: "fix it"},
		model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 2, firstSession)},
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
	before := maps.Clone(f.store.sessions)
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
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession), PromptHead: "not read"},
	}
	ctx := context.Background()

	pending, err := f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Empty(t, pending, "a log without new lines, a missing log and a bridge without a session")

	f.logs.append(firstInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 2, firstSession), PromptHead: "fix it"})
	pending, err = f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{firstInstance}, pending)
	require.Zero(t, f.store.updates, "the check writes nothing")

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
