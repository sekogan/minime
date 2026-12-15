package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"github.com/sekogan/minime/internal/picker"
)

// The variables that place the data directory and the config file. The
// data directory holds the files of the model, the bridge directories
// and the plugin.
const (
	dataHomeVariable   = "XDG_DATA_HOME"
	configHomeVariable = "XDG_CONFIG_HOME"
	homeVariable       = "HOME"
	dataDirectoryName  = "minime"
)

// defaultDataHome and defaultConfigHome are the data home and the config
// home under the home directory when their variables are unset.
var (
	defaultDataHome   = filepath.Join(".local", "share")
	defaultConfigHome = ".config"
)

// configFile is the path of the config file under the config home.
var configFile = filepath.Join("minime", "config.yaml")

// defaultProjectMasks are the project masks when the config file has no
// key "project-masks".
var defaultProjectMasks = []string{"*.git"}

// The keys of the config file that the errors name.
const (
	jiraURLKey             = "jira.url"
	jiraUserKey            = "jira.user"
	jiraTokenPathKey       = "jira.token-path"
	projectMasksKey        = "project-masks"
	ticketSessionPromptKey = "ticket-session-prompts"
)

var (
	errUnsetVariable    = errors.New("required environment variable is unset")
	errRelativeBaseHome = errors.New("the base directory is not an absolute path")
	errRelativeHome     = errors.New("the home directory is not an absolute path")
	errEmptyConfig      = errors.New("the config file is empty")
	errManyConfigs      = errors.New("the config file holds more than one YAML document")
	errMissingConfigKey = errors.New("required key of the config file is missing")
)

// config holds the checked settings of the config file.
type config struct {
	jira           jiraConfig
	projectMasks   []picker.ProjectMask
	sessionPrompts []picker.SessionPrompt
}

// configDocument is the content of the config file. Its format is YAML.
// Every key is listed here. An unknown key is an error.
type configDocument struct {
	Jira jiraConfig `yaml:"jira"`
	// ProjectMasks is nil if the key is absent or null.
	ProjectMasks         *[]string             `yaml:"project-masks"`
	TicketSessionPrompts []sessionPromptConfig `yaml:"ticket-session-prompts"`
}

// jiraConfig holds the access to Jira. Every key is required.
type jiraConfig struct {
	URL       string `yaml:"url"`
	User      string `yaml:"user"`
	TokenPath string `yaml:"token-path"`
}

// sessionPromptConfig is one session prompt of the config file.
type sessionPromptConfig struct {
	Name   string `yaml:"name"`
	Prompt string `yaml:"prompt"`
}

func requiredVariable(lookup func(string) (string, bool), name string) (string, error) {
	value, isSet := lookup(name)
	if !isSet || value == "" {
		return "", fmt.Errorf("%w: %s", errUnsetVariable, name)
	}
	return value, nil
}

// readBaseHome returns the value of the variable if it is set and not
// empty. Otherwise it returns the fallback under HOME. The result must
// be absolute.
func readBaseHome(lookup func(string) (string, bool), variable, fallback string) (string, error) {
	baseHome, isSet := lookup(variable)
	name := variable
	if !isSet || baseHome == "" {
		home, err := requiredVariable(lookup, homeVariable)
		if err != nil {
			return "", fmt.Errorf("%w. %s is unset too", err, variable)
		}
		baseHome = filepath.Join(home, fallback)
		name = homeVariable
	}
	if !filepath.IsAbs(baseHome) {
		return "", fmt.Errorf("%w: %s gives %q", errRelativeBaseHome, name, baseHome)
	}
	return baseHome, nil
}

// readDataDirectory returns "minime" under the data home. The data home
// is XDG_DATA_HOME if it is set and not empty. Otherwise it is
// ".local/share" under HOME. The data home must be absolute.
func readDataDirectory(lookup func(string) (string, bool)) (string, error) {
	dataHome, err := readBaseHome(lookup, dataHomeVariable, defaultDataHome)
	if err != nil {
		return "", err
	}
	return filepath.Join(dataHome, dataDirectoryName), nil
}

// readConfigPath returns the path of the config file. It is
// "minime/config.yaml" under the config home. The config home is
// XDG_CONFIG_HOME if it is set and not empty. Otherwise it is ".config"
// under HOME. The config home must be absolute. This is the rule of
// os.UserConfigDir.
func readConfigPath(lookup func(string) (string, bool)) (string, error) {
	configHome, err := readBaseHome(lookup, configHomeVariable, defaultConfigHome)
	if err != nil {
		return "", err
	}
	return filepath.Join(configHome, configFile), nil
}

// readHomeDirectory returns HOME. It must be set and absolute.
func readHomeDirectory(lookup func(string) (string, bool)) (string, error) {
	home, err := requiredVariable(lookup, homeVariable)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("%w: %s gives %q", errRelativeHome, homeVariable, home)
	}
	return home, nil
}

// readConfig reads and checks the config file. A missing file is an
// error. Every error names the path of the file.
func readConfig(lookup func(string) (string, bool)) (config, error) {
	path, err := readConfigPath(lookup)
	if err != nil {
		return config{}, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return config{}, fmt.Errorf("read the config file: %w", err)
	}
	parsed, err := parseConfig(content)
	if err != nil {
		return config{}, fmt.Errorf("config file %s: %w", path, err)
	}
	return parsed, nil
}

// parseConfig decodes and checks the content of a config file. The
// content must hold exactly one YAML document. An unknown key is an
// error. So is a missing required key. Without the key "project-masks"
// the masks are defaultProjectMasks. An empty list gives no masks. A bad
// mask and a bad session prompt are errors.
func parseConfig(content []byte) (config, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	var document configDocument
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
		return config{}, errManyConfigs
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
	masks, err := parseProjectMasks(document.ProjectMasks)
	if err != nil {
		return config{}, err
	}
	prompts, err := parseSessionPrompts(document.TicketSessionPrompts)
	if err != nil {
		return config{}, err
	}
	return config{jira: document.Jira, projectMasks: masks, sessionPrompts: prompts}, nil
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
