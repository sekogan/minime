package cli

import (
	"context"
	"path/filepath"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
)

// tmuxWindows opens the windows of instances on a tmux server.
type tmuxWindows struct {
	server *tmux.Server
}

func (w tmuxWindows) OpenWindow(ctx context.Context, window launch.Window) error {
	return w.server.OpenWindow(ctx, tmux.Window{
		Instance: window.Instance,
		Ticket:   window.Ticket,
		WorkDir:  window.WorkDir,
		Command:  window.Command,
	})
}

func newLauncher(dataDirectory string, config launch.Config, windows *tmux.Server) (*launch.Launcher, error) {
	modelStore, err := store.New(dataDirectory)
	if err != nil {
		return nil, err
	}
	bridges := bridge.NewRoot(filepath.Join(dataDirectory, bridgesDirectory))
	return launch.New(config, modelStore, bridges, tmuxWindows{server: windows})
}
