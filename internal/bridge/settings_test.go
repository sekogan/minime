package bridge

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var testSettings = Settings{JiraURL: "https://api.atlassian.com/ex/jira/cloud-id", JiraUser: "user@example.com"}

func TestSettingsReadBackWhatTheHostWrote(t *testing.T) {
	t.Parallel()
	root := NewRoot(t.TempDir())
	dir, err := root.CreateBridge(testInstance)
	require.NoError(t, err)
	require.NoError(t, root.WriteSettings(testInstance, testSettings))

	settings, err := ReadSettings(dir)
	require.NoError(t, err)
	require.Equal(t, testSettings, settings)

	events, badLines, _, err := root.Events(testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Empty(t, events)
	instances, err := root.Instances()
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{testInstance}, instances)
}

func TestSettingsAreWrittenOnce(t *testing.T) {
	t.Parallel()
	root := NewRoot(t.TempDir())
	_, err := root.CreateBridge(testInstance)
	require.NoError(t, err)
	require.NoError(t, root.WriteSettings(testInstance, testSettings))
	require.ErrorIs(t, root.WriteSettings(testInstance, testSettings), os.ErrExist)
}

func TestSettingsNeedEveryValue(t *testing.T) {
	t.Parallel()
	root := NewRoot(t.TempDir())
	dir, err := root.CreateBridge(testInstance)
	require.NoError(t, err)
	for _, settings := range []Settings{
		{JiraUser: testSettings.JiraUser},
		{JiraURL: testSettings.JiraURL},
	} {
		require.ErrorIs(t, root.WriteSettings(testInstance, settings), model.ErrMissingInput)
	}
	_, err = os.Stat(filepath.Join(dir, SettingsFileName))
	require.ErrorIs(t, err, os.ErrNotExist)

	for _, text := range []string{
		`{"jira-url":"https://api.atlassian.com/ex/jira/cloud-id"}`,
		`{"jira-user":"user@example.com"}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, SettingsFileName), []byte(text), 0o600))
		_, err = ReadSettings(dir)
		require.ErrorIs(t, err, model.ErrMissingInput, text)
	}
}

func TestReadSettingsFailsWithoutAValidFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := ReadSettings(dir)
	require.ErrorIs(t, err, os.ErrNotExist)

	_, err = ReadSettings("")
	require.ErrorIs(t, err, errMissingPath)

	require.NoError(t, os.WriteFile(filepath.Join(dir, SettingsFileName), []byte(`{"jira-url":"a","jira-user":"b","other":1}`), 0o600))
	_, err = ReadSettings(dir)
	require.Error(t, err)
}
