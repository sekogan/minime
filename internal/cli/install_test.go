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
	require.Contains(t, string(content), configFile)
}

func TestReadmeRunsConfigInit(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile(filepath.Join(moduleRoot(t), "README.md"))
	require.NoError(t, err)
	require.Contains(t, string(content), "mm config init")
	require.Contains(t, string(content), configFile)
}

func TestTmuxConfLineRunsTmuxSetup(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile(filepath.Join(moduleRoot(t), "README.md"))
	require.NoError(t, err)
	match := tmuxConfPattern.FindStringSubmatch(string(readme))
	require.NotNil(t, match, "the README has no tmux.conf line")
	program := buildProgram(t)
	config := filepath.Join(t.TempDir(), "tmux.conf")
	line := strings.Replace(match[0], match[1], program, 1)
	require.NoError(t, os.WriteFile(config, []byte(line+"\n"), 0o600))
	_, socket, _ := startTmuxServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", "-S", socket, "source-file", config).CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.Eventually(t, func() bool {
		for _, hook := range []string{"session-window-changed", "client-session-changed"} {
			output, err := exec.CommandContext(ctx, "tmux", "-S", socket, "show-hooks", "-g", hook).CombinedOutput()
			if err != nil || !strings.Contains(string(output), program+" tmux mark-seen") {
				return false
			}
		}
		return true
	}, popupWaitTimeout, recordWaitPeriod, "the hooks do not run %s", program)
}
