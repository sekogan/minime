package picker

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const pendingTicket = model.TicketID("PROJ-1234")

func forget(query string, row RowID) Choice {
	return Choice{Key: KeyCtrlX, Query: query, Row: row}
}

func pendingSession(id string, ticketID model.TicketID, ago time.Duration) model.Session {
	return session(id, ticketID, model.StatePending, ago, false)
}

func TestPendingSessionsStandBetweenLiveAndStoppedOnesInTheStartOrder(t *testing.T) {
	t.Parallel()
	tickets := []model.Ticket{
		{ID: "PROJ-1", Priority: model.PriorityMajor, CreatedAt: testNow.Add(-time.Hour)},
		{ID: "PROJ-2", Priority: model.PriorityMajor, CreatedAt: testNow.Add(-48 * time.Hour)},
		{ID: "PROJ-3", Priority: model.PriorityBlocker, CreatedAt: testNow.Add(-time.Minute)},
	}
	f := newFixture(t, tickets, []model.Session{
		pendingSession("a-new", "PROJ-1", 3*time.Hour),
		pendingSession("b-old", "PROJ-2", 2*time.Minute),
		pendingSession("c-blocker", "PROJ-3", time.Second),
		session("live", model.NoTicket, model.StateWorking, 100*time.Hour, false),
		session("stopped", model.NoTicket, model.StateStopped, time.Second, false),
	})
	rows := printRows(t, f.list, sessionsMenu)
	require.Equal(t, []RowID{
		sessionRowID("live"), sessionRowID("c-blocker"), sessionRowID("b-old"), sessionRowID("a-new"),
		sessionRowID("stopped"), startFreeSessionRowID(),
	}, rowIDs(rows))
	require.Contains(t, findRow(t, rows, sessionRowID("b-old")).text, "2m", "the age counts from the pending state")
	for _, row := range rows {
		require.NotContains(t, row.text, unreadMark)
	}
}

func TestTicketListAndTicketsViewHoldThePendingSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, []model.Ticket{{ID: pendingTicket}}, []model.Session{
		pendingSession("pending", pendingTicket, time.Hour),
		session("live", pendingTicket, model.StateWorking, 2*time.Hour, false),
		session("stopped", pendingTicket, model.StateStopped, time.Minute, false),
	})
	rows := printRows(t, f.list, ticketListOf(pendingTicket))
	require.Equal(t, []RowID{sessionRowID("live"), sessionRowID("pending"), sessionRowID("stopped")}, rowIDs(rows)[:3])
	tickets := printRows(t, f.list, ticketsMenu)
	require.Equal(t, "3", strings.TrimSpace(namedCell(ticketsTable(), sessionsHeader, tickets[0].text)))
	_, directories := printDirectories(t, f, RecentDirectories, pendingTicket)
	require.Contains(t, directoryPaths(t, directories), "/work/pending")
}

func TestPreviewOfAPendingSessionShowsTheDirectoryAndTheCleanPrompt(t *testing.T) {
	t.Parallel()
	pending := pendingSession("pending", model.NoTicket, time.Hour)
	pending.InitialPrompt = "first \x1b[31mline\x1b[0m\nsecond line"
	withoutPrompt := pendingSession("plain", model.NoTicket, time.Hour)
	f := newFixture(t, nil, []model.Session{pending, withoutPrompt})

	lines := previewOf(t, f, sessionRowID(pending.ID), testWidth)
	require.Contains(t, lines[0], "starts")
	require.Contains(t, lines[1], pending.WorkDir)
	require.Equal(t, []string{promptMark + "first line", promptMark + "second line"}, lines[len(lines)-2:])

	lines = previewOf(t, f, sessionRowID(withoutPrompt.ID), testWidth)
	require.Len(t, lines, 2)
	require.Contains(t, lines[1], withoutPrompt.WorkDir)
}

func TestEnterOnAPendingSessionStartsAndShowsIt(t *testing.T) {
	t.Parallel()
	for name, opening := range map[string][]Choice{
		"sessions view": nil,
		"ticket list":   {switchMode, accept("", ticketRowID(pendingTicket))},
	} {
		pending := pendingSession("pending", pendingTicket, time.Hour)
		f := newFixture(t, []model.Ticket{{ID: pendingTicket}}, []model.Session{pending})
		require.NoError(t, f.open(append(opening, accept("", sessionRowID(pending.ID)))...), name)
		require.Equal(t, []model.SessionID{pending.ID}, f.launcher.pending, name)
		require.Empty(t, f.launcher.resumes, name)
		started := f.session(t, pending.ID)
		require.True(t, started.IsLive(), name)
		require.Equal(t, []model.InstanceID{started.InstanceID}, f.screen.shown, name)
	}
}

func TestCtrlXForgetsAPendingOrStoppedSessionAndOpensTheSameListAgain(t *testing.T) {
	t.Parallel()
	for _, state := range []model.SessionState{model.StatePending, model.StateStopped} {
		for name, opening := range map[string][]Choice{
			"sessions view": nil,
			"ticket list":   {switchMode, accept("", ticketRowID(pendingTicket))},
		} {
			chosen := session("chosen", pendingTicket, state, time.Hour, false)
			other := session("other", pendingTicket, state, time.Hour, false)
			f := newFixture(t, []model.Ticket{{ID: pendingTicket}}, []model.Session{chosen, other})
			choice := at(3, forget("text", sessionRowID(chosen.ID)))
			require.NoError(t, f.open(append(opening, choice, quit)...), name)
			require.Equal(t, []model.Session{other}, f.store.allSessions(), name)
			require.Contains(t, f.store.tickets, pendingTicket, name)
			menus := menusOf(f.chooser.runs)
			reopened := withQuery(menus[len(menus)-2], "text")
			reopened.Position, reopened.Row = 3, choice.Row
			require.Equal(t, reopened, menus[len(menus)-1], name)
		}
	}
}

func TestForgottenSessionLeavesItsActivityToTheTicket(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct{ ticketAgo, wantAgo time.Duration }{
		"newer session": {ticketAgo: 3 * time.Hour, wantAgo: time.Hour},
		"older session": {ticketAgo: time.Minute, wantAgo: time.Minute},
	} {
		ticket := model.Ticket{ID: pendingTicket, Title: "fix it", ActivityAt: testNow.Add(-test.ticketAgo), ExpiredAt: testNow.Add(-time.Second)}
		f := newFixture(t, []model.Ticket{ticket}, []model.Session{session("chosen", pendingTicket, model.StateStopped, time.Hour, false)})
		require.NoError(t, f.open(forget("", sessionRowID("chosen")), quit), name)
		require.Empty(t, f.store.sessions, name)
		ticket.ActivityAt, ticket.ExpiredAt = testNow.Add(-test.wantAgo), time.Time{}
		require.Equal(t, ticket, f.store.tickets[pendingTicket], name)
	}
}

func TestOtherViewAfterCtrlXOpensAtTheFirstRow(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{pendingSession("chosen", model.NoTicket, time.Hour)})
	require.NoError(t, f.open(at(2, forget("", sessionRowID("chosen"))), switchMode, quit))
	menus := menusOf(f.chooser.runs)
	require.Equal(t, 2, menus[1].Position)
	require.Equal(t, sessionRowID("chosen"), menus[1].Row)
	require.Zero(t, menus[2].Position)
	require.Empty(t, menus[2].Row)
}

func TestCtrlXOnALiveSessionOrAnotherRowChangesNothing(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateReady, time.Hour, true)
	for _, row := range []RowID{
		"", sessionRowID(live.ID), sessionRowID("gone"), startFreeSessionRowID(),
		startTicketSessionRowID(pendingTicket), forgetTicketRowID(pendingTicket),
	} {
		f := newFixture(t, []model.Ticket{{ID: pendingTicket}}, []model.Session{live})
		require.NoError(t, f.open(switchMode, accept("", ticketRowID(pendingTicket)), forget("", row), quit), "%q", row)
		require.Zero(t, f.store.writes, "%q", row)
		reopened := ticketList(pendingTicket, TicketsView)
		reopened.Row = row
		require.Equal(t, reopened, f.chooser.runs[3].menu, "%q", row)
	}
}

func TestCtrlXKeepsASessionThatBecameLiveAfterTheListWasShown(t *testing.T) {
	t.Parallel()
	for _, state := range []model.SessionState{model.StatePending, model.StateStopped} {
		for name, setHook := range map[string]func(fixture, func()){
			"found by the refresh":          func(f fixture, start func()) { f.refresher.change = start },
			"started right before the lock": func(f fixture, start func()) { f.store.beforeUpdate = start },
		} {
			f := newFixture(t, nil, []model.Session{session("chosen", model.NoTicket, state, time.Hour, false)})
			live := session("chosen", model.NoTicket, model.StateWorking, 0, false)
			setHook(f, func() {
				if len(f.chooser.runs) > 0 {
					f.store.save(live, model.Instance{ID: live.InstanceID, ForegroundSessionID: live.ID})
				}
			})
			require.NoError(t, f.open(forget("", sessionRowID(live.ID)), quit), name)
			require.Equal(t, live, f.session(t, live.ID), name)
			require.Zero(t, f.store.writes, name)
		}
	}
}

func TestOnlyListsWithSessionsOfferTheKeysOfSessions(t *testing.T) {
	t.Parallel()
	for _, offered := range []struct {
		menu Menu
		keys []Key
	}{
		{menu: sessionsMenu, keys: []Key{KeyEnter, KeyTab, KeyAltP, KeyCtrlX, KeyAltN, KeyAltT, KeyEsc, KeyCtrlC}},
		{menu: ticketsMenu, keys: []Key{KeyEnter, KeyTab, KeyEsc, KeyCtrlC}},
		{menu: ticketList(pendingTicket, TicketsView), keys: []Key{KeyEnter, KeyAltP, KeyCtrlX, KeyAltN, KeyEsc, KeyCtrlC}},
		{menu: Menu{Kind: TicketMenu, Mode: TicketsView}, keys: []Key{KeyEnter, KeyAltEnter, KeyEsc, KeyCtrlC}},
		{menu: directoryMenu(pendingTicket), keys: []Key{KeyEnter, KeyAltEnter, KeyTab, KeyEsc, KeyCtrlC}},
	} {
		hints := keyHints(menuBindings(offered.menu))
		require.Equal(t, offered.keys, keysOf(hints), "%+v", offered.menu)
		for _, key := range []Key{KeyCtrlX, KeyAltP} {
			words, ok := hintWords(t, hints)[key]
			require.Equal(t, ok, words != "", "%+v", offered.menu)
		}
		require.Empty(t, hintWords(t, hints)[KeyAltN], "%+v", offered.menu)
		require.Empty(t, hintWords(t, hints)[KeyAltT], "%+v", offered.menu)
	}
}

func TestPreviewOfAWaitingOrStoppedSessionSaysWhoAddedItAndWhen(t *testing.T) {
	t.Parallel()
	for _, state := range []model.SessionState{model.StatePending, model.StateStopped} {
		added := session("added", model.NoTicket, state, time.Minute, false)
		added.CreatorSessionID, added.CreatedAt = "crea\x1b[31mtor", testNow.Add(-3*time.Hour)
		creator := session(string(added.CreatorSessionID), model.NoTicket, model.StateStopped, time.Minute, false)
		creator.Name = "night\n\x1b[31mshift"
		unnamed := creator
		unnamed.Name, unnamed.PromptHead = "", ""
		for name, test := range map[string]struct {
			sessions []model.Session
			want     string
		}{
			"named":   {[]model.Session{added, creator}, "night shift"},
			"unnamed": {[]model.Session{added, unnamed}, "creator"},
			"gone":    {[]model.Session{added}, "creator"},
		} {
			f := newFixture(t, nil, test.sessions)
			lines := previewOf(t, f, sessionRowID(added.ID), testWidth)
			index := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "Added 3h ago") })
			require.GreaterOrEqual(t, index, 0, "%s %s", state, name)
			require.Contains(t, lines[index], `"`+test.want+`"`, "%s %s", state, name)
			require.NotContains(t, withoutColors(lines[index]), "\x1b", "%s %s", state, name)
			narrow := previewOf(t, f, sessionRowID(added.ID), 20)
			require.Contains(t, withoutColors(strings.Join(narrow, "")), withoutColors(lines[index]), "%s %s", state, name)
			require.NotContains(t, narrow, lines[index], "%s %s", state, name)
		}
	}
}

func TestPreviewOfASessionWithoutACreatorHasNoLineAboutOne(t *testing.T) {
	t.Parallel()
	for _, state := range []model.SessionState{model.StatePending, model.StateStopped} {
		withoutCreator := session("without creator", model.NoTicket, state, time.Minute, false)
		withoutCreator.CreatedAt = testNow.Add(-time.Hour)
		f := newFixture(t, nil, []model.Session{withoutCreator})
		require.NotContains(t, strings.Join(previewOf(t, f, sessionRowID(withoutCreator.ID), testWidth), "\n"), "Added")
	}
}
