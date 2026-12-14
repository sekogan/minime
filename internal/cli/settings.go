package cli

import (
	"errors"
	"fmt"
	"path/filepath"
)

// The variables that place the data directory. The data directory holds
// the files of the model, the bridge directories and the plugin.
const (
	dataHomeVariable  = "XDG_DATA_HOME"
	homeVariable      = "HOME"
	dataDirectoryName = "minime"
)

// defaultDataHome is the data home under the home directory when
// XDG_DATA_HOME is unset.
var defaultDataHome = filepath.Join(".local", "share")

// The settings that the picker and the start of an instance need.
const (
	defaultDirectoryVariable = "MINIME_DEFAULT_DIR"
	jiraURLVariable          = "MINIME_JIRA_URL"
	jiraUserVariable         = "MINIME_JIRA_USER"
	jiraTokenPathVariable    = "MINIME_JIRA_TOKEN_PATH"
)

var (
	errUnsetVariable    = errors.New("required environment variable is unset")
	errRelativeDataHome = errors.New("the data home is not an absolute path")
	errRelativeHome     = errors.New("the home directory is not an absolute path")
)

func requiredVariable(lookup func(string) (string, bool), name string) (string, error) {
	value, isSet := lookup(name)
	if !isSet || value == "" {
		return "", fmt.Errorf("%w: %s", errUnsetVariable, name)
	}
	return value, nil
}

// readDataDirectory returns "minime" under the data home. The data home
// is XDG_DATA_HOME if it is set and not empty. Otherwise it is
// ".local/share" under HOME. The data home must be absolute.
func readDataDirectory(lookup func(string) (string, bool)) (string, error) {
	dataHome, isSet := lookup(dataHomeVariable)
	name := dataHomeVariable
	if !isSet || dataHome == "" {
		home, err := requiredVariable(lookup, homeVariable)
		if err != nil {
			return "", fmt.Errorf("%w. %s is unset too", err, dataHomeVariable)
		}
		dataHome = filepath.Join(home, defaultDataHome)
		name = homeVariable
	}
	if !filepath.IsAbs(dataHome) {
		return "", fmt.Errorf("%w: %s gives %q", errRelativeDataHome, name, dataHome)
	}
	return filepath.Join(dataHome, dataDirectoryName), nil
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
