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

func startTmuxServer(t *testing.T) (*tmux.Server, string) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "tmux")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
		defer cancel()
		_ = exec.CommandContext(ctx, "tmux", "-S", socket, "kill-server").Run()
	})
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", "-S", socket, "-f", os.DevNull, "new-session", "-d", "cat").CombinedOutput()
	require.NoError(t, err, "%s", output)
	server, err := tmux.NewOnSocket(socket)
	require.NoError(t, err)
	return server, socket
}

func TestTmuxSetupPutsTheFullPathOfTheProgramIntoTheHooks(t *testing.T) {
	t.Parallel()
	server, socket := startTmuxServer(t)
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
		{dataDirectoryVariable: ""},
	} {
		lookup := func(name string) (string, bool) {
			value, isSet := environment[name]
			return value, isSet
		}
		_, err := requiredVariable(lookup, dataDirectoryVariable)
		require.ErrorIs(t, err, errUnsetVariable)
		require.ErrorContains(t, err, dataDirectoryVariable)
	}
	value, err := requiredVariable(func(string) (string, bool) { return "/data", true }, dataDirectoryVariable)
	require.NoError(t, err)
	require.Equal(t, "/data", value)
}
