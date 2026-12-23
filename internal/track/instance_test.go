package track

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func TestSharedInstanceIsReadOnceAndItsWindowFollowsTheForegroundSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.store.tickets = []model.Ticket{{ID: testTicketID}}
	f.store.instances = []model.Instance{{ID: firstInstance, ForegroundSessionID: secondSession}}
	f.store.sessions = []model.Session{
		{ID: firstSession, WorkDir: workDir, State: model.StateReady, InstanceID: firstInstance},
		{ID: secondSession, WorkDir: workDir, TicketID: testTicketID, State: model.StateReady, InstanceID: firstInstance},
	}
	f.logs.append(firstInstance, model.WorkStartedEvent{EventHeader: header(1, firstSession), PromptHead: "fix it"})
	pending, err := f.tracker.PendingInstances(context.Background())
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{firstInstance}, pending)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, []string{"scan", "move " + string(firstInstance), "scan"}, f.panes.calls)
	require.Equal(t, []model.LogOffset{0, 0, 1}, f.logs.reads[firstInstance])
	require.Equal(t, model.StateWorking, f.store.session(t, firstSession).State)
}

func TestSessionOpenInTwoWindows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, secondSession, firstInstance)
	f.startSession(t, firstSession, secondInstance)
	ctx := context.Background()
	refresh := func(minute int) {
		t.Helper()
		require.NoError(t, f.tracker.Refresh(ctx, at(minute)))
	}
	f.logs.append(secondInstance, model.SessionStartedEvent{EventHeader: header(1, firstSession), Source: model.StartSourceResume})
	refresh(1)
	require.Equal(t, secondInstance, f.store.session(t, firstSession).InstanceID)

	f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: header(2, firstSession), Source: model.StartSourceResume})
	refresh(2)
	require.Equal(t, firstInstance, f.store.session(t, firstSession).InstanceID)
	require.Equal(t, model.StateStopped, f.store.session(t, secondSession).State)
	require.Equal(t, model.Instance{ID: secondInstance, LogOffset: 1}, f.store.instance(t, secondInstance))

	f.logs.append(firstInstance, model.SessionEndedEvent{EventHeader: header(3, firstSession)})
	refresh(3)
	returned := f.store.session(t, firstSession)
	require.Equal(t, secondInstance, returned.InstanceID)
	require.Equal(t, model.StateReady, returned.State)
	require.Equal(t, at(1), returned.StateSince)
	require.False(t, returned.IsUnread())
	require.Equal(t, model.Instance{ID: secondInstance, LogOffset: 1, ForegroundSessionID: firstSession}, f.store.instance(t, secondInstance))
	delete(f.panes.ticketOf, firstInstance)
	refresh(4)
	require.Equal(t, returned, f.store.session(t, firstSession))
	require.Equal(t, []model.InstanceID{firstInstance}, f.logs.removed)

	f.logs.append(secondInstance, model.WorkStartedEvent{EventHeader: header(5, firstSession), PromptHead: "go on"})
	pending, err := f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{secondInstance}, pending)
	refresh(5)
	returned = f.store.session(t, firstSession)
	require.Equal(t, secondInstance, returned.InstanceID)
	require.Equal(t, model.StateWorking, returned.State)

	f.logs.append(secondInstance, model.SessionEndedEvent{EventHeader: header(6, firstSession)})
	refresh(6)
	refresh(7)
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, []model.Instance{{ID: secondInstance, LogOffset: 3}}, f.store.instances)

	delete(f.panes.ticketOf, secondInstance)
	refresh(8)
	require.Empty(t, f.store.instances)
	require.Equal(t, []model.InstanceID{firstInstance, secondInstance}, f.logs.removed)
}

func newFixtureWithoutLiveSessions(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, firstInstance, secondInstance)
	f.store.tickets = []model.Ticket{{ID: testTicketID}}
	f.store.instances = []model.Instance{{ID: firstInstance, LogOffset: 1}, {ID: secondInstance, LogOffset: 1}}
	f.store.sessions = []model.Session{{ID: firstSession, WorkDir: workDir, TicketID: testTicketID, State: model.StateStopped, StateSince: at(5)}}
	f.logs.append(firstInstance, model.TurnEndedEvent{EventHeader: header(1, firstSession), ResponseTail: "Done."})
	f.logs.append(secondInstance, model.TurnEndedEvent{EventHeader: header(2, firstSession), ResponseTail: "Done."})
	return f
}

func TestOnlyOneInstanceGetsTheLastSessionBackAndItsWindowMoves(t *testing.T) {
	t.Parallel()
	f := newFixtureWithoutLiveSessions(t)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
	require.Equal(t, firstInstance, f.store.session(t, firstSession).InstanceID)
	require.Equal(t, model.Instance{ID: secondInstance, LogOffset: 1}, f.store.instance(t, secondInstance))
	require.Equal(t, testTicketID, f.panes.ticketOf[firstInstance])

	delete(f.panes.ticketOf, firstInstance)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(7)))
	require.Equal(t, secondInstance, f.store.session(t, firstSession).InstanceID)
}

func TestClearAfterTheReturnOfTheLastSessionIsTracked(t *testing.T) {
	t.Parallel()
	f := newFixtureWithoutLiveSessions(t)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
	f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: header(7, clearedSession), Source: model.StartSourceClear})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(7)))
	cleared := f.store.session(t, clearedSession)
	require.Equal(t, firstInstance, cleared.InstanceID)
	require.Equal(t, testTicketID, cleared.TicketID)
}

type growingLogs struct {
	*fakeLogs
	late model.SessionEvent
}

func (l growingLogs) Events(instanceID model.InstanceID, from model.LogOffset) ([]model.SessionEvent, model.LogOffset, error) {
	events, next, err := l.fakeLogs.Events(instanceID, from)
	l.append(instanceID, l.late)
	return events, next, err
}

func TestLineAfterTheOffsetIsLeftToTheNextRefresh(t *testing.T) {
	t.Parallel()
	f := newFixtureWithoutLiveSessions(t)
	late := model.SessionEndedEvent{EventHeader: header(6, firstSession)}
	tracker := New(f.store, growingLogs{fakeLogs: f.logs, late: late}, f.panes)
	require.NoError(t, tracker.Refresh(context.Background(), at(6)))
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset)
}
