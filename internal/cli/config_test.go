package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/picker"
)

// configKeys returns the keys of the config file. Each key is the YAML
// tag of a field of the type or of a type inside it.
func configKeys(t *testing.T, of reflect.Type) []string {
	t.Helper()
	var keys []string
	for field := range of.Fields() {
		key := field.Tag.Get("yaml")
		require.NotEmpty(t, key, "the field %s has no YAML tag", field.Name)
		keys = append(keys, key)
		inner := field.Type
		for inner.Kind() == reflect.Pointer || inner.Kind() == reflect.Slice {
			inner = inner.Elem()
		}
		if inner.Kind() == reflect.Struct && inner != reflect.TypeFor[yaml.Node]() {
			keys = append(keys, configKeys(t, inner)...)
		}
	}
	return keys
}

const (
	hostSampleStart   = "start-command: claude {{.AgentArgs}}"
	dockerSampleStart = "start-command: |\n#  docker run"
	curbSampleStart   = "start-command: |\n#  curb claude"
)

// uncommentBlock removes the "#" in front of the commented line that begins
// with start and in front of each line after it that starts with "#" and two
// spaces. A start of several lines has the "#" in front of all but the first.
func uncommentBlock(t *testing.T, text, start string) string {
	t.Helper()
	block := regexp.MustCompile(`(?m)^#` + regexp.QuoteMeta(start) + `.*\n(#  .*\n)*`).FindString(text)
	require.NotEmpty(t, block, "the example has no commented block %q", start)
	uncommented := regexp.MustCompile(`(?m)^#`).ReplaceAllString(block, "")
	return strings.Replace(text, block, uncommented, 1)
}

func TestConfigInitWritesTheExample(t *testing.T) {
	t.Parallel()
	configHomeDir := filepath.Join(t.TempDir(), "config")
	var output bytes.Buffer
	require.NoError(t, initConfig(lookupIn(map[string]string{configHomeVariable: configHomeDir}), &output))
	path := filepath.Join(configHomeDir, relativeConfigPath)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, exampleConfig, content)
	require.Contains(t, output.String(), path)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, configFilePerm, info.Mode().Perm())
	info, err = os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	require.Equal(t, configDirPerm, info.Mode().Perm())
}

func TestConfigInitLeavesAnExistingFile(t *testing.T) {
	t.Parallel()
	configHomeDir := writeConfig(t, minimalConfigText)
	path := filepath.Join(configHomeDir, relativeConfigPath)
	var output bytes.Buffer
	err := initConfig(lookupIn(map[string]string{configHomeVariable: configHomeDir}), &output)
	require.ErrorIs(t, err, os.ErrExist)
	require.ErrorContains(t, err, path)
	require.Empty(t, output.String())
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, minimalConfigText, string(content))
}

func TestConfigInitTakesNoArguments(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"config", "init", "extra"}, &bytes.Buffer{})
	require.ErrorIs(t, err, errUnexpectedArguments)
	found, _, err := findCommand([]string{"config", "init"})
	require.NoError(t, err)
	require.False(t, found.isPlumbing)
}

func TestExampleConfigGivesTheDefaults(t *testing.T) {
	t.Parallel()
	parsed := mustParseConfig(t, uncommentBlock(t, string(exampleConfig), hostSampleStart))
	require.Positive(t, parsed.startLimits.MaxInstances)
	want, err := picker.ParseProjectMasks(defaultProjectMasks)
	require.NoError(t, err)
	require.Equal(t, want, parsed.projectMasks)
	require.Equal(t, []picker.SessionCommand{ticketCommand}, parsed.sessionCommands)
	require.Empty(t, parsed.allowedDirs)
	require.Equal(t, model.StartRate{Burst: defaultStartBurst, PerHour: defaultStartsPerHour}, parsed.startLimits.Rate)
	require.Equal(t, defaultMaxPending, parsed.maxPending)
	require.Equal(t, mustParseConfig(t, minimalConfigText).retention, parsed.retention)
}

func TestExampleConfigAsksForAStartCommand(t *testing.T) {
	t.Parallel()
	_, err := parseConfigText(string(exampleConfig))
	require.ErrorIs(t, err, errMissingConfigKey)
	require.ErrorContains(t, err, startCommandKey)
}

func TestExampleConfigStartCommandsAreValid(t *testing.T) {
	t.Parallel()
	agentArgs := []string{"--plugin-dir", "/plugin", "--session-id"}
	for start, wantFor := range map[string]func(bridgeDir string) []string{
		hostSampleStart: func(string) []string { return []string{"claude"} },
		dockerSampleStart: func(bridgeDir string) []string {
			return []string{
				"docker", "run", "--rm", "-it", "--workdir", "/work", "--volume", "/work:/work",
				"--volume", "/home/a user/.claude:/home/a user/.claude", "--env", "CLAUDE_CONFIG_DIR=/home/a user/.claude",
				"--volume", bridgeDir + ":" + bridgeDir + ":rw", "--volume", "/plugin:/plugin:ro", "--volume", "/bin/mm:/bin/mm:ro",
				"--env", "MINIME_BRIDGE_DIR=" + bridgeDir, "--env", "CLAUDE_CODE_DISABLE_AGENT_VIEW=1",
				"my-claude-image", "claude",
			}
		},
		curbSampleStart: func(bridgeDir string) []string {
			return []string{
				"curb", "claude",
				"--mount", bridgeDir + ":" + bridgeDir + ":rw", "--mount", "/plugin:/plugin:ro", "--mount", "/bin/mm:/bin/mm:ro",
				"--env", "MINIME_BRIDGE_DIR=" + bridgeDir, "--env", "CLAUDE_CODE_DISABLE_AGENT_VIEW=1",
				"--",
			}
		},
	} {
		text := uncommentBlock(t, string(exampleConfig), start)
		f := newPendingFixture(t, 1)
		launcher, err := launch.New(launch.Config{StartCommand: mustParseConfig(t, text).startCommand, BinaryPath: "/bin/mm", PluginDir: "/plugin", HomeDir: "/home/a user"}, f.store, f.bridges, f.windows)
		require.NoError(t, err)
		instanceID, err := launcher.StartPending(t.Context(), f.pending[0].ID, nil, time.Now())
		require.NoError(t, err)
		want := slices.Concat(wantFor(filepath.Join(f.bridgesDir, string(instanceID))), agentArgs, []string{string(f.pending[0].ID), "--name=Fix timeout", "--", "do it"})
		require.Equal(t, want, f.windows.command)
	}
}

func TestExampleConfigSampleDirectoriesAreValid(t *testing.T) {
	t.Parallel()
	text := startCommandConfig + uncommentBlock(t, string(exampleConfig), allowedDirectoriesKey+":")
	require.Equal(t, []string{"/home/user/src/inbox", "/srv/work"}, mustParseConfig(t, text).allowedDirs)
}

func TestExampleConfigSampleCommandsAreValid(t *testing.T) {
	t.Parallel()
	text := startCommandConfig + uncommentBlock(t, string(exampleConfig), newSessionCommandsKey+":")
	commands, err := picker.NewSessionCommands([]picker.SessionCommandEntry{
		{Title: "triage a ticket...", Prompt: "Run /mm:link-ticket {ticket} first. If it fails, stop and tell me.\nThen triage the ticket and propose a plan.\n"},
		{Title: "review the last commit of minime", Prompt: "Review the last commit.\n", Dir: "/home/user/src/minime", ShowIn: new("sessions")},
	})
	require.NoError(t, err)
	require.Equal(t, append(commands, ticketCommand), mustParseConfig(t, text).sessionCommands)
}

func TestExampleConfigNamesEveryKey(t *testing.T) {
	t.Parallel()
	keys := configKeys(t, reflect.TypeFor[configDocument]())
	require.Contains(t, keys, "show-in")
	for _, key := range keys {
		require.Regexp(t, `(?m)^#?\s*(- )?`+regexp.QuoteMeta(key)+`:`, string(exampleConfig))
	}
}
