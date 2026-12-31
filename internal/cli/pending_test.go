package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/track"
)

const (
	pendingTicketID   = model.TicketID("PROJ-1234")
	concurrentStarts  = 8
	concurrencyRounds = 10
)

var errNoWindow = errors.New("no window")

type fakeWindows struct {
	mutex     sync.Mutex
	live      map[model.InstanceID]model.TicketID
	dead      map[model.InstanceID]bool
	opened    int
	command   []string
	err       error
	afterOpen func()
}

func (w *fakeWindows) CheckProgram(launch.Window) error {
	return nil
}

func (w *fakeWindows) OpenWindow(_ context.Context, window launch.Window) error {
	if w.err != nil {
		return w.err
	}
	w.mutex.Lock()
	w.live[window.InstanceID] = window.TicketID
	delete(w.dead, window.InstanceID)
	w.opened++
	w.command = window.Command
	w.mutex.Unlock()
	if w.afterOpen != nil {
		w.afterOpen()
	}
	return nil
}

func (w *fakeWindows) LiveInstances(context.Context) (map[model.InstanceID]model.TicketID, error) {
	return w.live, nil
}

func (w *fakeWindows) HasDeadPane(_ context.Context, instanceID model.InstanceID) (bool, error) {
	return w.dead[instanceID], nil
}

func (w *fakeWindows) IsVisible(context.Context, model.InstanceID) (bool, error) {
	return false, nil
}

func (w *fakeWindows) MoveToTicket(context.Context, model.InstanceID, model.TicketID) error {
	return nil
}

type pendingFixture struct {
	store      *store.Store
	bridgesDir string
	bridges    *bridge.Root
	windows    *fakeWindows
	tracker    *track.Tracker
	pending    []model.Session
}

func newPendingFixture(t *testing.T, count int) pendingFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	modelStore, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	bridgesDir := filepath.Join(dir, bridgesDirName)
	f := pendingFixture{
		store:      modelStore,
		bridgesDir: bridgesDir,
		bridges:    bridge.NewRoot(bridgesDir),
		windows:    &fakeWindows{live: map[model.InstanceID]model.TicketID{}, dead: map[model.InstanceID]bool{}},
	}
	f.tracker = track.New(modelStore, f.bridges, f.windows, newSessionRequests(nil, defaultMaxPending), droppingNavigator{}, errorlog.New(modelStore), discardingSink{})
	ticket := model.Ticket{ID: pendingTicketID, Title: "Fix timeout"}
	require.NoError(t, modelStore.AddTicket(ctx, ticket))
	for i := range count {
		session, err := model.NewPendingSession(launch.SessionIDFromKey(strconv.Itoa(i)), "/work", ticket.ID, ticket.Title, "do it", "", time.Now())
		require.NoError(t, err)
		require.NoError(t, modelStore.AddSession(ctx, session))
		stored, err := modelStore.SessionByID(ctx, session.ID)
		require.NoError(t, err)
		f.pending = append(f.pending, stored)
	}
	return f
}

func (f pendingFixture) newLauncher(t *testing.T, modelStore *store.Store) *launch.Launcher {
	t.Helper()
	launcher, err := launch.New(launch.Config{
		StartCommand: startCommandOf(t, []string{"true"}),
		BinaryPath:   "/bin/mm",
		PluginDir:    "/plugin",
		HomeDir:      "/home/user",
	}, modelStore, f.bridges, f.windows)
	require.NoError(t, err)
	return launcher
}

func (f pendingFixture) requireStillPending(t *testing.T) {
	t.Helper()
	session, err := f.store.SessionByID(context.Background(), f.pending[0].ID)
	require.NoError(t, err)
	require.Equal(t, f.pending[0], session)
	instances, err := f.store.Instances(context.Background())
	require.NoError(t, err)
	require.Empty(t, instances)
}

type startResult struct {
	instanceID model.InstanceID
	err        error
}

func (f pendingFixture) startAtOnce(t *testing.T, sessionIDs []model.SessionID, limits *model.StartLimits) []startResult {
	t.Helper()
	results := make([]startResult, len(sessionIDs))
	begin := make(chan struct{})
	var group sync.WaitGroup
	for i, sessionID := range sessionIDs {
		clone, err := f.store.Clone(context.Background())
		require.NoError(t, err)
		launcher := f.newLauncher(t, clone)
		group.Go(func() {
			defer func() { _ = clone.Close() }()
			<-begin
			results[i].instanceID, results[i].err = launcher.StartPending(context.Background(), sessionID, limits, time.Now())
		})
	}
	close(begin)
	group.Wait()
	return results
}

func TestStartsAtOnceOpenOneWindowForAPendingSession(t *testing.T) {
	t.Parallel()
	for range concurrencyRounds {
		f := newPendingFixture(t, 1)
		ids := make([]model.SessionID, concurrentStarts)
		for i := range ids {
			ids[i] = f.pending[0].ID
		}
		for _, result := range f.startAtOnce(t, ids, limitsOf(1)) {
			require.NoError(t, result.err)
			require.Contains(t, f.windows.live, result.instanceID)
		}
		require.Equal(t, 1, f.windows.opened)
	}
}

func TestAutomaticStartKeepsThePark(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, 1)
	parked := f.pending[0]
	parked.Park(parked.CreatedAt.Add(time.Minute))
	require.NoError(t, f.store.UpdateSession(context.Background(), parked))
	f.startWithin(t, limitsOf(1), time.Now())
	started := f.liveSessions(t)
	require.Len(t, started, 1)
	require.Equal(t, parked.ParkedAt, started[0].ParkedAt)
}

func TestStartsAtOnceDoNotPassALimit(t *testing.T) {
	t.Parallel()
	for want, limits := range map[int]*model.StartLimits{
		2: limitsOf(2),
		3: {MaxInstances: concurrentStarts, Rate: model.StartRate{Burst: 3, PerHour: 1}},
	} {
		for range concurrencyRounds {
			f := newPendingFixture(t, concurrentStarts)
			var ids []model.SessionID
			for _, session := range f.pending {
				ids = append(ids, session.ID)
			}
			started := 0
			for _, result := range f.startAtOnce(t, ids, limits) {
				if result.err == nil {
					started++
					continue
				}
				require.ErrorIs(t, result.err, model.ErrSessionLimit)
			}
			require.Equal(t, want, started)
			require.Equal(t, want, f.windows.opened)
			require.Len(t, f.liveSessions(t), want)
		}
	}
}

func TestSecondStartWaitsForTheOpenWindowOfTheFirst(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, 1)
	clone, err := f.store.Clone(context.Background())
	require.NoError(t, err)
	defer func() { _ = clone.Close() }()
	second := f.newLauncher(t, clone)
	results := make(chan startResult, 1)
	f.windows.afterOpen = func() {
		go func() {
			instanceID, err := second.StartPending(context.Background(), f.pending[0].ID, limitsOf(1), time.Now())
			results <- startResult{instanceID: instanceID, err: err}
		}()
		select {
		case <-results:
			require.Fail(t, "the second start did not wait")
		case <-time.After(50 * time.Millisecond):
		}
	}
	first, err := f.newLauncher(t, f.store).StartPending(context.Background(), f.pending[0].ID, limitsOf(1), time.Now())
	require.NoError(t, err)
	result := <-results
	require.NoError(t, result.err)
	require.Equal(t, first, result.instanceID)
	require.Equal(t, 1, f.windows.opened)
}

func TestFailedWindowLeavesTheSessionPendingUntilTheNextTry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newPendingFixture(t, 1)
	launcher := f.newLauncher(t, f.store)
	f.windows.err = errNoWindow
	_, err := launcher.StartPending(ctx, f.pending[0].ID, limitsOf(1), time.Now())
	require.ErrorIs(t, err, errNoWindow)
	f.requireStillPending(t)

	f.windows.err = nil
	require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
	f.requireStillPending(t)
	_, err = launcher.StartPending(ctx, f.pending[0].ID, limitsOf(1), time.Now())
	require.NoError(t, err)
	require.Equal(t, 1, f.windows.opened)
}

func TestLostCommitAfterTheWindowOpensLeadsToNoSecondWindow(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]func(*testing.T, pendingFixture, func() error){
		"crash": func(t *testing.T, f pendingFixture, start func() error) {
			f.windows.afterOpen = func() { panic("crash") }
			require.Panics(t, func() { _ = start() })
		},
		"failed commit": func(t *testing.T, f pendingFixture, start func() error) {
			f.windows.afterOpen = func() {
				require.NoError(t, f.store.RemoveTicket(context.Background(), pendingTicketID))
			}
			require.Error(t, start())
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newPendingFixture(t, 1)
			launcher := f.newLauncher(t, f.store)
			startPending := func() error {
				_, err := launcher.StartPending(ctx, f.pending[0].ID, limitsOf(1), time.Now())
				return err
			}
			start(t, f, startPending)
			f.windows.afterOpen = nil
			f.requireStillPending(t)
			require.Error(t, startPending())
			require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
			require.Error(t, startPending(), "the refresh keeps the bridge directory of the open window")
			f.requireStillPending(t)
			require.Equal(t, 1, f.windows.opened)

			clear(f.windows.live)
			require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
			require.NoError(t, startPending())
			require.Equal(t, 2, f.windows.opened)
			session, err := f.store.SessionByID(ctx, f.pending[0].ID)
			require.NoError(t, err)
			require.True(t, session.IsLive())
			require.Equal(t, f.pending[0].Name, session.Name)
			require.Equal(t, f.pending[0].InitialPrompt, session.InitialPrompt)
		})
	}
}
