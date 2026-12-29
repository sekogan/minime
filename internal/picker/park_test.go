package picker

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const parkTicket = model.TicketID("PROJ-1201")

func parked(s model.Session, ago time.Duration) model.Session {
	s.Park(testNow.Add(-ago))
	return s
}

func TestParkedSessionsStandBetweenBusyAndPendingOnesTheLatestActivityFirst(t *testing.T) {
	t.Parallel()
	blocker := parked(session("parked-blocker", parkTicket, model.StateStopped, 85*time.Hour, false), 4*time.Hour)
	blocker.Priority = model.PriorityBlocker
	f := newFixture(t, []model.Ticket{{ID: parkTicket}}, []model.Session{
		session("asking", parkTicket, model.StateAsking, time.Hour, true),
		session("ready", parkTicket, model.StateReady, time.Hour, false),
		session("working", parkTicket, model.StateWorking, 100*time.Hour, false),
		blocker,
		parked(session("parked-asking", parkTicket, model.StateAsking, time.Minute, true), 3*time.Hour),
		parked(pendingSession("parked-pending", parkTicket, 90*time.Hour), 2*time.Hour),
		parked(session("parked-unread", parkTicket, model.StateReady, 95*time.Hour, true), time.Hour),
		pendingSession("pending", parkTicket, time.Second),
		session("stopped", parkTicket, model.StateStopped, time.Second, false),
	})
	for _, menu := range []Menu{sessionsMenu, ticketListOf(parkTicket)} {
		require.Equal(t, []RowID{
			sessionRowID("asking"), sessionRowID("ready"), sessionRowID("working"),
			sessionRowID("parked-asking"), sessionRowID("parked-blocker"), sessionRowID("parked-pending"), sessionRowID("parked-unread"),
			sessionRowID("pending"), sessionRowID("stopped"),
		}, rowIDs(printRows(t, f.list, menu))[:9])
	}
}

func TestParkedRowShowsParkedInItsOwnColorInPlaceOfTheState(t *testing.T) {
	t.Parallel()
	for _, state := range allStates {
		if state == model.StateStopped {
			continue
		}
		s := session("chosen", model.NoTicket, state, 2*time.Hour, true)
		before := findRow(t, printRows(t, newFixture(t, nil, []model.Session{s}).list, sessionsMenu), sessionRowID(s.ID)).text
		after := findRow(t, printRows(t, newFixture(t, nil, []model.Session{parked(s, time.Minute)}).list, sessionsMenu), sessionRowID(s.ID)).text
		word := stateStyles[state].color + string(state) + colorReset + padding(string(state), stateWordWidth)
		require.Contains(t, before, word)
		require.Equal(t, strings.Replace(before, word, parkedColor+parkedWord+colorReset+padding(parkedWord, stateWordWidth), 1), after)
	}
}

func TestOnlyTheAgeOfAParkedStoppedRowIsQuiet(t *testing.T) {
	t.Parallel()
	stopped := session("chosen", model.NoTicket, model.StateStopped, 2*time.Hour, false)
	for _, s := range []model.Session{stopped, parked(stopped, time.Minute)} {
		row := findRow(t, printRows(t, newFixture(t, nil, []model.Session{s}).list, sessionsMenu), sessionRowID(s.ID)).text
		word := string(s.State)
		if s.IsParked() {
			word = parkedWord
		}
		plain := textOutside(row, quietColor)
		require.True(t, strings.HasPrefix(withoutColors(row), stateStyles[s.State].glyph+" "+word), "%q", row)
		require.Equal(t, s.IsParked(), strings.Contains(plain, word), "%q", row)
		require.Equal(t, s.IsParked(), strings.Contains(plain, s.PromptHead), "%q", row)
		require.NotContains(t, plain, age(s.StateSince, testNow), "%q", row)
	}
}

func pressAltP(query string, row RowID) Choice {
	return Choice{Key: KeyAltP, Query: query, Row: row}
}

func TestAltPParksASessionInAnyStateAndASecondAltPEndsThePark(t *testing.T) {
	t.Parallel()
	for _, state := range allStates {
		for name, opening := range map[string][]Choice{
			"sessions view": nil,
			"ticket list":   {switchMode, accept("", ticketRowID(parkTicket))},
		} {
			chosen := session("chosen", parkTicket, state, time.Hour, true)
			f := newFixture(t, []model.Ticket{{ID: parkTicket}}, []model.Session{chosen})
			choice := at(3, pressAltP("text", sessionRowID(chosen.ID)))
			require.NoError(t, f.open(append(opening, choice, quit)...), name)
			require.Equal(t, parked(chosen, 0), f.session(t, chosen.ID), name)
			menus := menusOf(f.chooser.runs)
			reopened := withQuery(menus[len(menus)-2], "text")
			reopened.Position, reopened.Row = 3, choice.Row
			require.Equal(t, reopened, menus[len(menus)-1], name)

			f.chooser.runs = nil
			require.NoError(t, f.open(append(opening, choice, quit)...), name)
			require.Equal(t, chosen, f.session(t, chosen.ID), name)
		}
	}
}

func TestAltPOnARowWithoutASessionChangesNothing(t *testing.T) {
	t.Parallel()
	for _, row := range []RowID{
		"", sessionRowID("gone"), startFreeSessionRowID(), startTicketSessionRowID(parkTicket),
		forgetTicketRowID(parkTicket), ticketRowID(parkTicket),
	} {
		f := newFixture(t, []model.Ticket{{ID: parkTicket}}, nil)
		require.NoError(t, f.open(switchMode, accept("", ticketRowID(parkTicket)), pressAltP("", row), quit), "%q", row)
		require.Zero(t, f.store.writes, "%q", row)
		require.Len(t, f.chooser.runs, 4, "%q", row)
	}
}
