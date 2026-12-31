package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/track"
	"github.com/sekogan/minime/plugin"
)

const (
	standInMarker     = "minime-stand-in"
	errorRecordName   = "error"
	recordSuffix      = ".json"
	buildTimeout      = 3 * time.Minute
	recordWaitTimeout = 30 * time.Second
	recordWaitPeriod  = 20 * time.Millisecond
	mountFieldCount   = 2
	readWriteMode     = "rw"
	readOnlyMode      = "ro"

	// instanceProgram is the program of the start command in the config file
	// of the tests. instanceArgument is its first argument.
	instanceProgram  = "stub"
	instanceArgument = "claude"
	// containerArguments is the end of the start command of the tests.
	containerArguments = `
  {{- range .Mounts}} --mount {{.Path}}:{{if .IsReadOnly}}ro{{else}}rw{{end}}{{end}}
  {{- range .Env}} --env {{.Name}}={{.Value}}{{end}} -- {{.AgentArgs}}
`
	startCommandConfig = "start-command: |\n  " + instanceProgram + " " + instanceArgument + containerArguments
	typedPrompt        = "triage the build logs"
	standInPaneTitle   = "✳ build topic"
)

var (
	errNoVariable = errors.New("the command does not pass a variable of its environment")
	errBadMount   = errors.New("bad mount")
	errNoFlag     = errors.New("no such flag for Claude Code")
)

// TestMain runs the test binary as the stand-in for the program that
// starts an instance when its first argument is the stand-in marker. It
// runs no test for any other command. Otherwise a tmux server that takes the
// test binary for "mm" would start all tests again.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == standInMarker {
		os.Exit(runStandIn(os.Args[2:]))
	}
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		os.Exit(2)
	}
	os.Exit(m.Run())
}

// standInRecord is what the stand-in writes after it fed the hook inputs.
type standInRecord struct {
	Arguments []string `json:"arguments"`
	Error     string   `json:"error"`
}

// runStandIn acts like a container that runs Claude Code. Its arguments
// are the record directory, the directory of the hook inputs and then the
// arguments of the instance command.
func runStandIn(args []string) int {
	if len(args) < 2 {
		return 2
	}
	recordDir, hooksDir, instanceArgs := args[0], args[1], args[2:]
	fmt.Print("\033]2;" + standInPaneTitle + "\033\\")
	recordName, err := feedHooks(hooksDir, instanceArgs)
	record := standInRecord{Arguments: instanceArgs}
	if err != nil {
		record.Error = err.Error()
	}
	if recordName == "" {
		recordName = errorRecordName
	}
	err = writeRecord(filepath.Join(recordDir, recordName+recordSuffix), record)
	if err != nil {
		return 1
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

func feedHooks(hooksDir string, instanceArgs []string) (string, error) {
	bridgeDir := os.Getenv(launch.BridgeDirVariable)
	if !slices.Contains(instanceArgs, launch.BridgeDirVariable+"="+bridgeDir) {
		return "", fmt.Errorf("%w: %s", errNoVariable, launch.BridgeDirVariable)
	}
	recordName := filepath.Base(bridgeDir)
	pluginDir, err := pluginDirOf(instanceArgs)
	if err != nil {
		return recordName, err
	}
	programPath := filepath.Join(pluginDir, plugin.ProgramPath)
	sessionFlag, session, err := sessionOf(instanceArgs)
	if err != nil {
		return recordName, err
	}
	startHook := "session-start-startup.json"
	if sessionFlag == launch.ResumeFlag {
		startHook = "session-start-resume.json"
	}
	for _, hook := range []string{startHook, "user-prompt-submit-typed.json", "permission-request-bash.json"} {
		_, err = reportHookInput(programPath, bridgeDir, filepath.Join(hooksDir, hook), session)
		if err != nil {
			return recordName, err
		}
	}
	return recordName, nil
}

// reportHookInput returns the standard output of "mm".
func reportHookInput(programPath, bridgeDir, hookPath, session string) (string, error) {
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
	command := exec.CommandContext(ctx, programPath, "bridge", "report")
	command.Env = append(os.Environ(), launch.BridgeDirVariable+"="+bridgeDir)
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

// parseMounts returns the modes of the mounts by their paths.
func parseMounts(instanceArgs []string) (map[string]string, error) {
	mounts := map[string]string{}
	for i := 0; i < len(instanceArgs) && instanceArgs[i] != launch.ArgumentSeparator; i++ {
		if instanceArgs[i] != "--mount" {
			continue
		}
		if i+1 >= len(instanceArgs) {
			return nil, fmt.Errorf("%w: no value", errBadMount)
		}
		i++
		fields := strings.Split(instanceArgs[i], ":")
		if len(fields) != mountFieldCount {
			return nil, fmt.Errorf("%w %q", errBadMount, instanceArgs[i])
		}
		if _, ok := mounts[fields[0]]; ok {
			return nil, fmt.Errorf("%w: two mounts at %q", errBadMount, fields[0])
		}
		mounts[fields[0]] = fields[1]
	}
	return mounts, nil
}

// claudeFlag returns the first of the flags for Claude Code and its value.
func claudeFlag(instanceArgs []string, names ...string) (string, string, error) {
	separator := slices.Index(instanceArgs, launch.ArgumentSeparator)
	claudeArgs := instanceArgs[separator+1:]
	for i, argument := range claudeArgs {
		if slices.Contains(names, argument) && i+1 < len(claudeArgs) {
			return argument, claudeArgs[i+1], nil
		}
	}
	return "", "", fmt.Errorf("%w: %q", errNoFlag, names)
}

func sessionOf(instanceArgs []string) (string, string, error) {
	return claudeFlag(instanceArgs, launch.SessionIDFlag, launch.ResumeFlag)
}

func pluginDirOf(instanceArgs []string) (string, error) {
	_, dir, err := claudeFlag(instanceArgs, launch.PluginDirFlag)
	return dir, err
}

func writeRecord(path string, record standInRecord) error {
	content, err := json.Marshal(record)
	if err != nil {
		return err
	}
	temporaryPath := path + ".new"
	err = os.WriteFile(temporaryPath, content, 0o600)
	if err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func buildProgram(t *testing.T) string {
	t.Helper()
	programPath := filepath.Join(t.TempDir(), programName)
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "go", "build", "-o", programPath, "./cmd/mm")
	command.Dir = moduleRoot(t)
	command.Env = append(os.Environ(), "CGO_ENABLED=0")
	output, err := command.CombinedOutput()
	require.NoError(t, err, "go build: %s", output)
	return programPath
}

type launchFixture struct {
	server      *tmux.Server
	socketPath  string
	config      launch.Config
	standIn     []string
	dataHomeDir string
	dataDir     string
	recordDir   string
	store       *store.Store
	launcher    *launch.Launcher
	tracker     *track.Tracker
}

func newLaunchFixture(t *testing.T) launchFixture {
	t.Helper()
	server, socketPath, dataHomeDir := startTmuxServer(t)
	standInPath, err := os.Executable()
	require.NoError(t, err)
	hooksDir, err := filepath.Abs(filepath.Join("..", "bridge", "testdata", "rebuilt"))
	require.NoError(t, err)
	programPath := buildProgram(t)
	pluginDir, err := plugin.Install(t.TempDir(), programPath)
	require.NoError(t, err)

	f := launchFixture{
		server:      server,
		socketPath:  socketPath,
		dataHomeDir: dataHomeDir,
		dataDir:     filepath.Join(dataHomeDir, dataDirName),
		recordDir:   t.TempDir(),
	}
	f.config = launch.Config{
		BinaryPath: programPath,
		PluginDir:  pluginDir,
		HomeDir:    "/home/user",
	}
	f.standIn = []string{standInPath, standInMarker, f.recordDir, hooksDir}
	f.config.StartCommand = startCommandOf(t, f.standIn)
	f.store, err = store.Open(context.Background(), f.dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.store.Close() })
	f.launcher = f.launcherOf(t, f.store, f.standIn)
	f.tracker = newTracker(f.store, f.dataDir, nil, defaultMaxPending, server, droppingNavigator{}, errorlog.New(f.store, noStatusLine{}))
	return f
}

// startCommandOf returns the start command of a container program with these
// first arguments.
func startCommandOf(t *testing.T, command []string) launch.StartCommand {
	t.Helper()
	var text strings.Builder
	for _, argument := range command {
		text.WriteString(shellQuote(t, argument) + " ")
	}
	parsed, err := launch.ParseStartCommand(text.String() + containerArguments)
	require.NoError(t, err)
	return parsed
}

func (f launchFixture) launcherOf(t *testing.T, modelStore *store.Store, command []string) *launch.Launcher {
	t.Helper()
	config := f.config
	config.StartCommand = startCommandOf(t, command)
	launcher, err := newLauncher(modelStore, pickerSettings{dataDir: f.dataDir, pluginVersionsDir: filepath.Dir(config.PluginDir), launch: config}, f.server)
	require.NoError(t, err)
	return launcher
}

func (f launchFixture) waitForRecord(t *testing.T, instanceID model.InstanceID) standInRecord {
	t.Helper()
	path := filepath.Join(f.recordDir, string(instanceID)+recordSuffix)
	errorPath := filepath.Join(f.recordDir, errorRecordName+recordSuffix)
	deadline := time.Now().Add(recordWaitTimeout)
	for time.Now().Before(deadline) {
		for _, candidatePath := range []string{path, errorPath} {
			content, err := os.ReadFile(candidatePath)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			require.NoError(t, err)
			var record standInRecord
			require.NoError(t, json.Unmarshal(content, &record))
			require.Empty(t, record.Error, "the stand-in failed with the arguments %q", record.Arguments)
			require.Equal(t, path, candidatePath)
			return record
		}
		time.Sleep(recordWaitPeriod)
	}
	require.FailNow(t, "the stand-in wrote no record", "instance %q", instanceID)
	return standInRecord{}
}

func (f launchFixture) requireCommandLine(t *testing.T, record standInRecord, instanceID model.InstanceID, sessionFlag string, sessionID model.SessionID) {
	t.Helper()
	mounts, err := parseMounts(record.Arguments)
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		filepath.Join(f.dataDir, bridgesDirName, string(instanceID)): readWriteMode,
		f.config.PluginDir:  readOnlyMode,
		f.config.BinaryPath: readOnlyMode,
	}, mounts)
	pluginDir, err := pluginDirOf(record.Arguments)
	require.NoError(t, err)
	require.Equal(t, f.config.PluginDir, pluginDir)

	foundFlag, foundSession, err := sessionOf(record.Arguments)
	require.NoError(t, err)
	require.Equal(t, sessionFlag, foundFlag)
	require.Equal(t, string(sessionID), foundSession)
	otherFlag := launch.SessionIDFlag
	if sessionFlag == launch.SessionIDFlag {
		otherFlag = launch.ResumeFlag
	}
	require.NotContains(t, record.Arguments, otherFlag)
}

// requirePaneShows checks that the pane of the instance shows the text.
func (f launchFixture) requirePaneShows(t *testing.T, ctx context.Context, instanceID model.InstanceID, text string) {
	t.Helper()
	visible, err := f.server.Capture(ctx, instanceID)
	require.NoError(t, err)
	require.Contains(t, visible, text)
}

func (f launchFixture) loadSession(t *testing.T, ctx context.Context, id model.SessionID) model.Session {
	t.Helper()
	session, err := f.store.SessionByID(ctx, id)
	require.NoError(t, err)
	return session
}

func (f launchFixture) sessionByInstance(t *testing.T, ctx context.Context, instanceID model.InstanceID) model.Session {
	t.Helper()
	session, err := f.store.ForegroundSession(ctx, instanceID)
	require.NoError(t, err)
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
	session := f.sessionByInstance(t, ctx, instanceID)
	record := f.waitForRecord(t, instanceID)
	f.requireCommandLine(t, record, instanceID, launch.SessionIDFlag, session.ID)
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
	session := f.sessionByInstance(t, ctx, first)
	f.waitForRecord(t, first)
	pane, found, err := f.server.FindPane(ctx, first)
	require.NoError(t, err)
	require.True(t, found)
	output, err := exec.CommandContext(ctx, "tmux", "-S", f.socketPath, "kill-pane", "-t", pane.ID).CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
	require.Equal(t, model.StateStopped, f.loadSession(t, ctx, session.ID).State)

	second, err := f.launcher.Resume(ctx, session.ID, time.Now())
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	record := f.waitForRecord(t, second)
	f.requireCommandLine(t, record, second, launch.ResumeFlag, session.ID)
	f.requirePaneShows(t, ctx, second, "resuming session "+string(session.ID))
	f.requireAskingAfterRefresh(t, ctx, second, session.ID)
}

func TestFailedSetupNeverMakesAStartFail(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	noServerPath := filepath.Join(dir, "no-server")
	badSocketPath := filepath.Join(dir, strings.Repeat("s", 200))
	silentPath := filepath.Join(t.TempDir(), "silent")
	listener, err := net.Listen("unix", silentPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	logPath := filepath.Join(dir, loopLogFileName)
	for name, test := range map[string]struct {
		socketPath string
		logPath    string
		timeout    time.Duration
		startErr   error
		wantLog    string
	}{
		"failed setup":               {socketPath: noServerPath, logPath: logPath + "1", timeout: tmuxTimeout, wantLog: "no-server"},
		"failed setup without a log": {socketPath: noServerPath, logPath: dir, timeout: tmuxTimeout},
		"failed check":               {socketPath: badSocketPath, logPath: logPath + "2", timeout: tmuxTimeout, wantLog: "list-sessions"},
		"failed check without a log": {socketPath: badSocketPath, logPath: dir, timeout: tmuxTimeout},
		"server without an answer":   {socketPath: silentPath, logPath: logPath + "4", timeout: 100 * time.Millisecond, wantLog: "killed"},
		"failed start":               {socketPath: noServerPath, logPath: logPath + "3", timeout: tmuxTimeout, startErr: errNoWindow},
	} {
		server, err := tmux.NewOnSocket(test.socketPath)
		require.NoError(t, err)
		launcher := setupLauncher{server: server, setup: tmux.SetupConfig{ProgramPath: "/bin/mm"}, logPath: test.logPath, timeout: test.timeout}
		starts := 0
		instanceID, err := launcher.withSetup(t.Context(), func() (model.InstanceID, error) {
			starts++
			return "k3f9", test.startErr
		})
		require.ErrorIs(t, err, test.startErr, name)
		require.Equal(t, model.InstanceID("k3f9"), instanceID, name)
		require.Equal(t, 1, starts, name)
		if test.wantLog != "" {
			content, err := os.ReadFile(test.logPath)
			require.NoError(t, err, name)
			require.Contains(t, string(content), test.wantLog, name)
		}
	}
	require.NoFileExists(t, logPath+"3")
}
