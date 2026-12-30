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
)

const messageTimeout = 2 * time.Second

var errPickerOpen = errors.New("the picker is open, ask again")

// navigator takes the terminals of a tmux server to another session.
type navigator struct {
	*tmux.Server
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

// ShowMessage shows the text even if ctx has ended.
func (n navigator) ShowMessage(ctx context.Context, instanceID model.InstanceID, text string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), messageTimeout)
	defer cancel()
	return n.Server.ShowMessage(ctx, instanceID, text)
}

// newLazyNavigator returns a navigator that installs the plugin only for a
// resume.
func newLazyNavigator(modelStore *store.Store, dataDir string, startCommand launch.StartCommand, server *tmux.Server) navigator {
	return navigator{Server: server, newLauncher: func() (deadlineLauncher, error) {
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

// refusingNavigator refuses each request to go to another session with
// errPickerOpen. It shows messages as navigator does.
type refusingNavigator struct {
	navigator
}

func newRefusingNavigator(server *tmux.Server) refusingNavigator {
	return refusingNavigator{navigator: navigator{Server: server}}
}

func (refusingNavigator) Resume(context.Context, model.SessionID, time.Time) (model.InstanceID, error) {
	return "", errPickerOpen
}

func (refusingNavigator) SwitchClients(context.Context, model.InstanceID, model.InstanceID) error {
	return errPickerOpen
}
