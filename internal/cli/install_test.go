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

var (
	variablePattern = regexp.MustCompile(`"(MINIME_[A-Z_]+)"`)
	tmuxConfPattern = regexp.MustCompile(`run-shell "(\S+) tmux setup"`)
)

// readVariables returns the names of the environment variables that the
// code of this package names.
func readVariables(t *testing.T) []string {
	t.Helper()
	sources, err := filepath.Glob("*.go")
	require.NoError(t, err)
	seen := map[string]bool{}
	var names []string
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		content, err := os.ReadFile(source)
		require.NoError(t, err)
		for _, match := range variablePattern.FindAllStringSubmatch(string(content), -1) {
			if !seen[match[1]] {
				seen[match[1]] = true
				names = append(names, match[1])
			}
		}
	}
	require.Contains(t, names, dataDirectoryVariable)
	return names
}

func TestInstallNamesEveryVariable(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile(filepath.Join(moduleRoot(t), "Makefile"))
	require.NoError(t, err)
	for _, name := range readVariables(t) {
		require.Contains(t, string(content), name)
	}
}

func TestReadmeNamesEveryVariable(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile(filepath.Join(moduleRoot(t), "README.md"))
	require.NoError(t, err)
	for _, name := range readVariables(t) {
		require.Contains(t, string(content), name)
	}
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
	_, socket := startTmuxServer(t)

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
