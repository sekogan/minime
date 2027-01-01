package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/picker"
	"github.com/sekogan/minime/plugin"
)

// ticketCommand is the built-in command that ends every list of session
// commands.
var ticketCommand = picker.NewTicketCommand(plugin.LinkTicketSkill)

// minimalConfigText holds every required key and no other one. It ends inside
// the section "automatic-starts". So a test can append more keys of it.
const minimalConfigText = startCommandConfig + "automatic-starts:\n  max-running-sessions: 5\n"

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

func commandTitles(commands []picker.SessionCommand) []string {
	titles := make([]string, 0, len(commands))
	for _, command := range commands {
		titles = append(titles, command.Title())
	}
	return titles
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
		"tmux: [",
		"",
		"project-masks: []\n",
		minimalConfigText + "project-masks: [acme]\n",
		minimalConfigText + "new-session-commands:\n  - title: develop\n",
	} {
		configHomeDir := writeConfig(t, content)
		_, err := readConfig(lookupIn(map[string]string{configHomeVariable: configHomeDir}))
		require.ErrorContains(t, err, "config file "+filepath.Join(configHomeDir, relativeConfigPath)+":", "%q", content)
	}
}

func TestConfigGivesItsValues(t *testing.T) {
	t.Parallel()
	parsed := mustParseConfig(t, minimalConfigText+`project-masks:
  - "acme-*.repo"
  - "*"
new-session-commands:
  - title: review
    prompt: |
      Review {ticket}.
  - title: develop
    prompt: /start-ticket-dev {ticket};
    show-in: ticket
    directory: ~/src
  - title: explore
    directory: /srv/work
    prompt: look around
    show-in: sessions
  - title: "null"
    prompt: go
    show-in:
`)
	require.Equal(t, 5, parsed.startLimits.MaxInstances)
	masks, err := picker.ParseProjectMasks([]string{"acme-*.repo", "*"})
	require.NoError(t, err)
	require.Equal(t, masks, parsed.projectMasks)
	commands, err := picker.NewSessionCommands([]picker.SessionCommandEntry{
		{Title: "review", Prompt: "Review {ticket}.\n"},
		{Title: "develop", Prompt: "/start-ticket-dev {ticket};", ShowIn: new("ticket"), Dir: "/home/user/src"},
		{Title: "explore", Prompt: "look around", ShowIn: new("sessions"), Dir: "/srv/work"},
		{Title: "null", Prompt: "go"},
	})
	require.NoError(t, err)
	require.Equal(t, append(commands, ticketCommand), parsed.sessionCommands, "the list order is the order of the commands")
}

func TestSessionLimitIsRequiredAndPositive(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]error{
		"project-masks: []\n":                              errMissingConfigKey,
		"automatic-starts:\n":                              errMissingConfigKey,
		"automatic-starts: {}\n":                           errMissingConfigKey,
		"automatic-starts: {burst: 1}\n":                   errMissingConfigKey,
		"automatic-starts: {max-running-sessions: }\n":     errMissingConfigKey,
		"automatic-starts: {max-running-sessions: null}\n": errMissingConfigKey,
		"automatic-starts: {max-running-sessions: 0}\n":    errBadLimit,
		"automatic-starts: {max-running-sessions: -1}\n":   errBadLimit,
	} {
		_, err := parseConfigText(text)
		require.ErrorIs(t, err, want, "%q", text)
		require.ErrorContains(t, err, maxRunningSessionsKey, "%q", text)
	}
	require.Equal(t, 1, mustParseConfig(t, startCommandConfig+"automatic-starts: {max-running-sessions: 1}\n").startLimits.MaxInstances)
}

func TestOptionalLimitsHaveDefaultsAndArePositive(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]model.StartRate{
		"":                            {Burst: 20, PerHour: 2},
		"  burst: 1\n":                {Burst: 1, PerHour: 2},
		"  per-hour: 7\n":             {Burst: 20, PerHour: 7},
		"  per-hour: 1\n  burst: 3\n": {Burst: 3, PerHour: 1},
	} {
		require.Equal(t, want, mustParseConfig(t, minimalConfigText+text).startLimits.Rate, "%q", text)
	}
	require.Equal(t, 50, mustParseConfig(t, minimalConfigText).maxPending)
	require.Equal(t, 1, mustParseConfig(t, minimalConfigText+"  max-pending-sessions: 1\n").maxPending)
	for text, key := range map[string]string{
		"  burst: %s\n":                startBurstKey,
		"  per-hour: %s\n":             startsPerHourKey,
		"  max-pending-sessions: %s\n": maxPendingKey,
	} {
		for value, want := range map[string]error{"0": errBadLimit, "-1": errBadLimit, "": errMissingConfigKey, "null": errMissingConfigKey} {
			_, err := parseConfigText(minimalConfigText + fmt.Sprintf(text, value))
			require.ErrorIs(t, err, want, "%s: %q", key, value)
			require.ErrorContains(t, err, key, "%q", value)
		}
		_, err := parseConfigText(minimalConfigText + fmt.Sprintf(text, "many"))
		require.ErrorContains(t, err, "cannot unmarshal", key)
	}
}

func TestRetentionPeriodsAreDaysOrYears(t *testing.T) {
	t.Parallel()
	defaults := model.RetentionPeriods{Sessions: 30 * day, Tickets: 365 * day}
	for text, want := range map[string]model.RetentionPeriods{
		"":                                 defaults,
		"retention: {}\n":                  defaults,
		"retention: {sessions: 1d}\n":      {Sessions: 24 * time.Hour, Tickets: defaults.Tickets},
		"retention: {tickets: 100y}\n":     {Sessions: defaults.Sessions, Tickets: 100 * 365 * day},
		"retention:\n  sessions: \"2y\"\n": {Sessions: 2 * 365 * day, Tickets: defaults.Tickets},
		"retention: {tickets: 106751d}\n":  {Sessions: defaults.Sessions, Tickets: 106751 * day},
		"retention: {tickets: 292y}\n":     {Sessions: defaults.Sessions, Tickets: 292 * 365 * day},
	} {
		require.Equal(t, want, mustParseConfig(t, minimalConfigText+text).retention, "%q", text)
	}
}

func TestBadRetentionPeriodIsAnErrorThatNamesTheKey(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]string{"sessions": sessionRetentionKey, "tickets": ticketRetentionKey} {
		for value, want := range map[string]error{
			"": errMissingConfigKey, "null": errMissingConfigKey,
			`""`: errBadPeriod, "0d": errBadPeriod, "0y": errBadPeriod, "-1d": errBadPeriod, "+1d": errBadPeriod, "30": errBadPeriod,
			"d": errBadPeriod, "1.5d": errBadPeriod, "1 d": errBadPeriod, `" 1d"`: errBadPeriod, `"1d\n"`: errBadPeriod,
			"12h": errBadPeriod, "1D": errBadPeriod, "1y30d": errBadPeriod, "never": errBadPeriod,
			"106752d": errLongPeriod, "293y": errLongPeriod, "99999999999999999999d": errLongPeriod,
		} {
			_, err := parseConfigText(minimalConfigText + "retention:\n  " + name + ": " + value + "\n")
			require.ErrorIs(t, err, want, "%s: %q", key, value)
			require.ErrorContains(t, err, key, "%q", value)
		}
	}
}

func TestUnknownKeyIsAnError(t *testing.T) {
	t.Parallel()
	for _, content := range []string{
		minimalConfigText + "unknown: 1\n",
		minimalConfigText + "tmux:\n  unknown: 1\n",
		minimalConfigText + "  unknown: 1\n",
		minimalConfigText + "retention:\n  unknown: 1d\n",
		minimalConfigText + "new-session-commands:\n  - title: a\n    prompt: b\n    unknown: c\n",
	} {
		_, err := parseConfigText(content)
		require.ErrorContains(t, err, "unknown", "%q", content)
	}
}

func TestOldKeyOfTheSessionCommandsIsAnUnknownKey(t *testing.T) {
	t.Parallel()
	const entries = ":\n  - title: develop\n    prompt: go\n"
	_, unknownErr := parseConfigText(minimalConfigText + "unknown" + entries)
	require.Error(t, unknownErr)
	_, err := parseConfigText(minimalConfigText + "ticket-session-prompts" + entries)
	require.EqualError(t, err, strings.ReplaceAll(unknownErr.Error(), "unknown", "ticket-session-prompts"))
}

func TestLimitAtTheTopLevelIsAnUnknownKey(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"max-live-sessions", "max-running-sessions", "max-pending-sessions", "burst", "per-hour"} {
		for _, content := range []string{key + ": 5\n", minimalConfigText + key + ": 5\n"} {
			_, err := parseConfigText(content)
			require.ErrorContains(t, err, "field "+key+" not found", "%q", content)
		}
	}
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
	for _, second := range []string{"---\n" + minimalConfigText, "---\nunknown: 1\n", "---\n"} {
		_, err := parseConfigText(minimalConfigText + second)
		require.ErrorIs(t, err, errMultipleDocuments, "%q", second)
	}
}

func TestOptionalKeysHaveTheirDefaults(t *testing.T) {
	t.Parallel()
	defaults, err := picker.ParseProjectMasks(defaultProjectMasks)
	require.NoError(t, err)
	for _, content := range []string{minimalConfigText, minimalConfigText + "project-masks:\n"} {
		parsed := mustParseConfig(t, content)
		require.Equal(t, defaults, parsed.projectMasks, "%q", content)
		require.Equal(t, []picker.SessionCommand{ticketCommand}, parsed.sessionCommands, "%q", content)
	}
	require.Empty(t, mustParseConfig(t, minimalConfigText+"project-masks: []\n").projectMasks, "an empty list gives no masks")
}

func TestBadProjectMaskIsAnErrorThatNamesTheKey(t *testing.T) {
	t.Parallel()
	for _, content := range []string{
		"project-masks: [acme]\n",
		"project-masks: [\"*.git\", \"\"]\n",
		"project-masks: [\"a*b*\"]\n",
	} {
		_, err := parseConfigText(minimalConfigText + content)
		require.ErrorContains(t, err, projectMasksKey, "%q", content)
	}
	for _, content := range []string{"project-masks: \"*.git\"\n", "project-masks: {a: b}\n"} {
		_, err := parseConfigText(minimalConfigText + content)
		require.ErrorContains(t, err, "cannot unmarshal", "the decoder rejects a value that is not a list: %q", content)
	}
}

func TestBadSessionCommandNamesItsItem(t *testing.T) {
	t.Parallel()
	for _, item := range []string{
		"  - title: develop\n",
		"  - prompt: go\n",
		"  - title: develop\n    prompt: \"\"\n",
		"  - title: develop\n    prompt: go {title}\n",
		"  - title: a\n    prompt: c\n",
		"  - title: develop\n    prompt: go\n    show-in: both\n",
		"  - title: develop\n    prompt: go\n    show-in: \"\"\n",
	} {
		_, err := parseConfigText(minimalConfigText + "new-session-commands:\n  - title: a\n    prompt: b\n" + item)
		require.ErrorContains(t, err, newSessionCommandsKey+"[1]:", "%q", item)
	}
}

func TestDirectoryOfASessionCommandIsAbsoluteOrUnderHome(t *testing.T) {
	t.Parallel()
	const entries = "new-session-commands:\n  - title: a\n    prompt: b\n  - title: develop\n    prompt: go\n    directory: "
	for _, value := range []string{"", "null", "~", `""`, "src", "./src", "~other/src", "$HOME/src"} {
		_, err := parseConfigText(minimalConfigText + entries + value + "\n")
		require.ErrorIs(t, err, errBadDirectory, "%q", value)
		require.ErrorContains(t, err, newSessionCommandsKey+"[1]: directory:", "%q", value)
	}
	_, err := parseConfigText(minimalConfigText + entries + "[/src]\n")
	require.ErrorContains(t, err, newSessionCommandsKey+"[1]: directory:")
	_, err = parseConfig(lookupIn(nil), []byte(minimalConfigText+entries+"~/src\n"))
	require.ErrorIs(t, err, errUnsetVariable)
	_, err = parseConfig(lookupIn(nil), []byte(minimalConfigText+entries+"/srv/missing\n"))
	require.NoError(t, err)
}

func TestNameOfASessionCommandIsAnUnknownKey(t *testing.T) {
	t.Parallel()
	_, err := parseConfigText(minimalConfigText + "new-session-commands:\n  - name: develop\n    prompt: go\n")
	require.ErrorContains(t, err, "field name not found")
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
		require.Equal(t, want, mustParseConfig(t, minimalConfigText+text).allowedDirs, "%q", text)
	}
	for _, entry := range []string{`""`, "~", "src", "./src", "~other/src", "$HOME/src", ""} {
		_, err := parseConfigText(minimalConfigText + "allowed-directories:\n  - /srv/a\n  - " + entry + "\n")
		require.ErrorIs(t, err, errBadDirectory, "%q", entry)
		require.ErrorContains(t, err, allowedDirectoriesKey+"[1]:", "%q", entry)
	}
	_, err := parseConfig(lookupIn(nil), []byte(minimalConfigText+"allowed-directories: [~/src]\n"))
	require.ErrorIs(t, err, errUnsetVariable)
	require.ErrorContains(t, err, allowedDirectoriesKey+"[0]:")
	_, err = parseConfig(lookupIn(map[string]string{homeVariable: "home/user"}), []byte(minimalConfigText+"allowed-directories: [~/src]\n"))
	require.ErrorIs(t, err, errRelativeHome)
	_, err = parseConfig(lookupIn(nil), []byte(minimalConfigText+"allowed-directories: [/srv/a]\n"))
	require.NoError(t, err)
}

func TestPickerSettingsComeFromTheConfigFile(t *testing.T) {
	t.Parallel()
	settings, err := readPickerSettings(settingsLookup(t, minimalConfigText+"allowed-directories: [~/src]\nnew-session-commands:\n  - title: develop\n    prompt: go\n"), "/bin/mm")
	require.NoError(t, err)
	require.NotZero(t, settings.launch.StartCommand)
	require.Equal(t, "/bin/mm", settings.launch.BinaryPath)
	require.Equal(t, "/home/user", settings.launch.HomeDir)
	require.Equal(t, 5, settings.startLimits.MaxInstances)
	require.Equal(t, model.StartRate{Burst: 20, PerHour: 2}, settings.startLimits.Rate)
	require.Equal(t, 50, settings.maxPending)
	require.Equal(t, model.RetentionPeriods{Sessions: 30 * day, Tickets: 365 * day}, settings.retention)
	require.Equal(t, "/home/user", settings.homeDir)
	require.Equal(t, filepath.Join("/data", dataDirName), settings.dataDir)
	require.True(t, strings.HasPrefix(settings.pluginVersionsDir, settings.dataDir+"/"))
	require.Equal(t, []string{"develop", ticketCommand.Title()}, commandTitles(settings.sessionCommands))
	require.Equal(t, []string{"/home/user/src"}, settings.allowedDirs)
}

func TestStartCommandIsRequired(t *testing.T) {
	t.Parallel()
	const otherKeys = "automatic-starts:\n  max-running-sessions: 5\n"
	for _, text := range []string{"", "start-command:\n", "start-command: \"\"\n", "start-command: \" \\n\"\n"} {
		_, err := parseConfigText(text + otherKeys)
		require.ErrorIs(t, err, errMissingConfigKey, "%q", text)
		require.ErrorContains(t, err, startCommandKey, "%q", text)
	}
	_, err := parseConfigText("start-command: claude {{.AgentArgs\n" + otherKeys)
	require.ErrorContains(t, err, startCommandKey+": ")
}

func TestPickerSettingsRejectABadConfigFile(t *testing.T) {
	t.Parallel()
	for content, key := range map[string]string{
		"project-masks: []\n":                                             maxRunningSessionsKey,
		minimalConfigText + "project-masks: [acme]\n":                     projectMasksKey,
		minimalConfigText + "new-session-commands:\n  - title: develop\n": newSessionCommandsKey,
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
