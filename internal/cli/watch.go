package cli

import (
	"context"
	"errors"
	"time"

	"github.com/sekogan/minime/internal/errorlog"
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
	limited := deadlineLauncher{launcher: launcher, limits: &settings.startLimits}
	goTo := navigator{server: server, newLauncher: func() (deadlineLauncher, error) { return limited, nil }}
	refresher := deadlineRefresher{tracker: newTracker(modelStore, settings.dataDir, settings.allowedDirs, settings.maxPending, runningPanes{Server: server}, goTo, errorlog.New(modelStore, statusLine{server: server}))}
	starter := watch.NewStarter(modelStore, limited)
	return func(ctx context.Context) error {
		return watch.Run(ctx, refresher, starter, time.Now)
	}, nil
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
