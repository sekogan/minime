package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/sekogan/minime/internal/picker"
	"github.com/sekogan/minime/internal/tmux"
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

// The keys of the config file that the errors name.
const (
	jiraURLKey             = "jira.url"
	jiraUserKey            = "jira.user"
	jiraTokenPathKey       = "jira.token-path"
	tmuxServerKey          = "tmux.server"
	projectMasksKey        = "project-masks"
	ticketSessionPromptKey = "ticket-session-prompts"
	maxLiveSessionsKey     = "watchers.max-live-sessions"
	jiraRulesKey           = "watchers.jira.rules"
)

var (
	errUnsetVariable     = errors.New("required environment variable is unset")
	errRelativeBaseDir   = errors.New("the base directory is not an absolute path")
	errRelativeHome      = errors.New("the home directory is not an absolute path")
	errEmptyConfig       = errors.New("the config file is empty")
	errMultipleDocuments = errors.New("the config file holds more than one YAML document")
	errMissingConfigKey  = errors.New("required key of the config file is missing")
)

// config holds the checked settings of the config file.
type config struct {
	jira           jiraConfig
	tmuxServer     tmux.ServerName
	projectMasks   []picker.ProjectMask
	sessionPrompts []picker.SessionPrompt
	// watchers is nil if the config file has no section "watchers".
	watchers *watcherSettings
}

// configDocument is the content of the config file. Its format is YAML.
// Every key is listed here. An unknown key is an error.
type configDocument struct {
	Jira jiraConfig `yaml:"jira"`
	Tmux tmuxConfig `yaml:"tmux"`
	// ProjectMasks is nil if the key is absent or null.
	ProjectMasks         *[]string             `yaml:"project-masks"`
	TicketSessionPrompts []sessionPromptConfig `yaml:"ticket-session-prompts"`
	// Watchers is nil if the key is absent or null.
	Watchers *watchersConfig `yaml:"watchers"`
}

// jiraConfig holds the access to Jira. Every key is required.
type jiraConfig struct {
	URL       string `yaml:"url"`
	User      string `yaml:"user"`
	TokenPath string `yaml:"token-path"`
}

type tmuxConfig struct {
	// Server points to defaultTmuxServer before the decoding. So it is nil
	// only if the key has no value.
	Server *string `yaml:"server"`
}

// sessionPromptConfig is one session prompt of the config file.
type sessionPromptConfig struct {
	Name   string `yaml:"name"`
	Prompt string `yaml:"prompt"`
}

func requiredVariable(lookupEnv func(string) (string, bool), name string) (string, error) {
	value, ok := lookupEnv(name)
	if !ok || value == "" {
		return "", fmt.Errorf("%w: %s", errUnsetVariable, name)
	}
	return value, nil
}

// readBaseDir returns the value of the variable if it is set and not
// empty. Otherwise it returns fallbackDir under HOME. The result must be
// absolute.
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

// readDataDir returns "minime" under the data home. The data home
// is XDG_DATA_HOME if it is set and not empty. Otherwise it is
// ".local/share" under HOME. The data home must be absolute.
func readDataDir(lookupEnv func(string) (string, bool)) (string, error) {
	dataHomeDir, err := readBaseDir(lookupEnv, dataHomeVariable, defaultDataHomeDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dataHomeDir, dataDirName), nil
}

// readConfigPath returns the path of the config file. It is
// "minime/config.yaml" under the config home. The config home is
// XDG_CONFIG_HOME if it is set and not empty. Otherwise it is ".config"
// under HOME. The config home must be absolute. This is the rule of
// os.UserConfigDir.
func readConfigPath(lookupEnv func(string) (string, bool)) (string, error) {
	configHomeDir, err := readBaseDir(lookupEnv, configHomeVariable, defaultConfigHomeDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(configHomeDir, relativeConfigPath), nil
}

// readHomeDir returns HOME. It must be set and absolute.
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

// expandHome replaces "~" at the start of a path with HOME if the path
// starts with "~/". The rest of the path stays as it is. Any other path is
// returned unchanged and does not need HOME.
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

// readConfig reads and checks the config file. A missing file is an
// error. Every error names the path of the file.
func readConfig(lookupEnv func(string) (string, bool)) (config, error) {
	path, err := readConfigPath(lookupEnv)
	if err != nil {
		return config{}, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return config{}, fmt.Errorf("read the config file: %w", err)
	}
	parsed, err := parseConfig(lookupEnv, content)
	if err != nil {
		return config{}, fmt.Errorf("config file %s: %w", path, err)
	}
	return parsed, nil
}

// parseConfig decodes and checks the content of a config file. The
// content must hold exactly one YAML document. An unknown key is an
// error. So is a missing required key. Without the key "tmux.server" the
// tmux server is defaultTmuxServer. Without the key "project-masks" the
// masks are defaultProjectMasks. An empty list gives no masks. A bad
// mask and a bad session prompt are errors. So are a bad server name and a
// bad rule of a watcher. A path that starts with "~/" needs HOME.
func parseConfig(lookupEnv func(string) (string, bool), content []byte) (config, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	document := configDocument{Tmux: tmuxConfig{Server: new(defaultTmuxServer)}}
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
	for _, required := range []struct {
		key, value string
	}{
		{key: jiraURLKey, value: document.Jira.URL},
		{key: jiraUserKey, value: document.Jira.User},
		{key: jiraTokenPathKey, value: document.Jira.TokenPath},
	} {
		if required.value == "" {
			return config{}, fmt.Errorf("%w: %s", errMissingConfigKey, required.key)
		}
	}
	jira := document.Jira
	jira.TokenPath, err = expandHome(lookupEnv, jira.TokenPath)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", jiraTokenPathKey, err)
	}
	if document.Tmux.Server == nil {
		return config{}, fmt.Errorf("%w: %s", errMissingConfigKey, tmuxServerKey)
	}
	tmuxServer, err := tmux.ParseServerName(*document.Tmux.Server)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", tmuxServerKey, err)
	}
	masks, err := parseProjectMasks(document.ProjectMasks)
	if err != nil {
		return config{}, err
	}
	prompts, err := parseSessionPrompts(document.TicketSessionPrompts)
	if err != nil {
		return config{}, err
	}
	watchers, err := parseWatchers(lookupEnv, document.Watchers)
	if err != nil {
		return config{}, err
	}
	return config{jira: jira, tmuxServer: tmuxServer, projectMasks: masks, sessionPrompts: prompts, watchers: watchers}, nil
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

func parseSessionPrompts(entries []sessionPromptConfig) ([]picker.SessionPrompt, error) {
	pairs := make([]picker.SessionPromptEntry, 0, len(entries))
	for _, entry := range entries {
		pairs = append(pairs, picker.SessionPromptEntry{Name: entry.Name, Text: entry.Prompt})
	}
	prompts, err := picker.NewSessionPrompts(pairs)
	var bad *picker.BadSessionPromptError
	if errors.As(err, &bad) {
		return nil, fmt.Errorf("%s[%d]: %w", ticketSessionPromptKey, bad.Index, bad.Err)
	}
	return prompts, err
}
