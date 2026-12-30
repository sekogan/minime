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
	checked := checkedLauncher{
		deadlineLauncher: deadlineLauncher{launcher: launcher, limits: &settings.startLimits},
		program:          settings.launch.InstanceCommand[0],
	}
	goTo := navigator{Server: server, newLauncher: func() (checkedLauncher, error) { return checked, nil }}
	refresher := deadlineRefresher{tracker: newTracker(modelStore, settings.dataDir, settings.allowedDirs, settings.maxPending, runningPanes{Server: server}, goTo)}
	starter := watch.NewStarter(modelStore, checked)
	return func(ctx context.Context) error {
		return watch.Run(ctx, refresher, starter, time.Now)
	}, nil
}

// checkedLauncher starts and resumes no session if the program of an instance
// is missing. The session then stays pending or stopped.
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

func (l checkedLauncher) Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	_, err := exec.LookPath(l.program)
	if err != nil {
		return "", fmt.Errorf("resume: %w", err)
	}
	return l.deadlineLauncher.Resume(ctx, sessionID, now)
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
