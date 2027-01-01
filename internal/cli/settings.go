package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/picker"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/plugin"
)

// The variables that place the data directory and the config file. The
// data directory holds the files of the model, the bridge directories
// and the plugin.
const (
	dataHomeVariable   = "XDG_DATA_HOME"
	configHomeVariable = "XDG_CONFIG_HOME"
	homeVariable       = "HOME"
	dataDirName        = "minime"
)

// defaultDataHomeDir and defaultConfigHomeDir are the data home and the
// config home under the home directory when their variables are unset.
var (
	defaultDataHomeDir   = filepath.Join(".local", "share")
	defaultConfigHomeDir = ".config"
)

// homePrefix starts a path under the home directory.
const homePrefix = "~/"

// relativeConfigPath is the path of the config file under the config home.
var relativeConfigPath = filepath.Join("minime", "config.yaml")

// defaultProjectMasks are the project masks when the config file has no
// key "project-masks".
var defaultProjectMasks = []string{"*.git"}

// defaultTmuxServer is the name of the tmux server when the config file
// has no key "tmux.server".
const defaultTmuxServer = "minime"

// The limits when the config file does not have their keys.
const (
	defaultStartBurst    = 20
	defaultStartsPerHour = 2
	defaultMaxPending    = 50
)

const (
	defaultSessionRetention = "30d"
	defaultTicketRetention  = "1y"
)

const (
	dayUnit     = "d"
	yearUnit    = "y"
	day         = 24 * time.Hour
	daysPerYear = 365
)

// The keys of the config file that the errors name.
const (
	startCommandKey       = "start-command"
	tmuxServerKey         = "tmux.server"
	projectMasksKey       = "project-masks"
	newSessionCommandsKey = "new-session-commands"
	allowedDirectoriesKey = "allowed-directories"
	backgroundWatcherKey  = "background-watcher"
	maxRunningSessionsKey = "automatic-starts.max-running-sessions"
	maxPendingKey         = "automatic-starts.max-pending-sessions"
	startBurstKey         = "automatic-starts.burst"
	startsPerHourKey      = "automatic-starts.per-hour"
	sessionRetentionKey   = "retention.sessions"
	ticketRetentionKey    = "retention.tickets"
)

var periodPattern = regexp.MustCompile("^([1-9][0-9]*)([" + dayUnit + yearUnit + "])$")

var (
	errUnsetVariable     = errors.New("required environment variable is unset")
	errRelativeBaseDir   = errors.New("the base directory is not an absolute path")
	errRelativeHome      = errors.New("the home directory is not an absolute path")
	errEmptyConfig       = errors.New("the config file is empty")
	errMultipleDocuments = errors.New("the config file holds more than one YAML document")
	errMissingConfigKey  = errors.New("required key of the config file is missing")
	errBadLimit          = errors.New("the limit is not positive")
	errBadPeriod         = errors.New(`the period is not a positive whole number followed by "d" or "y"`)
	errLongPeriod        = errors.New("the period is too long")
	errBadDirectory      = errors.New(`the directory starts with neither "/" nor "~/"`)
)

// config holds the checked settings of the config file.
type config struct {
	startCommand          launch.StartCommand
	tmuxServer            tmux.ServerName
	isBackgroundWatcherOn bool
	projectMasks          []picker.ProjectMask
	// sessionCommands ends with the built-in command for a ticket.
	sessionCommands []picker.SessionCommand
	// allowedDirs holds absolute paths. An agent can add a session only in
	// one of them or below it.
	allowedDirs []string
	// startLimits holds only positive numbers.
	startLimits model.StartLimits
	// maxPending is the most sessions that can wait after a request of an
	// agent. It is positive.
	maxPending int
	// retention holds only positive periods.
	retention model.RetentionPeriods
	// modTime is the modification time of the file from before the read.
	modTime time.Time
}

// configDocument is the content of the config file. Its format is YAML.
// Every key is listed here. An unknown key is an error.
type configDocument struct {
	StartCommand string     `yaml:"start-command"`
	Tmux         tmuxConfig `yaml:"tmux"`
	// ProjectMasks is nil if the key is absent or null.
	ProjectMasks       *[]string              `yaml:"project-masks"`
	NewSessionCommands []sessionCommandConfig `yaml:"new-session-commands"`
	// AllowedDirectories holds nil for an entry without a value. YAML reads
	// a plain "~" as such an entry.
	AllowedDirectories []*string `yaml:"allowed-directories"`
	// BackgroundWatcher is nil if the key has no value. It points to true if
	// the key is absent.
	BackgroundWatcher *bool                 `yaml:"background-watcher"`
	AutomaticStarts   automaticStartsConfig `yaml:"automatic-starts"`
	Retention         retentionConfig       `yaml:"retention"`
}

type tmuxConfig struct {
	// Server points to defaultTmuxServer before the decoding. So it is nil
	// only if the key has no value.
	Server *string `yaml:"server"`
}

// automaticStartsConfig holds the defaults of the optional keys before the
// decoding. So the field of such a key is nil only if the key has no value.
type automaticStartsConfig struct {
	// MaxRunningSessions is nil if the key is absent or null.
	MaxRunningSessions *int `yaml:"max-running-sessions"`
	MaxPendingSessions *int `yaml:"max-pending-sessions"`
	Burst              *int `yaml:"burst"`
	PerHour            *int `yaml:"per-hour"`
}

// retentionConfig holds the defaults before the decoding. So a field is nil only
// if its key has no value.
type retentionConfig struct {
	Sessions *string `yaml:"sessions"`
	Tickets  *string `yaml:"tickets"`
}

// sessionCommandConfig is one session command of the config file.
type sessionCommandConfig struct {
	Title  string `yaml:"title"`
	Prompt string `yaml:"prompt"`
	// Directory is the zero node if the key is absent. So a key without a
	// value differs from an absent key.
	Directory yaml.Node `yaml:"directory"`
	// ShowIn is nil if the key is absent or null.
	ShowIn *string `yaml:"show-in"`
}

func requiredVariable(lookupEnv func(string) (string, bool), name string) (string, error) {
	value, ok := lookupEnv(name)
	if !ok || value == "" {
		return "", fmt.Errorf("%w: %s", errUnsetVariable, name)
	}
	return value, nil
}

// readBaseDir returns fallbackDir under HOME if the variable is unset or
// empty. The result must be absolute.
func readBaseDir(lookupEnv func(string) (string, bool), variable, fallbackDir string) (string, error) {
	baseDir, ok := lookupEnv(variable)
	name := variable
	if !ok || baseDir == "" {
		homeDir, err := requiredVariable(lookupEnv, homeVariable)
		if err != nil {
			return "", fmt.Errorf("%w. %s is unset too", err, variable)
		}
		baseDir = filepath.Join(homeDir, fallbackDir)
		name = homeVariable
	}
	if !filepath.IsAbs(baseDir) {
		return "", fmt.Errorf("%w: %s gives %q", errRelativeBaseDir, name, baseDir)
	}
	return baseDir, nil
}

func readDataDir(lookupEnv func(string) (string, bool)) (string, error) {
	dataHomeDir, err := readBaseDir(lookupEnv, dataHomeVariable, defaultDataHomeDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dataHomeDir, dataDirName), nil
}

// readConfigPath returns the path of the config file. It follows the rule
// of os.UserConfigDir.
func readConfigPath(lookupEnv func(string) (string, bool)) (string, error) {
	configHomeDir, err := readBaseDir(lookupEnv, configHomeVariable, defaultConfigHomeDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(configHomeDir, relativeConfigPath), nil
}

func readHomeDir(lookupEnv func(string) (string, bool)) (string, error) {
	homeDir, err := requiredVariable(lookupEnv, homeVariable)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(homeDir) {
		return "", fmt.Errorf("%w: %s gives %q", errRelativeHome, homeVariable, homeDir)
	}
	return homeDir, nil
}

// expandHome replaces "~" with HOME in a path that starts with "~/". Any
// other path does not need HOME.
func expandHome(lookupEnv func(string) (string, bool), path string) (string, error) {
	if !strings.HasPrefix(path, homePrefix) {
		return path, nil
	}
	homeDir, err := readHomeDir(lookupEnv)
	if err != nil {
		return "", err
	}
	return homeDir + strings.TrimPrefix(path, "~"), nil
}

// readConfig reads and checks the config file. Every error names the path
// of the file.
func readConfig(lookupEnv func(string) (string, bool)) (config, error) {
	path, err := readConfigPath(lookupEnv)
	if err != nil {
		return config{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return config{}, fmt.Errorf("read the config file: %w", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return config{}, fmt.Errorf("read the config file: %w", err)
	}
	parsed, err := parseConfig(lookupEnv, content)
	if err != nil {
		return config{}, fmt.Errorf("config file %s: %w", path, err)
	}
	parsed.modTime = info.ModTime()
	return parsed, nil
}

// parseConfig decodes and checks the content of a config file. An unknown
// key is an error.
func parseConfig(lookupEnv func(string) (string, bool), content []byte) (config, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	document := configDocument{
		Tmux:              tmuxConfig{Server: new(defaultTmuxServer)},
		BackgroundWatcher: new(true),
		AutomaticStarts: automaticStartsConfig{
			MaxPendingSessions: new(defaultMaxPending),
			Burst:              new(defaultStartBurst),
			PerHour:            new(defaultStartsPerHour),
		},
		Retention: retentionConfig{Sessions: new(defaultSessionRetention), Tickets: new(defaultTicketRetention)},
	}
	err := decoder.Decode(&document)
	if errors.Is(err, io.EOF) {
		return config{}, errEmptyConfig
	}
	if err != nil {
		return config{}, err
	}
	var next yaml.Node
	err = decoder.Decode(&next)
	if !errors.Is(err, io.EOF) {
		return config{}, errMultipleDocuments
	}
	if document.Tmux.Server == nil {
		return config{}, fmt.Errorf("%w: %s", errMissingConfigKey, tmuxServerKey)
	}
	tmuxServer, err := tmux.ParseServerName(*document.Tmux.Server)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", tmuxServerKey, err)
	}
	if document.BackgroundWatcher == nil {
		return config{}, fmt.Errorf("%w: %s", errMissingConfigKey, backgroundWatcherKey)
	}
	masks, err := parseProjectMasks(document.ProjectMasks)
	if err != nil {
		return config{}, err
	}
	commands, err := parseSessionCommands(lookupEnv, document.NewSessionCommands)
	if err != nil {
		return config{}, err
	}
	allowedDirs, err := parseAllowedDirectories(lookupEnv, document.AllowedDirectories)
	if err != nil {
		return config{}, err
	}
	maxRunningSessions, err := parseLimit(maxRunningSessionsKey, document.AutomaticStarts.MaxRunningSessions)
	if err != nil {
		return config{}, err
	}
	maxPending, err := parseLimit(maxPendingKey, document.AutomaticStarts.MaxPendingSessions)
	if err != nil {
		return config{}, err
	}
	startBurst, err := parseLimit(startBurstKey, document.AutomaticStarts.Burst)
	if err != nil {
		return config{}, err
	}
	startsPerHour, err := parseLimit(startsPerHourKey, document.AutomaticStarts.PerHour)
	if err != nil {
		return config{}, err
	}
	sessionRetention, err := parsePeriod(sessionRetentionKey, document.Retention.Sessions)
	if err != nil {
		return config{}, err
	}
	ticketRetention, err := parsePeriod(ticketRetentionKey, document.Retention.Tickets)
	if err != nil {
		return config{}, err
	}
	if isBlank(document.StartCommand) {
		return config{}, fmt.Errorf("%w: %s", errMissingConfigKey, startCommandKey)
	}
	startCommand, err := launch.ParseStartCommand(document.StartCommand)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", startCommandKey, err)
	}
	return config{
		startCommand:          startCommand,
		tmuxServer:            tmuxServer,
		isBackgroundWatcherOn: *document.BackgroundWatcher,
		projectMasks:          masks,
		sessionCommands:       commands,
		allowedDirs:           allowedDirs,
		startLimits:           model.StartLimits{MaxInstances: maxRunningSessions, Rate: model.StartRate{Burst: startBurst, PerHour: startsPerHour}},
		maxPending:            maxPending,
		retention:             model.RetentionPeriods{Sessions: sessionRetention, Tickets: ticketRetention},
	}, nil
}

func parseProjectMasks(texts *[]string) ([]picker.ProjectMask, error) {
	if texts == nil {
		texts = &defaultProjectMasks
	}
	masks, err := picker.ParseProjectMasks(*texts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", projectMasksKey, err)
	}
	return masks, nil
}

// parseAllowedDirectories does not look at the file system. A directory can
// be created later.
func parseAllowedDirectories(lookupEnv func(string) (string, bool), entries []*string) ([]string, error) {
	allowedDirs := make([]string, 0, len(entries))
	for i, entry := range entries {
		allowedDir, err := parseDirectory(lookupEnv, entry)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", allowedDirectoriesKey, i, err)
		}
		allowedDirs = append(allowedDirs, allowedDir)
	}
	return allowedDirs, nil
}

// parseDirectory returns an absolute path. A nil text stands for a missing
// value. That is an error.
func parseDirectory(lookupEnv func(string) (string, bool), text *string) (string, error) {
	if text == nil {
		return "", fmt.Errorf("%w: it has no value", errBadDirectory)
	}
	dir, err := expandHome(lookupEnv, *text)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%w: %q", errBadDirectory, *text)
	}
	return dir, nil
}

// parseLimit takes nil for a key without a value. That is an error.
func parseLimit(key string, limit *int) (int, error) {
	if limit == nil {
		return 0, fmt.Errorf("%w: %s", errMissingConfigKey, key)
	}
	if *limit < 1 {
		return 0, fmt.Errorf("%s: %w: %d", key, errBadLimit, *limit)
	}
	return *limit, nil
}

// parsePeriod takes nil for a key without a value. That is an error. A year has
// 365 days.
func parsePeriod(key string, text *string) (time.Duration, error) {
	if text == nil {
		return 0, fmt.Errorf("%w: %s", errMissingConfigKey, key)
	}
	match := periodPattern.FindStringSubmatch(*text)
	if match == nil {
		return 0, fmt.Errorf("%s: %w: %q", key, errBadPeriod, *text)
	}
	unit := day
	if match[2] == yearUnit {
		unit = daysPerYear * day
	}
	count, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || count > int64(math.MaxInt64/unit) {
		return 0, fmt.Errorf("%s: %w: %q", key, errLongPeriod, *text)
	}
	return time.Duration(count) * unit, nil
}

// parseSessionCommands does not look at the file system. A directory can be
// created later.
func parseSessionCommands(lookupEnv func(string) (string, bool), entries []sessionCommandConfig) ([]picker.SessionCommand, error) {
	commandEntries := make([]picker.SessionCommandEntry, 0, len(entries))
	for i, entry := range entries {
		dir, err := parseCommandDirectory(lookupEnv, entry.Directory)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: directory: %w", newSessionCommandsKey, i, err)
		}
		commandEntries = append(commandEntries, picker.SessionCommandEntry{Title: entry.Title, Prompt: entry.Prompt, Dir: dir, ShowIn: entry.ShowIn})
	}
	commands, err := picker.NewSessionCommands(commandEntries)
	var bad *picker.BadSessionCommandError
	if errors.As(err, &bad) {
		return nil, fmt.Errorf("%s[%d]: %w", newSessionCommandsKey, bad.Index, bad.Err)
	}
	if err != nil {
		return nil, err
	}
	return append(commands, picker.NewTicketCommand(plugin.LinkTicketSkill)), nil
}

// parseCommandDirectory returns an empty path for the zero node.
func parseCommandDirectory(lookupEnv func(string) (string, bool), node yaml.Node) (string, error) {
	if node.IsZero() {
		return "", nil
	}
	var text *string
	err := node.Decode(&text)
	if err != nil {
		return "", err
	}
	return parseDirectory(lookupEnv, text)
}
