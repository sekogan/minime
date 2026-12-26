package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/picker"
	"github.com/sekogan/minime/plugin"
)

const (
	testJiraURL       = "https://api.atlassian.com/ex/jira/cloud-id"
	testJiraUser      = "user@example.com"
	testJiraTokenPath = "/secrets/jira-token"
)

// ticketCommand is the built-in command that ends every list of session
// commands.
var ticketCommand = picker.NewTicketCommand(plugin.LinkTicketSkill)

// jiraConfigText is a "jira" section with every required key.
var jiraConfigText = jiraConfigFor(testJiraURL, testJiraUser, testJiraTokenPath)

func jiraConfigFor(url, user, tokenPath string) string {
	return fmt.Sprintf("jira:\n  url: %q\n  user: %q\n  token-path: %q\n", url, user, tokenPath)
}

// writeConfig returns the config home of the new config file.
func writeConfig(t *testing.T, content string) string {
	t.Helper()
	configHomeDir := t.TempDir()
	path := filepath.Join(configHomeDir, relativeConfigPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return configHomeDir
}

// settingsLookup returns a lookup with a home directory, a data home and
// a config home whose config file has the content.
func settingsLookup(t *testing.T, content string) func(string) (string, bool) {
	t.Helper()
	return lookupIn(map[string]string{
		homeVariable:       "/home/user",
		dataHomeVariable:   "/data",
		configHomeVariable: writeConfig(t, content),
	})
}

// parseConfigText parses the text with the home directory "/home/user".
func parseConfigText(text string) (config, error) {
	return parseConfig(lookupIn(map[string]string{homeVariable: "/home/user"}), []byte(text))
}

func mustParseConfig(t *testing.T, text string) config {
	t.Helper()
	parsed, err := parseConfigText(text)
	require.NoError(t, err, "%q", text)
	return parsed
}

func commandNames(commands []picker.SessionCommand) []string {
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		names = append(names, command.Name())
	}
	return names
}

func TestBaseDirIsTheVariableOrAFallbackUnderHome(t *testing.T) {
	t.Parallel()
	const variable, fallbackDir = "XDG_TEST_HOME", "fallback"
	for _, test := range []struct {
		environment map[string]string
		wantDir     string
		err         error
	}{
		{environment: map[string]string{variable: "/xdg", homeVariable: "/home/user"}, wantDir: "/xdg"},
		{environment: map[string]string{variable: "/xdg"}, wantDir: "/xdg"},
		{environment: map[string]string{homeVariable: "/home/user"}, wantDir: "/home/user/fallback"},
		{environment: map[string]string{variable: "", homeVariable: "/home/user"}, wantDir: "/home/user/fallback"},
		{environment: map[string]string{}, err: errUnsetVariable},
		{environment: map[string]string{variable: "", homeVariable: ""}, err: errUnsetVariable},
		{environment: map[string]string{variable: "xdg", homeVariable: "/home/user"}, err: errRelativeBaseDir},
		{environment: map[string]string{homeVariable: "home/user"}, err: errRelativeBaseDir},
	} {
		baseDir, err := readBaseDir(lookupIn(test.environment), variable, fallbackDir)
		require.ErrorIs(t, err, test.err, "%v", test.environment)
		require.Equal(t, test.wantDir, baseDir, "%v", test.environment)
		if errors.Is(test.err, errUnsetVariable) {
			require.ErrorContains(t, err, variable)
			require.ErrorContains(t, err, homeVariable)
		}
	}
}

func TestDataDirectoryIsMinimeUnderTheDataHome(t *testing.T) {
	t.Parallel()
	dir, err := readDataDir(lookupIn(map[string]string{homeVariable: "/home/user"}))
	require.NoError(t, err)
	require.Equal(t, "/home/user/.local/share/minime", dir)
}

func TestConfigPathIsUnderTheConfigHome(t *testing.T) {
	t.Parallel()
	path, err := readConfigPath(lookupIn(map[string]string{homeVariable: "/home/user"}))
	require.NoError(t, err)
	require.Equal(t, "/home/user/.config/minime/config.yaml", path)
}

func TestMissingConfigFileIsAnErrorThatNamesThePath(t *testing.T) {
	t.Parallel()
	configHomeDir := t.TempDir()
	_, err := readConfig(lookupIn(map[string]string{configHomeVariable: configHomeDir}))
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorContains(t, err, filepath.Join(configHomeDir, relativeConfigPath))
}

func TestEveryConfigErrorNamesThePath(t *testing.T) {
	t.Parallel()
	for _, content := range []string{
		"jira: [",
		"",
		"project-masks: []\n",
		jiraConfigText + "project-masks: [acme]\n",
		jiraConfigText + "new-session-commands:\n  - name: develop\n",
	} {
		configHomeDir := writeConfig(t, content)
		_, err := readConfig(lookupIn(map[string]string{configHomeVariable: configHomeDir}))
		require.ErrorContains(t, err, "config file "+filepath.Join(configHomeDir, relativeConfigPath)+":", "%q", content)
	}
}

func TestConfigGivesItsValues(t *testing.T) {
	t.Parallel()
	parsed := mustParseConfig(t, jiraConfigText+`project-masks:
  - "acme-*.repo"
  - "*"
new-session-commands:
  - name: review
    prompt: |
      Review {ticket}.
  - name: develop
    prompt: /start-ticket-dev {ticket};
    show-in: ticket
  - name: explore
    prompt: look around
    show-in: sessions
  - name: "null"
    prompt: go
    show-in:
`)
	require.Equal(t, jiraConfig{URL: testJiraURL, User: testJiraUser, TokenPath: testJiraTokenPath}, parsed.jira)
	masks, err := picker.ParseProjectMasks([]string{"acme-*.repo", "*"})
	require.NoError(t, err)
	require.Equal(t, masks, parsed.projectMasks)
	commands, err := picker.NewSessionCommands([]picker.SessionCommandEntry{
		{Name: "review", Prompt: "Review {ticket}.\n"},
		{Name: "develop", Prompt: "/start-ticket-dev {ticket};", ShowIn: new("ticket")},
		{Name: "explore", Prompt: "look around", ShowIn: new("sessions")},
		{Name: "null", Prompt: "go"},
	})
	require.NoError(t, err)
	require.Equal(t, append(commands, ticketCommand), parsed.sessionCommands, "the list order is the order of the commands")
}

func TestTokenPathExpandsOnlyTheHomePrefix(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"~/secrets/token":  "/home/user/secrets/token",
		"/secrets/token":   "/secrets/token",
		"/secrets/~/token": "/secrets/~/token",
	} {
		require.Equal(t, want, mustParseConfig(t, jiraConfigFor(testJiraURL, testJiraUser, path)).jira.TokenPath, path)
	}
}

func TestTokenPathThatIsNotAbsoluteIsAnError(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"~", "~other/token", "$HOME/secrets/token", "secrets/token", "./token"} {
		_, err := parseConfigText(jiraConfigFor(testJiraURL, testJiraUser, path))
		require.ErrorIs(t, err, errRelativeTokenPath, path)
		require.ErrorContains(t, err, jiraTokenPathKey, path)
		require.ErrorContains(t, err, path)
	}
}

func TestOnlyAPathUnderHomeNeedsTheHomeDirectory(t *testing.T) {
	t.Parallel()
	_, err := parseConfig(lookupIn(nil), []byte(jiraConfigText))
	require.NoError(t, err)
	content := []byte(jiraConfigFor(testJiraURL, testJiraUser, "~/token"))
	_, err = parseConfig(lookupIn(nil), content)
	require.ErrorIs(t, err, errUnsetVariable)
	require.ErrorContains(t, err, jiraTokenPathKey)
	_, err = parseConfig(lookupIn(map[string]string{homeVariable: "home/user"}), content)
	require.ErrorIs(t, err, errRelativeHome)
}

func TestMissingRequiredKeyIsAnErrorThatNamesIt(t *testing.T) {
	t.Parallel()
	for content, key := range map[string]string{
		"jira:\n  user: user@example.com\n  token-path: /home/user/token\n":                 jiraURLKey,
		"jira:\n  url: https://example.com\n  token-path: /home/user/token\n":               jiraUserKey,
		"jira:\n  url: https://example.com\n  user: user@example.com\n":                     jiraTokenPathKey,
		"jira:\n  url: \"\"\n  user: user@example.com\n  token-path: /home/user/token\n":    jiraURLKey,
		"jira:\n  url: https://example.com\n  user: \"\"\n  token-path: /home/user/token\n": jiraUserKey,
		"jira:\n  url: https://example.com\n  user: user@example.com\n  token-path: \"\"\n": jiraTokenPathKey,
	} {
		_, err := parseConfigText(content)
		require.ErrorIs(t, err, errMissingConfigKey, "%q", content)
		require.ErrorContains(t, err, key, "%q", content)
	}
}

func TestUnknownKeyIsAnError(t *testing.T) {
	t.Parallel()
	for _, content := range []string{
		jiraConfigText + "unknown: 1\n",
		jiraConfigText + "  unknown: 1\n",
		jiraConfigText + "new-session-commands:\n  - name: a\n    prompt: b\n    unknown: c\n",
	} {
		_, err := parseConfigText(content)
		require.ErrorContains(t, err, "unknown", "%q", content)
	}
}

func TestOldKeyOfTheSessionCommandsIsAnUnknownKey(t *testing.T) {
	t.Parallel()
	const entries = ":\n  - name: develop\n    prompt: go\n"
	_, unknownErr := parseConfigText(jiraConfigText + "unknown" + entries)
	require.Error(t, unknownErr)
	_, err := parseConfigText(jiraConfigText + "ticket-session-prompts" + entries)
	require.EqualError(t, err, strings.ReplaceAll(unknownErr.Error(), "unknown", "ticket-session-prompts"))
}

func TestEmptyConfigIsAnError(t *testing.T) {
	t.Parallel()
	for _, content := range []string{"", "\n", "# only a comment\n"} {
		_, err := parseConfigText(content)
		require.ErrorIs(t, err, errEmptyConfig, "%q", content)
	}
}

func TestSecondYAMLDocumentIsAnError(t *testing.T) {
	t.Parallel()
	for _, second := range []string{"---\n" + jiraConfigText, "---\nunknown: 1\n", "---\n"} {
		_, err := parseConfigText(jiraConfigText + second)
		require.ErrorIs(t, err, errMultipleDocuments, "%q", second)
	}
}

func TestOptionalKeysHaveTheirDefaults(t *testing.T) {
	t.Parallel()
	defaults, err := picker.ParseProjectMasks(defaultProjectMasks)
	require.NoError(t, err)
	for _, content := range []string{jiraConfigText, jiraConfigText + "project-masks:\n"} {
		parsed := mustParseConfig(t, content)
		require.Equal(t, defaults, parsed.projectMasks, "%q", content)
		require.Equal(t, []picker.SessionCommand{ticketCommand}, parsed.sessionCommands, "%q", content)
	}
	require.Empty(t, mustParseConfig(t, jiraConfigText+"project-masks: []\n").projectMasks, "an empty list gives no masks")
}

func TestBadProjectMaskIsAnErrorThatNamesTheKey(t *testing.T) {
	t.Parallel()
	for _, content := range []string{
		"project-masks: [acme]\n",
		"project-masks: [\"*.git\", \"\"]\n",
		"project-masks: [\"a*b*\"]\n",
	} {
		_, err := parseConfigText(jiraConfigText + content)
		require.ErrorContains(t, err, projectMasksKey, "%q", content)
	}
	for _, content := range []string{"project-masks: \"*.git\"\n", "project-masks: {a: b}\n"} {
		_, err := parseConfigText(jiraConfigText + content)
		require.ErrorContains(t, err, "cannot unmarshal", "the decoder rejects a value that is not a list: %q", content)
	}
}

func TestBadSessionCommandNamesItsItem(t *testing.T) {
	t.Parallel()
	for _, item := range []string{
		"  - name: develop\n",
		"  - prompt: go\n",
		"  - name: develop\n    prompt: \"\"\n",
		"  - name: develop\n    prompt: go {title}\n",
		"  - name: a\n    prompt: c\n",
		"  - name: develop\n    prompt: go\n    show-in: both\n",
		"  - name: develop\n    prompt: go\n    show-in: \"\"\n",
	} {
		_, err := parseConfigText(jiraConfigText + "new-session-commands:\n  - name: a\n    prompt: b\n" + item)
		require.ErrorContains(t, err, newSessionCommandsKey+"[1]:", "%q", item)
	}
}

func TestAllowedDirectoriesAreAbsoluteOrUnderHome(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		"":                                       {},
		"allowed-directories:\n":                 {},
		"allowed-directories: []\n":              {},
		"allowed-directories: [/]\n":             {"/"},
		"allowed-directories: [~/]\n":            {"/home/user/"},
		"allowed-directories: [/srv/a, ~/src]\n": {"/srv/a", "/home/user/src"},
	} {
		require.Equal(t, want, mustParseConfig(t, jiraConfigText+text).allowedDirs, "%q", text)
	}
	for _, entry := range []string{`""`, "~", "src", "./src", "~other/src", "$HOME/src", ""} {
		_, err := parseConfigText(jiraConfigText + "allowed-directories:\n  - /srv/a\n  - " + entry + "\n")
		require.ErrorIs(t, err, errBadDirectory, "%q", entry)
		require.ErrorContains(t, err, allowedDirectoriesKey+"[1]:", "%q", entry)
	}
	_, err := parseConfig(lookupIn(nil), []byte(jiraConfigText+"allowed-directories: [~/src]\n"))
	require.ErrorIs(t, err, errUnsetVariable)
	require.ErrorContains(t, err, allowedDirectoriesKey+"[0]:")
}

func TestPickerSettingsComeFromTheConfigFile(t *testing.T) {
	t.Parallel()
	settings, err := readPickerSettings(settingsLookup(t, jiraConfigText+"allowed-directories: [~/src]\nnew-session-commands:\n  - name: develop\n    prompt: go\n"), "/bin/mm")
	require.NoError(t, err)
	require.Equal(t, []string{"curb", "claude"}, settings.launch.InstanceCommand)
	require.Equal(t, "/bin/mm", settings.launch.BinaryPath)
	require.Equal(t, jiraConfig{URL: testJiraURL, User: testJiraUser, TokenPath: testJiraTokenPath}, settings.jira)
	require.Equal(t, "/home/user", settings.homeDir)
	require.Equal(t, filepath.Join("/data", dataDirName), settings.dataDir)
	require.True(t, strings.HasPrefix(settings.pluginVersionsDir, settings.dataDir+"/"))
	require.Equal(t, []string{"develop", ticketCommand.Name()}, commandNames(settings.sessionCommands))
	require.Equal(t, []string{"/home/user/src"}, settings.allowedDirs)
}

func TestPickerSettingsRejectABadConfigFile(t *testing.T) {
	t.Parallel()
	for content, key := range map[string]string{
		"jira:\n  url: " + testJiraURL + "\n":                         jiraUserKey,
		jiraConfigText + "project-masks: [acme]\n":                    projectMasksKey,
		jiraConfigText + "new-session-commands:\n  - name: develop\n": newSessionCommandsKey,
	} {
		_, err := readPickerSettings(settingsLookup(t, content), "/bin/mm")
		require.ErrorContains(t, err, key, "%q", content)
	}
	_, err := readPickerSettings(lookupIn(map[string]string{
		homeVariable:       "/home/user",
		configHomeVariable: t.TempDir(),
	}), "/bin/mm")
	require.ErrorIs(t, err, os.ErrNotExist)
}
