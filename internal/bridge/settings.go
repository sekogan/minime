package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sekogan/minime/internal/model"
)

// SettingsFileName is the name of the settings file in a bridge
// directory. The host writes it once. The container only reads it.
//
// The file holds one JSON object with two string fields:
// "jira-url", the base address for Jira API calls, and "jira-user", the
// account email that goes with the Jira token. Example:
//
//	{"jira-url":"https://api.atlassian.com/ex/jira/<cloud ID>","jira-user":"user@example.com"}
const SettingsFileName = "settings.json"

const settingsFilePermissions = 0o644

// Settings are the values that a command inside the container needs
// from the host. The Jira token is not one of them. It has its own file.
type Settings struct {
	JiraURL  string `json:"jira-url"`
	JiraUser string `json:"jira-user"`
}

func (s Settings) check() error {
	switch {
	case s.JiraURL == "":
		return fmt.Errorf("%w: Jira address", model.ErrMissingInput)
	case s.JiraUser == "":
		return fmt.Errorf("%w: Jira account email", model.ErrMissingInput)
	}
	return nil
}

// WriteSettings writes the settings file of the instance. The bridge
// directory must exist. An existing settings file is an error.
func (r *Root) WriteSettings(instanceID model.InstanceID, settings Settings) error {
	err := settings.check()
	if err != nil {
		return err
	}
	dir, err := r.bridgePath(instanceID)
	if err != nil {
		return err
	}
	text, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, SettingsFileName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, settingsFilePermissions)
	if err != nil {
		return err
	}
	_, err = file.Write(append(text, lineSeparator))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// ReadSettings reads the settings file in the bridge directory dir.
// Every setting is required.
func ReadSettings(dir string) (Settings, error) {
	if dir == "" {
		return Settings{}, fmt.Errorf("%w: bridge directory", errMissingPath)
	}
	path := filepath.Join(dir, SettingsFileName)
	text, err := os.ReadFile(path)
	if err != nil {
		return Settings{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	var settings Settings
	err = decoder.Decode(&settings)
	if err != nil {
		return Settings{}, fmt.Errorf("%s: %w", path, err)
	}
	err = settings.check()
	if err != nil {
		return Settings{}, fmt.Errorf("%s: %w", path, err)
	}
	return settings, nil
}
