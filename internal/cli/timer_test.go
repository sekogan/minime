package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func readUnits(t *testing.T, configHomeDir string) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(configHomeDir, relativeUnitDir, "*"))
	require.NoError(t, err)
	var text strings.Builder
	for _, path := range paths {
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		text.Write(content)
	}
	return text.String()
}

func TestInstalledServiceGetsTheVariablesOfTheCallerThatAreSet(t *testing.T) {
	t.Parallel()
	standIn := []string{"true"}
	configHomeDir := t.TempDir()
	lookupEnv := lookupIn(map[string]string{
		configHomeVariable: configHomeDir,
		pathVariable:       "/home/user/bin:/usr/bin",
		tmuxTmpDirVariable: "/run/tmux",
		"SSH_AUTH_SOCK":    "/run/ssh-agent",
		"OTHER":            "value",
	})
	require.NoError(t, installTimer(context.Background(), lookupEnv, standIn, "/bin/mm"))
	units := readUnits(t, configHomeDir)
	require.Contains(t, units, "/bin/mm")
	require.Contains(t, units, configHomeVariable+"="+configHomeDir)
	require.Contains(t, units, "PATH=/home/user/bin:/usr/bin")
	require.Contains(t, units, "TMUX_TMPDIR=/run/tmux")
	require.Contains(t, units, "SSH_AUTH_SOCK=/run/ssh-agent")
	require.NotContains(t, units, dataHomeVariable)
	require.NotContains(t, units, "OTHER")

	require.NoError(t, uninstallTimer(context.Background(), lookupEnv, standIn))
	require.Empty(t, readUnits(t, configHomeDir))
}

func TestUnitsAreUnderHomeWithoutAConfigHome(t *testing.T) {
	t.Parallel()
	homeDir := t.TempDir()
	lookupEnv := lookupIn(map[string]string{homeVariable: homeDir})
	require.NoError(t, installTimer(context.Background(), lookupEnv, []string{"true"}, "/bin/mm"))
	require.NotEmpty(t, readUnits(t, filepath.Join(homeDir, ".config")))
}

func TestUserCommandsOfTheTimerTakeNoArguments(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"install", "uninstall"} {
		err := Run(context.Background(), []string{"watcher", word, "extra"}, &bytes.Buffer{})
		require.ErrorIs(t, err, errUnexpectedArguments, word)
		found, _, err := findCommand([]string{"watcher", word})
		require.NoError(t, err)
		require.False(t, found.isPlumbing, word)
	}
}
