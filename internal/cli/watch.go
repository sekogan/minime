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

// newBackgroundPass returns the work of one pass of the background watcher.
func newBackgroundPass(modelStore *store.Store, settings pickerSettings, server *tmux.Server) (func(context.Context) error, error) {
	launcher, err := newLauncher(modelStore, settings, server)
	if err != nil {
		return nil, err
	}
	refresher := deadlineRefresher{tracker: newTracker(modelStore, settings.dataDir, settings.allowedDirs, settings.maxPending, runningPanes{Server: server})}
	limits := &model.StartLimits{MaxInstances: settings.maxLiveSessions, Rate: settings.automaticStartRate}
	starter := watch.NewStarter(modelStore, checkedLauncher{
		deadlineLauncher: deadlineLauncher{launcher: launcher, limits: limits},
		program:          settings.launch.InstanceCommand[0],
	})
	return func(ctx context.Context) error {
		return watch.Run(ctx, refresher, starter, time.Now)
	}, nil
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
