package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/fzf"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/picker"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/plugin"
)

const (
	popupWaitTimeout  = 30 * time.Second
	attachedSession   = "0"
	actionRowText     = "create a new free session"
	popupBorderCorner = "┌"
	noActionText      = "no row matches"
	prefixKey         = "C-b"
	popupKey          = "j"
	outerWindowWidth  = "200"
	outerWindowHeight = "50"
	pickerExitText    = "picker exit status "
	// checkedChangeDelay is the longest wait for a change that the check
	// of the bridge logs reports. It is shorter than the full reload
	// interval of fzf.
	checkedChangeDelay = 5 * time.Second
	// seenStatusDelay is the longest wait for the status line after the
	// user sees a session. Without a redraw by "mm tmux mark-seen" the
	// status line of the test changes only after about 5 seconds.
	seenStatusDelay = 3 * time.Second
)

func TestPickerCommandsCheckTheirArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"picker", "rows"},
		{"picker", "rows", "80"},
		{"picker", "rows", "80", string(picker.SessionsView), "PROJ-1", "PROJ-2"},
		{"picker", "preview"},
		{"picker", "preview", "80"},
		{"picker", "preview", "80", "20"},
		{"picker", "preview", "80", "20", "a", "b"},
		{"picker", "directories"},
		{"picker", "directories", "recent", "PROJ-1", "PROJ-2"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
	}
	for _, args := range [][]string{
		{"picker", "rows", "PROJ-1", string(picker.TicketsView)},
		{"picker", "rows", "", string(picker.SessionsView), "PROJ-1"},
		{"picker", "preview", "wide", "20", "session:a"},
		{"picker", "preview", "", "20", "session:a"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errBadWidth, "%q", args)
	}
	for _, height := range []string{"", "tall", "0", "-3"} {
		args := []string{"picker", "preview", "80", height, "session:a"}
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errBadHeight, "%q", args)
	}
	for _, args := range [][]string{{"picker", "open", "now"}, {"bridge", "check", "now"}} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errUnexpectedArguments, "%q", args)
	}
}

func TestHomeDirectoryMustBeSetAndAbsolute(t *testing.T) {
	t.Parallel()
	lookupHome := func(home string, isSet bool) func(string) (string, bool) {
		return func(name string) (string, bool) {
			if name != homeVariable {
				return "", false
			}
			return home, isSet
		}
	}
	home, err := readHomeDirectory(lookupHome("/home/user", true))
	require.NoError(t, err)
	require.Equal(t, "/home/user", home)
	for _, unset := range []func(string) (string, bool){lookupHome("", false), lookupHome("", true)} {
		_, err = readHomeDirectory(unset)
		require.ErrorIs(t, err, errUnsetVariable)
	}
	for _, relative := range []string{"home/user", "~", "."} {
		_, err = readHomeDirectory(lookupHome(relative, true))
		require.ErrorIs(t, err, errRelativeHome, relative)
	}
}

func TestDirectoriesCommandFailsWithoutAnAbsoluteHome(t *testing.T) {
	t.Parallel()
	program := buildProgram(t)
	for _, home := range []string{"", "relative/home"} {
		ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
		defer cancel()
		command := exec.CommandContext(ctx, program, "picker", "directories", string(picker.RecentDirectories))
		command.Env = []string{dataHomeVariable + "=" + t.TempDir()}
		wanted := errUnsetVariable
		if home != "" {
			command.Env = append(command.Env, homeVariable+"="+home)
			wanted = errRelativeHome
		}
		output, err := command.CombinedOutput()
		require.Error(t, err, "HOME %q", home)
		require.Contains(t, string(output), wanted.Error(), "HOME %q", home)
	}
}

func TestDirectoriesCommandIsPlumbing(t *testing.T) {
	t.Parallel()
	found, _, err := findCommand([]string{"picker", "directories"})
	require.NoError(t, err)
	require.True(t, found.isPlumbing)
	var output bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{helpOption}, &output))
	require.NotContains(t, output.String(), found.name())
}

func TestEveryMenuKindOfThePickerHasAKindOfFzf(t *testing.T) {
	t.Parallel()
	seen := map[fzf.MenuKind]bool{}
	for _, kind := range []picker.MenuKind{picker.MainList, picker.TicketList, picker.DirectoryMenu} {
		converted, err := fzfMenuKind(kind)
		require.NoError(t, err, "%d", kind)
		require.False(t, seen[converted], "%d", kind)
		seen[converted] = true
	}
	_, err := fzfMenuKind(0)
	require.ErrorIs(t, err, errUnknownMenu)
}

func TestEveryKeyOfThePickerHasAKeyOfFzfAndBack(t *testing.T) {
	t.Parallel()
	seen := map[fzf.Key]bool{}
	for _, key := range []picker.Key{picker.KeyEnter, picker.KeyEsc, picker.KeyCtrlC, picker.KeyTab} {
		converted, err := fzfKey(key)
		require.NoError(t, err, "%d", key)
		require.False(t, seen[converted], "%d", key)
		seen[converted] = true
		back, err := pickerKey(converted)
		require.NoError(t, err, "%d", key)
		require.Equal(t, key, back)
	}
	_, err := fzfKey(0)
	require.ErrorIs(t, err, errUnknownKey)
	_, err = pickerKey(0)
	require.ErrorIs(t, err, errUnknownKey)
}

func TestPickerSettingsRequireEveryVariable(t *testing.T) {
	t.Parallel()
	environment := map[string]string{
		dataHomeVariable:      "/data",
		homeVariable:          "/home/user",
		jiraURLVariable:       "https://api.atlassian.com/ex/jira/cloud-id",
		jiraUserVariable:      "user@example.com",
		jiraTokenPathVariable: "/secrets/jira-token",
	}
	lookupWithout := func(missing string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			value, isSet := environment[name]
			return value, isSet && name != missing
		}
	}
	settings, err := readPickerSettings(lookupWithout(""), noEnviron, "/bin/mm")
	require.NoError(t, err)
	require.Equal(t, []string{"curb", "claude"}, settings.launch.InstanceCommand)
	require.Equal(t, "/bin/mm", settings.launch.BinaryPath)
	require.Equal(t, "/home/user", settings.homeDirectory)
	require.Equal(t, filepath.Join("/data", dataDirectoryName), settings.dataDirectory)
	require.True(t, strings.HasPrefix(settings.pluginRoot, settings.dataDirectory+"/"))

	for name := range environment {
		settings, err := readPickerSettings(lookupWithout(name), noEnviron, "/bin/mm")
		if name == dataHomeVariable {
			require.NoError(t, err)
			require.Equal(t, filepath.Join("/home/user", defaultDataHome, dataDirectoryName), settings.dataDirectory, "the data home falls back to HOME")
			continue
		}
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
		homeVariable + "=" + t.TempDir(),
		dataHomeVariable + "=" + t.TempDir(),
		jiraURLVariable + "=https://api.atlassian.com/ex/jira/cloud-id",
		jiraUserVariable + "=user@example.com",
		jiraTokenPathVariable + "=/secrets/jira-token",
	}
	output, err := command.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(output), errNoTmuxServer.Error())
}

// pickerFixture is a tmux server with an attached client and one live
// instance. The client runs in a pane of a second tmux server. That
// pane is the terminal of the user.
type pickerFixture struct {
	launchFixture
	outerSocket   string
	homePane      string
	instance      model.InstanceID
	session       model.SessionID
	commandTarget string
}

// newPickerServer returns a fixture with the tmux server and the live
// instance. Its terminal does not run yet.
func newPickerServer(t *testing.T) pickerFixture {
	t.Helper()
	for _, program := range []string{"tmux", "fzf"} {
		_, err := exec.LookPath(program)
		require.NoError(t, err, "the picker tests need %s", program)
	}
	f := pickerFixture{launchFixture: newLaunchFixture(t)}
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	for name, value := range map[string]string{
		dataHomeVariable:      f.dataHome,
		jiraURLVariable:       f.config.JiraURL,
		jiraUserVariable:      f.config.JiraUser,
		jiraTokenPathVariable: f.config.JiraTokenPath,
		"PATH":                installStandInAsCurb(t, f.config.InstanceCommand) + string(os.PathListSeparator) + os.Getenv("PATH"),
	} {
		runTmux(t, f.socket, "set-environment", "-g", name, value)
	}
	for _, name := range []string{"FZF_DEFAULT_OPTS", "FZF_DEFAULT_OPTS_FILE"} {
		_, _ = exec.CommandContext(ctx, "tmux", "-S", f.socket, "set-environment", "-g", "-u", name).CombinedOutput()
	}

	var err error
	f.instance, err = f.launcher.Start(ctx, t.TempDir(), model.NoTicket, "", time.Now())
	require.NoError(t, err)
	f.session = f.sessionOfInstance(t, ctx, f.instance).ID
	f.waitForRecord(t, f.instance)
	return f
}

// newPickerFixture returns a fixture whose terminal runs an attached
// client of the tmux server. The popup key is set.
func newPickerFixture(t *testing.T) pickerFixture {
	t.Helper()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.attachTerminal(t)
	f.homePane = f.clientPane(t)
	require.NoError(t, f.server.Setup(ctx, f.config.BinaryPath))
	return f
}

// pickerOutsideTmux returns a shell command that runs "mm picker open"
// outside tmux and then prints its exit status. The tmux server of the
// fixture is the default server of that "mm".
func (f pickerFixture) pickerOutsideTmux(t *testing.T) string {
	t.Helper()
	return "env -u TMUX -u FZF_DEFAULT_OPTS -u FZF_DEFAULT_OPTS_FILE TMUX_TMPDIR=" + shellQuote(t, f.defaultSocketDirectory(t)) + " " +
		shellQuote(t, f.config.BinaryPath) + " picker open; echo " + pickerExitText + "$?; exec cat"
}

// defaultSocketDirectory returns a directory for "TMUX_TMPDIR". tmux
// looks for its default server at "tmux-<uid>/default" in it. That path
// links to the socket of the fixture.
func (f pickerFixture) defaultSocketDirectory(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	socketDirectory := filepath.Join(directory, fmt.Sprintf("tmux-%d", os.Getuid()))
	require.NoError(t, os.Mkdir(socketDirectory, 0o700))
	require.NoError(t, os.Symlink(f.socket, filepath.Join(socketDirectory, "default")))
	return directory
}

// startTerminal starts the terminal of the user. It runs the shell
// command with the environment of the tmux server of the fixture.
func (f *pickerFixture) startTerminal(t *testing.T, command string) {
	t.Helper()
	f.outerSocket = filepath.Join(t.TempDir(), "outer")
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), tmuxTimeout)
		defer cleanupCancel()
		_ = exec.CommandContext(cleanupCtx, "tmux", "-S", f.outerSocket, "kill-server").Run()
	})
	args := []string{"-f", os.DevNull, "new-session", "-d", "-x", outerWindowWidth, "-y", outerWindowHeight}
	for _, line := range strings.Split(strings.TrimSpace(runTmux(t, f.socket, "show-environment", "-g")), "\n") {
		if strings.Contains(line, "=") {
			args = append(args, "-e", line)
		}
	}
	runTmux(t, f.outerSocket, append(args, command)...)
	f.commandTarget = strings.TrimSpace(runTmux(t, f.outerSocket, "list-panes", "-F", "#{pane_id}"))
}

// attachTerminal starts the terminal of the user with a client that
// attaches to the first session of the tmux server. It waits until the
// client attaches.
func (f *pickerFixture) attachTerminal(t *testing.T) {
	t.Helper()
	attachedClientCount := func() int {
		clients := runTmux(t, f.socket, "list-clients", "-f", "#{==:#{client_session},"+attachedSession+"}", "-F", "#{client_name}")
		return len(strings.Fields(clients))
	}
	countBefore := attachedClientCount()
	f.startTerminal(t, "env -u TMUX tmux -S "+f.socket+" attach-session -t ="+attachedSession+":")
	f.waitFor(t, "a client attaches", func() bool {
		return attachedClientCount() == countBefore+1
	})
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
	return runTmux(t, f.outerSocket, "capture-pane", "-p", "-t", f.commandTarget)
}

func (f pickerFixture) clientPane(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(runTmux(t, f.socket, "list-clients", "-F", "#{pane_id}"))
}

// openPopup presses the popup key in the terminal of the user.
func (f pickerFixture) openPopup(t *testing.T) {
	t.Helper()
	f.sendKeys(t, prefixKey, popupKey)
	f.waitForRows(t)
}

func (f pickerFixture) waitForRows(t *testing.T) {
	t.Helper()
	f.waitFor(t, "the picker shows its rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, standInPaneTitle) && strings.Contains(screen, actionRowText)
	})
}

// waitForClientOn waits until the client shows the pane of the instance.
// It returns the tmux session of that pane.
func (f pickerFixture) waitForClientOn(t *testing.T, ctx context.Context, instance model.InstanceID) string {
	t.Helper()
	pane, isFound, err := f.server.FindPane(ctx, instance)
	require.NoError(t, err)
	require.True(t, isFound)
	f.waitFor(t, "the client shows the instance", func() bool {
		return f.clientPane(t) == pane.ID
	})
	return pane.SessionName
}

func (f pickerFixture) sendKeys(t *testing.T, args ...string) {
	t.Helper()
	runTmux(t, f.outerSocket, append([]string{"send-keys", "-t", f.commandTarget}, args...)...)
}

// waitForClosedPopup waits until the terminal shows no popup border. The
// popup closes only when "mm" ends well. The border stays while "mm"
// acts on the choice after fzf ends and the screen is empty.
func (f pickerFixture) waitForClosedPopup(t *testing.T) {
	t.Helper()
	f.waitFor(t, "the popup closes", func() bool {
		return !strings.Contains(f.terminal(t), popupBorderCorner)
	})
}

func TestPickerOutsideTmuxAttachesTheTerminalToTheSessionChosenWithEnter(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.startTerminal(t, f.pickerOutsideTmux(t))
	f.waitForRows(t)

	f.sendKeys(t, "-l", "build")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "1/2") && !strings.Contains(screen, actionRowText)
	})
	f.sendKeys(t, "Enter")

	sessionName := f.waitForClientOn(t, ctx, f.instance)
	runTmux(t, f.socket, "detach-client", "-s", "="+sessionName+":")
	f.waitFor(t, "the picker ends well after the detach", func() bool {
		return strings.Contains(f.terminal(t), pickerExitText+"0")
	})
	require.False(t, f.loadSession(t, ctx, f.session).IsUnread())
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

	f.waitForClosedPopup(t)
	f.waitForClientOn(t, ctx, f.instance)
	session := f.loadSession(t, ctx, f.session)
	require.Equal(t, f.instance, session.InstanceID)
	require.False(t, session.IsUnread())
}

func TestPickerInAPopupStartsAFreeSessionInARecentDirectoryThroughCurb(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	recent := f.loadSession(t, ctx, f.session).WorkDir
	f.openPopup(t)

	f.sendKeys(t, "-l", "free session")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "1/2") && !strings.Contains(screen, standInPaneTitle)
	})
	f.sendKeys(t, "Enter")
	f.waitFor(t, "the directory menu shows the recent directory", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "RECENT") && strings.Contains(screen, recent)
	})
	f.sendKeys(t, "Enter")

	f.waitForClosedPopup(t)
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
	require.Equal(t, recent, started.WorkDir)
	record := f.waitForRecord(t, started.InstanceID)
	require.Equal(t, instanceArgument, record.Arguments[0], "the stand-in runs as %q", instanceProgram)
	mounts, err := parseMounts(record.Arguments)
	require.NoError(t, err)
	mountedPlugin, err := hostPathOf(mounts, launch.ContainerPluginDirectory)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(f.dataDirectory, pluginDirectory), filepath.Dir(mountedPlugin))
	require.FileExists(t, filepath.Join(mountedPlugin, plugin.HooksFile))
	f.waitForClientOn(t, ctx, started.InstanceID)
}

func TestPickerInAPopupShowsOnlyTheTicketsAfterTab(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	f.openPopup(t)

	f.sendKeys(t, "Tab")
	f.waitFor(t, "the tickets view without the sessions", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "tickets >") && strings.Contains(screen, "SESSIONS") && !strings.Contains(screen, standInPaneTitle)
	})
	f.sendKeys(t, "Escape")

	f.waitForClosedPopup(t)
	require.Equal(t, f.homePane, f.clientPane(t))
}

func TestPickerInAPopupClosesOnEsc(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.openPopup(t)

	f.sendKeys(t, "Escape")

	f.waitForClosedPopup(t)
	require.Equal(t, f.homePane, f.clientPane(t))
	require.True(t, f.loadSession(t, ctx, f.session).IsLive())
}

func TestPickerInAPopupKeepsAnErrorVisible(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	f.openPopup(t)

	f.sendKeys(t, "-l", "nothing-matches-this")
	f.waitFor(t, "no row matches the typed text", func() bool {
		return strings.Contains(f.terminal(t), "0/2")
	})
	f.sendKeys(t, "Enter")

	f.waitFor(t, "the popup shows the error", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, noActionText) && strings.Contains(screen, "picker open:")
	})
	require.Equal(t, f.homePane, f.clientPane(t))
	require.Contains(t, f.terminal(t), noActionText, "the popup closed after the error")
}

func TestSwitchingToAWindowWithTmuxMarksItsSessionSeen(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.requireAskingAfterRefresh(t, ctx, f.instance, f.session)
	require.True(t, f.loadSession(t, ctx, f.session).IsUnread())
	pane, isFound, err := f.server.FindPane(ctx, f.instance)
	require.NoError(t, err)
	require.True(t, isFound)

	runTmux(t, f.socket, "switch-client", "-t", pane.ID)

	f.waitFor(t, "the hook marks the session seen", func() bool {
		return !f.loadSession(t, ctx, f.session).IsUnread()
	})
	markSeen := shellQuote(t, f.config.BinaryPath) + " tmux mark-seen " + shellQuote(t, string(f.instance))
	require.Empty(t, runTmux(t, f.socket, "run-shell", markSeen), "tmux shows the output of a hook over the pane")
}

// runMM runs "mm" with the arguments outside tmux. The tmux server of
// the fixture is its default server. It returns the standard output, the
// standard error and the error of the run.
func (f pickerFixture) runMM(t *testing.T, ctx context.Context, args ...string) (string, string, error) {
	t.Helper()
	command := exec.CommandContext(ctx, f.config.BinaryPath, args...)
	command.Env = append(os.Environ(),
		"TMUX=",
		"TMUX_TMPDIR="+f.defaultSocketDirectory(t),
		dataHomeVariable+"="+f.dataHome,
		homeVariable+"="+t.TempDir())
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	return stdout.String(), stderr.String(), err
}

func TestBridgeCheckNamesTheInstanceUntilTheRowsApplyItsLog(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	check, _, err := f.runMM(t, ctx, "bridge", "check")
	require.NoError(t, err)
	require.Equal(t, string(f.instance)+"\n", check, "the hooks of the start are not applied yet")
	_, _, err = f.runMM(t, ctx, "picker", "rows", "150", string(picker.SessionsView))
	require.NoError(t, err)
	check, _, err = f.runMM(t, ctx, "bridge", "check")
	require.NoError(t, err)
	require.Empty(t, check)

	f.reportHook(t, "user-prompt-submit-typed.json")
	check, _, err = f.runMM(t, ctx, "bridge", "check")
	require.NoError(t, err)
	require.Equal(t, string(f.instance)+"\n", check)
	_, _, err = f.runMM(t, ctx, "picker", "rows", "150", string(picker.SessionsView))
	require.NoError(t, err)
	check, _, err = f.runMM(t, ctx, "bridge", "check")
	require.NoError(t, err)
	require.Empty(t, check)
}

// reportHook feeds the hook input of the test data to the bridge of the
// instance of the fixture.
func (f pickerFixture) reportHook(t *testing.T, hook string) {
	t.Helper()
	bridgeDirectory := filepath.Join(f.dataDirectory, bridgesDirectory, string(f.instance))
	hookPath := filepath.Join("..", "bridge", "testdata", "rebuilt", hook)
	_, err := reportHookInput(f.config.BinaryPath, bridgeDirectory, hookPath, string(f.session))
	require.NoError(t, err)
}

func TestPickerRowsShowAnEventOfTheBridgeLogAfterThePreviousRun(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	rows, _, err := f.runMM(t, ctx, "picker", "rows", "150", string(picker.SessionsView))
	require.NoError(t, err)
	require.Contains(t, rows, string(model.StateAsking))

	f.reportHook(t, "user-prompt-submit-typed.json")

	rows, _, err = f.runMM(t, ctx, "picker", "rows", "150", string(picker.SessionsView))
	require.NoError(t, err)
	require.Contains(t, rows, string(model.StateWorking))
	require.NotContains(t, rows, string(model.StateAsking))
}

func TestPickerRowsAfterAFailedRefreshShowTheStoredRowsAndTheError(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	require.NoError(t, os.RemoveAll(filepath.Join(f.dataDirectory, bridgesDirectory, string(f.instance))))

	rows, errorText, err := f.runMM(t, ctx, "picker", "rows", "150", string(picker.SessionsView))

	require.Error(t, err)
	require.Contains(t, errorText, string(f.instance))
	require.Contains(t, rows, standInPaneTitle)
	require.Contains(t, rows, actionRowText)
}

func TestPickerInAPopupShowsAStateChangeWithoutAKeyPress(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	f.openPopup(t)
	f.waitFor(t, "the list shows the asking session", func() bool {
		return strings.Contains(f.terminal(t), string(model.StateAsking))
	})

	f.reportHook(t, "user-prompt-submit-typed.json")
	reported := time.Now()

	f.waitFor(t, "the list shows the working session", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, string(model.StateWorking)) && !strings.Contains(screen, string(model.StateAsking))
	})
	require.Less(t, time.Since(reported), checkedChangeDelay, "the check shows the change before a full reload")
}

func TestTmuxStatusCountsTheSessionsAfterARefresh(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()

	status, _, err := f.runMM(t, ctx, "tmux", "status")
	require.NoError(t, err)
	require.Contains(t, status, "1 "+string(model.StateAsking))

	f.reportHook(t, "user-prompt-submit-typed.json")
	status, _, err = f.runMM(t, ctx, "tmux", "status")
	require.NoError(t, err)
	require.Empty(t, status, "a working session needs nothing from the user")

	f.reportHook(t, "stop-plain.json")
	status, _, err = f.runMM(t, ctx, "tmux", "status")
	require.NoError(t, err)
	require.Contains(t, status, "1 "+string(model.StateReady))
	require.NotContains(t, status, string(model.StateAsking))
}

func TestTmuxStatusLeavesOutTheSessionOfTheGivenInstance(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	askingCounter := "1 " + string(model.StateAsking)

	status, _, err := f.runMM(t, ctx, "tmux", "status", string(f.instance))
	require.NoError(t, err)
	require.NotContains(t, status, askingCounter)

	for _, args := range [][]string{{"tmux", "status"}, {"tmux", "status", ""}} {
		status, _, err = f.runMM(t, ctx, args...)
		require.NoError(t, err)
		require.Contains(t, status, askingCounter, "%q", args)
	}
}

func TestTmuxStatusAfterAFailedRefreshPrintsTheStoredCountsAndTheError(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	_, _, err := f.runMM(t, ctx, "tmux", "status")
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(f.dataDirectory, bridgesDirectory, string(f.instance))))

	status, errorText, err := f.runMM(t, ctx, "tmux", "status")

	require.Error(t, err)
	require.Contains(t, errorText, string(f.instance))
	require.Contains(t, status, "1 "+string(model.StateAsking))
}

func TestTmuxStatusLineDropsAReadySessionAsSoonAsTheUserSeesIt(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	runTmux(t, f.socket, "set-option", "-g", "status-interval", "0")
	userClient := strings.TrimSpace(runTmux(t, f.socket, "list-clients", "-F", "#{client_name}"))
	other := f
	other.attachTerminal(t)
	f.reportHook(t, "user-prompt-submit-typed.json")
	f.reportHook(t, "stop-plain.json")
	readyCounter := "1 " + string(model.StateReady)
	require.NoError(t, f.server.RefreshStatus(ctx))
	for _, terminal := range []pickerFixture{f, other} {
		terminal.waitFor(t, "the status line counts the ready session", func() bool {
			return strings.Contains(terminal.terminal(t), readyCounter)
		})
	}
	pane, isFound, err := f.server.FindPane(ctx, f.instance)
	require.NoError(t, err)
	require.True(t, isFound)

	runTmux(t, f.socket, "switch-client", "-c", userClient, "-t", pane.ID)
	switched := time.Now()

	other.waitFor(t, "the status line of the other client drops the ready session", func() bool {
		return !strings.Contains(other.terminal(t), readyCounter)
	})
	require.Less(t, time.Since(switched), seenStatusDelay, "mark-seen redraws the status line of every client")
	require.False(t, f.loadSession(t, ctx, f.session).IsUnread())
}

func TestFileDirectoriesReportAMissingDirectoryToThePicker(t *testing.T) {
	t.Parallel()
	_, err := fileDirectories{}.Resolve(filepath.Join(t.TempDir(), "missing"))
	require.ErrorIs(t, err, picker.ErrNotDirectory)
}

func TestProjectMasksComeFromTheirVariableInOrder(t *testing.T) {
	t.Parallel()
	masks, err := readProjectMasks(lookupIn(map[string]string{}))
	require.NoError(t, err)
	want, err := picker.ParseProjectMasks([]string{"*.git"})
	require.NoError(t, err)
	require.Equal(t, want, masks, "an unset variable gives the default")

	masks, err = readProjectMasks(lookupIn(map[string]string{projectMasksVariable: ""}))
	require.NoError(t, err)
	require.Empty(t, masks, "an empty value gives no masks")

	masks, err = readProjectMasks(lookupIn(map[string]string{projectMasksVariable: "acme-*.repo:*.git:*"}))
	require.NoError(t, err)
	want, err = picker.ParseProjectMasks([]string{"acme-*.repo", "*.git", "*"})
	require.NoError(t, err)
	require.Equal(t, want, masks)
}

func TestBadProjectMaskIsAnErrorThatNamesTheVariable(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"acme", "*.git:", ":*.git", "*.git::*", "a*b*", "*.git:plain"} {
		_, err := readProjectMasks(lookupIn(map[string]string{projectMasksVariable: value}))
		require.ErrorContains(t, err, projectMasksVariable, "%q", value)
	}
}

func TestPickerSettingsRejectABadProjectMask(t *testing.T) {
	t.Parallel()
	environment := map[string]string{
		homeVariable:          "/home/user",
		jiraURLVariable:       "https://api.atlassian.com/ex/jira/cloud-id",
		jiraUserVariable:      "user@example.com",
		jiraTokenPathVariable: "/secrets/jira-token",
		projectMasksVariable:  "acme",
	}
	_, err := readPickerSettings(lookupIn(environment), noEnviron, "/bin/mm")
	require.ErrorContains(t, err, projectMasksVariable)
}
