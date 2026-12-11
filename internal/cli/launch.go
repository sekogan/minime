package cli

import (
	"context"
	"path/filepath"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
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

// bridgeRoot makes the bridge directories of new instances with their
// settings.
type bridgeRoot struct {
	root *bridge.Root
}

func (b bridgeRoot) CreateBridge(instance model.InstanceID, settings launch.ContainerSettings) (string, error) {
	dir, err := b.root.CreateBridge(instance)
	if err != nil {
		return "", err
	}
	err = b.root.WriteSettings(instance, bridge.Settings{JiraURL: settings.JiraURL, JiraUser: settings.JiraUser})
	if err != nil {
		return "", err
	}
	return dir, nil
}

func newLauncher(dataDirectory string, config launch.Config, windows *tmux.Server) (*launch.Launcher, error) {
	modelStore, err := store.New(dataDirectory)
	if err != nil {
		return nil, err
	}
	bridges := bridgeRoot{root: bridge.NewRoot(filepath.Join(dataDirectory, bridgesDirectory))}
	return launch.New(config, modelStore, bridges, tmuxWindows{server: windows})
}
