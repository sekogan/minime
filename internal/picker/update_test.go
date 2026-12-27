package picker

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

// openList is a list that Open shows. The test runs its checks one by one.
type openList struct {
	fixture
	now time.Time
	// waits gets a value when the list starts to wait for the next check.
	// ticks ends the wait.
	waits chan struct{}
	ticks chan time.Time

	rows      []printedRow
	header    []string
	headers   int
	current   RowID
	loads     int
	refreshes int
	// err makes SetRows, SetHeader and RefreshPreview fail if it is set.
	err error
	t   *testing.T
}

func (l *openList) SetRows(_ context.Context, rows string) error {
	if l.err != nil {
		return l.err
	}
	l.rows = parseRows(l.t, rows)[1:]
	l.loads++
	return nil
}

func (l *openList) SetHeader(_ context.Context, lines []string) error {
	require.Positive(l.t, l.loads, "the header comes after the first rows")
	if l.err != nil {
		return l.err
	}
	l.header = lines
	l.headers++
	return nil
}

func (l *openList) CurrentRow(context.Context) (RowID, error) {
	return l.current, nil
}

func (l *openList) RefreshPreview(context.Context) error {
	if l.err == nil {
		l.refreshes++
	}
	return l.err
}

// withOpenList opens the main list and runs test after the first check. No
// row is the current one yet.
func withOpenList(t *testing.T, sessions []model.Session, test func(l *openList)) {
	t.Helper()
	l := &openList{t: t, fixture: newFixture(t, nil, sessions), now: testNow, waits: make(chan struct{}), ticks: make(chan time.Time)}
	l.chooser.choices = []Choice{quit}
	l.chooser.whileOpen = func(_ Menu, update func(context.Context, OpenList)) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			update(ctx, l)
		}()
		<-l.waits
		test(l)
		cancel()
		<-done
	}
	after := func(time.Duration) <-chan time.Time {
		l.waits <- struct{}{}
		return l.ticks
	}
	require.NoError(t, l.picker.Open(context.Background(), func() time.Time { return l.now }, after))
}

func (l *openList) check() {
	l.ticks <- l.now
	<-l.waits
}

// loadsAfterCheck runs one check and returns the number of times that the
// list got rows in it.
func (l *openList) loadsAfterCheck() int {
	before := l.loads
	l.check()
	return l.loads - before
}

// refreshesAfterCheck runs one check and returns the number of times that
// the preview showed again in it.
func (l *openList) refreshesAfterCheck() int {
	before := l.refreshes
	l.check()
	return l.refreshes - before
}

// setState writes the state as another process does.
func (l *openList) setState(id model.SessionID, state model.SessionState) {
	changed := l.store.sessions[id]
	changed.State = state
	l.store.sessions[id] = changed
	l.store.version++
}

func openSessions() []model.Session {
	return []model.Session{session("build", model.NoTicket, model.StateWorking, 5*time.Minute, false)}
}

func TestOpenListGetsRowsOnceForEachChange(t *testing.T) {
	t.Parallel()
	withOpenList(t, openSessions(), func(l *openList) {
		require.Equal(t, 1, l.loads, "the first rows")
		require.Contains(t, rowIDs(l.rows), sessionRowID("build"))
		require.Zero(t, l.loadsAfterCheck(), "without a change")
		for _, state := range []model.SessionState{model.StateAsking, model.StateReady, model.StateWorking} {
			l.setState("build", state)
			require.Equal(t, 1, l.loadsAfterCheck(), state)
			require.Contains(t, findRow(t, l.rows, sessionRowID("build")).text, string(state))
			require.Zero(t, l.loadsAfterCheck(), state)
		}
	})
}

func TestOpenListIgnoresAChangeThatItDoesNotShow(t *testing.T) {
	t.Parallel()
	young := session("build", model.NoTicket, model.StateWorking, 20*time.Second, false)
	withOpenList(t, []model.Session{young}, func(l *openList) {
		l.now = l.now.Add(ageInterval / 2)
		l.store.version++
		require.Zero(t, l.loadsAfterCheck())
	})
}

func TestOpenListFindsAChangeDuringTheBuildOfItsRows(t *testing.T) {
	t.Parallel()
	withOpenList(t, openSessions(), func(l *openList) {
		l.screen.beforeTitles = func() {
			l.screen.beforeTitles = nil
			l.setState("build", model.StateReady)
		}
		l.setState("build", model.StateAsking)
		require.Equal(t, 1, l.loadsAfterCheck())
		require.Equal(t, 1, l.loadsAfterCheck())
		require.Contains(t, findRow(t, l.rows, sessionRowID("build")).text, string(model.StateReady))
	})
}

func TestOpenListAppliesAPendingLogItself(t *testing.T) {
	t.Parallel()
	withOpenList(t, openSessions(), func(l *openList) {
		l.refresher.pending = []model.InstanceID{"i-build"}
		l.refresher.change = func() { l.setState("build", model.StateAsking) }
		calls := l.refresher.calls
		require.Equal(t, 1, l.loadsAfterCheck())
		require.Equal(t, calls+1, l.refresher.calls)
		l.refresher.change = nil
		require.Zero(t, l.loadsAfterCheck(), "the version changed, but the rows did not")
	})
}

func TestOpenListShowsANewAgeAndANewTitleAfterTheAgeInterval(t *testing.T) {
	t.Parallel()
	withOpenList(t, openSessions(), func(l *openList) {
		l.now = l.now.Add(ageInterval)
		require.Zero(t, l.loadsAfterCheck(), "the ages in minutes are equal")
		l.now = l.now.Add(time.Minute)
		require.Equal(t, 1, l.loadsAfterCheck(), "the age changed")
		l.screen.titles["i-build"] = "new title"
		require.Zero(t, l.loadsAfterCheck(), "the interval did not pass")
		l.now = l.now.Add(ageInterval)
		require.Equal(t, 1, l.loadsAfterCheck(), "the title changed")
	})
}

func TestOpenListKeepsItsRowsDuringAFailureAndTriesAgain(t *testing.T) {
	t.Parallel()
	for name, setError := range map[string]func(*openList, error){
		"the rows cannot be read":   func(l *openList, err error) { l.screen.titlesErr = err },
		"the list refuses the rows": func(l *openList, err error) { l.err = err },
	} {
		withOpenList(t, openSessions(), func(l *openList) {
			setError(l, errFake)
			l.setState("build", model.StateAsking)
			require.Zero(t, l.loadsAfterCheck(), name)
			setError(l, nil)
			require.Equal(t, 1, l.loadsAfterCheck(), name)
			require.Zero(t, l.loadsAfterCheck(), name)
		})
	}
}

func TestOpenListShowsTheStoredModelDuringAFailedRefresh(t *testing.T) {
	t.Parallel()
	withOpenList(t, openSessions(), func(l *openList) {
		l.refresher.err = errFake
		l.store.version++
		require.Zero(t, l.loadsAfterCheck())
		l.setState("build", model.StateAsking)
		require.Equal(t, 1, l.loadsAfterCheck())
	})
}

func TestPreviewRefreshesOnceForEachChangeOfItsText(t *testing.T) {
	t.Parallel()
	withOpenList(t, openSessions(), func(l *openList) {
		require.Zero(t, l.refreshesAfterCheck(), "no row is the current one")
		l.screen.texts["i-build"] = "first"
		l.current = sessionRowID("build")
		require.Equal(t, 1, l.refreshesAfterCheck(), "nobody knows what the menu shows after a move of the cursor")
		require.Zero(t, l.refreshesAfterCheck(), "without a change")
		l.screen.texts["i-build"] = "second"
		require.Equal(t, 1, l.refreshesAfterCheck())
		require.Zero(t, l.refreshesAfterCheck())
		require.Equal(t, 1, l.loads, "the rows did not change")
	})
}

func TestPreviewRefreshesAfterAWayBackToTheSameRow(t *testing.T) {
	t.Parallel()
	withOpenList(t, openSessions(), func(l *openList) {
		for _, other := range []RowID{startFreeSessionRowID(), ""} {
			l.current = sessionRowID("build")
			l.check()
			l.current = other
			l.check()
			l.current = sessionRowID("build")
			require.Equal(t, 1, l.refreshesAfterCheck(), "%q", other)
		}
	})
}

func TestPreviewOfAStoppedSessionStaysAsTimePasses(t *testing.T) {
	t.Parallel()
	stopped := session("old", model.NoTicket, model.StateStopped, 5*time.Hour, false)
	withOpenList(t, []model.Session{stopped}, func(l *openList) {
		l.current = sessionRowID("old")
		l.check()
		for range 5 {
			l.now = l.now.Add(ageInterval)
			l.store.version++
			require.Zero(t, l.refreshesAfterCheck())
		}
	})
}

func TestPreviewTriesAgainAfterAFailedRefresh(t *testing.T) {
	t.Parallel()
	withOpenList(t, openSessions(), func(l *openList) {
		l.current = sessionRowID("build")
		l.err = errFake
		require.Zero(t, l.refreshesAfterCheck())
		l.err = nil
		require.Equal(t, 1, l.refreshesAfterCheck())
	})
}

func TestDirectoryMenuGetsNoUpdate(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "triage=look at {ticket}")
	kinds := map[MenuKind]bool{}
	f.chooser.whileOpen = func(menu Menu, update func(context.Context, OpenList)) { kinds[menu.Kind] = update != nil }
	require.NoError(t, f.open(
		accept("", triageRow), accept("PROJ-9", ""), back, back,
		switchMode, accept("", ticketRowID(commandTicket.ID)), quit,
	))
	require.Equal(t, map[MenuKind]bool{MainList: true, TicketMenu: true, TicketList: true, DirectoryMenu: false}, kinds)
}

func TestTicketMenuShowsATicketThatArrivesWhileItIsOpen(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "triage=look at {ticket}")
	l := &openList{t: t}
	u := &updater{picker: f.picker, menu: Menu{Kind: TicketMenu, Mode: TicketsView, FirstMessage: "look at {ticket}"}}
	require.True(t, u.updateRows(context.Background(), l, testNow))
	require.Equal(t, []RowID{ticketRowID(commandTicket.ID)}, rowIDs(l.rows))
	added := model.Ticket{ID: "PROJ-9", Title: "New", Type: "Task"}
	f.store.tickets[added.ID] = added
	f.store.version++
	require.True(t, u.updateRows(context.Background(), l, testNow))
	require.ElementsMatch(t, []RowID{ticketRowID(commandTicket.ID), ticketRowID(added.ID)}, rowIDs(l.rows))
}

func TestRefreshOfATicketListKeepsAnyTicketAsItIs(t *testing.T) {
	t.Parallel()
	for _, ticketID := range []model.TicketID{"group/project#5", "a{q}b", "a'b\"$(c)`d`", "-h"} {
		linked := session("linked", ticketID, model.StateWorking, time.Minute, false)
		f := newFixture(t, []model.Ticket{{ID: ticketID, Title: "Odd one", Type: "Bug"}}, []model.Session{linked})
		l := &openList{t: t, fixture: f}
		u := &updater{picker: f.picker, menu: ticketListOf(ticketID)}
		for _, state := range []model.SessionState{model.StateAsking, model.StateReady} {
			l.setState(linked.ID, state)
			require.True(t, u.updateRows(context.Background(), l, testNow))
			require.Contains(t, findRow(t, l.rows, sessionRowID(linked.ID)).text, string(state), "%q", ticketID)
			require.Contains(t, rowIDs(l.rows), startTicketSessionRowID(ticketID))
		}
	}
}
