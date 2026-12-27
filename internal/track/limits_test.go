package track

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func (f fixture) countPending() int {
	count := 0
	for _, session := range f.store.sessions {
		if session.State == model.StatePending {
			count++
		}
	}
	return count
}

// requestMany appends requests with the keys "<prefix> 0", "<prefix> 1" and
// so on.
func (f fixture) requestMany(instanceID model.InstanceID, creatorID model.SessionID, prefix string, count int) {
	for i := range count {
		event := request(1, fmt.Sprintf("%s %d", prefix, i), model.NoTicket)
		event.SessionID = creatorID
		f.logs.append(instanceID, event)
	}
}

func TestPileUpOfRequestsFillsOnlyTheShareOfItsCreator(t *testing.T) {
	t.Parallel()
	const count = 5000
	f := newRequestFixture(t)
	f.panes.ticketOf[secondInstance] = model.NoTicket
	f.startSession(t, secondSession, secondInstance)
	f.requestMany(firstInstance, firstSession, "loop", count)
	f.requestMany(secondInstance, secondSession, "other", 1)
	f.refresh(t, 2)
	require.Equal(t, testShare+1, f.countPending())
	require.Contains(t, f.store.sessions, sessionIDFromKey("loop 0"), "the first requests win")
	require.Contains(t, f.store.sessions, sessionIDFromKey("other 0"))
	require.Equal(t, 1, f.store.pendingReads)
	require.Len(t, f.errorSink.reported, count-testShare)
	require.Equal(t, model.RequestRefusals{Count: count - testShare, LastAt: at(2), LastCreatorID: firstSession}, f.store.refusals)

	f.refresh(t, 3)
	require.Equal(t, count-testShare, f.store.refusals.Count, "a refused request is not tried again")
	require.Len(t, f.errorSink.reported, count-testShare)
}

func TestAllCreatorsTogetherStayWithinTheCap(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	for i := range 4 {
		instanceID, creatorID := model.InstanceID(fmt.Sprintf("a%d", i)), model.SessionID(fmt.Sprintf("creator %d", i))
		f.panes.ticketOf[instanceID] = model.NoTicket
		f.startSession(t, creatorID, instanceID)
		f.requestMany(instanceID, creatorID, string(creatorID), 2)
	}
	f.refresh(t, 2)
	require.Equal(t, testMaxPending, f.countPending())
	require.Equal(t, 2, f.store.refusals.Count)
	var refused *model.RequestRefusedError
	require.ErrorAs(t, f.errorSink.reported[0], &refused)
	require.Equal(t, model.PendingLimit{Max: testMaxPending}, refused.Limit)
}

func TestReportOfARefusedRequestHoldsAllOfIt(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.requestMany(firstInstance, firstSession, "loop", testShare)
	refusedEvent := request(1, "too many", "PROJ-404")
	refusedEvent.Request.WorkDir = "/secret"
	f.logs.append(firstInstance, refusedEvent)
	f.refresh(t, 2)
	require.Len(t, f.errorSink.reported, 1)
	require.ErrorIs(t, f.errorSink.reported[0], model.ErrInvalidEvent)
	var refused *model.RequestRefusedError
	require.ErrorAs(t, f.errorSink.reported[0], &refused, "the limit comes before the directory and the ticket")
	require.Equal(t, &model.RequestRefusedError{
		Event: refusedEvent, InstanceID: firstInstance, Limit: model.PendingLimit{Max: testShare, IsPerCreator: true},
	}, refused)
}

func TestKnownKeyIsNoRefusalAtTheCap(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.requestMany(firstInstance, firstSession, "loop", testShare)
	f.requestMany(firstInstance, firstSession, "loop", testShare)
	f.refresh(t, 2)
	require.Empty(t, f.errorSink.reported)
	require.Zero(t, f.store.refusals)
}

func TestStartedOrRemovedSessionFreesItsPlace(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.requestMany(firstInstance, firstSession, "loop", testShare)
	f.refresh(t, 2)
	started := sessionIDFromKey("loop 0")
	f.store.instances["b1"] = model.Instance{ID: "b1"}
	f.panes.ticketOf["b1"] = model.NoTicket
	f.logs.append("b1", model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 3, started), Source: model.StartSourceStartup})
	delete(f.store.sessions, sessionIDFromKey("loop 1"))
	f.requestMany(firstInstance, firstSession, "more", 1)
	f.refresh(t, 4)
	require.Contains(t, f.store.sessions, sessionIDFromKey("more 0"))
	require.True(t, f.store.session(t, started).IsLive())

	f.requestMany(firstInstance, firstSession, "last", 2)
	f.refresh(t, 5)
	require.Contains(t, f.store.sessions, sessionIDFromKey("last 0"), "the place of the started session")
	require.NotContains(t, f.store.sessions, sessionIDFromKey("last 1"))
}

func TestSessionsOverTheCapStay(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	for i := range 2 * testMaxPending {
		id := model.SessionID(fmt.Sprintf("old %d", i))
		f.store.sessions[id] = model.Session{ID: id, WorkDir: workDir, State: model.StatePending, StateSince: at(0)}
	}
	f.requestMany(firstInstance, firstSession, "new", 1)
	f.refresh(t, 2)
	require.Equal(t, 2*testMaxPending, f.countPending())
	require.Equal(t, 1, f.store.refusals.Count)
}

func TestCountOfRefusalsGoesOnOverRefreshesForADay(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.requestMany(firstInstance, firstSession, "loop", testShare+1)
	f.refresh(t, 2)
	f.requestMany(firstInstance, firstSession, "more", 1)
	f.refresh(t, 3)
	require.Equal(t, model.RequestRefusals{Count: 2, LastAt: at(3), LastCreatorID: firstSession}, f.store.refusals)
	f.requestMany(firstInstance, firstSession, "late", 1)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3).Add(24*time.Hour)))
	require.Equal(t, 1, f.store.refusals.Count)
}

func TestFailedRefreshCountsNoRefusal(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.requestMany(firstInstance, firstSession, "loop", testShare+1)
	f.store.commitErr = errInjected
	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(2)), errInjected)
	require.Zero(t, f.store.refusals)
	require.Empty(t, f.errorSink.reported)
	f.store.commitErr = nil
	f.refresh(t, 3)
	require.Equal(t, 1, f.store.refusals.Count)
}

func TestRequestsReadNoSessionThatAlreadyWaits(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	for i := range 2 * testMaxPending {
		id := model.SessionID(fmt.Sprintf("old %d", i))
		f.store.sessions[id] = model.Session{ID: id, WorkDir: workDir, State: model.StatePending, StateSince: at(0)}
	}
	for i := range 3 {
		f.requestMany(firstInstance, firstSession, fmt.Sprintf("new %d", i), 1)
		f.logs.append(firstInstance, model.PrioritySetEvent{EventHeader: header(1, firstSession), Priority: model.PriorityMajor})
	}
	f.store.readSessionIDs = nil
	f.refresh(t, 2)
	require.Equal(t, 3, f.store.refusals.Count)
	require.Equal(t, 1, f.store.pendingReads)
	for id, session := range f.store.sessions {
		if session.State == model.StatePending {
			require.NotContains(t, f.store.readSessionIDs, id)
		}
	}
}

func TestStartFreesOnePlaceInTheSameRefresh(t *testing.T) {
	t.Parallel()
	for name, refusedBefore := range map[string]int{"before the first request": 0, "after a refused request": 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRequestFixture(t)
			f.requestMany(firstInstance, firstSession, "loop", testShare)
			f.refresh(t, 2)
			started := sessionIDFromKey("loop 0")
			f.requestMany(firstInstance, firstSession, "early", refusedBefore)
			f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 3, started), Source: model.StartSourceResume})
			f.requestMany(firstInstance, started, "child", testShare+1)
			f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 3, firstSession), Source: model.StartSourceResume})
			f.requestMany(firstInstance, firstSession, "last", 2)
			f.refresh(t, 4)
			require.Contains(t, f.store.sessions, sessionIDFromKey("last 0"))
			require.Equal(t, testMaxPending, f.countPending())
			require.Equal(t, refusedBefore+2, f.store.refusals.Count)
		})
	}
}
