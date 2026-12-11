package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
)

const (
	popupWaitTimeout  = 30 * time.Second
	popupStatusFile   = "picker-status"
	attachedSession   = "0"
	actionRowText     = "create a new free session"
	successStatus     = "0"
	outerWindowWidth  = "200"
	outerWindowHeight = "50"
)

func TestPickerCommandsCheckTheirArgumentCount(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"picker", "rows", "PROJ-1", "PROJ-2"},
		{"picker", "preview"},
		{"picker", "preview", "a", "b"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
	}
	err := Run(context.Background(), []string{"picker", "open", "now"}, &bytes.Buffer{})
	require.ErrorIs(t, err, errUnexpectedArguments)
}

func TestPickerSettingsRequireEveryVariable(t *testing.T) {
	t.Parallel()
	environment := map[string]string{
		dataDirectoryVariable:    "/data",
		defaultDirectoryVariable: "/work",
		jiraURLVariable:          "https://api.atlassian.com/ex/jira/cloud-id",
		jiraUserVariable:         "user@example.com",
		jiraTokenPathVariable:    "/secrets/jira-token",
	}
	lookupWithout := func(missing string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			value, isSet := environment[name]
			return value, isSet && name != missing
		}
	}
	settings, err := readPickerSettings(lookupWithout(""), "/bin/mm")
	require.NoError(t, err)
	require.Equal(t, []string{"curb", "claude"}, settings.launch.InstanceCommand)
	require.Equal(t, "/bin/mm", settings.launch.BinaryPath)
	require.Equal(t, "/work", settings.defaultDirectory)
	require.True(t, strings.HasPrefix(settings.launch.PluginDir, "/data/"))

	for name := range environment {
		_, err := readPickerSettings(lookupWithout(name), "/bin/mm")
		require.ErrorIs(t, err, errUnsetVariable, name)
		require.ErrorContains(t, err, name)
	}
}

func TestPickerNeedsTheTmuxServerOnlyInsideTmux(t *testing.T) {
	t.Parallel()
	for _, decision := range []struct {
		isInsideTmux, isRunning, shouldSetup bool
		err                                  error
	}{
		{isInsideTmux: true, isRunning: true, shouldSetup: true},
		{isInsideTmux: true, isRunning: false, err: errNoTmuxServer},
		{isInsideTmux: false, isRunning: true, shouldSetup: true},
		{isInsideTmux: false, isRunning: false, shouldSetup: false},
	} {
		shouldSetup, err := shouldSetupTmux(decision.isInsideTmux, decision.isRunning)
		require.ErrorIs(t, err, decision.err, "%+v", decision)
		require.Equal(t, decision.shouldSetup, shouldSetup, "%+v", decision)
	}
}

func TestPickerInsideTmuxFailsWhenItsServerDoesNotAnswer(t *testing.T) {
	t.Parallel()
	program := buildProgram(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, program, "picker", "open")
	command.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"TMUX=" + filepath.Join(t.TempDir(), "missing-socket") + ",1,0",
		dataDirectoryVariable + "=" + t.TempDir(),
		defaultDirectoryVariable + "=" + t.TempDir(),
		jiraURLVariable + "=https://api.atlassian.com/ex/jira/cloud-id",
		jiraUserVariable + "=user@example.com",
		jiraTokenPathVariable + "=/secrets/jira-token",
	}
	output, err := command.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(output), errNoTmuxServer.Error())
}

func TestJiraLookupFailsUntilTheClientExists(t *testing.T) {
	t.Parallel()
	_, err := missingJiraClient{}.Fetch(context.Background(), "PROJ-1")
	require.ErrorIs(t, err, errNotImplemented)
}

// pickerFixture is a tmux server with an attached client and one live
// instance. The client runs in a pane of a second tmux server. That
// pane is the terminal of the user.
type pickerFixture struct {
	launchFixture
	outerSocket   string
	client        string
	homePane      string
	instance      model.InstanceID
	session       model.SessionID
	statusPath    string
	commandTarget string
}

func newPickerFixture(t *testing.T) pickerFixture {
	t.Helper()
	for _, program := range []string{"tmux", "fzf"} {
		_, err := exec.LookPath(program)
		require.NoError(t, err, "the picker tests need %s", program)
	}
	f := pickerFixture{launchFixture: newLaunchFixture(t)}
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	for name, value := range map[string]string{
		dataDirectoryVariable:    f.dataDirectory,
		defaultDirectoryVariable: t.TempDir(),
		jiraURLVariable:          f.config.JiraURL,
		jiraUserVariable:         f.config.JiraUser,
		jiraTokenPathVariable:    f.config.JiraTokenPath,
		"PATH":                   installStandInAsCurb(t, f.config.InstanceCommand) + string(os.PathListSeparator) + os.Getenv("PATH"),
	} {
		f.tmux(t, f.socket, "set-environment", "-g", name, value)
	}
	for _, name := range []string{"FZF_DEFAULT_OPTS", "FZF_DEFAULT_OPTS_FILE"} {
		_, _ = exec.CommandContext(ctx, "tmux", "-S", f.socket, "set-environment", "-g", "-u", name).CombinedOutput()
	}

	var err error
	f.instance, err = f.launcher.Start(ctx, t.TempDir(), model.NoTicket, time.Now())
	require.NoError(t, err)
	f.session = f.sessionOfInstance(t, ctx, f.instance).ID
	f.waitForRecord(t, f.instance)

	f.outerSocket = filepath.Join(t.TempDir(), "outer")
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), tmuxTimeout)
		defer cleanupCancel()
		_ = exec.CommandContext(cleanupCtx, "tmux", "-S", f.outerSocket, "kill-server").Run()
	})
	attach := "env -u TMUX tmux -S " + f.socket + " attach-session -t =" + attachedSession + ":"
	f.tmux(t, f.outerSocket, "-f", os.DevNull, "new-session", "-d", "-x", outerWindowWidth, "-y", outerWindowHeight, attach)
	f.commandTarget = strings.TrimSpace(f.tmux(t, f.outerSocket, "list-panes", "-F", "#{pane_id}"))
	f.waitFor(t, "a client attaches", func() bool {
		return strings.TrimSpace(f.tmux(t, f.socket, "list-clients", "-F", "#{client_session}")) == attachedSession
	})
	f.client = strings.TrimSpace(f.tmux(t, f.socket, "list-clients", "-F", "#{client_name}"))
	f.homePane = f.clientPane(t)
	f.statusPath = filepath.Join(t.TempDir(), popupStatusFile)
	return f
}

// installStandInAsCurb writes a script named like the instance program
// into a new directory and returns the directory. The script runs the
// stand-in command with its own arguments.
func installStandInAsCurb(t *testing.T, standIn []string) string {
	t.Helper()
	directory := t.TempDir()
	quoted := make([]string, 0, len(standIn))
	for _, argument := range standIn {
		quoted = append(quoted, shellQuote(t, argument))
	}
	script := "#!/bin/sh\nexec " + strings.Join(quoted, " ") + " \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(directory, instanceProgram), []byte(script), 0o700))
	return directory
}

// shellQuote returns the value in single quotes for "sh". It fails the
// test if the value holds a single quote.
func shellQuote(t *testing.T, value string) string {
	t.Helper()
	require.NotContains(t, value, "'")
	return "'" + value + "'"
}

func (f pickerFixture) tmux(t *testing.T, socket string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", socket}, args...)...).CombinedOutput()
	require.NoError(t, err, "tmux %q: %s", args, output)
	return string(output)
}

func (f pickerFixture) waitFor(t *testing.T, what string, isDone func() bool) {
	t.Helper()
	deadline := time.Now().Add(popupWaitTimeout)
	for time.Now().Before(deadline) {
		if isDone() {
			return
		}
		time.Sleep(recordWaitPeriod)
	}
	require.FailNow(t, "timed out", "%s. The terminal shows:\n%s", what, f.terminal(t))
}

// terminal returns what the terminal of the user shows.
func (f pickerFixture) terminal(t *testing.T) string {
	t.Helper()
	return f.tmux(t, f.outerSocket, "capture-pane", "-p", "-t", f.commandTarget)
}

func (f pickerFixture) clientPane(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(f.tmux(t, f.socket, "list-clients", "-F", "#{pane_id}"))
}

// openPopup runs the command of the popup key in a popup of the client.
// The popup writes the exit status of "mm" into the status file.
func (f pickerFixture) openPopup(t *testing.T) {
	t.Helper()
	command := f.config.BinaryPath + " picker open; echo $? > " + f.statusPath
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	popup := exec.CommandContext(ctx, "tmux", "-S", f.socket,
		"display-popup", "-c", f.client, "-E", "-w", "100%", "-h", "100%", command)
	require.NoError(t, popup.Start())
	t.Cleanup(func() {
		cancel()
		_ = popup.Wait()
	})
	f.waitFor(t, "the picker shows its rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, typedPrompt) && strings.Contains(screen, actionRowText)
	})
}

func (f pickerFixture) sendKeys(t *testing.T, args ...string) {
	t.Helper()
	f.tmux(t, f.outerSocket, append([]string{"send-keys", "-t", f.commandTarget}, args...)...)
}

func (f pickerFixture) waitForStatus(t *testing.T) string {
	t.Helper()
	var status string
	f.waitFor(t, "the picker ends", func() bool {
		content, err := os.ReadFile(f.statusPath)
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		require.NoError(t, err)
		status = strings.TrimSpace(string(content))
		return status != ""
	})
	return status
}

func TestPickerInAPopupShowsTheSessionChosenWithEnter(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.openPopup(t)
	require.True(t, f.loadSession(t, ctx, f.session).IsUnread())

	f.sendKeys(t, "-l", "build")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "1/2") && !strings.Contains(screen, actionRowText)
	})
	f.sendKeys(t, "Enter")

	require.Equal(t, successStatus, f.waitForStatus(t))
	pane, isFound, err := f.server.FindPane(ctx, f.instance)
	require.NoError(t, err)
	require.True(t, isFound)
	f.waitFor(t, "the client shows the instance", func() bool {
		return f.clientPane(t) == pane.ID
	})
	session := f.loadSession(t, ctx, f.session)
	require.Equal(t, f.instance, session.InstanceID)
	require.False(t, session.IsUnread())
}

func TestPickerInAPopupStartsAFreeSessionThroughCurb(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.openPopup(t)

	f.sendKeys(t, "-l", "create")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "1/2") && !strings.Contains(screen, typedPrompt)
	})
	f.sendKeys(t, "Enter")

	require.Equal(t, successStatus, f.waitForStatus(t))
	modelStore, err := store.New(f.dataDirectory)
	require.NoError(t, err)
	loaded, err := modelStore.Load(ctx)
	require.NoError(t, err)
	var started model.Session
	for _, session := range loaded.LiveSessions() {
		if session.ID != f.session {
			started = session
		}
	}
	require.True(t, started.IsLive(), "no new live session")
	require.True(t, started.IsFree())
	record := f.waitForRecord(t, started.InstanceID)
	require.Equal(t, instanceArgument, record.Arguments[0], "the stand-in runs as %q", instanceProgram)
	pane, isFound, err := f.server.FindPane(ctx, started.InstanceID)
	require.NoError(t, err)
	require.True(t, isFound)
	f.waitFor(t, "the client shows the new instance", func() bool {
		return f.clientPane(t) == pane.ID
	})
}

func TestPickerInAPopupClosesOnEsc(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.openPopup(t)

	f.sendKeys(t, "Escape")

	require.Equal(t, successStatus, f.waitForStatus(t))
	f.waitFor(t, "the popup closes", func() bool {
		return !strings.Contains(f.terminal(t), actionRowText)
	})
	require.Equal(t, f.homePane, f.clientPane(t))
	require.True(t, f.loadSession(t, ctx, f.session).IsLive())
}
