package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
)

// tmuxWindows opens the windows of instances on a tmux server. Each
// window runs the instance command through "mm instance run" with a
// message about its session.
type tmuxWindows struct {
	server  *tmux.Server
	program string
}

func (w tmuxWindows) OpenWindow(ctx context.Context, window launch.Window) error {
	command := append([]string{w.program, "instance", "run", windowMessage(window)}, window.Command...)
	return w.server.OpenWindow(ctx, tmux.Window{
		InstanceID: window.InstanceID,
		TicketID:   window.TicketID,
		WorkDir:    window.WorkDir,
		Command:    command,
	})
}

func windowMessage(window launch.Window) string {
	action := "starting"
	if window.IsResume {
		action = "resuming"
	}
	return fmt.Sprintf("%s: %s session %s", programName, action, window.SessionID)
}

// bridgeRoot makes the bridge directories of new instances with their
// settings.
type bridgeRoot struct {
	root *bridge.Root
}

func (b bridgeRoot) CreateBridge(instanceID model.InstanceID, settings launch.ContainerSettings) (string, error) {
	dir, err := b.root.CreateBridge(instanceID)
	if err != nil {
		return "", err
	}
	err = b.root.WriteSettings(instanceID, bridge.Settings{JiraURL: settings.JiraURL, JiraUser: settings.JiraUser})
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
	return launch.New(config, modelStore, bridges, tmuxWindows{server: windows, program: config.BinaryPath})
}
