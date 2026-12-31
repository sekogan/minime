package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/track"
)

// navigator takes the terminals of a tmux server to another session.
type navigator struct {
	server *tmux.Server
	// newLauncher runs only for a resume.
	newLauncher func() (deadlineLauncher, error)
}

func (n navigator) Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	launcher, err := n.newLauncher()
	if err != nil {
		return "", err
	}
	return launcher.ResumeOnRequest(ctx, sessionID, now)
}

func (n navigator) SwitchClients(ctx context.Context, from, to model.InstanceID) error {
	err := n.server.SwitchClients(ctx, from, to)
	if errors.Is(err, tmux.ErrNoPane) {
		return fmt.Errorf("%w: %w", track.ErrWindowGone, err)
	}
	return err
}

// newLazyNavigator returns a navigator that installs the plugin only for a
// resume.
func newLazyNavigator(modelStore *store.Store, dataDir string, startCommand launch.StartCommand, server *tmux.Server) navigator {
	return navigator{server: server, newLauncher: func() (deadlineLauncher, error) {
		programPath, err := os.Executable()
		if err != nil {
			return deadlineLauncher{}, fmt.Errorf("path of %q: %w", programName, err)
		}
		homeDir, err := readHomeDir(os.LookupEnv)
		if err != nil {
			return deadlineLauncher{}, err
		}
		settings := pickerSettings{dataDir: dataDir, pluginVersionsDir: pluginVersionsDir(dataDir), launch: newLaunchConfig(programPath, homeDir, startCommand)}
		launcher, err := newLauncher(modelStore, settings, server)
		if err != nil {
			return deadlineLauncher{}, err
		}
		return deadlineLauncher{launcher: launcher}, nil
	}}
}

// refusingNavigator refuses each request to go to another session, because the
// picker is open.
type refusingNavigator struct{}

func (refusingNavigator) Resume(context.Context, model.SessionID, time.Time) (model.InstanceID, error) {
	return "", track.ErrPickerOpen
}

func (refusingNavigator) SwitchClients(context.Context, model.InstanceID, model.InstanceID) error {
	return track.ErrPickerOpen
}
