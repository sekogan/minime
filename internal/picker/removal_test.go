package picker

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const removalTicket = model.TicketID("PROJ-1234")

func removed(t *testing.T, session model.Session) model.Session {
	t.Helper()
	require.NoError(t, session.Remove(testNow.Add(-time.Minute)))
	return session
}

func showingRemoved(menu Menu) Menu {
	menu.ShownRemoved = ShownRemoved{Sessions: true, Tickets: true}
	return menu
}

// newRemovalFixture returns a fixture with a ticket. The ticket is removed if all
// its sessions are.
func newRemovalFixture(t *testing.T, sessions ...model.Session) fixture {
	t.Helper()
	ticket := model.Ticket{ID: removalTicket, Title: "fix it", ActivityAt: testNow.Add(-3 * time.Hour)}
	if !slices.ContainsFunc(sessions, func(session model.Session) bool { return !session.IsRemoved() }) {
		ticket.RemovedAt = testNow.Add(-time.Minute)
	}
	return newFixture(t, []model.Ticket{ticket}, sessions)
}

func TestCtrlXRemovesAndRestoresASessionAndOpensTheSameListAgain(t *testing.T) {
	t.Parallel()
	for _, state := range []model.SessionState{model.StatePending, model.StateStopped} {
		for name, opening := range map[string][]Choice{
			"sessions view": nil,
			"ticket list":   {switchMode, accept("", ticketRowID(removalTicket))},
		} {
			chosen := session("chosen", removalTicket, state, time.Hour, false)
			other := session("other", removalTicket, state, time.Hour, false)
			f := newRemovalFixture(t, chosen, other)
			choice := at(3, pressCtrlX("text", sessionRowID(chosen.ID)))
			require.NoError(t, f.open(append(slices.Clone(opening), choice, quit)...), name)
			require.True(t, f.session(t, chosen.ID).IsRemoved(), name)
			require.Equal(t, other, f.session(t, other.ID), name)
			ticket := f.store.tickets[removalTicket]
			require.Equal(t, chosen.StateSince, ticket.ActivityAt, name)
			require.False(t, ticket.IsRemoved(), name)
			menus := menusOf(f.chooser.runs)
			reopened := withQuery(menus[len(menus)-2], "text")
			reopened.Position, reopened.Row = 3, choice.Row
			require.Equal(t, reopened, menus[len(menus)-1], name)

			require.NoError(t, f.open(append(slices.Clone(opening), choice, quit)...), name)
			require.Equal(t, chosen, f.session(t, chosen.ID), name)
		}
	}
}

func TestCtrlXRemovesAndRestoresAFreeSession(t *testing.T) {
	t.Parallel()
	chosen := stoppedSession("chosen")
	f := newFixture(t, nil, []model.Session{chosen})
	require.NoError(t, f.open(pressCtrlX("", sessionRowID(chosen.ID)), quit))
	require.True(t, f.session(t, chosen.ID).IsRemoved())
	require.NoError(t, f.open(pressCtrlX("", sessionRowID(chosen.ID)), quit))
	require.Equal(t, chosen, f.session(t, chosen.ID))
}

func TestRestoreOfASessionRestoresItsTicketButNotTheOtherSessions(t *testing.T) {
	t.Parallel()
	chosen := session("chosen", removalTicket, model.StateStopped, time.Hour, false)
	other := session("other", removalTicket, model.StatePending, time.Hour, false)
	f := newRemovalFixture(t, removed(t, chosen), removed(t, other))
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(removalTicket)), pressCtrlX("", sessionRowID(chosen.ID)), quit))
	require.False(t, f.session(t, chosen.ID).IsRemoved())
	require.True(t, f.session(t, other.ID).IsRemoved())
	require.False(t, f.store.tickets[removalTicket].IsRemoved())
}

func TestEnterOnARemovedSessionResumesIt(t *testing.T) {
	t.Parallel()
	chosen := session("chosen", removalTicket, model.StateStopped, time.Hour, false)
	f := newRemovalFixture(t, removed(t, chosen))
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(removalTicket)), accept("", sessionRowID(chosen.ID))))
	require.Equal(t, []model.SessionID{chosen.ID}, f.launcher.resumes)
}

func TestCtrlXRemovesAndRestoresATicketWithAllItsSessions(t *testing.T) {
	t.Parallel()
	stopped := session("stopped", removalTicket, model.StateStopped, time.Hour, false)
	pending := session("pending", removalTicket, model.StatePending, time.Hour, false)
	earlier := session("earlier", removalTicket, model.StateStopped, time.Hour, false)
	free := stoppedSession("free")
	f := newRemovalFixture(t, stopped, pending, removed(t, earlier), free)
	choice := at(2, pressCtrlX("text", ticketRowID(removalTicket)))
	require.NoError(t, f.open(switchMode, choice, quit))
	require.True(t, f.store.tickets[removalTicket].IsRemoved())
	for _, session := range f.store.linkedSessions(removalTicket) {
		require.True(t, session.IsRemoved(), session.ID)
	}
	require.Equal(t, free, f.session(t, free.ID))
	reopened := withQuery(ticketsMenu, "text")
	reopened.Position, reopened.Row = 2, choice.Row
	require.Equal(t, reopened, f.chooser.runs[2].menu)

	require.NoError(t, f.open(switchMode, choice, quit))
	require.False(t, f.store.tickets[removalTicket].IsRemoved())
	require.Equal(t, []model.Session{earlier, free, pending, stopped}, f.store.allSessions())
}

func TestTicketWithALiveSessionStaysAndTheListSaysWhy(t *testing.T) {
	t.Parallel()
	for count, want := range map[int]string{
		1: "Cannot remove PROJ-1234: 1 of its sessions is live.",
		2: "Cannot remove PROJ-1234: 2 of its sessions are live.",
	} {
		sessions := []model.Session{session("stopped", removalTicket, model.StateStopped, time.Hour, false)}
		for _, id := range []string{"live-1", "live-2"}[:count] {
			sessions = append(sessions, session(id, removalTicket, model.StateWorking, time.Hour, false))
		}
		f := newRemovalFixture(t, sessions...)
		before := maps.Clone(f.store.sessions)
		ticket := f.store.tickets[removalTicket]
		require.Equal(t, want, f.openWithFailure(t, switchMode, pressCtrlX("text", ticketRowID(removalTicket))))
		require.Equal(t, before, f.store.sessions)
		require.Equal(t, ticket, f.store.tickets[removalTicket])
		require.Zero(t, f.store.writes)
	}
}

func TestTicketStaysIfItsSessionBecameLiveRightBeforeTheLock(t *testing.T) {
	t.Parallel()
	f := newRemovalFixture(t, session("chosen", removalTicket, model.StateStopped, time.Hour, false))
	live := session("chosen", removalTicket, model.StateWorking, 0, false)
	f.store.beforeUpdate = func() {
		f.store.save(live, model.Instance{ID: live.InstanceID, ForegroundSessionID: live.ID})
	}
	require.Contains(t, f.openWithFailure(t, switchMode, pressCtrlX("", ticketRowID(removalTicket))), "1 of its sessions is live")
	require.Equal(t, live, f.session(t, live.ID))
	require.False(t, f.store.tickets[removalTicket].IsRemoved())
}

func TestCtrlXOnATicketThatIsGoneChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(switchMode, pressCtrlX("", ticketRowID("PROJ-404")), quit))
	require.Zero(t, f.store.writes)
	require.Empty(t, f.chooser.runs[2].header)
}

func TestAltPOnARemovedSessionChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{removed(t, stoppedSession("chosen"))})
	require.NoError(t, f.open(pressAltP("", sessionRowID("chosen")), quit))
	require.Zero(t, f.store.writes)
}

func TestListsLeaveOutRemovedObjectsUntilTheUserAsksForThem(t *testing.T) {
	t.Parallel()
	removedTicket := model.Ticket{ID: "PROJ-2", Title: "old", Kind: model.TicketKindBug, ActivityAt: testNow.Add(-time.Hour), RemovedAt: testNow}
	tickets := []model.Ticket{{ID: removalTicket, ActivityAt: testNow}, removedTicket, {ID: "PROJ-3", ActivityAt: testNow.Add(-2 * time.Hour)}}
	f := newFixture(t, tickets, []model.Session{
		pendingSession("a-pending", removalTicket, 3*time.Hour),
		removed(t, pendingSession("b-removed-pending", removalTicket, 2*time.Hour)),
		pendingSession("c-pending", removalTicket, time.Hour),
		session("d-stopped", removalTicket, model.StateStopped, time.Hour, false),
		removed(t, session("e-removed-stopped", removalTicket, model.StateStopped, 2*time.Hour, false)),
		session("f-stopped", removalTicket, model.StateStopped, 3*time.Hour, false),
	})
	all := []RowID{
		sessionRowID("a-pending"), sessionRowID("b-removed-pending"), sessionRowID("c-pending"),
		sessionRowID("d-stopped"), sessionRowID("e-removed-stopped"), sessionRowID("f-stopped"),
	}
	isRemoved := func(row RowID) bool { return strings.Contains(string(row), "removed") }
	present := slices.DeleteFunc(slices.Clone(all), isRemoved)
	for menu, create := range map[Menu]RowID{sessionsMenu: startFreeSessionRowID(), ticketListOf(removalTicket): startTicketSessionRowID(removalTicket)} {
		commands := []RowID{create, showRemovedSessionsRowID()}
		rows := printRows(t, f.list, menu)
		require.Equal(t, slices.Concat(present, commands), rowIDs(rows))
		require.Contains(t, findRow(t, rows, showRemovedSessionsRowID()).text, "^ show removed sessions")

		rows = printRows(t, f.list, showingRemoved(menu))
		require.Equal(t, slices.Concat(all, commands), rowIDs(rows))
		require.Contains(t, findRow(t, rows, showRemovedSessionsRowID()).text, "^ hide removed sessions")
		for _, row := range rows[:len(all)] {
			require.Equal(t, isRemoved(row.id), strings.Contains(withoutColors(row.text), removedWord+" "), "%q", row.id)
		}
	}

	rows := printRows(t, f.list, ticketsMenu)
	require.Equal(t, []RowID{ticketRowID(removalTicket), ticketRowID("PROJ-3"), showRemovedTicketsRowID()}, rowIDs(rows))
	require.Equal(t, "4", strings.TrimSpace(namedCell(ticketsTable(), sessionsHeader, rows[0].text)))
	require.Contains(t, rows[2].text, "^ show removed tickets")
	rows = printRows(t, f.list, showingRemoved(ticketsMenu))
	require.Equal(t, []RowID{ticketRowID(removalTicket), ticketRowID("PROJ-2"), ticketRowID("PROJ-3"), showRemovedTicketsRowID()}, rowIDs(rows))
	require.Contains(t, rows[1].text, removedWord)
	require.Contains(t, rows[3].text, "^ hide removed tickets")
	for _, menu := range []Menu{ticketMenu(""), showingRemoved(ticketMenu(""))} {
		require.Equal(t, []RowID{ticketRowID(removalTicket), ticketRowID("PROJ-3")}, rowIDs(printRows(t, f.list, menu)))
	}
}

func TestOnlyRowsOfRemovedObjectsAreCrossedOut(t *testing.T) {
	t.Parallel()
	gone := model.Ticket{ID: "PROJ-2", Title: "old title", ActivityAt: testNow, RemovedAt: testNow}
	f := newFixture(t, []model.Ticket{{ID: removalTicket, Title: "new title", ActivityAt: testNow}, gone}, []model.Session{
		removed(t, pendingSession("gone", removalTicket, time.Hour)),
		session("stopped", removalTicket, model.StateStopped, time.Hour, false),
	})
	for row, menu := range map[RowID]Menu{sessionRowID("gone"): sessionsMenu, ticketRowID(gone.ID): ticketsMenu} {
		text := findRow(t, printRows(t, f.list, showingRemoved(menu)), row).text
		require.Contains(t, text, removedColor+removedWord+colorReset)
		outside := withoutColors(strings.Replace(textOutside(text, crossedOut), removedWord, "", 1))
		require.Len(t, strings.Fields(outside), 1, "%q: only the glyph is left", outside)
	}
	for row, menu := range map[RowID]Menu{sessionRowID("stopped"): sessionsMenu, ticketRowID(removalTicket): ticketsMenu} {
		require.NotContains(t, findRow(t, printRows(t, f.list, showingRemoved(menu)), row).text, crossedOut)
	}
}

func TestListOfARemovedTicketShowsItsSessionsWithoutTheCommand(t *testing.T) {
	t.Parallel()
	f := newRemovalFixture(t, removed(t, session("stopped", removalTicket, model.StateStopped, time.Hour, false)))
	rows := printRows(t, f.list, ticketListOf(removalTicket))
	require.Equal(t, []RowID{sessionRowID("stopped"), startTicketSessionRowID(removalTicket)}, rowIDs(rows))
	require.Contains(t, rows[0].text, removedWord)
	require.Len(t, previewOf(t, f, ticketRowID(removalTicket), testWidth), 2)
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(removalTicket)), quit))
	require.True(t, f.store.tickets[removalTicket].IsRemoved(), "a look at the list restores nothing")
}

func TestPreviewOfATicketShowsTheSessionsOfItsList(t *testing.T) {
	t.Parallel()
	f := newRemovalFixture(t,
		session("stopped", removalTicket, model.StateStopped, time.Hour, false),
		removed(t, session("removed", removalTicket, model.StateStopped, time.Hour, false)),
	)
	for areShown, wantLines := range map[bool]int{false: 2, true: 3} {
		var preview strings.Builder
		require.NoError(t, f.list.WritePreview(t.Context(), &preview, ticketRowID(removalTicket), testWidth, testHeight, areShown, testNow))
		require.Equal(t, wantLines, strings.Count(preview.String(), "\n"), "%t", areShown)
	}
}

func TestPreviewOfARemovedSessionSaysThatEnterRestoresIt(t *testing.T) {
	t.Parallel()
	for _, state := range []model.SessionState{model.StatePending, model.StateStopped} {
		f := newFixture(t, nil, []model.Session{removed(t, session("chosen", model.NoTicket, state, time.Hour, false))})
		require.Contains(t, strings.Join(previewOf(t, f, sessionRowID("chosen"), testWidth), "\n"), "Enter restores", state)
	}
}

func TestShowRemovedLastsUntilThePickerClosesOrTheUserTurnsItOff(t *testing.T) {
	t.Parallel()
	toggleSessions, toggleTickets := accept("removed", showRemovedSessionsRowID()), accept("removed", showRemovedTicketsRowID())
	openTicket := accept("", ticketRowID(removalTicket))
	f := newRemovalFixture(t, session("stopped", removalTicket, model.StateStopped, time.Hour, false))
	require.NoError(t, f.open(
		toggleSessions, switchMode, toggleTickets, openTicket, accept("", startTicketSessionRowID(removalTicket)), back,
		toggleSessions, back, toggleTickets, switchMode, toggleSessions, quit,
	))
	on, off := true, false
	want := []struct {
		kind              MenuKind
		sessions, tickets bool
	}{
		{MainList, off, off}, {MainList, on, off}, {MainList, on, off}, {MainList, on, on},
		{TicketList, on, on}, {DirectoryMenu, on, on}, {TicketList, on, on}, {TicketList, off, on},
		{MainList, off, on}, {MainList, off, off}, {MainList, off, off}, {MainList, on, off},
	}
	menus := menusOf(f.chooser.runs)
	require.Len(t, menus, len(want))
	for i, menu := range menus {
		require.Equal(t, want[i].kind, menu.Kind, i)
		require.Equal(t, ShownRemoved{Sessions: want[i].sessions, Tickets: want[i].tickets}, menu.ShownRemoved, i)
	}
	for _, toggled := range []int{1, 3, 7, 9, 11} {
		require.Empty(t, menus[toggled].Query, toggled)
		require.Empty(t, menus[toggled].Row, toggled)
		require.Zero(t, menus[toggled].Position, toggled)
	}
	require.Zero(t, f.store.writes)

	f.chooser.runs = nil
	require.NoError(t, f.open(quit))
	require.Zero(t, f.chooser.runs[0].menu.ShownRemoved)
}

func TestTypedIDOfARemovedTicketStartsASessionForIt(t *testing.T) {
	t.Parallel()
	f := newRemovalFixture(t)
	f.picker.commands = []SessionCommand{NewTicketCommand("/link")}
	require.NoError(t, f.open(
		accept("", sessionCommandRowID(model.NoTicket, ticketCommandTitle)),
		accept(string(removalTicket), ""),
		accept("/work", ""),
	))
	require.Len(t, f.launcher.starts, 1)
	require.Equal(t, removalTicket, f.launcher.starts[0].ticketID)
}
