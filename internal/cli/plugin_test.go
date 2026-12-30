package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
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

func readHooks(t *testing.T) hooksFile {
	t.Helper()
	content, err := fs.ReadFile(plugin.Files(), plugin.HooksPath)
	require.NoError(t, err)
	var hooks hooksFile
	require.NoError(t, json.Unmarshal(content, &hooks))
	return hooks
}

func TestEveryPluginHookRunsTheProgramOfThePlugin(t *testing.T) {
	t.Parallel()
	hooks := readHooks(t)
	require.NotEmpty(t, hooks.Hooks)

	found, _, err := findCommand([]string{"bridge", "report"})
	require.NoError(t, err)
	require.Equal(t, "bridge report", found.topic+" "+found.word)
	for event, groups := range hooks.Hooks {
		require.NotEmpty(t, groups, event)
		for _, group := range groups {
			require.NotEmpty(t, group.Hooks, event)
			for _, hook := range group.Hooks {
				require.Equal(t, "command", hook.Type, event)
				require.Equal(t, `"${CLAUDE_PLUGIN_ROOT}"/`+plugin.ProgramPath+" bridge report", hook.Command, event)
			}
		}
	}
}

func TestPluginHookReportsThroughAShell(t *testing.T) {
	t.Parallel()
	hooks := readHooks(t)
	pluginDir, err := plugin.Install(filepath.Join(t.TempDir(), "a 'plugin' $dir"), buildProgram(t))
	require.NoError(t, err)
	bridgeDir := t.TempDir()
	command := exec.CommandContext(t.Context(), "sh", "-c", hooks.Hooks["SessionStart"][0].Hooks[0].Command)
	command.Env = append(os.Environ(), "CLAUDE_PLUGIN_ROOT="+pluginDir, launch.BridgeDirVariable+"="+bridgeDir)
	command.Stdin = strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"2ab00538","source":"startup"}`)
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.FileExists(t, filepath.Join(bridgeDir, bridge.LogFileName))
}

// flagNames returns the names of the flags without the left out ones.
func flagNames(flags *flag.FlagSet, leftOut ...string) []string {
	var names []string
	flags.VisitAll(func(option *flag.Flag) {
		if !slices.Contains(leftOut, option.Name) {
			names = append(names, option.Name)
		}
	})
	return names
}

// skillWithFlags returns the text of the skill and the rows of its table of
// flags. The table must hold exactly the flags with these names. The example
// must hold them too.
func skillWithFlags(t *testing.T, skill string, names []string) (string, map[string]string) {
	t.Helper()
	content, err := fs.ReadFile(plugin.Files(), "skills/"+skill+"/SKILL.md")
	require.NoError(t, err)
	text := string(content)
	rows := map[string]string{}
	for line := range strings.Lines(text) {
		if name, ok := strings.CutPrefix(line, "| `--"); ok {
			name, row, _ := strings.Cut(name, "`")
			rows[name] = row
		}
	}
	for _, name := range names {
		require.Contains(t, rows, name)
		require.Contains(t, text, " --"+name+" ", "the example has the flag")
	}
	require.Len(t, rows, len(names))
	return text, rows
}

// The skill gives the prompt only through promptFileFlag.
func TestAddSessionSkillNamesEveryFlagAndLimit(t *testing.T) {
	t.Parallel()
	text, _ := skillWithFlags(t, "add-session", flagNames(newSessionFlags(&[]promptInput{}), promptFlag))
	require.Contains(t, text, "Bash(mm session add *)\n")
	require.Contains(t, text, fmt.Sprintf("at most %d bytes", model.MaxInitialPromptBytes))
	require.Contains(t, text, fmt.Sprintf("at most %d bytes", model.MaxSessionKeyBytes))
}

func TestSyncTicketSkillNamesEveryFlagAndEverySupportedValue(t *testing.T) {
	t.Parallel()
	text, rows := skillWithFlags(t, "sync-ticket", flagNames(newTicketFlags()))
	require.Contains(t, text, "allowed-tools: Bash(mm ticket sync *)\n")
	require.Len(t, rows, len(requiredTicketFlags)+1)
	for _, kind := range model.TicketKinds {
		require.Contains(t, rows[kindFlag], `"`+string(kind)+`"`)
	}
	for _, priority := range model.Priorities {
		require.Contains(t, rows[priorityFlag], `"`+string(priority)+`"`)
	}
}
