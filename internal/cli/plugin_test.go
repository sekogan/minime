package cli

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/plugin"
)

// hooksFile is the layout of a Claude Code hooks file.
type hooksFile struct {
	Hooks map[string][]struct {
		Hooks []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func TestEveryPluginHookReportsToTheBridgeDirectoryOfTheContainer(t *testing.T) {
	t.Parallel()
	content, err := fs.ReadFile(plugin.Files(), plugin.HooksFile)
	require.NoError(t, err)
	var hooks hooksFile
	require.NoError(t, json.Unmarshal(content, &hooks))
	require.NotEmpty(t, hooks.Hooks)

	want := []string{launch.ContainerBinaryPath, "bridge", "report", launch.ContainerBridgeDirectory}
	found, _, err := findCommand(want[1:3])
	require.NoError(t, err)
	require.Equal(t, "bridge report", found.topic+" "+found.word)
	for event, groups := range hooks.Hooks {
		require.NotEmpty(t, groups, event)
		for _, group := range groups {
			require.NotEmpty(t, group.Hooks, event)
			for _, hook := range group.Hooks {
				require.Equal(t, "command", hook.Type, event)
				require.Equal(t, want, strings.Fields(hook.Command), event)
			}
		}
	}
}
