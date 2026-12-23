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
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	delete(f.panes.ticketOf, firstInstance)
	refresh(4)
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, []model.InstanceID{firstInstance}, f.logs.removed)

	f.logs.append(secondInstance, model.WorkStartedEvent{EventHeader: header(5, firstSession), PromptHead: "go on"})
	pending, err := f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{secondInstance}, pending)
	refresh(5)
	returned := f.store.session(t, firstSession)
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
