package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/picker"
)

// configKeys returns the keys of the config file. Each key is the YAML
// tag of a field of the type or of a type inside it. An inline field has
// no key of its own.
func configKeys(t *testing.T, of reflect.Type) []string {
	t.Helper()
	var keys []string
	for field := range of.Fields() {
		key, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if options == "inline" {
			continue
		}
		require.NotEmpty(t, key, "the field %s has no YAML tag", field.Name)
		keys = append(keys, key)
		inner := field.Type
		for inner.Kind() == reflect.Pointer || inner.Kind() == reflect.Slice {
			inner = inner.Elem()
		}
		if inner.Kind() == reflect.Struct {
			keys = append(keys, configKeys(t, inner)...)
		}
	}
	return keys
}

// uncommentBlock removes the "#" in front of the commented key and in
// front of each line after it that starts with "#" and two spaces.
func uncommentBlock(t *testing.T, text, key string) string {
	t.Helper()
	var lines []string
	isInBlock, found := false, false
	for line := range strings.Lines(text) {
		switch {
		case line == "#"+key+":\n":
			isInBlock, found = true, true
			line = strings.TrimPrefix(line, "#")
		case isInBlock && strings.HasPrefix(line, "#  "):
			line = strings.TrimPrefix(line, "#")
		default:
			isInBlock = false
		}
		lines = append(lines, line)
	}
	require.True(t, found, "the example has no commented key %q", key)
	return strings.Join(lines, "")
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
	configHomeDir := writeConfig(t, jiraConfigText)
	path := filepath.Join(configHomeDir, relativeConfigPath)
	var output bytes.Buffer
	err := initConfig(lookupIn(map[string]string{configHomeVariable: configHomeDir}), &output)
	require.ErrorIs(t, err, os.ErrExist)
	require.ErrorContains(t, err, path)
	require.Empty(t, output.String())
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, jiraConfigText, string(content))
}

func TestConfigInitTakesNoArguments(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"config", "init", "extra"}, &bytes.Buffer{})
	require.ErrorIs(t, err, errUnexpectedArguments)
	found, _, err := findCommand([]string{"config", "init"})
	require.NoError(t, err)
	require.False(t, found.isPlumbing)
}

func TestExampleConfigNeedsTheJiraKeys(t *testing.T) {
	t.Parallel()
	_, err := parseConfigText(string(exampleConfig))
	require.ErrorIs(t, err, errMissingConfigKey)
	require.ErrorContains(t, err, jiraURLKey)
}

func TestExampleConfigWithJiraGivesTheDefaults(t *testing.T) {
	t.Parallel()
	parsed := mustParseConfig(t, uncommentBlock(t, string(exampleConfig), "jira"))
	require.Equal(t, jiraConfig{
		URL:       "https://api.atlassian.com/ex/jira/<cloud ID>",
		User:      "user@example.com",
		TokenPath: "/home/user/.config/minime/jira-token",
	}, parsed.jira)
	want, err := picker.ParseProjectMasks(defaultProjectMasks)
	require.NoError(t, err)
	require.Equal(t, want, parsed.projectMasks)
	require.Equal(t, []picker.SessionCommand{ticketCommand}, parsed.sessionCommands)
	require.Nil(t, parsed.watchers)
	require.Empty(t, parsed.allowedDirs)
}

func TestExampleConfigSampleDirectoriesAreValid(t *testing.T) {
	t.Parallel()
	text := uncommentBlock(t, string(exampleConfig), "jira")
	text = uncommentBlock(t, text, allowedDirectoriesKey)
	require.Equal(t, []string{"/home/user/src/inbox", "/srv/work"}, mustParseConfig(t, text).allowedDirs)
}

func TestExampleConfigSampleCommandsAreValid(t *testing.T) {
	t.Parallel()
	text := uncommentBlock(t, string(exampleConfig), "jira")
	text = uncommentBlock(t, text, newSessionCommandsKey)
	commands, err := picker.NewSessionCommands([]picker.SessionCommandEntry{
		{Name: "triage", Prompt: "Run /mm:link-ticket {ticket} first. If it fails, stop and tell me.\nThen triage the ticket and propose a plan.\n"},
		{Name: "review", Prompt: "Review the last commit.\n", ShowIn: new("sessions")},
	})
	require.NoError(t, err)
	require.Equal(t, append(commands, ticketCommand), mustParseConfig(t, text).sessionCommands)
}

func TestExampleConfigSampleWatchersAreValid(t *testing.T) {
	t.Parallel()
	text := uncommentBlock(t, string(exampleConfig), "jira")
	watchers := mustParseConfig(t, uncommentBlock(t, text, "watchers")).watchers
	require.Positive(t, watchers.maxLiveSessions)
	require.NotNil(t, watchers.ticketMatcher)
}

func TestExampleConfigNamesEveryKey(t *testing.T) {
	t.Parallel()
	keys := configKeys(t, reflect.TypeFor[configDocument]())
	require.Contains(t, keys, "token-path")
	for _, key := range keys {
		require.Regexp(t, `(?m)^#?\s*(- )?`+regexp.QuoteMeta(key)+`:`, string(exampleConfig))
	}
}
