package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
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

func TestStatusLeavesOutOnlyTheForegroundSessionOfTheInstance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	modelStore, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	defer func() { _ = modelStore.Close() }()
	const viewedID, otherID = model.InstanceID("k3f9"), model.InstanceID("m2x7")
	require.NoError(t, modelStore.AddInstance(ctx, model.Instance{ID: viewedID}))
	require.NoError(t, modelStore.AddInstance(ctx, model.Instance{ID: otherID}))
	for _, session := range []model.Session{
		{ID: "foreground", InstanceID: viewedID, State: model.StateAsking},
		{ID: "background", InstanceID: viewedID, State: model.StateAsking},
		{ID: "other", InstanceID: otherID, State: model.StateReady, StateSince: time.Now()},
		{ID: "pending", WorkDir: "/work", State: model.StatePending, StateSince: time.Now()},
	} {
		require.NoError(t, modelStore.AddSession(ctx, session))
	}
	require.NoError(t, modelStore.UpdateInstance(ctx, model.Instance{ID: viewedID, ForegroundSessionID: "foreground"}))

	for excludedID, want := range map[model.InstanceID]model.AttentionCounts{
		"":        {Asking: 2, UnreadReady: 1},
		viewedID:  {Asking: 1, UnreadReady: 1},
		otherID:   {Asking: 2, UnreadReady: 1},
		"unknown": {Asking: 2, UnreadReady: 1},
	} {
		counts, err := countAttention(ctx, modelStore, excludedID)
		require.NoError(t, err)
		require.Equal(t, want, counts, "%q", excludedID)
	}
}

// runTmux runs tmux on the socket at socketPath and returns its output.
func runTmux(t *testing.T, socketPath string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", socketPath}, args...)...).CombinedOutput()
	require.NoError(t, err, "tmux %q: %s", args, output)
	return string(output)
}

// newSocketPath returns the path where tmux looks for the server
// defaultTmuxServer in a new "TMUX_TMPDIR".
func newSocketPath(t *testing.T) string {
	t.Helper()
	socketDir := filepath.Join(t.TempDir(), fmt.Sprintf("tmux-%d", os.Getuid()))
	require.NoError(t, os.Mkdir(socketDir, 0o700))
	return filepath.Join(socketDir, defaultTmuxServer)
}

func tmuxTmpDirOf(socketPath string) string {
	return filepath.Dir(filepath.Dir(socketPath))
}

// startTmuxServer starts a private tmux server with the name
// defaultTmuxServer. It returns the server, its socket and the data home
// of the server. Every process that the server starts has the data home in
// XDG_DATA_HOME, a config file and the "TMUX_TMPDIR" of the server. So no
// "mm" that it runs can reach the data, the config or a tmux server of the
// user.
func startTmuxServer(t *testing.T) (*tmux.Server, string, string) {
	t.Helper()
	socketPath := newSocketPath(t)
	dataHomeDir := t.TempDir()
	t.Cleanup(func() { stopTmuxServer(t, socketPath, dataHomeDir) })
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "tmux", "-S", socketPath, "-f", os.DevNull, "new-session", "-d", "cat")
	command.Env = append(os.Environ(),
		dataHomeVariable+"="+dataHomeDir,
		configHomeVariable+"="+writeConfig(t, jiraConfigText),
		tmuxTmpDirVariable+"="+tmuxTmpDirOf(socketPath))
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
	server, err := tmux.NewOnSocket(socketPath)
	require.NoError(t, err)
	return server, socketPath, dataHomeDir
}

// stopTmuxServer stops the tmux server. Then it waits until no process
// has the data home in its environment. tmux does not stop the command
// of a hook when it ends. So an "mm" of a hook may still write into the
// data home. The wait reads "/proc" and works on Linux only.
func stopTmuxServer(t *testing.T, socketPath string, dataHomeDir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, "tmux", "-S", socketPath, "kill-server").Run()
	entry := []byte(dataHomeVariable + "=" + dataHomeDir + "\x00")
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
	server, socketPath, _ := startTmuxServer(t)
	programPath, err := os.Executable()
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(programPath))

	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	require.NoError(t, setupTmux(ctx, server, os.Executable))
	for _, query := range [][]string{
		{"show-hooks", "-g", "session-window-changed"},
		{"show-hooks", "-g", "client-session-changed"},
		{"list-keys", "-T", "prefix"},
	} {
		output, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", socketPath}, query...)...).CombinedOutput()
		require.NoError(t, err, "%s", output)
		require.Contains(t, string(output), programPath+" ", "%q", query)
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
		{homeVariable: ""},
	} {
		_, err := requiredVariable(lookupIn(environment), homeVariable)
		require.ErrorIs(t, err, errUnsetVariable)
		require.ErrorContains(t, err, homeVariable)
	}
	value, err := requiredVariable(func(string) (string, bool) { return "/work", true }, homeVariable)
	require.NoError(t, err)
	require.Equal(t, "/work", value)
}

// lookupIn returns a lookup of the variables in the environment.
func lookupIn(environment map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := environment[name]
		return value, ok
	}
}
