package track

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const otherTicketID = model.TicketID("PROJ-5")

// newLinkedFixture returns a live working session of testTicketID. Its state
// began after the last activity of both tickets. Both tickets are in a grace
// period.
func newLinkedFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, firstInstance)
	for _, id := range []model.TicketID{testTicketID, otherTicketID} {
		f.store.tickets[id] = model.Ticket{ID: id, ActivityAt: at(1), ExpiredAt: at(2)}
	}
	session := newSession(firstSession, firstInstance)
	session.TicketID, session.State, session.StateSince = testTicketID, model.StateWorking, at(5)
	f.store.put(t, model.Instance{ID: firstInstance, ForegroundSessionID: firstSession}, session)
	f.logs.bridges[firstInstance] = nil
	f.panes.ticketOf[firstInstance] = testTicketID
	return f
}

func TestTicketKeepsTheActivityOfEachSessionThatLeavesIt(t *testing.T) {
	t.Parallel()
	ready := headerWithState(model.StateReady, 7, clearedSession)
	for name, event := range map[string]model.SessionEvent{
		"unlink":                     model.TicketUnlinkedEvent{EventHeader: header(8, firstSession)},
		"link to another ticket":     model.TicketLinkedEvent{EventHeader: header(8, firstSession), TicketID: otherTicketID},
		"end without a transcript":   model.SessionEndedEvent{EventHeader: header(8, firstSession), HasNoTranscript: true},
		"clear without a transcript": model.SessionStartedEvent{EventHeader: ready, Source: model.StartSourceClear, Previous: model.PreviousSession{ID: firstSession, HasNoTranscript: true}},
	} {
		f := newLinkedFixture(t)
		f.logs.append(firstInstance, event)
		require.NoError(t, f.tracker.Refresh(context.Background(), at(9)), name)
		f.requireErrors(t)
		require.Equal(t, model.Ticket{ID: testTicketID, ActivityAt: at(5)}, f.store.tickets[testTicketID], name)
		require.Equal(t, at(1), f.store.tickets[otherTicketID].ActivityAt, name)
	}
}

func TestEachTicketOfOneRefreshKeepsTheActivityAtItsUnlink(t *testing.T) {
	t.Parallel()
	f := newLinkedFixture(t)
	f.logs.append(firstInstance,
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateReady, 6, firstSession)},
		model.TicketLinkedEvent{EventHeader: header(7, firstSession), TicketID: otherTicketID},
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 8, firstSession)},
		model.TicketUnlinkedEvent{EventHeader: header(9, firstSession)},
		model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 10, firstSession)},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(11)))
	require.Equal(t, at(6), f.store.tickets[testTicketID].ActivityAt)
	require.Equal(t, at(8), f.store.tickets[otherTicketID].ActivityAt)
}

func TestSyncAndOtherEventsKeepTheActivityOfATicket(t *testing.T) {
	t.Parallel()
	f := newLinkedFixture(t)
	f.syncAndLink(firstInstance, firstSession, 6, completeTicket("newer", 6))
	f.logs.append(firstInstance, model.SessionEndedEvent{EventHeader: header(7, firstSession)})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(8)))
	f.requireErrors(t)
	want := completeTicket("newer", 6)
	want.ActivityAt, want.ExpiredAt = at(1), at(2)
	require.Equal(t, want, f.store.tickets[testTicketID])
	require.Equal(t, testTicketID, f.store.session(t, firstSession).TicketID)
}

func TestTicketOfARefreshThatAddsItKeepsTheLaterActivity(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.syncAndLink(firstInstance, firstSession, 1, completeTicket("new", 0))
	f.logs.append(firstInstance, model.TicketUnlinkedEvent{EventHeader: header(2, firstSession)})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, at(3), f.store.tickets[testTicketID].ActivityAt)
}
