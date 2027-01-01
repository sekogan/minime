package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/fzf"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/picker"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/plugin"
)

const (
	popupWaitTimeout  = 30 * time.Second
	attachedSession   = "0"
	createCommandText = "create a new session"
	popupBorderCorner = "┌"
	noRowText         = "No row matches."
	prefixKey         = "C-b"
	popupKey          = "j"
	errorsPopupKey    = "e"
	outerWindowWidth  = "200"
	outerWindowHeight = "50"
	narrowWindowWidth = "80"
	previewBorders    = "╭│╰"
	pickerExitText    = "picker exit status "
	// checkedChangeDelay is the longest wait for a change of the model. It
	// is shorter than the time between two builds of the rows without a change.
	checkedChangeDelay = 5 * time.Second
	// seenStatusDelay is the longest wait for the status line after the
	// user sees a session. Without a redraw by "mm tmux mark-seen" the
	// status line of the test changes only after about 5 seconds.
	seenStatusDelay = 3 * time.Second
	// quietStatusPeriod is long enough for some runs of the status command.
	quietStatusPeriod = time.Second
)

func TestPickerCommandsCheckTheirArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"picker", "preview"},
		{"picker", "preview", "80"},
		{"picker", "preview", "80", "20"},
		{"picker", "preview", "80", "20", "a", "b"},
		{"picker", "preview", showRemovedSessionsFlag, "80", "20"},
		{"picker", "directories"},
		{"picker", "directories", "recent", "PROJ-1", "PROJ-2"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
	}
	for _, args := range [][]string{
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
	for _, args := range [][]string{{"picker", "open", "now"}, {"errors", "show", "now"}} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errUnexpectedArguments, "%q", args)
	}
}

func TestHomeDirectoryMustBeSetAndAbsolute(t *testing.T) {
	t.Parallel()
	lookupHome := func(homeDir string, isSet bool) func(string) (string, bool) {
		return func(name string) (string, bool) {
			if name != homeVariable {
				return "", false
			}
			return homeDir, isSet
		}
	}
	homeDir, err := readHomeDir(lookupHome("/home/user", true))
	require.NoError(t, err)
	require.Equal(t, "/home/user", homeDir)
	for _, unset := range []func(string) (string, bool){lookupHome("", false), lookupHome("", true)} {
		_, err = readHomeDir(unset)
		require.ErrorIs(t, err, errUnsetVariable)
	}
	for _, relativeDir := range []string{"home/user", "~", "."} {
		_, err = readHomeDir(lookupHome(relativeDir, true))
		require.ErrorIs(t, err, errRelativeHome, relativeDir)
	}
}

func TestDirectoriesCommandFailsWithoutAnAbsoluteHome(t *testing.T) {
	t.Parallel()
	programPath := buildProgram(t)
	for _, homeDir := range []string{"", "relative/home"} {
		ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
		defer cancel()
		command := exec.CommandContext(ctx, programPath, "picker", "directories", string(picker.RecentDirectories))
		command.Env = []string{dataHomeVariable + "=" + t.TempDir()}
		wanted := errUnsetVariable
		if homeDir != "" {
			command.Env = append(command.Env, homeVariable+"="+homeDir)
			wanted = errRelativeHome
		}
		output, err := command.CombinedOutput()
		require.Error(t, err, "HOME %q", homeDir)
		require.Contains(t, string(output), wanted.Error(), "HOME %q", homeDir)
	}
}

func TestCommandsThatOnlyProgramsCallArePlumbing(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"picker", "directories"}, {"errors", "show"}} {
		found, _, err := findCommand(args)
		require.NoError(t, err)
		require.True(t, found.isPlumbing)
		var output bytes.Buffer
		require.NoError(t, Run(context.Background(), []string{helpFlag}, &output))
		require.NotContains(t, output.String(), found.name())
	}
}

func TestEveryMenuKindOfThePickerHasAKindOfFzf(t *testing.T) {
	t.Parallel()
	for kind, want := range map[picker.MenuKind]fzf.MenuKind{
		picker.MainList:      fzf.ListMenu,
		picker.TicketList:    fzf.ListMenu,
		picker.TicketMenu:    fzf.ListMenu,
		picker.DirectoryMenu: fzf.DirectoryMenu,
		picker.ErrorList:     fzf.AlertMenu,
		picker.NoticeMenu:    fzf.NoticeMenu,
	} {
		converted, err := fzfMenuKind(kind)
		require.NoError(t, err, "%d", kind)
		require.Equal(t, want, converted, "%d", kind)
	}
	_, err := fzfMenuKind(0)
	require.ErrorIs(t, err, errUnknownMenu)
}

func TestEveryKeyOfThePickerHasAKeyOfFzfAndBack(t *testing.T) {
	t.Parallel()
	seen := map[fzf.Key]bool{}
	for _, key := range []picker.Key{picker.KeyEnter, picker.KeyAltEnter, picker.KeyEsc, picker.KeyCtrlC, picker.KeyTab, picker.KeyCtrlX, picker.KeyAltP, picker.KeyAltN, picker.KeyAltT} {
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

// pickerFixture is a tmux server with an attached client and one live
// instance. The client runs in a pane of a second tmux server. That
// pane is the terminal of the user.
type pickerFixture struct {
	launchFixture
	configHomeDir   string
	outerSocketPath string
	homePane        string
	instanceID      model.InstanceID
	sessionID       model.SessionID
	commandTarget   string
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
	f.configHomeDir = writeConfig(t, backgroundWatcherOffConfig)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	for name, value := range map[string]string{
		dataHomeVariable:   f.dataHomeDir,
		configHomeVariable: f.configHomeDir,
		"PATH":             installInstanceProgram(t, f.standIn) + string(os.PathListSeparator) + os.Getenv("PATH"),
	} {
		runTmux(t, f.socketPath, "set-environment", "-g", name, value)
	}
	for _, name := range []string{"FZF_DEFAULT_OPTS", "FZF_DEFAULT_OPTS_FILE"} {
		_, _ = exec.CommandContext(ctx, "tmux", "-S", f.socketPath, "set-environment", "-g", "-u", name).CombinedOutput()
	}

	var err error
	f.instanceID, err = f.launcher.Start(ctx, t.TempDir(), model.NoTicket, "", time.Now())
	require.NoError(t, err)
	f.sessionID = f.sessionByInstance(t, ctx, f.instanceID).ID
	f.waitForRecord(t, f.instanceID)
	return f
}

// newPickerFixture returns a fixture whose terminal runs an attached
// client of the tmux server. The popup keys are set.
func newPickerFixture(t *testing.T) pickerFixture {
	t.Helper()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.attachTerminal(t)
	f.homePane = f.clientPane(t)
	require.NoError(t, f.server.Setup(ctx, tmux.SetupConfig{ProgramPath: f.config.BinaryPath}))
	return f
}

// pickerOutsideTmux returns a shell command that runs "mm picker open"
// outside tmux and then prints its exit status.
func (f pickerFixture) pickerOutsideTmux(t *testing.T) string {
	t.Helper()
	return "env -u TMUX -u FZF_DEFAULT_OPTS -u FZF_DEFAULT_OPTS_FILE " +
		shellQuote(t, f.config.BinaryPath) + " picker open; echo " + pickerExitText + "$?; exec cat"
}

func (f *pickerFixture) startTerminal(t *testing.T, command string) {
	t.Helper()
	f.outerSocketPath = filepath.Join(t.TempDir(), "outer")
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), tmuxTimeout)
		defer cleanupCancel()
		_ = exec.CommandContext(cleanupCtx, "tmux", "-S", f.outerSocketPath, "kill-server").Run()
	})
	args := []string{"-f", os.DevNull, "new-session", "-d", "-x", outerWindowWidth, "-y", outerWindowHeight}
	for _, line := range strings.Split(strings.TrimSpace(runTmux(t, f.socketPath, "show-environment", "-g")), "\n") {
		if strings.Contains(line, "=") {
			args = append(args, "-e", line)
		}
	}
	runTmux(t, f.outerSocketPath, append(args, command)...)
	f.commandTarget = strings.TrimSpace(runTmux(t, f.outerSocketPath, "list-panes", "-F", "#{pane_id}"))
}

func (f *pickerFixture) attachTerminal(t *testing.T) {
	t.Helper()
	attachedClientCount := func() int {
		clients := runTmux(t, f.socketPath, "list-clients", "-f", "#{==:#{client_session},"+attachedSession+"}", "-F", "#{client_name}")
		return len(strings.Fields(clients))
	}
	countBefore := attachedClientCount()
	f.startTerminal(t, "env -u TMUX tmux -S "+f.socketPath+" attach-session -t ="+attachedSession+":")
	f.waitFor(t, "a client attaches", func() bool {
		return attachedClientCount() == countBefore+1
	})
}

// installInstanceProgram returns the directory of a script that is named
// like the instance program and runs the stand-in.
func installInstanceProgram(t *testing.T, standIn []string) string {
	t.Helper()
	dir := t.TempDir()
	quoted := make([]string, 0, len(standIn))
	for _, argument := range standIn {
		quoted = append(quoted, shellQuote(t, argument))
	}
	script := "#!/bin/sh\nexec " + strings.Join(quoted, " ") + " \"$@\"\n"
	writeProgram(t, filepath.Join(dir, instanceProgram), script)
	return dir
}

// writeProgram writes an executable file. No other test starts a process
// meanwhile. Such a process would hold the file open for a moment, and Linux
// does not run a file that is open for writing.
func writeProgram(t *testing.T, path, content string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o700))
}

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
	return runTmux(t, f.outerSocketPath, "capture-pane", "-p", "-t", f.commandTarget)
}

func (f pickerFixture) clientPane(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(runTmux(t, f.socketPath, "list-clients", "-F", "#{pane_id}"))
}

// clientName returns the name of the tmux client in the terminal of the
// user.
func (f pickerFixture) clientName(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(runTmux(t, f.outerSocketPath, "display-message", "-p", "-t", f.commandTarget, "#{pane_tty}"))
}

func (f pickerFixture) openPopup(t *testing.T) {
	t.Helper()
	f.sendKeys(t, prefixKey, popupKey)
	f.waitForRows(t)
}

func (f pickerFixture) waitForRows(t *testing.T) {
	t.Helper()
	f.waitFor(t, "the picker shows its rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, standInPaneTitle) && strings.Contains(screen, createCommandText)
	})
}

// waitForClientOn waits until the client shows the pane of the instance.
// It returns the tmux session of that pane.
func (f pickerFixture) waitForClientOn(t *testing.T, ctx context.Context, instanceID model.InstanceID) string {
	t.Helper()
	pane, found, err := f.server.FindPane(ctx, instanceID)
	require.NoError(t, err)
	require.True(t, found)
	f.waitFor(t, "the client shows the instance", func() bool {
		return f.clientPane(t) == pane.ID
	})
	return pane.SessionName
}

// addPendingSession stores a free pending session in a new directory.
func (f pickerFixture) addPendingSession(t *testing.T, ctx context.Context, id model.SessionID, name, prompt string, createdAt time.Time) {
	t.Helper()
	pending, err := model.NewPendingSession(id, t.TempDir(), model.NoTicket, name, prompt, "", createdAt)
	require.NoError(t, err)
	require.NoError(t, f.store.AddSession(ctx, pending))
}

// openPopupWithThreeSessions stores three pending sessions and opens the popup.
// The returned function waits for the preview of the session with the ID.
func (f pickerFixture) openPopupWithThreeSessions(t *testing.T, ctx context.Context) func(id string) {
	t.Helper()
	start := time.Now().Add(-time.Hour)
	for i, id := range []model.SessionID{"11111111-first", "22222222-second", "33333333-third"} {
		f.addPendingSession(t, ctx, id, string(id), "prompt of "+string(id), start.Add(time.Duration(i)*time.Minute))
	}
	f.openPopup(t)
	return func(id string) {
		t.Helper()
		f.waitFor(t, "the preview of "+id, func() bool { return strings.Contains(f.terminal(t), "prompt of "+id) })
	}
}

func (f pickerFixture) sendKeys(t *testing.T, args ...string) {
	t.Helper()
	runTmux(t, f.outerSocketPath, append([]string{"send-keys", "-t", f.commandTarget}, args...)...)
}

func (f pickerFixture) chooseBuildSession(t *testing.T) {
	t.Helper()
	f.sendKeys(t, "-l", "build")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "1/4") && !strings.Contains(screen, createCommandText)
	})
	f.sendKeys(t, "Enter")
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

	f.chooseBuildSession(t)

	sessionName := f.waitForClientOn(t, ctx, f.instanceID)
	runTmux(t, f.socketPath, "detach-client", "-s", "="+sessionName+":")
	f.waitFor(t, "the picker ends well after the detach", func() bool {
		return strings.Contains(f.terminal(t), pickerExitText+"0")
	})
	require.False(t, f.loadSession(t, ctx, f.sessionID).IsUnread())
}

func TestPickerInAPopupShowsTheSessionChosenWithEnter(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.openPopup(t)
	require.True(t, f.loadSession(t, ctx, f.sessionID).IsUnread())

	f.chooseBuildSession(t)

	f.waitForClosedPopup(t)
	f.waitForClientOn(t, ctx, f.instanceID)
	session := f.loadSession(t, ctx, f.sessionID)
	require.Equal(t, f.instanceID, session.InstanceID)
	require.False(t, session.IsUnread())
}

func TestPickerInAPopupShowsTheSessionInItsOwnTerminal(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	pane, found, err := f.server.FindPane(ctx, f.instanceID)
	require.NoError(t, err)
	require.True(t, found)
	other := f
	runTmux(t, f.socketPath, "switch-client", "-c", other.clientName(t), "-t", pane.ID)
	f.attachTerminal(t)
	f.openPopup(t)
	other.sendKeys(t, "x")
	f.waitFor(t, "the other terminal is the last used one", func() bool {
		return strings.TrimSpace(runTmux(t, f.socketPath, "display-message", "-p", "#{client_name}")) == other.clientName(t)
	})

	f.chooseBuildSession(t)

	f.waitForClosedPopup(t)
	for _, terminal := range []pickerFixture{f, other} {
		shown := runTmux(t, f.socketPath, "list-clients", "-f", "#{==:#{client_name},"+terminal.clientName(t)+"}", "-F", "#{pane_id}")
		require.Equal(t, pane.ID, strings.TrimSpace(shown))
	}
}

func TestPickerInAPopupMovesOnlyItsOwnTerminalWhateverHappensBelowThePopup(t *testing.T) {
	t.Parallel()
	const ticketID, targetTicketID = model.TicketID("PROJ-1"), model.TicketID("PROJ-77")
	for name, test := range map[string]struct {
		isOtherOnSameWindow bool
		change              func(t *testing.T, ctx context.Context, f pickerFixture, otherInstanceID model.InstanceID)
		wantOtherOnCaller   bool
	}{
		"both terminals show the same tmux session": {
			isOtherOnSameWindow: true,
			change:              func(*testing.T, context.Context, pickerFixture, model.InstanceID) {},
			wantOtherOnCaller:   true,
		},
		"the window moves to the tmux session of the other terminal": {
			change: func(t *testing.T, ctx context.Context, f pickerFixture, _ model.InstanceID) {
				t.Helper()
				bridgeDir := filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID))
				require.NoError(t, linkTicket(&bytes.Buffer{}, f.sessionID, bridgeDir, string(ticketID), time.Now()))
				f.waitFor(t, "the window moves", func() bool {
					moved, _, err := f.server.FindPane(ctx, f.instanceID)
					require.NoError(t, err)
					return moved.TicketID == ticketID
				})
			},
			wantOtherOnCaller: true,
		},
		"the terminal goes to the window of the other terminal": {
			change: func(t *testing.T, ctx context.Context, f pickerFixture, otherInstanceID model.InstanceID) {
				t.Helper()
				require.NoError(t, f.server.SwitchClients(ctx, f.instanceID, otherInstanceID))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPickerFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 2*popupWaitTimeout)
			defer cancel()
			start := func(id model.TicketID) model.InstanceID {
				require.NoError(t, f.store.AddTicket(ctx, model.Ticket{ID: id}))
				instanceID, err := f.launcher.Start(ctx, t.TempDir(), id, "", time.Now())
				require.NoError(t, err)
				f.waitForRecord(t, instanceID)
				return instanceID
			}
			otherInstanceID, targetInstanceID := start(ticketID), start(targetTicketID)
			paneID := func(instanceID model.InstanceID) string {
				pane, found, err := f.server.FindPane(ctx, instanceID)
				require.NoError(t, err)
				require.True(t, found)
				return pane.ID
			}
			show := func(terminal pickerFixture, instanceID model.InstanceID) {
				runTmux(t, f.socketPath, "switch-client", "-c", terminal.clientName(t), "-t", paneID(instanceID))
			}
			other := f
			f.attachTerminal(t)
			show(f, f.instanceID)
			show(other, otherInstanceID)
			if test.isOtherOnSameWindow {
				show(other, f.instanceID)
			}
			f.openPopup(t)
			test.change(t, ctx, f, otherInstanceID)
			other.sendKeys(t, "x")
			f.waitFor(t, "the other terminal is the last used one", func() bool {
				return strings.TrimSpace(runTmux(t, f.socketPath, "display-message", "-p", "#{client_name}")) == other.clientName(t)
			})

			f.sendKeys(t, "-l", string(targetTicketID))
			f.waitFor(t, "the typed text filters the rows", func() bool {
				screen := f.terminal(t)
				return strings.Contains(screen, " 1/") && !strings.Contains(screen, createCommandText)
			})
			f.sendKeys(t, "Enter")
			f.waitForClosedPopup(t)

			wantOther := otherInstanceID
			if test.wantOtherOnCaller {
				wantOther = f.instanceID
			}
			shownPane := func(terminal pickerFixture) string {
				return strings.TrimSpace(runTmux(t, f.socketPath, "list-clients", "-f", "#{==:#{client_name},"+terminal.clientName(t)+"}", "-F", "#{pane_id}"))
			}
			require.Equal(t, paneID(targetInstanceID), shownPane(f))
			require.Equal(t, paneID(wantOther), shownPane(other))
		})
	}
}

func TestPickerInAPopupStartsAFreeSessionInARecentDirectoryThroughTheConfiguredCommand(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	recentDir := f.loadSession(t, ctx, f.sessionID).WorkDir
	f.openPopup(t)

	f.sendKeys(t, "-l", "new session...")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "1/4") && !strings.Contains(screen, standInPaneTitle)
	})
	f.sendKeys(t, "Enter")
	f.waitFor(t, "the directory menu shows the recent directory", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "RECENT") && strings.Contains(screen, recentDir)
	})
	f.sendKeys(t, "Enter")

	f.waitForClosedPopup(t)
	sessions, err := f.store.LiveSessions(ctx)
	require.NoError(t, err)
	var started model.Session
	for _, session := range sessions {
		if session.ID != f.sessionID {
			started = session
		}
	}
	require.True(t, started.IsLive(), "no new live session")
	require.True(t, started.IsFree())
	require.Equal(t, recentDir, started.WorkDir)
	record := f.waitForRecord(t, started.InstanceID)
	require.Equal(t, instanceArgument, record.Arguments[0], "the stand-in runs as %q", instanceProgram)
	mounts, err := parseMounts(record.Arguments)
	require.NoError(t, err)
	pluginDir, err := pluginDirOf(record.Arguments)
	require.NoError(t, err)
	require.Equal(t, readOnlyMode, mounts[pluginDir])
	require.Equal(t, filepath.Join(f.dataDir, pluginDirName), filepath.Dir(pluginDir))
	require.FileExists(t, filepath.Join(pluginDir, plugin.HooksPath))
	f.waitForClientOn(t, ctx, started.InstanceID)
}

func TestPickerInAPopupOpensTheDirectoryMenuOnAltNAndGoesBackOnEsc(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	recentDir := f.loadSession(t, ctx, f.sessionID).WorkDir
	f.openPopup(t)
	require.Equal(t, 1, strings.Count(f.terminal(t), "Alt-N"), "only the row names the key")

	f.sendKeys(t, "-l", "nothing matches")
	f.waitFor(t, "no row matches", func() bool { return strings.Contains(f.terminal(t), "0/4") })
	f.sendKeys(t, "M-n")
	f.waitFor(t, "the directory menu without the typed text", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "RECENT") && strings.Contains(screen, recentDir) && !strings.Contains(screen, "nothing matches")
	})
	f.sendKeys(t, "Escape")
	f.waitFor(t, "the list with the typed text", func() bool {
		return strings.Contains(f.terminal(t), "sessions > nothing matches")
	})
}

func TestPickerInAPopupOpensTheTicketMenuOnAltTAndGoesBackOnEsc(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	f.openPopup(t)
	require.Equal(t, 1, strings.Count(f.terminal(t), "Alt-T"), "only the row names the key")

	f.sendKeys(t, "-l", "nothing matches")
	f.waitFor(t, "no row matches", func() bool { return strings.Contains(f.terminal(t), "0/4") })
	f.sendKeys(t, "M-t")
	f.waitFor(t, "the ticket menu without the typed text", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "ticket? >") && !strings.Contains(screen, "nothing matches")
	})
	f.sendKeys(t, "Escape")
	f.waitFor(t, "the list with the typed text", func() bool {
		return strings.Contains(f.terminal(t), "sessions > nothing matches")
	})
}

func TestPickerInAPopupRemovesAPendingSessionAndStartsAnother(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	for _, id := range []model.SessionID{"11111111-unwanted", "22222222-started"} {
		f.addPendingSession(t, ctx, id, string(id), "do it", time.Now())
	}
	f.openPopup(t)

	f.sendKeys(t, "-l", "unwanted")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		return strings.Contains(f.terminal(t), "1/6")
	})
	f.sendKeys(t, "C-x")
	f.waitFor(t, "the same list opens again without the session", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "sessions > unwanted") && strings.Contains(screen, "0/5")
	})
	require.True(t, f.loadSession(t, ctx, "11111111-unwanted").IsRemoved())

	f.sendKeys(t, "C-u")
	f.sendKeys(t, "-l", "started")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		return strings.Contains(f.terminal(t), "1/5")
	})
	f.sendKeys(t, "Enter")
	f.waitForClosedPopup(t)
	started := f.loadSession(t, ctx, "22222222-started")
	require.True(t, started.IsLive())
	f.waitForClientOn(t, ctx, started.InstanceID)
}

func TestPickerInAPopupShowsAndRestoresARemovedSession(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	const sessionID, ticketID = model.SessionID("11111111-old"), model.TicketID("PROJ-1")
	kept := model.Session{ID: "22222222-kept", Name: "kept name", TicketID: ticketID, State: model.StateStopped, StateSince: time.Now()}
	removed := model.Session{ID: sessionID, Name: "old name", TicketID: ticketID, State: model.StateStopped, StateSince: time.Now(), RemovedAt: time.Now()}
	require.NoError(t, f.store.AddTicket(ctx, model.Ticket{ID: ticketID}))
	require.NoError(t, f.store.AddSession(ctx, kept))
	require.NoError(t, f.store.AddSession(ctx, removed))
	f.openPopup(t)
	require.NotContains(t, f.terminal(t), removed.Name)

	f.sendKeys(t, "-l", "^^ show removed")
	f.waitForTexts(t, "1/5", "Turn the removed sessions")
	f.sendKeys(t, "Enter")
	f.waitForTexts(t, removed.Name, "do not show removed sessions", "6/6", "Turn the removed sessions")
	f.sendKeys(t, "Tab")
	f.waitForTexts(t, "tickets >", string(ticketID), kept.Name, removed.Name)
	f.sendKeys(t, "Tab")
	f.sendKeys(t, "-l", removed.Name)
	f.waitForTexts(t, "1/6", "Enter restores and resumes")
	f.sendKeys(t, "C-x")
	f.waitForTexts(t, "1/6", "Enter resumes")
	require.False(t, f.loadSession(t, ctx, sessionID).IsRemoved())
}

func TestPickerInAPopupKeepsTheCursorPositionAfterCtrlX(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	waitForPreview := f.openPopupWithThreeSessions(t, ctx)

	f.sendKeys(t, "Down", "Down")
	waitForPreview("22222222-second")
	f.sendKeys(t, "C-x")
	waitForPreview("33333333-third")
	f.sendKeys(t, "C-x")
	f.waitFor(t, "the list without both sessions", func() bool {
		return strings.Contains(f.terminal(t), "5/5")
	})
	summaries, err := f.store.SessionSummaries(ctx)
	require.NoError(t, err)
	pending := model.PendingSessions(summaries)
	require.Len(t, pending, 1)
	require.Equal(t, model.SessionID("11111111-first"), pending[0].Session.ID)
}

func TestPickerInAPopupKeepsTheCursorOnTheSessionAfterAltP(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	_, err := f.launcher.Start(ctx, t.TempDir(), model.NoTicket, "", time.Now())
	require.NoError(t, err)
	waitForPreview := f.openPopupWithThreeSessions(t, ctx)
	parkAndUnpark := func(id model.SessionID) {
		for _, want := range []bool{true, false} {
			f.sendKeys(t, "M-p")
			f.waitFor(t, "the change of the park", func() bool { return f.loadSession(t, ctx, id).IsParked() == want })
			f.waitFor(t, "the rows with the change", func() bool {
				screen := f.terminal(t)
				return strings.Contains(screen, "8/8") && strings.Contains(screen, "parked") == want
			})
		}
	}

	parkAndUnpark(f.sessionID)
	f.sendKeys(t, "Down", "Down", "Down")
	waitForPreview("22222222-second")
	parkAndUnpark("22222222-second")
}

func TestPickerInAPopupGoesBackToTheListWithItsTextAndCursorAfterEsc(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	for _, id := range []model.SessionID{"11111111-new", "22222222-new"} {
		f.addPendingSession(t, ctx, id, string(id), "do it", time.Now())
	}
	waitForCommand := func(count string) {
		f.waitFor(t, "the cursor is on the command", func() bool {
			screen := f.terminal(t)
			return strings.Contains(screen, "sessions > new") && strings.Contains(screen, count) && strings.Contains(screen, "Choose a directory")
		})
	}
	f.openPopup(t)

	f.sendKeys(t, "-l", "new")
	f.waitFor(t, "the typed text filters the rows", func() bool { return strings.Contains(f.terminal(t), "4/6") })
	f.sendKeys(t, "Down", "Down")
	waitForCommand("4/6")
	f.sendKeys(t, "Enter")
	f.waitFor(t, "the recent directories", func() bool { return strings.Contains(f.terminal(t), "RECENT") })
	f.addPendingSession(t, ctx, "33333333-new", "33333333-new", "do it", time.Now())
	f.sendKeys(t, "Escape")

	waitForCommand("5/7")
	f.sendKeys(t, "Escape")
	f.waitForClosedPopup(t)
	require.Equal(t, f.homePane, f.clientPane(t))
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
	require.True(t, f.loadSession(t, ctx, f.sessionID).IsLive())
}

func TestPickerInAPopupShowsTheErrorOfAChoiceAndKeepsTheTypedText(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	f.openPopup(t)

	f.sendKeys(t, "-l", "nothing-matches-this")
	f.waitFor(t, "no row matches the typed text", func() bool {
		return strings.Contains(f.terminal(t), "0/4")
	})
	f.sendKeys(t, "Enter")

	f.waitFor(t, "the same list opens again with the error", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, noRowText) && strings.Contains(screen, "sessions > nothing-matches-this") && strings.Contains(screen, "0/4")
	})
	f.sendKeys(t, "C-u")
	f.waitForRows(t)
	f.chooseBuildSession(t)
	f.waitForClosedPopup(t)
}

func TestPickerInANarrowTerminalShowsAWholeErrorNextToThePreview(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	goneID := model.SessionID("11111111-" + strings.Repeat("0123456789", 6))
	f.addPendingSession(t, ctx, goneID, "deleted-name", "do it", time.Now())
	f.startTerminal(t, f.pickerOutsideTmux(t))
	runTmux(t, f.outerSocketPath, "resize-window", "-t", f.commandTarget, "-x", narrowWindowWidth, "-y", outerWindowHeight)
	f.waitFor(t, "the picker shows its rows", func() bool {
		return strings.Contains(f.terminal(t), createCommandText)
	})

	f.sendKeys(t, "-l", "deleted-name")
	f.waitFor(t, "the typed text filters the rows", func() bool {
		return strings.Contains(f.terminal(t), "1/5")
	})
	require.NoError(t, f.store.DeleteSession(ctx, goneID))
	f.sendKeys(t, "Enter")

	f.waitFor(t, "the list shows the whole error", func() bool {
		var list strings.Builder
		for _, line := range strings.Split(f.terminal(t), "\n") {
			end := strings.IndexAny(line, previewBorders)
			if end >= 0 {
				line = line[:end]
			}
			list.WriteString(strings.TrimSpace(line))
		}
		return strings.Contains(list.String(), string(goneID))
	})
}

func TestPickerInAPopupKeepsAnErrorThatEndsItVisible(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.configHomeDir, relativeConfigPath), []byte("no-such-key: 1\n"), 0o600))

	f.sendKeys(t, prefixKey, popupKey)

	f.waitFor(t, "the popup shows the error", func() bool {
		screen := f.terminal(t)
		return strings.Contains(screen, "no-such-key") && strings.Contains(screen, "picker open:")
	})
	require.Equal(t, f.homePane, f.clientPane(t))
	require.Contains(t, f.terminal(t), "no-such-key", "the popup closed after the error")
}

func TestSwitchingToAWindowWithTmuxMarksItsSessionSeen(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.requireAskingAfterRefresh(t, ctx, f.instanceID, f.sessionID)
	require.True(t, f.loadSession(t, ctx, f.sessionID).IsUnread())
	pane, found, err := f.server.FindPane(ctx, f.instanceID)
	require.NoError(t, err)
	require.True(t, found)

	runTmux(t, f.socketPath, "switch-client", "-t", pane.ID)

	f.waitFor(t, "the hook marks the session seen", func() bool {
		return !f.loadSession(t, ctx, f.sessionID).IsUnread()
	})
	markSeen := shellQuote(t, f.config.BinaryPath) + " tmux mark-seen " + shellQuote(t, string(f.instanceID))
	require.Empty(t, runTmux(t, f.socketPath, "run-shell", markSeen), "tmux shows the output of a hook over the pane")
}

// runMM runs "mm" with the arguments outside tmux. It returns the standard
// output, the standard error and the error of the run.
func (f pickerFixture) runMM(t *testing.T, ctx context.Context, args ...string) (string, string, error) {
	t.Helper()
	return f.runMMInTerminal(t, ctx, "", args...)
}

// runMMInTerminal is runMM with this value of the "TMUX" variable.
func (f pickerFixture) runMMInTerminal(t *testing.T, ctx context.Context, callerTerminal string, args ...string) (string, string, error) {
	t.Helper()
	command := exec.CommandContext(ctx, f.config.BinaryPath, args...)
	command.Env = append(os.Environ(),
		"TMUX="+callerTerminal,
		tmuxTmpDirVariable+"="+tmuxTmpDirOf(f.socketPath),
		dataHomeVariable+"="+f.dataHomeDir,
		configHomeVariable+"="+f.configHomeDir,
		homeVariable+"="+t.TempDir())
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	return stdout.String(), stderr.String(), err
}

// reportHook feeds the hook input of the test data to the bridge of the
// instance of the fixture.
func (f pickerFixture) reportHook(t *testing.T, hook string) {
	t.Helper()
	bridgeDir := filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID))
	hookPath := filepath.Join("..", "bridge", "testdata", "rebuilt", hook)
	_, err := reportHookInput(f.config.BinaryPath, bridgeDir, hookPath, string(f.sessionID))
	require.NoError(t, err)
}

func TestOpenListShowsTheStoredRowsAfterAFailedRefresh(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.openPopup(t)
	require.NoError(t, os.RemoveAll(filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID))))

	f.addPendingSession(t, ctx, "11111111-added", "added session", "do it", time.Now())

	f.waitFor(t, "the list shows the new row", func() bool { return strings.Contains(f.terminal(t), "added session") })
	require.Contains(t, f.terminal(t), standInPaneTitle)
}

func TestPreviewFollowsTheWindowWithoutAKeyPress(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f.openPopup(t)
	pane, found, err := f.server.FindPane(ctx, f.instanceID)
	require.NoError(t, err)
	require.True(t, found)

	for _, text := range []string{"FIRST-LINE", "SECOND-LINE"} {
		runTmux(t, f.socketPath, "send-keys", "-l", "-t", pane.ID, text)
		written := time.Now()
		f.waitFor(t, "the preview shows "+text, func() bool { return strings.Contains(f.terminal(t), text) })
		require.Less(t, time.Since(written), checkedChangeDelay)
	}
}

// stopTmux stops the tmux server of the sessions until resume or the end of
// the test.
func (f pickerFixture) stopTmux(t *testing.T) (resume func()) {
	t.Helper()
	serverPID, err := strconv.Atoi(strings.TrimSpace(runTmux(t, f.socketPath, "display-message", "-p", "#{pid}")))
	require.NoError(t, err)
	resume = func() { require.NoError(t, syscall.Kill(serverPID, syscall.SIGCONT)) }
	t.Cleanup(resume)
	require.NoError(t, syscall.Kill(serverPID, syscall.SIGSTOP))
	return resume
}

func TestMenuOpensAndClosesWhileTmuxDoesNotAnswer(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	f.startTerminal(t, f.pickerOutsideTmux(t))
	f.waitForRows(t)
	f.sendKeys(t, "Tab")
	f.waitForTexts(t, "tickets >")
	f.stopTmux(t)

	f.sendKeys(t, "Tab")
	f.waitForTexts(t, "sessions >")
	f.sendKeys(t, "Escape")
	f.waitForTexts(t, pickerExitText+"0")
}

func TestEnterBeforeTheRowsTakesTheRowOfTheTypedText(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	f.startTerminal(t, f.pickerOutsideTmux(t))
	f.waitForRows(t)
	f.sendKeys(t, "Tab")
	f.waitForTexts(t, "tickets >")
	resume := f.stopTmux(t)

	f.sendKeys(t, "Tab")
	f.waitForTexts(t, "sessions >")
	f.pasteAndPress(t, createCommandText+"...", "Enter")
	time.Sleep(time.Second)
	require.Contains(t, f.terminal(t), "sessions > "+createCommandText)
	require.NotContains(t, f.terminal(t), noRowText)
	resume()

	f.waitForTexts(t, directoryMenuText)
}

func TestPickerRemovesItsTemporaryDirectoryAfterASignal(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM} {
		tempDir, err := os.MkdirTemp("", "")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(tempDir) })
		f.startTerminal(t, "exec env -u TMUX -u FZF_DEFAULT_OPTS -u FZF_DEFAULT_OPTS_FILE TMPDIR="+tempDir+" "+shellQuote(t, f.config.BinaryPath)+" picker open")
		f.waitForRows(t)
		entries, err := os.ReadDir(tempDir)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		pickerPID, err := strconv.Atoi(strings.TrimSpace(runTmux(t, f.outerSocketPath, "list-panes", "-F", "#{pane_pid}")))
		require.NoError(t, err)

		require.NoError(t, syscall.Kill(pickerPID, signal))

		require.Eventually(t, func() bool {
			entries, err := os.ReadDir(tempDir)
			return err == nil && len(entries) == 0
		}, popupWaitTimeout, recordWaitPeriod, "%v", signal)
	}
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
	require.Less(t, time.Since(reported), checkedChangeDelay, "the list shows the change before the next build for the ages")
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
	require.Contains(t, status, "1 unread")
	require.NotContains(t, status, string(model.StateAsking))
}

func TestTmuxStatusLeavesOutTheSessionOfTheGivenInstance(t *testing.T) {
	t.Parallel()
	f := newPickerServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	askingCounter := "1 " + string(model.StateAsking)

	status, _, err := f.runMM(t, ctx, "tmux", "status", string(f.instanceID))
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
	require.NoError(t, os.RemoveAll(filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID))))

	status, errorText, err := f.runMM(t, ctx, "tmux", "status")

	require.Error(t, err)
	require.Contains(t, errorText, string(f.instanceID))
	require.Contains(t, status, "1 "+string(model.StateAsking))
}

func (f pickerFixture) appendBadLine(t *testing.T, text string) {
	t.Helper()
	appendText(t, filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID), bridge.LogFileName), text+"\n")
}

func TestTmuxStatusCountsTheErrorsThatItRecordedItself(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	runTmux(t, f.socketPath, "set-option", "-g", "status", "off")
	require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
	attention, _, err := f.runMM(t, ctx, "tmux", "status")
	require.NoError(t, err)
	require.NotContains(t, attention, "error")

	f.appendBadLine(t, "not JSON")
	for range 2 {
		status, _, err := f.runMM(t, ctx, "tmux", "status")
		require.NoError(t, err)
		require.Equal(t, tmux.StatusText(1, model.AttentionCounts{})+attention, status)
	}
	f.appendBadLine(t, `{"event":"end"}`)
	status, _, err := f.runMM(t, ctx, "tmux", "status")
	require.NoError(t, err)
	require.Equal(t, tmux.StatusText(2, model.AttentionCounts{})+attention, status)
}

func TestNewErrorRedrawsTheStatusLineOfAllClientsWithoutALoop(t *testing.T) {
	t.Parallel()
	for name, failLine := range map[string]func(t *testing.T, ctx context.Context, f pickerFixture){
		"background watcher": func(t *testing.T, ctx context.Context, f pickerFixture) {
			t.Helper()
			f.appendBadLine(t, "not JSON")
			require.NoError(t, runBackgroundWork(ctx, f.launchFixture, f.server, 9))
		},
		"picker": func(t *testing.T, _ context.Context, f pickerFixture) {
			t.Helper()
			f.openPopup(t)
			runTmux(t, f.socketPath, "set-option", "-g", "status-interval", "0")
			time.Sleep(quietStatusPeriod)
			f.appendBadLine(t, "not JSON")
		},
		"status command": func(t *testing.T, ctx context.Context, f pickerFixture) {
			t.Helper()
			f.appendBadLine(t, "not JSON")
			_, _, err := f.runMM(t, ctx, "tmux", "status")
			require.NoError(t, err)
		},
		"status line": func(t *testing.T, ctx context.Context, f pickerFixture) {
			t.Helper()
			f.appendBadLine(t, "not JSON")
			require.NoError(t, f.server.RefreshStatus(ctx))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPickerFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
			defer cancel()
			runTmux(t, f.socketPath, "set-option", "-g", "status-interval", "0")
			runsPath := filepath.Join(t.TempDir(), "runs")
			runTmux(t, f.socketPath, "set-option", "-ga", "status-left", "#(echo run >> "+shellQuote(t, runsPath)+")")
			countRuns := func() int {
				runs, err := os.ReadFile(runsPath)
				if errors.Is(err, os.ErrNotExist) {
					return 0
				}
				require.NoError(t, err)
				return strings.Count(string(runs), "run")
			}
			other := f
			other.attachTerminal(t)
			require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
			f.waitFor(t, "the first status line", func() bool { return countRuns() > 0 })
			time.Sleep(quietStatusPeriod)
			before := countRuns()

			failLine(t, ctx, f)

			other.waitFor(t, "the status line counts the error", func() bool {
				return strings.Contains(other.terminal(t), " 1 error (C-b e) ")
			})
			time.Sleep(quietStatusPeriod)
			after := countRuns()
			require.Greater(t, after, before)
			time.Sleep(quietStatusPeriod)
			require.Equal(t, after, countRuns(), "the redraw ends")
			require.Less(t, after-before, 20)
		})
	}
}

func TestRefreshIgnoresAnUnreachableStatusLine(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	ctx := context.Background()
	noDirectory := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(noDirectory, nil, 0o600))
	server, err := tmux.NewOnSocket(filepath.Join(noDirectory, "socket"))
	require.NoError(t, err)
	broken := statusLine{server: server}
	require.Error(t, broken.Redraw(ctx))
	tracker := newTracker(f.store, filepath.Dir(f.bridgesDir), nil, 1, f.windows, droppingNavigator{}, errorlog.New(f.store, broken))
	appendText(t, f.logPath, "not JSON\n")
	require.NoError(t, tracker.Refresh(ctx, f.now))
	count, err := errorlog.New(f.store, noStatusLine{}).Count(ctx, f.now)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestTmuxStatusLineDropsAReadySessionAsSoonAsTheUserSeesIt(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	runTmux(t, f.socketPath, "set-option", "-g", "status-interval", "0")
	userClient := strings.TrimSpace(runTmux(t, f.socketPath, "list-clients", "-F", "#{client_name}"))
	other := f
	other.attachTerminal(t)
	f.reportHook(t, "user-prompt-submit-typed.json")
	f.reportHook(t, "stop-plain.json")
	unreadCounter := "1 unread"
	require.NoError(t, f.server.RefreshStatus(ctx))
	for _, terminal := range []pickerFixture{f, other} {
		terminal.waitFor(t, "the status line counts the ready session", func() bool {
			return strings.Contains(terminal.terminal(t), unreadCounter)
		})
	}
	pane, found, err := f.server.FindPane(ctx, f.instanceID)
	require.NoError(t, err)
	require.True(t, found)

	runTmux(t, f.socketPath, "switch-client", "-c", userClient, "-t", pane.ID)
	switched := time.Now()

	other.waitFor(t, "the status line of the other client drops the ready session", func() bool {
		return !strings.Contains(other.terminal(t), unreadCounter)
	})
	require.Less(t, time.Since(switched), seenStatusDelay, "mark-seen redraws the status line of every client")
	require.False(t, f.loadSession(t, ctx, f.sessionID).IsUnread())
}

func TestFileDirectoriesReportAMissingDirectoryToThePicker(t *testing.T) {
	t.Parallel()
	_, err := fileDirectories{}.Resolve(filepath.Join(t.TempDir(), "missing"))
	require.ErrorIs(t, err, picker.ErrNotDirectory)
}
