package cli

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/sekogan/minime/internal/picker"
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
	jiraURLVariable       = "MINIME_JIRA_URL"
	jiraUserVariable      = "MINIME_JIRA_USER"
	jiraTokenPathVariable = "MINIME_JIRA_TOKEN_PATH"
)

// The setting of the project names. It is optional. Its value is a list
// of project masks. A colon separates two masks.
const (
	projectMasksVariable = "MINIME_PROJECT_MASKS"
	defaultProjectMasks  = "*.git"
)

// The settings of the session prompts. They are optional. Each variable
// is sessionPromptPrefix, "_" and a decimal number. The number orders the
// prompts. The value is "name=text".
const (
	sessionPromptPrefix    = "MINIME_TICKET_SESSION_PROMPT"
	sessionPromptSeparator = "_"
)

var (
	errBadPromptVariable  = errors.New("bad name of a session prompt variable")
	errRepeatedPromptName = errors.New("repeated name of a session prompt")
	errUnsetVariable      = errors.New("required environment variable is unset")
	errRelativeDataHome   = errors.New("the data home is not an absolute path")
	errRelativeHome       = errors.New("the home directory is not an absolute path")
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

// readProjectMasks returns the project masks of MINIME_PROJECT_MASKS in
// their order. An unset variable gives defaultProjectMasks. An empty
// value gives no masks. A bad mask is an error.
func readProjectMasks(lookup func(string) (string, bool)) ([]picker.ProjectMask, error) {
	value, isSet := lookup(projectMasksVariable)
	if !isSet {
		value = defaultProjectMasks
	}
	masks, err := picker.ParseProjectMasks(filepath.SplitList(value))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", projectMasksVariable, err)
	}
	return masks, nil
}

// readSessionPrompts returns the session prompts of the environment in
// the order of their numbers. The numbers can have gaps. A variable that
// starts with sessionPromptPrefix and has another form is an error. Two
// variables with the same number are an error. A bad value is an error.
// So is a name that repeats. No such variable gives no prompts.
func readSessionPrompts(environ func() []string) ([]picker.SessionPrompt, error) {
	entries := map[uint64]string{}
	for _, entry := range environ() {
		name, _, _ := strings.Cut(entry, "=")
		rest, hasPrefix := strings.CutPrefix(name, sessionPromptPrefix)
		if !hasPrefix {
			continue
		}
		number, err := parsePromptNumber(rest)
		if err != nil {
			return nil, fmt.Errorf("%w %s: %w", errBadPromptVariable, name, err)
		}
		if other, isTaken := entries[number]; isTaken {
			otherName, _, _ := strings.Cut(other, "=")
			return nil, fmt.Errorf("%w %s: %s has the same number", errBadPromptVariable, name, otherName)
		}
		entries[number] = entry
	}
	prompts := make([]picker.SessionPrompt, 0, len(entries))
	variableOfName := map[string]string{}
	for _, number := range slices.Sorted(maps.Keys(entries)) {
		name, value, _ := strings.Cut(entries[number], "=")
		prompt, err := picker.ParseSessionPrompt(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if other, isTaken := variableOfName[prompt.Name()]; isTaken {
			return nil, fmt.Errorf("%s: %w %q: %s has it too", name, errRepeatedPromptName, prompt.Name(), other)
		}
		variableOfName[prompt.Name()] = name
		prompts = append(prompts, prompt)
	}
	return prompts, nil
}

// parsePromptNumber returns the number in the rest of the name of a
// session prompt variable. The rest is "_" and a decimal number.
func parsePromptNumber(rest string) (uint64, error) {
	digits, hasSeparator := strings.CutPrefix(rest, sessionPromptSeparator)
	if !hasSeparator {
		return 0, fmt.Errorf("want %q and a number after %s", sessionPromptSeparator, sessionPromptPrefix)
	}
	return strconv.ParseUint(digits, 10, 64)
}
