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
	"github.com/sekogan/minime/plugin"
)

// tmuxWindows opens the windows of instances on a tmux server. Each
// window runs the instance command through "mm instance run" with a
// message about its session.
type tmuxWindows struct {
	server      *tmux.Server
	programPath string
}

func (w tmuxWindows) OpenWindow(ctx context.Context, window launch.Window) error {
	command := append([]string{w.programPath, "instance", "run", windowMessage(window)}, window.Command...)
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

// newLauncher installs the plugin and returns a launcher that uses it.
func newLauncher(modelStore *store.Store, settings pickerSettings, windows *tmux.Server) (*launch.Launcher, error) {
	pluginDir, err := plugin.Install(settings.pluginVersionsDir)
	if err != nil {
		return nil, err
	}
	config := settings.launch
	config.PluginDir = pluginDir
	bridges := bridgeRoot{root: bridge.NewRoot(filepath.Join(settings.dataDir, bridgesDirName))}
	return launch.New(config, modelStore, bridges, tmuxWindows{server: windows, programPath: config.BinaryPath})
}
