package track

import (
	"context"
	"errors"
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

var errNestedUpdate = errors.New("a resume inside an update")

// fakeNavigator fails to resume a session that is not in the store. It also
// fails to resume inside an Update of the store.
type fakeNavigator struct {
	store      *fakeStore
	calls      []string
	resumeErr  error
	switchErr  error
	messageErr error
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

func (n *fakeNavigator) ShowMessage(_ context.Context, instanceID model.InstanceID, text string) error {
	n.calls = append(n.calls, "message "+string(instanceID)+" "+text)
	return n.messageErr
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
	require.Empty(t, f.errorSink.reported)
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

func TestGoToSessionWithoutAnotherSessionShowsAMessage(t *testing.T) {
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
			require.Len(t, f.navigator.calls, 1)
			require.Contains(t, f.navigator.calls[0], "message k3f9 ")
			require.Contains(t, f.navigator.calls[0], string(ticketID))
			require.Empty(t, f.errorSink.reported)
		})
	}
}

func TestOldOrHiddenGoToRequestDoesNothing(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		age       time.Duration
		isVisible bool
		want      int
	}{
		"5 seconds":           {5 * time.Second, true, 1},
		"more than 5 seconds": {5*time.Second + time.Millisecond, true, 0},
		"hidden":              {0, false, 0},
	} {
		for _, ticketID := range []model.TicketID{testTicketID, "PROJ-404"} {
			f := newGoToFixture(t)
			f.panes.visible[firstInstance] = test.isVisible
			f.logs.append(firstInstance, goTo(1, firstSession, ticketID))
			require.NoError(t, f.tracker.Refresh(context.Background(), at(1).Add(test.age)), name)
			require.Empty(t, f.errorSink.reported, name)
			require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset, name)
			require.Len(t, f.navigator.calls, test.want, name)
		}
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
	require.Len(t, f.errorSink.reported, 1)
}

func TestInvalidGoToRequestIsReportedAndLaterLinesApply(t *testing.T) {
	t.Parallel()
	withState := goTo(1, firstSession, testTicketID)
	withState.State = model.StateReady
	for name, test := range map[string]struct {
		event model.GoToSessionRequestedEvent
		want  error
	}{
		"foreign session": {goTo(1, targetSession, testTicketID), model.ErrInvalidEvent},
		"unknown session": {goTo(1, clearedSession, testTicketID), model.ErrInvalidEvent},
		"no ticket":       {goTo(1, firstSession, model.NoTicket), model.ErrMissingInput},
		"future":          {goTo(1000, firstSession, testTicketID), model.ErrFutureTime},
		"state":           {withState, model.ErrInvalidEvent},
	} {
		f := newGoToFixture(t)
		f.logs.append(firstInstance, test.event, model.PrioritySetEvent{EventHeader: header(1, firstSession), Priority: model.PriorityMinor})
		f.refresh(t, 1)
		require.Empty(t, f.navigator.calls, name)
		require.Len(t, f.errorSink.reported, 1, name)
		require.ErrorIs(t, f.errorSink.reported[0], model.ErrInvalidEvent, name)
		require.ErrorIs(t, f.errorSink.reported[0], test.want, name)
		require.Equal(t, model.PriorityMinor, f.store.session(t, firstSession).Priority, name)
	}
}

func TestFailedGoToIsReportedAndShownAndDoesNotFailTheRefresh(t *testing.T) {
	t.Parallel()
	const message = "message k3f9 Cannot go to ticket PROJ-1234: injected failure"
	for name, test := range map[string]struct {
		ticketID model.TicketID
		fail     func(f fixture)
		want     []string
	}{
		"visibility": {testTicketID, func(f fixture) { f.panes.visibleErr = errInjected }, nil},
		"read":       {testTicketID, func(f fixture) { f.store.afterUpdate = func() { f.store.ticketErr = errInjected } }, []string{message}},
		"resume":     {testTicketID, func(f fixture) { f.addStopped(); f.navigator.resumeErr = errInjected }, []string{"resume stopped", message}},
		"switch":     {testTicketID, func(f fixture) { f.navigator.switchErr = errInjected }, []string{"switch k3f9 t4r7", message}},
		"message":    {"PROJ-404", func(f fixture) { f.navigator.messageErr = errInjected }, []string{"message k3f9 No other session of ticket PROJ-404"}},
	} {
		f := newGoToFixture(t)
		f.logs.append(firstInstance, goTo(1, firstSession, test.ticketID))
		f.logs.bridges[orphanInstance] = nil
		test.fail(f)
		f.refresh(t, 1)
		require.Equal(t, test.want, f.navigator.calls, name)
		require.Len(t, f.errorSink.reported, 1, name)
		require.ErrorIs(t, f.errorSink.reported[0], errInjected, name)
		require.ErrorContains(t, f.errorSink.reported[0], string(firstInstance), name)
		require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset, name)
		require.Equal(t, []model.InstanceID{orphanInstance}, f.logs.removed, name)
	}
}

func TestMessageOfAFailedGoToIsOneVisibleLine(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"first\nsecond":               "first",
		"\n first\r\nsecond":          "first",
		"a\tb\rc\u2028d":              "a b c d",
		"\x1b[31mred\x07 #(id)\u202e": "[31mred #(id)",
	} {
		f := newGoToFixture(t)
		f.navigator.switchErr = errors.New(text)
		f.logs.append(firstInstance, goTo(1, firstSession, testTicketID))
		f.refresh(t, 1)
		require.Equal(t, "message k3f9 Cannot go to ticket PROJ-1234: "+want, strings.TrimSpace(f.navigator.calls[1]), "%q", text)
		require.ErrorContains(t, f.errorSink.reported[0], text)
	}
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
}
