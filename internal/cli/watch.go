package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/watch"
)

var errNoAnswer = errors.New("the tmux server does not answer on its socket")

// backgroundWork is the work of one pass of the background watcher.
type backgroundWork struct {
	refresher watch.Watcher
	starter   *watch.Starter
}

func newBackgroundWork(modelStore *store.Store, settings pickerSettings, server *tmux.Server) (backgroundWork, error) {
	launcher, err := newLauncher(modelStore, settings, server)
	if err != nil {
		return backgroundWork{}, err
	}
	tracker := newTracker(modelStore, settings.dataDir, settings.allowedDirs, runningPanes{Server: server})
	return backgroundWork{
		refresher: deadlineWatcher{Watcher: tracker, timeout: lockedTmuxTimeout},
		starter: watch.NewStarter(modelStore, checkedLauncher{
			deadlineLauncher: deadlineLauncher{launcher: launcher, maxLive: settings.maxLiveSessions},
			program:          settings.launch.InstanceCommand[0],
		}),
	}, nil
}

func (w backgroundWork) run(ctx context.Context) error {
	return watch.Run(ctx, w.refresher, w.starter, time.Now)
}

// checkedLauncher starts no session if the program of an instance is
// missing. The session then stays pending.
type checkedLauncher struct {
	deadlineLauncher
	program string
}

func (l checkedLauncher) StartPending(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	_, err := exec.LookPath(l.program)
	if err != nil {
		return "", fmt.Errorf("start pending session %q: %w", sessionID, err)
	}
	return l.deadlineLauncher.StartPending(ctx, sessionID, now)
}

// runningPanes are the panes of a tmux server that is known to run.
type runningPanes struct {
	*tmux.Server
}

// LiveInstances returns an error if the server does not answer.
func (p runningPanes) LiveInstances(ctx context.Context) (map[model.InstanceID]model.TicketID, error) {
	live, err := p.Server.LiveInstances(ctx)
	if err == nil && live == nil {
		return nil, errNoAnswer
	}
	return live, err
}

type deadlineWatcher struct {
	watch.Watcher
	timeout time.Duration
}

func (w deadlineWatcher) Watch(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	return w.Watcher.Watch(ctx, now)
}
