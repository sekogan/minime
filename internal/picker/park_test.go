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

func TestParkedSessionsStandBetweenBusyAndPendingOnesTheLastParkedFirst(t *testing.T) {
	t.Parallel()
	blocker := parked(session("parked-blocker", parkTicket, model.StateStopped, time.Second, false), 4*time.Hour)
	blocker.Priority = model.PriorityBlocker
	f := newFixture(t, []model.Ticket{{ID: parkTicket}}, []model.Session{
		session("asking", parkTicket, model.StateAsking, time.Hour, true),
		session("ready", parkTicket, model.StateReady, time.Hour, false),
		session("working", parkTicket, model.StateWorking, 100*time.Hour, false),
		blocker,
		parked(session("parked-asking", parkTicket, model.StateAsking, time.Minute, true), 3*time.Hour),
		parked(pendingSession("parked-pending", parkTicket, 90*time.Hour), 2*time.Hour),
		parked(session("parked-unread", parkTicket, model.StateReady, 80*time.Hour, true), time.Hour),
		pendingSession("pending", parkTicket, time.Second),
		session("stopped", parkTicket, model.StateStopped, time.Second, false),
	})
	for _, menu := range []Menu{sessionsMenu, ticketListOf(parkTicket)} {
		require.Equal(t, []RowID{
			sessionRowID("asking"), sessionRowID("ready"), sessionRowID("working"),
			sessionRowID("parked-unread"), sessionRowID("parked-pending"), sessionRowID("parked-asking"), sessionRowID("parked-blocker"),
			sessionRowID("pending"), sessionRowID("stopped"),
		}, rowIDs(printRows(t, f.list, menu))[:9])
	}
}

func TestParkedRowShowsParkedInPlaceOfTheStateAndChangesNothingElse(t *testing.T) {
	t.Parallel()
	for _, state := range allStates {
		s := session("chosen", model.NoTicket, state, 2*time.Hour, true)
		before := findRow(t, printRows(t, newFixture(t, nil, []model.Session{s}).list, sessionsMenu), sessionRowID(s.ID)).text
		after := findRow(t, printRows(t, newFixture(t, nil, []model.Session{parked(s, time.Minute)}).list, sessionsMenu), sessionRowID(s.ID)).text
		word := string(state) + colorReset + padding(string(state), stateWordWidth)
		require.Contains(t, before, word)
		require.Equal(t, strings.Replace(before, word, parkedWord+colorReset+padding(parkedWord, stateWordWidth), 1), after)
	}
}
