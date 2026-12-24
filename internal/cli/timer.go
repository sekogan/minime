package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sekogan/minime/internal/systemd"
)

const (
	pathVariable          = "PATH"
	tmuxTmpDirVariable    = "TMUX_TMPDIR"
	sshAuthSocketVariable = "SSH_AUTH_SOCK"
)

// serviceVariables are the variables that the service of the timer gets
// from the caller of "mm watcher install". tmux gives a new window the
// PATH of the client that opens it. A new tmux session also takes
// SSH_AUTH_SOCK from that client.
var serviceVariables = []string{configHomeVariable, dataHomeVariable, tmuxTmpDirVariable, pathVariable, sshAuthSocketVariable}

var relativeUnitDir = filepath.Join("systemd", "user")

var systemctlCommand = []string{"systemctl"}

func runWatcherInstall(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	programPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("path of %q: %w", programName, err)
	}
	return installTimer(ctx, os.LookupEnv, systemctlCommand, programPath)
}

func runWatcherUninstall(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	return uninstallTimer(ctx, os.LookupEnv, systemctlCommand)
}

func installTimer(ctx context.Context, lookupEnv func(string) (string, bool), command []string, programPath string) error {
	timer, err := newTimer(lookupEnv, command)
	if err != nil {
		return err
	}
	environment := map[string]string{}
	for _, name := range serviceVariables {
		environment[name], _ = lookupEnv(name)
	}
	return timer.Install(ctx, programPath, environment)
}

func uninstallTimer(ctx context.Context, lookupEnv func(string) (string, bool), command []string) error {
	timer, err := newTimer(lookupEnv, command)
	if err != nil {
		return err
	}
	return timer.Uninstall(ctx)
}

func newTimer(lookupEnv func(string) (string, bool), command []string) (*systemd.Timer, error) {
	configHomeDir, err := readBaseDir(lookupEnv, configHomeVariable, defaultConfigHomeDir)
	if err != nil {
		return nil, err
	}
	return systemd.New(systemd.Config{UnitDir: filepath.Join(configHomeDir, relativeUnitDir), Command: command})
}
