package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/tmux"
)

const tmuxTimeout = 10 * time.Second

func TestMarkSeenWithAnEmptyArgumentDoesNothing(t *testing.T) {
	t.Parallel()
	require.NoError(t, Run(context.Background(), []string{"tmux", "mark-seen", ""}, &bytes.Buffer{}))
}

func TestMarkSeenTakesExactlyOneArgument(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"tmux", "mark-seen"},
		{"tmux", "mark-seen", "k3f9", "m2x7"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
		require.ErrorContains(t, err, "tmux mark-seen")
	}
}

func TestTmuxSetupTakesNoArguments(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"tmux", "setup", "now"}, &bytes.Buffer{})
	require.ErrorIs(t, err, errUnexpectedArguments)
}

func TestTmuxStatusTakesAtMostOneArgument(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"tmux", "status", "k3f9", "m2x7"}, &bytes.Buffer{})
	require.ErrorIs(t, err, errWrongArgumentCount)
	require.ErrorContains(t, err, "tmux status")
}

// runTmux runs tmux on the socket and returns its output.
func runTmux(t *testing.T, socket string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", socket}, args...)...).CombinedOutput()
	require.NoError(t, err, "tmux %q: %s", args, output)
	return string(output)
}

// startTmuxServer starts a private tmux server. It returns the server,
// its socket and the data home of the server. Every process that the
// server starts has the data home in XDG_DATA_HOME. So no "mm" that it
// runs can write into the data directory of the user.
func startTmuxServer(t *testing.T) (*tmux.Server, string, string) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "tmux")
	dataHome := t.TempDir()
	t.Cleanup(func() { stopTmuxServer(t, socket, dataHome) })
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "tmux", "-S", socket, "-f", os.DevNull, "new-session", "-d", "cat")
	command.Env = append(os.Environ(), dataHomeVariable+"="+dataHome)
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
	server, err := tmux.NewOnSocket(socket)
	require.NoError(t, err)
	return server, socket, dataHome
}

// stopTmuxServer stops the tmux server. Then it waits until no process
// has the data home in its environment. tmux does not stop the command
// of a hook when it ends. So an "mm" of a hook may still write into the
// data home. The wait reads "/proc" and works on Linux only.
func stopTmuxServer(t *testing.T, socket string, dataHome string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, "tmux", "-S", socket, "kill-server").Run()
	entry := []byte(dataHomeVariable + "=" + dataHome + "\x00")
	for hasProcessWithEnvironmentEntry(t, entry) {
		require.NoError(t, ctx.Err(), "the processes of the tmux server end")
		time.Sleep(recordWaitPeriod)
	}
}

// hasProcessWithEnvironmentEntry reports whether the environment of a
// process holds the entry. The entry ends with a zero byte.
func hasProcessWithEnvironmentEntry(t *testing.T, entry []byte) bool {
	t.Helper()
	paths, err := filepath.Glob("/proc/[0-9]*/environ")
	require.NoError(t, err)
	for _, path := range paths {
		environment, err := os.ReadFile(path)
		if err == nil && bytes.Contains(environment, entry) {
			return true
		}
	}
	return false
}

func TestTmuxSetupPutsTheFullPathOfTheProgramIntoTheHooks(t *testing.T) {
	t.Parallel()
	server, socket, _ := startTmuxServer(t)
	program, err := os.Executable()
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(program))

	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	require.NoError(t, setupTmux(ctx, server, os.Executable))
	for _, query := range [][]string{
		{"show-hooks", "-g", "session-window-changed"},
		{"show-hooks", "-g", "client-session-changed"},
		{"list-keys", "-T", "prefix"},
	} {
		output, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", socket}, query...)...).CombinedOutput()
		require.NoError(t, err, "%s", output)
		require.Contains(t, string(output), program+" ", "%q", query)
	}
}

func TestTmuxSetupFailsWithoutThePathOfTheProgram(t *testing.T) {
	t.Parallel()
	server, err := tmux.NewOnSocket(filepath.Join(t.TempDir(), "tmux"))
	require.NoError(t, err)
	errLookup := errors.New("no path")
	err = setupTmux(context.Background(), server, func() (string, error) { return "", errLookup })
	require.ErrorIs(t, err, errLookup)
}

func TestUnsetRequiredVariableIsAnError(t *testing.T) {
	t.Parallel()
	for _, environment := range []map[string]string{
		{},
		{jiraURLVariable: ""},
	} {
		_, err := requiredVariable(lookupIn(environment), jiraURLVariable)
		require.ErrorIs(t, err, errUnsetVariable)
		require.ErrorContains(t, err, jiraURLVariable)
	}
	value, err := requiredVariable(func(string) (string, bool) { return "/work", true }, jiraURLVariable)
	require.NoError(t, err)
	require.Equal(t, "/work", value)
}

// lookupIn returns a lookup of the variables in the environment.
func lookupIn(environment map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, isSet := environment[name]
		return value, isSet
	}
}

func TestDataDirectoryIsMinimeUnderTheDataHome(t *testing.T) {
	t.Parallel()
	for _, environment := range []map[string]string{
		{dataHomeVariable: "/xdg", homeVariable: "/home/user"},
		{dataHomeVariable: "/xdg"},
	} {
		directory, err := readDataDirectory(lookupIn(environment))
		require.NoError(t, err)
		require.Equal(t, filepath.Join("/xdg", dataDirectoryName), directory)
	}
	for _, environment := range []map[string]string{
		{homeVariable: "/home/user"},
		{dataHomeVariable: "", homeVariable: "/home/user"},
	} {
		directory, err := readDataDirectory(lookupIn(environment))
		require.NoError(t, err)
		require.Equal(t, filepath.Join("/home/user", defaultDataHome, dataDirectoryName), directory)
	}
}

func TestDataDirectoryNeedsAnAbsoluteDataHome(t *testing.T) {
	t.Parallel()
	for _, environment := range []map[string]string{
		{},
		{dataHomeVariable: "", homeVariable: ""},
	} {
		_, err := readDataDirectory(lookupIn(environment))
		require.ErrorIs(t, err, errUnsetVariable)
		require.ErrorContains(t, err, homeVariable)
		require.ErrorContains(t, err, dataHomeVariable)
	}
	for _, environment := range []map[string]string{
		{dataHomeVariable: "xdg", homeVariable: "/home/user"},
		{homeVariable: "home/user"},
	} {
		_, err := readDataDirectory(lookupIn(environment))
		require.ErrorIs(t, err, errRelativeDataHome)
	}
}
