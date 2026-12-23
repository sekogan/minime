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
