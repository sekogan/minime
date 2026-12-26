package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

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

// newLauncher installs the plugin and returns a launcher that uses it.
func newLauncher(modelStore *store.Store, settings pickerSettings, windows *tmux.Server) (*launch.Launcher, error) {
	pluginDir, err := plugin.Install(settings.pluginVersionsDir)
	if err != nil {
		return nil, err
	}
	config := settings.launch
	config.PluginDir = pluginDir
	bridges := bridge.NewRoot(filepath.Join(settings.dataDir, bridgesDirName))
	return launch.New(config, modelStore, bridges, tmuxWindows{server: windows, programPath: config.BinaryPath})
}

// setupLauncher sets up the tmux server after a start that created it.
type setupLauncher struct {
	deadlineLauncher
	server                *tmux.Server
	programPath           string
	isBackgroundWatcherOn bool
	logPath               string
	// timeout is the deadline of the check and of the setup, each.
	timeout time.Duration
}

func (l setupLauncher) Start(ctx context.Context, workDir string, ticketID model.TicketID, prompt string, now time.Time) (model.InstanceID, error) {
	return l.withSetup(ctx, func() (model.InstanceID, error) {
		return l.deadlineLauncher.Start(ctx, workDir, ticketID, prompt, now)
	})
}

func (l setupLauncher) Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	return l.withSetup(ctx, func() (model.InstanceID, error) {
		return l.deadlineLauncher.Resume(ctx, sessionID, now)
	})
}

func (l setupLauncher) StartPending(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	return l.withSetup(ctx, func() (model.InstanceID, error) {
		return l.deadlineLauncher.StartPending(ctx, sessionID, now)
	})
}

// withSetup writes a failed check of the server and a failed setup to the
// log. A late one counts as failed. The session runs also without them and
// without the log.
func (l setupLauncher) withSetup(ctx context.Context, start func() (model.InstanceID, error)) (model.InstanceID, error) {
	wasRunning, checkErr := l.isRunning(ctx)
	instanceID, err := start()
	if err != nil || wasRunning {
		return instanceID, err
	}
	l.log(errors.Join(checkErr, l.setup(ctx)))
	return instanceID, nil
}

func (l setupLauncher) isRunning(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	return l.server.IsRunning(ctx)
}

func (l setupLauncher) setup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	return l.server.Setup(ctx, l.programPath, l.isBackgroundWatcherOn)
}

func (l setupLauncher) log(err error) {
	if err == nil {
		return
	}
	log, openErr := openErrorLog(l.logPath)
	if openErr != nil {
		return
	}
	log.report(err)
	_ = log.Close()
}
