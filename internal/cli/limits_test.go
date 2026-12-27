package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/watch"
)

func (f pendingFixture) startWithin(t *testing.T, maxInstances int, now time.Time) {
	t.Helper()
	starter := watch.NewStarter(f.store, deadlineLauncher{launcher: f.newLauncher(t, f.store), maxInstances: maxInstances})
	require.NoError(t, starter.Start(context.Background(), now))
}

func (f pendingFixture) liveSessions(t *testing.T) []model.Session {
	t.Helper()
	live, err := f.store.LiveSessions(context.Background())
	require.NoError(t, err)
	return live
}

// appendEnd writes an "end" line as an agent can do it by hand.
func (f pendingFixture) appendEnd(t *testing.T, session model.Session, now time.Time) {
	t.Helper()
	log, err := os.OpenFile(filepath.Join(f.bridgesDir, string(session.InstanceID), bridge.LogFileName), os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = fmt.Fprintf(log, `{"time":%q,"session":%q,"event":"end"}`+"\n", now.Format(time.RFC3339Nano), session.ID)
	require.NoError(t, err)
	require.NoError(t, log.Close())
}

func TestForgedEndOfASessionFreesNoPlace(t *testing.T) {
	t.Parallel()
	const maxInstances = 2
	ctx := context.Background()
	f := newPendingFixture(t, 5)
	now := time.Now()
	f.startWithin(t, maxInstances, now)
	started := f.liveSessions(t)
	require.Len(t, started, maxInstances)

	for _, session := range started {
		f.appendEnd(t, session, now)
	}
	require.NoError(t, f.tracker.Refresh(ctx, now))
	require.Empty(t, f.liveSessions(t))
	f.startWithin(t, maxInstances, now)
	require.Equal(t, maxInstances, f.windows.opened)

	delete(f.windows.live, started[0].InstanceID)
	require.NoError(t, f.tracker.Refresh(ctx, now))
	f.startWithin(t, maxInstances, now)
	require.Equal(t, maxInstances+1, f.windows.opened, "a closed window frees its place")
}
