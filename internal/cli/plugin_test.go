package cli

import (
	"encoding/json"
	"flag"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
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
	content, err := fs.ReadFile(plugin.Files(), plugin.HooksPath)
	require.NoError(t, err)
	var hooks hooksFile
	require.NoError(t, json.Unmarshal(content, &hooks))
	require.NotEmpty(t, hooks.Hooks)

	want := []string{launch.ContainerBinaryPath, "bridge", "report", launch.ContainerBridgeDir}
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

func TestSyncTicketSkillNamesEveryFlagAndEverySupportedValue(t *testing.T) {
	t.Parallel()
	content, err := fs.ReadFile(plugin.Files(), "skills/sync-ticket/SKILL.md")
	require.NoError(t, err)
	text := string(content)
	require.Contains(t, text, "allowed-tools: Bash("+launch.ContainerBinaryPath+" ticket sync *)\n")
	rows := map[string]string{}
	for line := range strings.Lines(text) {
		if name, ok := strings.CutPrefix(line, "| `--"); ok {
			name, row, _ := strings.Cut(name, "`")
			rows[name] = row
		}
	}
	newTicketFlags().VisitAll(func(option *flag.Flag) {
		require.Contains(t, rows, option.Name)
		require.Contains(t, text, " --"+option.Name+" '", "the example has the flag")
	})
	require.Len(t, rows, len(requiredTicketFlags)+1)
	for _, kind := range model.TicketKinds {
		require.Contains(t, rows[kindFlag], `"`+string(kind)+`"`)
	}
	for _, priority := range model.Priorities {
		require.Contains(t, rows[priorityFlag], `"`+string(priority)+`"`)
	}
}
