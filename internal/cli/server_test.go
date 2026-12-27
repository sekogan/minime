package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/tmux"
)

const (
	markSeenCommand    = "tmux mark-seen"
	otherServerName    = "other"
	tmuxTmpDirVariable = "TMUX_TMPDIR"
)

func tmuxServerConfig(name string) string {
	return minimalConfigText + "tmux:\n  server: " + name + "\n"
}

func TestTmuxServerComesFromTheConfig(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]tmux.ServerName{
		minimalConfigText:           "minime",
		tmuxServerConfig("default"): "default",
		tmuxServerConfig("work"):    "work",
	} {
		require.Equal(t, want, mustParseConfig(t, text).tmuxServer, "%q", text)
	}
	for _, name := range []string{"", `""`, "a/b", "..", "a b"} {
		_, err := parseConfigText(tmuxServerConfig(name))
		require.ErrorContains(t, err, tmuxServerKey, "%q", name)
	}
}

// serverHost is an environment in which several tmux servers with names can
// run. HOME holds a "~/.tmux.conf" that runs "mm tmux setup".
type serverHost struct {
	programPath   string
	homeDir       string
	configHomeDir string
	dataHomeDir   string
	environment   []string
}

func newServerHost(t *testing.T, config string) serverHost {
	t.Helper()
	h := serverHost{programPath: buildProgram(t), homeDir: t.TempDir(), configHomeDir: writeConfig(t, config), dataHomeDir: t.TempDir()}
	t.Cleanup(func() { waitForNoProcess(t, h.dataHomeDir) })
	line := "run-shell \"" + h.programPath + " tmux setup\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(h.homeDir, ".tmux.conf"), []byte(line), 0o600))
	h.environment = []string{
		"PATH=" + os.Getenv("PATH"),
		"TERM=xterm-256color",
		homeVariable + "=" + h.homeDir,
		configHomeVariable + "=" + h.configHomeDir,
		dataHomeVariable + "=" + h.dataHomeDir,
		tmuxTmpDirVariable + "=" + t.TempDir(),
	}
	return h
}

func (h serverHost) run(t *testing.T, variables []string, program string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, program, args...)
	command.Env = slices.Concat(h.environment, variables)
	output, err := command.CombinedOutput()
	return strings.TrimSpace(string(output)), err
}

func (h serverHost) tmux(t *testing.T, serverName string, args ...string) string {
	t.Helper()
	output, err := h.run(t, nil, "tmux", append([]string{"-L", serverName}, args...)...)
	require.NoError(t, err, "tmux %q: %s", args, output)
	return output
}

func (h serverHost) startServer(t *testing.T, serverName string) {
	t.Helper()
	t.Cleanup(func() { _, _ = h.run(t, nil, "tmux", "-L", serverName, "kill-server") })
	h.tmux(t, serverName, "new-session", "-d", "cat")
}

// terminalOf returns the "TMUX" variable of a terminal of the server.
func (h serverHost) terminalOf(t *testing.T, serverName string) string {
	t.Helper()
	return "TMUX=" + h.tmux(t, serverName, "display-message", "-p", "#{socket_path},#{pid},0")
}

func (h serverHost) hooks(t *testing.T, serverName string) string {
	t.Helper()
	return h.tmux(t, serverName, "show-hooks", "-g", "session-window-changed")
}

func TestTmuxConfSetsUpOnlyTheServerOfTheConfig(t *testing.T) {
	t.Parallel()
	for config, names := range map[string][2]string{
		minimalConfigText:           {"minime", "default"},
		tmuxServerConfig("default"): {"default", "minime"},
	} {
		h := newServerHost(t, config)
		configuredName, otherName := names[0], names[1]
		h.startServer(t, otherName)
		h.startServer(t, configuredName)
		require.Eventually(t, func() bool {
			return strings.Contains(h.hooks(t, configuredName), markSeenCommand)
		}, tmuxTimeout, recordWaitPeriod, configuredName)

		output, err := h.run(t, []string{h.terminalOf(t, otherName)}, h.programPath, "tmux", "setup")
		require.NoError(t, err)
		require.Empty(t, output)
		require.NotContains(t, h.hooks(t, otherName), markSeenCommand)
	}
}

func TestPickerInsideAnotherServerStopsBeforeItChangesAnything(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.startServer(t, otherServerName)
	terminal := h.terminalOf(t, otherServerName)
	requireError := func() {
		output, err := h.run(t, []string{terminal}, h.programPath)
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.Contains(t, output, tmux.ErrOtherServer.Error())
		require.Contains(t, output, defaultTmuxServer)
		require.Contains(t, output, "outside tmux")
		entries, err := os.ReadDir(h.dataHomeDir)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
	requireError()

	h.removeTmuxConf(t)
	h.startServer(t, defaultTmuxServer)
	requireError()
	require.NotContains(t, h.hooks(t, defaultTmuxServer), markSeenCommand)
}

func TestCommandsInsideAnotherServerUseTheServerOfTheConfig(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	otherSocketPath := filepath.Join(filepath.Dir(f.socketPath), otherServerName)
	runTmux(t, otherSocketPath, "-f", os.DevNull, "new-session", "-d", "cat")
	t.Cleanup(func() { runTmux(t, otherSocketPath, "kill-server") })
	otherTerminal := strings.TrimSpace(runTmux(t, otherSocketPath, "display-message", "-p", "#{socket_path},#{pid},0"))

	for _, args := range [][]string{
		{"tmux", "status"},
		{"tmux", "mark-seen", string(f.instanceID)},
	} {
		_, errorText, err := f.runMMInTerminal(t, ctx, otherTerminal, args...)
		require.NoError(t, err, "%q: %s", args, errorText)
		require.True(t, f.loadSession(t, ctx, f.sessionID).IsLive(), "%q", args)
		require.DirExists(t, filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID)), "%q", args)
	}
	preview, _, err := f.runMMInTerminal(t, ctx, otherTerminal, "picker", "preview", "80", "20", "session:"+string(f.sessionID))
	require.NoError(t, err)
	require.NotEmpty(t, preview)
}

func TestMissingConfigStopsTheCommandsOfTmuxWithoutOutput(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	for _, args := range [][]string{
		{"tmux", "status"},
		{"tmux", "mark-seen", "k3f9"},
		{"tmux", "setup"},
	} {
		command := exec.CommandContext(ctx, h.programPath, args...)
		command.Env = append(slices.Clone(h.environment), configHomeVariable+"="+t.TempDir())
		stdout, err := command.Output()
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr, "%q", args)
		require.Empty(t, stdout, "%q", args)
		require.Contains(t, string(exitErr.Stderr), relativeConfigPath, "%q", args)
	}
	entries, err := os.ReadDir(h.dataHomeDir)
	require.NoError(t, err)
	require.Empty(t, entries)
}
