package track

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	targetSession  = model.SessionID("target")
	targetInstance = model.InstanceID("t4r7")
	newInstance    = model.InstanceID("n3w1")
)

var errNestedUpdate = errors.New("an update inside an update")

// fakeNavigator fails to resume a session that is not in the store. It also
// fails to resume inside an Update of the store.
type fakeNavigator struct {
	store     *fakeStore
	calls     []string
	resumeErr error
	switchErr error
	// afterSwitch runs at the end of each switch.
	afterSwitch func()
}

func (n *fakeNavigator) Resume(_ context.Context, sessionID model.SessionID, _ time.Time) (model.InstanceID, error) {
	if n.store.isUpdating {
		return "", errNestedUpdate
	}
	n.calls = append(n.calls, "resume "+string(sessionID))
	if n.resumeErr != nil {
		return "", n.resumeErr
	}
	session, err := lookUp(n.store.sessions, sessionID)
	if err != nil || session.IsLive() {
		return session.InstanceID, err
	}
	return newInstance, nil
}

func (n *fakeNavigator) SwitchClients(_ context.Context, from, to model.InstanceID) error {
	n.calls = append(n.calls, "switch "+string(from)+" "+string(to))
	if n.afterSwitch != nil {
		n.afterSwitch()
	}
	return n.switchErr
}

func goTo(minute int, sessionID model.SessionID, ticketID model.TicketID) model.GoToSessionRequestedEvent {
	return model.GoToSessionRequestedEvent{EventHeader: header(minute, sessionID), TicketID: ticketID}
}

// newGoToFixture returns a visible caller without a ticket. The ticket has one
// live session in another window.
func newGoToFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.panes.visible[firstInstance] = true
	f.store.tickets[testTicketID] = completeTicket("Fix timeout", 0)
	target := newSession(targetSession, targetInstance)
	target.TicketID = testTicketID
	f.store.put(t, model.Instance{ID: targetInstance, ForegroundSessionID: targetSession}, target)
	f.logs.bridges[targetInstance] = nil
	f.panes.ticketOf[targetInstance] = testTicketID
	return f
}

// addStopped adds a stopped session of the ticket. It is the most recently used
// one.
func (f fixture) addStopped() {
	stopped := newSession("stopped", "")
	stopped.TicketID, stopped.StateSince = testTicketID, at(1)
	f.store.sessions[stopped.ID] = stopped
}

func TestGoToSessionSwitchesToItsLiveSessionOnce(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
	f.refresh(t, 1)
	f.refresh(t, 1)
	require.Equal(t, []string{"switch k3f9 t4r7"}, f.navigator.calls)
	f.requireErrors(t)
}

func TestGoToSessionResumesAStoppedSessionBeforeTheSwitch(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.addStopped()
	f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
	f.refresh(t, 1)
	require.Equal(t, []string{"resume stopped", "switch k3f9 n3w1"}, f.navigator.calls)
}

func TestGoToSessionPicksFromTheSessionsAfterTheRefresh(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.panes.ticketOf[secondInstance] = model.NoTicket
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(firstInstance, goTo(2, firstSession, testTicketID))
	f.logs.append(secondInstance,
		model.TicketLinkedEvent{EventHeader: header(1, secondSession), TicketID: testTicketID},
		model.StateChangedEvent{EventHeader: headerWithState(model.StateWorking, 2, secondSession)},
	)
	f.refresh(t, 2)
	require.Equal(t, []string{"switch k3f9 m2x7"}, f.navigator.calls)
}

func TestGoToSessionWithoutAnotherSessionGivesAnError(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(f fixture) model.TicketID{
		"unknown ticket": func(fixture) model.TicketID { return "#(id)" },
		"no session": func(f fixture) model.TicketID {
			f.store.tickets["PROJ-5"] = model.Ticket{ID: "PROJ-5"}
			return "PROJ-5"
		},
		"only the caller": func(f fixture) model.TicketID {
			f.store.tickets["PROJ-5"] = model.Ticket{ID: "PROJ-5"}
			f.logs.append(firstInstance, model.TicketLinkedEvent{EventHeader: header(1, firstSession), TicketID: "PROJ-5"})
			return "PROJ-5"
		},
		"only a removed session": func(f fixture) model.TicketID {
			f.store.tickets["PROJ-5"] = model.Ticket{ID: "PROJ-5"}
			removed := newSession("removed", "")
			removed.TicketID = "PROJ-5"
			f.putRemoved(t, removed)
			return "PROJ-5"
		},
		"only a pending session": func(f fixture) model.TicketID {
			f.store.tickets["PROJ-5"] = model.Ticket{ID: "PROJ-5"}
			f.logs.append(firstInstance, request(1, testKey, "PROJ-5"))
			return "PROJ-5"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newGoToFixture(t)
			ticketID := prepare(f)
			f.logs.append(firstInstance, goTo(1, firstSession, ticketID))
			f.refresh(t, 1)
			require.Empty(t, f.navigator.calls)
			why := "it has no other session"
			if name == "unknown ticket" {
				why = "the ticket is unknown"
			}
			f.requireErrors(t, "Cannot go to ticket "+string(ticketID)+": "+why)
			require.Equal(t, firstSession, f.onlyError(t).SessionID)
			require.Equal(t, firstInstance, f.onlyError(t).InstanceID)
			require.NotEmpty(t, f.onlyError(t).RawData)
		})
	}
}

func TestLateEarlyOrHiddenGoToRequestIsNotFollowed(t *testing.T) {
	t.Parallel()
	const late, hidden = "the request came too late", "the asking session was not on the screen"
	for name, test := range map[string]struct {
		age       time.Duration
		isVisible bool
		want      string
	}{
		"5 seconds":           {5 * time.Second, true, ""},
		"more than 5 seconds": {5*time.Second + time.Millisecond, true, late},
		"late and hidden":     {time.Minute, false, late},
		"hidden":              {0, false, hidden},
		"early":               {-6 * time.Second, true, "the time of the request is wrong"},
	} {
		f := newGoToFixture(t)
		f.panes.visible[firstInstance] = test.isVisible
		f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
		require.NoError(t, f.tracker.Refresh(context.Background(), at(1).Add(test.age)), name)
		require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset, name)
		if test.want == "" {
			f.requireErrors(t)
			require.Len(t, f.navigator.calls, 1, name)
			continue
		}
		f.requireErrors(t, "Cannot go to ticket PROJ-1234: "+test.want)
		require.Empty(t, f.navigator.calls, name)
	}
}

func TestOnlyTheLastValidGoToRequestOfAnInstanceCounts(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.logs.append(firstInstance,
		goTo(1, firstSession, "PROJ-404"),
		goTo(1, firstSession, testTicketID),
		goTo(1, targetSession, "PROJ-405"),
	)
	f.refresh(t, 1)
	require.Equal(t, []string{"switch k3f9 t4r7"}, f.navigator.calls)
	f.requireErrors(t, "Cannot go to ticket PROJ-405: the request names a session of another window")
}

func TestInvalidGoToRequestIsRecordedAndLaterLinesApply(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		event model.GoToSessionRequestedEvent
		want  string
	}{
		"foreign session": {goTo(1, targetSession, testTicketID), "Cannot go to ticket PROJ-1234: the request names a session of another window"},
		"unknown session": {goTo(1, clearedSession, testTicketID), "Cannot go to ticket PROJ-1234: the request names a session of another window"},
		"no ticket":       {goTo(1, firstSession, model.NoTicket), "Cannot go to a ticket: the ticket ID is not valid"},
		"future":          {goTo(1000, firstSession, testTicketID), "Cannot go to ticket PROJ-1234: the time of the request is wrong"},
	} {
		f := newGoToFixture(t)
		f.logs.append(firstInstance, test.event, model.PrioritySetEvent{EventHeader: header(1, firstSession), Priority: model.PriorityMinor})
		f.refresh(t, 1)
		require.Empty(t, f.navigator.calls, name)
		f.requireErrors(t, test.want)
		require.Equal(t, model.PriorityMinor, f.store.session(t, firstSession).Priority, name)
	}
}

func TestFailedGoToIsRecordedAndDoesNotFailTheRefresh(t *testing.T) {
	t.Parallel()
	resumeFailure := func(err error) func(f fixture) {
		return func(f fixture) { f.addStopped(); f.navigator.resumeErr = err }
	}
	long := "/" + strings.Repeat("d", 1000)
	for name, test := range map[string]struct {
		fail      func(f fixture)
		want      string
		wantCause bool
	}{
		"visibility":         {func(f fixture) { f.panes.visibleErr = errInjected }, "tmux did not respond", true},
		"session gone":       {resumeFailure(fmt.Errorf("x: %w", model.ErrNotFound)), "the session is gone", false},
		"missing program":    {resumeFailure(fmt.Errorf("x: %w", &MissingProgramError{Program: "claude", Err: errInjected})), "the program claude is missing", false},
		"missing directory":  {resumeFailure(fmt.Errorf("x: %w", &MissingDirectoryError{Dir: "/gone", Err: errInjected})), "the directory /gone does not exist", false},
		"long directory":     {resumeFailure(&MissingDirectoryError{Dir: long, Err: errInjected}), "the directory " + shortName(long) + " does not exist", false},
		"resume":             {resumeFailure(errInjected), "the session did not start", true},
		"window gone":        {func(f fixture) { f.navigator.switchErr = fmt.Errorf("x: %w", ErrWindowGone) }, "the window of the session is gone", false},
		"switch":             {func(f fixture) { f.navigator.switchErr = errInjected }, "the terminal did not switch", true},
		"picker, resume":     {resumeFailure(ErrPickerOpen), "the picker was open", false},
		"picker, switch":     {func(f fixture) { f.navigator.switchErr = ErrPickerOpen }, "the picker was open", false},
		"error list, resume": {resumeFailure(ErrErrorListOpen), "the list of errors was open", false},
		"error list, switch": {func(f fixture) { f.navigator.switchErr = ErrErrorListOpen }, "the list of errors was open", false},
	} {
		f := newGoToFixture(t)
		f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
		f.logs.bridges[orphanInstance] = nil
		test.fail(f)
		f.refresh(t, 1)
		f.requireErrors(t, "Cannot go to ticket PROJ-1234: "+test.want)
		require.Equal(t, test.wantCause, f.onlyError(t).Cause != "", name)
		require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset, name)
		require.Equal(t, []model.InstanceID{orphanInstance}, f.logs.removed, name)

		f.refresh(t, 1)
		require.Len(t, f.store.userFacingErrors, 1, name)
	}
}

func TestFailureToReadTheTicketIsReturnedAndRecordsNothing(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
	f.store.afterUpdate = func() { f.store.ticketErr = errInjected }
	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(1)), errInjected)
	require.Empty(t, f.navigator.calls)
	f.requireErrors(t)
}

func TestFailureToRecordIsReturnedAndStopsNoOtherWork(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.startSession(t, secondSession, secondInstance)
	f.panes.ticketOf[secondInstance] = model.NoTicket
	f.panes.visible[secondInstance] = true
	f.logs.append(firstInstance, goTo(1, firstSession, "PROJ-404"))
	f.logs.append(secondInstance, goTo(1, secondSession, testTicketID))
	f.logs.bridges[orphanInstance] = nil
	f.errorLog.recordErr = errInjected
	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(1)), errInjected)
	require.Equal(t, []string{"switch m2x7 t4r7"}, f.navigator.calls)
	require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset)
	require.Equal(t, []model.InstanceID{orphanInstance}, f.logs.removed)
}

func TestFailedGoToIsRecordedAfterTheDeadlineOfTheRefresh(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.navigator.switchErr = context.Canceled
	f.navigator.afterSwitch = cancel
	f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
	require.NoError(t, f.tracker.Refresh(ctx, at(1)))
	f.requireErrors(t, "Cannot go to ticket PROJ-1234: the terminal did not switch")
}

func TestFailedMoveOrRemovalDoesNotStopTheGoTo(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.panes.ticketOf[targetInstance] = model.NoTicket
	f.panes.moveErr, f.logs.removeErr = errInjected, errInjected
	f.logs.bridges[orphanInstance] = nil
	f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(1)), errInjected)
	require.Equal(t, []string{"switch k3f9 t4r7"}, f.navigator.calls)
}

func TestGoToRequestOfAnUndoneRefreshWaitsForTheNextOne(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
	f.store.commitErr = errInjected
	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(1)), errInjected)
	require.Empty(t, f.navigator.calls)

	f.store.commitErr = nil
	f.refresh(t, 1)
	require.Equal(t, []string{"switch k3f9 t4r7"}, f.navigator.calls)
}

func TestSwitchDoesNotMakeAHiddenRequestOfTheShownWindowCount(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.navigator.afterSwitch = func() { f.panes.visible[targetInstance] = true }
	f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
	f.logs.append(targetInstance, goTo(1, targetSession, "PROJ-404"))
	f.refresh(t, 1)
	require.Equal(t, []string{"switch k3f9 t4r7"}, f.navigator.calls)
	f.requireErrors(t, "Cannot go to ticket PROJ-404: the asking session was not on the screen")
}
