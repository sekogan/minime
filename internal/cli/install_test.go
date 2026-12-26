package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var tmuxConfPattern = regexp.MustCompile(`run-shell "(\S+) tmux setup"`)

func TestInstallRunsConfigInit(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile(filepath.Join(moduleRoot(t), "Makefile"))
	require.NoError(t, err)
	require.Contains(t, string(content), "mm config init")
	require.Contains(t, string(content), relativeConfigPath)
}

func TestReadmeRunsConfigInit(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile(filepath.Join(moduleRoot(t), "README.md"))
	require.NoError(t, err)
	require.Contains(t, string(content), "mm config init")
	require.Contains(t, string(content), relativeConfigPath)
}

func TestUninstallRemovesTheBinaryWithoutACallOfIt(t *testing.T) {
	t.Parallel()
	prefix := t.TempDir()
	programPath := filepath.Join(prefix, "bin", programName)
	require.NoError(t, os.Mkdir(filepath.Dir(programPath), 0o700))
	writeProgram(t, programPath, "#!/bin/sh\ntouch \"$0.called\"\n")
	for range 2 {
		output, err := exec.CommandContext(t.Context(), "make", "-C", moduleRoot(t), "uninstall", "PREFIX="+prefix).CombinedOutput()
		require.NoError(t, err, "%s", output)
		require.NoFileExists(t, programPath)
		require.NoFileExists(t, programPath+".called")
	}
}

func TestTmuxConfLineRunsTmuxSetup(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile(filepath.Join(moduleRoot(t), "README.md"))
	require.NoError(t, err)
	match := tmuxConfPattern.FindStringSubmatch(string(readme))
	require.NotNil(t, match, "the README has no tmux.conf line")
	programPath := buildProgram(t)
	configPath := filepath.Join(t.TempDir(), "tmux.conf")
	line := strings.Replace(match[0], match[1], programPath, 1)
	require.NoError(t, os.WriteFile(configPath, []byte(line+"\n"), 0o600))
	_, socketPath, _ := startTmuxServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", "-S", socketPath, "source-file", configPath).CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.Eventually(t, func() bool {
		for _, hook := range []string{"session-window-changed", "client-session-changed"} {
			output, err := exec.CommandContext(ctx, "tmux", "-S", socketPath, "show-hooks", "-g", hook).CombinedOutput()
			if err != nil || !strings.Contains(string(output), programPath+" tmux mark-seen") {
				return false
			}
		}
		return true
	}, popupWaitTimeout, recordWaitPeriod, "the hooks do not run %s", programPath)
}
