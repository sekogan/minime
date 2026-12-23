package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/track"
	"github.com/sekogan/minime/plugin"
)

const (
	standInMarker     = "minime-stand-in"
	standInErrorFile  = "error"
	recordSuffix      = ".json"
	buildTimeout      = 3 * time.Minute
	recordWaitTimeout = 30 * time.Second
	recordWaitPeriod  = 20 * time.Millisecond
	mountFieldCount   = 3
	typedPrompt       = "triage the build logs"
	standInPaneTitle  = "✳ build topic"
)

var (
	errNoMount     = errors.New("no mount at the container path")
	errBadMount    = errors.New("bad mount")
	errNoSessionID = errors.New("no session ID in the arguments")
)

// TestMain runs the test binary as the stand-in for the program that
// starts an instance when its first argument is the stand-in marker.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == standInMarker {
		os.Exit(runStandIn(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// standInRecord is what the stand-in writes after it fed the hook inputs.
type standInRecord struct {
	Arguments []string `json:"arguments"`
	Error     string   `json:"error"`
}

// runStandIn acts like a container that runs Claude Code. Its arguments
// are the record directory, the directory of the hook inputs and then
// the arguments of the instance command. It resolves the container paths
// through the mounts. It feeds hook inputs to "mm bridge report". It
// records its arguments in the record directory under the instance ID.
// It sets the title of its pane as Claude Code does. Then it waits for
// the end of its standard input.
func runStandIn(args []string) int {
	if len(args) < 2 {
		return 2
	}
	recordDirectory, hooksDirectory, instanceArgs := args[0], args[1], args[2:]
	fmt.Print("\033]2;" + standInPaneTitle + "\033\\")
	recordName, err := feedHooks(hooksDirectory, instanceArgs)
	record := standInRecord{Arguments: instanceArgs}
	if err != nil {
		record.Error = err.Error()
	}
	if recordName == "" {
		recordName = standInErrorFile
	}
	err = writeRecord(filepath.Join(recordDirectory, recordName+recordSuffix), record)
	if err != nil {
		return 1
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

func feedHooks(hooksDirectory string, instanceArgs []string) (string, error) {
	mounts, err := parseMounts(instanceArgs)
	if err != nil {
		return "", err
	}
	bridgeDirectory, err := hostPathOf(mounts, launch.ContainerBridgeDirectory)
	if err != nil {
		return "", err
	}
	recordName := filepath.Base(bridgeDirectory)
	program, err := hostPathOf(mounts, launch.ContainerBinaryPath)
	if err != nil {
		return recordName, err
	}
	sessionOption, session, err := sessionOf(instanceArgs)
	if err != nil {
		return recordName, err
	}
	startHook := "session-start-startup.json"
	if sessionOption == launch.ResumeOption {
		startHook = "session-start-resume.json"
	}
	for _, hook := range []string{startHook, "user-prompt-submit-typed.json", "permission-request-bash.json"} {
		_, err = reportHookInput(program, bridgeDirectory, filepath.Join(hooksDirectory, hook), session)
		if err != nil {
			return recordName, err
		}
	}
	return recordName, nil
}

// reportHookInput runs "mm bridge report" with the hook input in the
// file at hookPath. The input gets the session ID. It returns the
// standard output of "mm".
func reportHookInput(program, bridgeDirectory, hookPath, session string) (string, error) {
	content, err := os.ReadFile(hookPath)
	if err != nil {
		return "", err
	}
	var input map[string]any
	err = json.Unmarshal(content, &input)
	if err != nil {
		return "", fmt.Errorf("%s: %w", hookPath, err)
	}
	input["session_id"] = session
	content, err = json.Marshal(input)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, program, "bridge", "report", bridgeDirectory)
	command.Stdin = bytes.NewReader(content)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err = command.Run()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s%s", hookPath, err, stdout.String(), stderr.String())
	}
	return stdout.String(), nil
}

// parseMounts returns the mounts before the argument separator. The key
// is the container path. The value is the host path and the mode.
func parseMounts(instanceArgs []string) (map[string][2]string, error) {
	mounts := map[string][2]string{}
	for i := 0; i < len(instanceArgs) && instanceArgs[i] != launch.ArgumentSeparator; i++ {
		if instanceArgs[i] != launch.MountOption {
			continue
		}
		if i+1 >= len(instanceArgs) {
			return nil, fmt.Errorf("%w: no value after %s", errBadMount, launch.MountOption)
		}
		i++
		fields := strings.Split(instanceArgs[i], ":")
		if len(fields) != mountFieldCount {
			return nil, fmt.Errorf("%w %q", errBadMount, instanceArgs[i])
		}
		if _, ok := mounts[fields[1]]; ok {
			return nil, fmt.Errorf("%w: two mounts at %q", errBadMount, fields[1])
		}
		mounts[fields[1]] = [2]string{fields[0], fields[2]}
	}
	return mounts, nil
}

func hostPathOf(mounts map[string][2]string, containerPath string) (string, error) {
	mount, ok := mounts[containerPath]
	if !ok {
		return "", fmt.Errorf("%w %q", errNoMount, containerPath)
	}
	return mount[0], nil
}

// sessionOf returns the session option for Claude Code and its value.
func sessionOf(instanceArgs []string) (string, string, error) {
	separator := slices.Index(instanceArgs, launch.ArgumentSeparator)
	if separator < 0 {
		return "", "", errNoSessionID
	}
	claudeArgs := instanceArgs[separator+1:]
	for i, argument := range claudeArgs {
		if (argument == launch.SessionIDOption || argument == launch.ResumeOption) && i+1 < len(claudeArgs) {
			return argument, claudeArgs[i+1], nil
		}
	}
	return "", "", errNoSessionID
}

func writeRecord(path string, record standInRecord) error {
	content, err := json.Marshal(record)
	if err != nil {
		return err
	}
	temporary := path + ".new"
	err = os.WriteFile(temporary, content, 0o600)
	if err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// buildProgram builds the "mm" binary into a temporary directory and
// returns its path.
func buildProgram(t *testing.T) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), programName)
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "go", "build", "-o", program, "./cmd/mm")
	command.Dir = moduleRoot(t)
	command.Env = append(os.Environ(), "CGO_ENABLED=0")
	output, err := command.CombinedOutput()
	require.NoError(t, err, "go build: %s", output)
	return program
}

type launchFixture struct {
	server          *tmux.Server
	socket          string
	config          launch.Config
	dataHome        string
	dataDirectory   string
	recordDirectory string
	launcher        *launch.Launcher
	tracker         *track.Tracker
}

func newLaunchFixture(t *testing.T) launchFixture {
	t.Helper()
	server, socket, dataHome := startTmuxServer(t)
	standIn, err := os.Executable()
	require.NoError(t, err)
	hooksDirectory, err := filepath.Abs(filepath.Join("..", "bridge", "testdata", "rebuilt"))
	require.NoError(t, err)
	tokenPath := filepath.Join(t.TempDir(), "jira-token")
	require.NoError(t, os.WriteFile(tokenPath, []byte("token"), 0o600))
	installedPlugin, err := plugin.Install(t.TempDir())
	require.NoError(t, err)

	f := launchFixture{
		server:          server,
		socket:          socket,
		dataHome:        dataHome,
		dataDirectory:   filepath.Join(dataHome, dataDirectoryName),
		recordDirectory: t.TempDir(),
	}
	f.config = launch.Config{
		InstanceCommand: []string{standIn, standInMarker, f.recordDirectory, hooksDirectory},
		BinaryPath:      buildProgram(t),
		PluginDir:       installedPlugin,
		JiraTokenPath:   tokenPath,
		JiraURL:         testJiraURL,
		JiraUser:        testJiraUser,
	}
	f.launcher, err = newLauncher(f.dataDirectory, f.config, server)
	require.NoError(t, err)
	f.tracker, err = newTracker(f.dataDirectory, server)
	require.NoError(t, err)
	return f
}

func (f launchFixture) waitForRecord(t *testing.T, instanceID model.InstanceID) standInRecord {
	t.Helper()
	path := filepath.Join(f.recordDirectory, string(instanceID)+recordSuffix)
	errorPath := filepath.Join(f.recordDirectory, standInErrorFile+recordSuffix)
	deadline := time.Now().Add(recordWaitTimeout)
	for time.Now().Before(deadline) {
		for _, candidate := range []string{path, errorPath} {
			content, err := os.ReadFile(candidate)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			require.NoError(t, err)
			var record standInRecord
			require.NoError(t, json.Unmarshal(content, &record))
			require.Empty(t, record.Error, "the stand-in failed with the arguments %q", record.Arguments)
			require.Equal(t, path, candidate)
			return record
		}
		time.Sleep(recordWaitPeriod)
	}
	require.FailNow(t, "the stand-in wrote no record", "instance %q", instanceID)
	return standInRecord{}
}

func (f launchFixture) requireCommandLine(t *testing.T, record standInRecord, instanceID model.InstanceID, sessionOption string, sessionID model.SessionID) {
	t.Helper()
	mounts, err := parseMounts(record.Arguments)
	require.NoError(t, err)
	require.Equal(t, map[string][2]string{
		launch.ContainerBridgeDirectory: {filepath.Join(f.dataDirectory, bridgesDirectory, string(instanceID)), launch.ReadWriteMode},
		launch.ContainerPluginDirectory: {f.config.PluginDir, launch.ReadOnlyMode},
		launch.ContainerBinaryPath:      {f.config.BinaryPath, launch.ReadOnlyMode},
		launch.ContainerJiraTokenPath:   {f.config.JiraTokenPath, launch.ReadOnlyMode},
	}, mounts)

	separator := slices.Index(record.Arguments, launch.ArgumentSeparator)
	require.GreaterOrEqual(t, separator, 0)
	claudeArgs := record.Arguments[separator+1:]
	pluginOption := slices.Index(claudeArgs, launch.PluginDirOption)
	require.GreaterOrEqual(t, pluginOption, 0, "%q", claudeArgs)
	require.Less(t, pluginOption+1, len(claudeArgs))
	require.Equal(t, launch.ContainerPluginDirectory, claudeArgs[pluginOption+1])

	foundOption, foundSession, err := sessionOf(record.Arguments)
	require.NoError(t, err)
	require.Equal(t, sessionOption, foundOption)
	require.Equal(t, string(sessionID), foundSession)
	otherOption := launch.SessionIDOption
	if sessionOption == launch.SessionIDOption {
		otherOption = launch.ResumeOption
	}
	require.NotContains(t, claudeArgs, otherOption)

	settings, err := bridge.ReadSettings(mounts[launch.ContainerBridgeDirectory][0])
	require.NoError(t, err)
	require.Equal(t, bridge.Settings{JiraURL: f.config.JiraURL, JiraUser: f.config.JiraUser}, settings)
}

// requirePaneShows checks that the pane of the instance shows the text.
func (f launchFixture) requirePaneShows(t *testing.T, ctx context.Context, instanceID model.InstanceID, text string) {
	t.Helper()
	visible, err := f.server.Capture(ctx, instanceID)
	require.NoError(t, err)
	require.Contains(t, visible, text)
}

func (f launchFixture) loadModel(t *testing.T, ctx context.Context) *model.Model {
	t.Helper()
	modelStore, err := store.New(f.dataDirectory)
	require.NoError(t, err)
	loaded, err := modelStore.Load(ctx)
	require.NoError(t, err)
	return loaded
}

func (f launchFixture) loadSession(t *testing.T, ctx context.Context, id model.SessionID) model.Session {
	t.Helper()
	loaded := f.loadModel(t, ctx)
	session, found := loaded.Session(id)
	require.True(t, found, "session %q", id)
	return session
}

func (f launchFixture) sessionOfInstance(t *testing.T, ctx context.Context, instanceID model.InstanceID) model.Session {
	t.Helper()
	loaded := f.loadModel(t, ctx)
	session, found := loaded.SessionOfInstance(instanceID)
	require.True(t, found, "instance %q", instanceID)
	return session
}

func (f launchFixture) requireAskingAfterRefresh(t *testing.T, ctx context.Context, instanceID model.InstanceID, id model.SessionID) {
	t.Helper()
	require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
	session := f.loadSession(t, ctx, id)
	require.Equal(t, instanceID, session.InstanceID)
	require.Equal(t, model.StateAsking, session.State)
	require.Equal(t, typedPrompt, session.PromptHead)
	pane, found, err := f.server.FindPane(ctx, instanceID)
	require.NoError(t, err)
	require.True(t, found)
	require.False(t, pane.IsDead)
}

func TestStartedInstanceGetsItsMountsAndReportsItsState(t *testing.T) {
	t.Parallel()
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()

	instanceID, err := f.launcher.Start(ctx, t.TempDir(), model.NoTicket, "", time.Now())
	require.NoError(t, err)
	session := f.sessionOfInstance(t, ctx, instanceID)
	record := f.waitForRecord(t, instanceID)
	f.requireCommandLine(t, record, instanceID, launch.SessionIDOption, session.ID)
	f.requirePaneShows(t, ctx, instanceID, "starting session "+string(session.ID))
	f.requireAskingAfterRefresh(t, ctx, instanceID, session.ID)
}

func TestResumedInstanceGetsItsMountsAndReportsItsState(t *testing.T) {
	t.Parallel()
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()

	first, err := f.launcher.Start(ctx, t.TempDir(), model.NoTicket, "", time.Now())
	require.NoError(t, err)
	session := f.sessionOfInstance(t, ctx, first)
	f.waitForRecord(t, first)
	pane, found, err := f.server.FindPane(ctx, first)
	require.NoError(t, err)
	require.True(t, found)
	output, err := exec.CommandContext(ctx, "tmux", "-S", f.socket, "kill-pane", "-t", pane.ID).CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
	require.Equal(t, model.StateStopped, f.loadSession(t, ctx, session.ID).State)

	second, err := f.launcher.Resume(ctx, session.ID, time.Now())
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	record := f.waitForRecord(t, second)
	f.requireCommandLine(t, record, second, launch.ResumeOption, session.ID)
	f.requirePaneShows(t, ctx, second, "resuming session "+string(session.ID))
	f.requireAskingAfterRefresh(t, ctx, second, session.ID)
}
