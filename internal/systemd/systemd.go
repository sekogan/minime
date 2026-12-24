// Package systemd installs the user timer that runs the watchers.
package systemd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	serviceName = "minime-watcher.service"
	timerName   = "minime-watcher.timer"
	dirPerm     = 0o755
	filePerm    = 0o644
	// startTimeout ends a run that hangs. The timer starts no other run
	// before that.
	startTimeout = "10min"

	timerUnit = `[Unit]
Description=Run the minime watchers every 5 minutes

[Timer]
OnCalendar=*:0/5

[Install]
WantedBy=timers.target
`
)

var (
	errMissingInput = errors.New("missing input")
	errRelativePath = errors.New("the path is not absolute")
	errBadValue     = errors.New("a unit file cannot hold the value")
)

type Config struct {
	// UnitDir is the directory of the user units, for example
	// "/home/user/.config/systemd/user". systemd does not have to search it.
	UnitDir string
	// Command is the "systemctl" program and its first arguments.
	Command []string
}

type Timer struct {
	unitDir string
	command []string
}

// New returns the timer. Every setting is required.
func New(config Config) (*Timer, error) {
	switch {
	case config.UnitDir == "":
		return nil, fmt.Errorf("%w: unit directory", errMissingInput)
	case len(config.Command) == 0:
		return nil, fmt.Errorf("%w: systemctl command", errMissingInput)
	}
	return &Timer{unitDir: config.UnitDir, command: config.Command}, nil
}

// Install installs and starts the timer. It replaces an earlier install.
// The timer runs "mm watcher run" with the program at programPath. The
// path must be absolute. The environment maps the name of a variable to
// its value. An empty value counts as unset.
func (t *Timer) Install(ctx context.Context, programPath string, environment map[string]string) error {
	service, err := serviceUnit(programPath, environment)
	if err != nil {
		return err
	}
	err = os.MkdirAll(t.unitDir, dirPerm)
	if err != nil {
		return fmt.Errorf("create the unit directory: %w", err)
	}
	for _, unit := range []struct{ name, text string }{{serviceName, service}, {timerName, timerUnit}} {
		err = os.WriteFile(t.unitPath(unit.name), []byte(unit.text), filePerm)
		if err != nil {
			return fmt.Errorf("write the unit: %w", err)
		}
	}
	for _, args := range [][]string{
		{"link", t.unitPath(serviceName), t.unitPath(timerName)},
		{"daemon-reload"},
		{"enable", "--now", timerName},
	} {
		err = t.systemctl(ctx, args...)
		if err != nil {
			return err
		}
	}
	return nil
}

// Uninstall stops the timer and a running service and removes both. It
// does nothing if no unit is installed.
func (t *Timer) Uninstall(ctx context.Context) error {
	var installed []string
	for _, name := range []string{timerName, serviceName} {
		hasUnit, err := t.hasUnit(name)
		if err != nil {
			return err
		}
		if hasUnit {
			installed = append(installed, name)
		}
	}
	if len(installed) == 0 {
		return nil
	}
	for _, name := range installed {
		err := t.systemctl(ctx, "stop", name)
		if err != nil {
			return err
		}
	}
	err := t.systemctl(ctx, append([]string{"disable"}, installed...)...)
	if err != nil {
		return err
	}
	for _, name := range []string{serviceName, timerName} {
		err = os.Remove(t.unitPath(name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove the unit: %w", err)
		}
	}
	return t.systemctl(ctx, "daemon-reload")
}

func (t *Timer) unitPath(name string) string {
	return filepath.Join(t.unitDir, name)
}

func (t *Timer) hasUnit(name string) (bool, error) {
	_, err := os.Stat(t.unitPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// systemctl runs systemctl for the user units. Stop a unit before you
// disable it. "disable" removes the link of a linked unit, and systemd then
// cannot stop it.
func (t *Timer) systemctl(ctx context.Context, args ...string) error {
	args = append([]string{"--user"}, args...)
	command := exec.CommandContext(ctx, t.command[0], slices.Concat(t.command[1:], args)...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	err := command.Run()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func serviceUnit(programPath string, environment map[string]string) (string, error) {
	if !filepath.IsAbs(programPath) {
		return "", fmt.Errorf("%w: %q", errRelativePath, programPath)
	}
	program, err := quote(programPath)
	if err != nil {
		return "", err
	}
	var unit strings.Builder
	unit.WriteString("[Unit]\nDescription=Run the minime watchers\n\n[Service]\nType=oneshot\nTimeoutStartSec=" + startTimeout + "\n")
	for _, name := range slices.Sorted(maps.Keys(environment)) {
		if environment[name] == "" {
			continue
		}
		assignment, err := quote(name + "=" + environment[name])
		if err != nil {
			return "", err
		}
		unit.WriteString("Environment=" + assignment + "\n")
	}
	unit.WriteString("ExecStart=" + program + " watcher run\n")
	return unit.String(), nil
}

var unitEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`)

// quote returns the value as one quoted word of a unit file. systemd
// reads "%" as the start of a specifier. It does not expand "$" in the
// program path or in "Environment", so "$" stays as it is.
func quote(value string) (string, error) {
	if !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
		return "", fmt.Errorf("%w %q", errBadValue, value)
	}
	return `"` + unitEscaper.Replace(value) + `"`, nil
}
