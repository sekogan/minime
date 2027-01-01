package track

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func (f fixture) putRemoved(t *testing.T, sessions ...model.Session) {
	t.Helper()
	for _, session := range sessions {
		require.NoError(t, session.Remove(at(0)))
		f.store.sessions[session.ID] = session
	}
}

// newRemovedTicketFixture returns a live session without a ticket and a removed
// ticket. The ticket has a stopped session that is removed too.
func newRemovedTicketFixture(t *testing.T) fixture {
	t.Helper()
	f := newRequestFixture(t)
	f.store.tickets[testTicketID] = model.Ticket{ID: testTicketID, Title: "stored", ActivityAt: at(0), RemovedAt: at(0)}
	removed := newSession(secondSession, "")
	removed.TicketID = testTicketID
	f.putRemoved(t, removed)
	return f
}

func TestSwitchToARemovedSessionRestoresItAndItsTicket(t *testing.T) {
	t.Parallel()
	f := newRemovedTicketFixture(t)
	f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 1, secondSession), Source: model.StartSourceResume})
	f.refresh(t, 2)
	f.requireErrors(t)
	require.True(t, f.store.session(t, secondSession).IsLive())
	require.False(t, f.store.session(t, secondSession).IsRemoved())
	require.False(t, f.store.tickets[testTicketID].IsRemoved())
}

func TestLinkAndRequestRestoreTheTicketButNotItsOtherSessions(t *testing.T) {
	t.Parallel()
	for name, event := range map[string]model.SessionEvent{
		"link":    model.TicketLinkedEvent{EventHeader: header(1, firstSession), TicketID: testTicketID},
		"request": request(1, testKey, testTicketID),
	} {
		f := newRemovedTicketFixture(t)
		f.logs.append(firstInstance, event)
		f.refresh(t, 2)
		f.requireErrors(t)
		require.False(t, f.store.tickets[testTicketID].IsRemoved(), name)
		require.True(t, f.store.session(t, secondSession).IsRemoved(), name)
	}
}

func TestSyncKeepsATicketRemoved(t *testing.T) {
	t.Parallel()
	f := newRemovedTicketFixture(t)
	f.logs.append(firstInstance, model.TicketSyncedEvent{EventHeader: header(1, firstSession), Ticket: completeTicket("newer", 1)})
	f.refresh(t, 2)
	f.requireErrors(t)
	require.Equal(t, "newer", f.store.tickets[testTicketID].Title)
	require.True(t, f.store.tickets[testTicketID].IsRemoved())
}

func TestRepeatedKeyOfARemovedSessionChangesNothing(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.store.tickets[testTicketID] = model.Ticket{ID: testTicketID}
	f.logs.append(firstInstance, request(1, testKey, testTicketID))
	f.refresh(t, 2)
	ticket, requested := f.store.tickets[testTicketID], f.store.session(t, sessionIDFromKey(testKey))
	changed, err := ticket.Remove([]model.Session{requested}, at(3))
	require.NoError(t, err)
	f.store.tickets[testTicketID], f.store.sessions[requested.ID] = ticket, changed[0]

	f.logs.append(firstInstance, request(4, testKey, testTicketID))
	f.refresh(t, 5)
	f.requireErrors(t)
	require.Equal(t, changed[0], f.store.session(t, requested.ID))
	require.Equal(t, ticket, f.store.tickets[testTicketID])
}

func TestRemovedPendingSessionFreesItsPlace(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.requestMany(firstInstance, firstSession, "loop", testShare)
	f.refresh(t, 2)
	f.putRemoved(t, f.store.session(t, sessionIDFromKey("loop 0")))
	f.requestMany(firstInstance, firstSession, "more", 2)
	f.refresh(t, 4)
	require.Contains(t, f.store.sessions, sessionIDFromKey("more 0"))
	require.NotContains(t, f.store.sessions, sessionIDFromKey("more 1"))
	f.requireErrors(t, creatorIsFull)
}
