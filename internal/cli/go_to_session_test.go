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

	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/track"
)

const (
	targetTicketID = model.TicketID("PROJ-1234")
	stoppedID      = model.SessionID("5b0d1c2e-0000-4000-8000-000000000001")
)

// goToFixture is a tmux server with a live session and two terminals that show
// it. A third terminal shows the first window of the server. The hooks of the
// setup work. The status line is off, so only the test refreshes the model.
type goToFixture struct {
	pickerFixture
	terminals []pickerFixture
	bystander pickerFixture
}

func newGoToFixture(t *testing.T, ctx context.Context) goToFixture {
	t.Helper()
	f := goToFixture{pickerFixture: newPickerServer(t)}
	require.NoError(t, f.server.Setup(ctx, tmux.SetupConfig{ProgramPath: f.config.BinaryPath}))
	runTmux(t, f.socketPath, "set-option", "-g", "status", "off")
	require.NoError(t, f.store.AddTicket(ctx, model.Ticket{ID: targetTicketID}))
	require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
	f.bystander = f.pickerFixture
	f.bystander.attachTerminal(t)
	for range 2 {
		terminal := f.pickerFixture
		terminal.attachTerminal(t)
		f.terminals = append(f.terminals, terminal)
	}
	f.showCaller(t, ctx)
	return f
}

func (f goToFixture) paneID(t *testing.T, ctx context.Context, instanceID model.InstanceID) string {
	t.Helper()
	pane, found, err := f.server.FindPane(ctx, instanceID)
	require.NoError(t, err)
	require.True(t, found)
	return pane.ID
}

func (f goToFixture) showCaller(t *testing.T, ctx context.Context) {
	t.Helper()
	for _, terminal := range f.terminals {
		runTmux(t, f.socketPath, "switch-client", "-c", terminal.clientName(t), "-t", f.paneID(t, ctx, f.instanceID))
	}
	f.requireTerminalsShow(t, ctx, f.instanceID)
}

func (f goToFixture) shownPane(t *testing.T, terminal pickerFixture) string {
	t.Helper()
	return strings.TrimSpace(runTmux(t, f.socketPath, "list-clients", "-f", "#{==:#{client_name},"+terminal.clientName(t)+"}", "-F", "#{pane_id}"))
}

// requireTerminalsShow also checks that the bystander did not move.
func (f goToFixture) requireTerminalsShow(t *testing.T, ctx context.Context, instanceID model.InstanceID) {
	t.Helper()
	for _, terminal := range f.terminals {
		require.Equal(t, f.paneID(t, ctx, instanceID), f.shownPane(t, terminal))
	}
	require.Equal(t, strings.TrimSpace(runTmux(t, f.socketPath, "list-panes", "-t", "="+attachedSession+":", "-F", "#{pane_id}")), f.shownPane(t, f.bystander))
}

func (f goToFixture) request(t *testing.T, ticketID model.TicketID, now time.Time) {
	t.Helper()
	bridgeDir := filepath.Join(f.dataDir, bridgesDirName, string(f.instanceID))
	require.NoError(t, goToSession(&bytes.Buffer{}, f.sessionID, bridgeDir, []string{"--ticket", string(ticketID)}, now))
}

// startUnread starts a session of the ticket and waits until it asks something
// that the user did not see.
func (f goToFixture) startUnread(t *testing.T, ctx context.Context) model.Session {
	t.Helper()
	instanceID, err := f.launcher.Start(ctx, t.TempDir(), targetTicketID, "", time.Now())
	require.NoError(t, err)
	f.waitForRecord(t, instanceID)
	require.NoError(t, f.tracker.Refresh(ctx, time.Now()))
	session := f.sessionByInstance(t, ctx, instanceID)
	require.True(t, session.IsUnread())
	return session
}

func (f goToFixture) addStopped(t *testing.T, ctx context.Context) {
	t.Helper()
	now := time.Now()
	require.NoError(t, f.store.AddSession(ctx, model.Session{ID: stoppedID, TicketID: targetTicketID, WorkDir: t.TempDir(), State: model.StateStopped, StateSince: now, LastSeenAt: now}))
}

// goToReaders are the refreshes that follow a request.
var goToReaders = map[string]func(f goToFixture, t *testing.T, ctx context.Context){
	"background watcher": func(f goToFixture, t *testing.T, ctx context.Context) {
		t.Helper()
		require.NoError(t, runBackgroundWork(ctx, f.launchFixture, f.server, 9))
	},
	"status command": func(f goToFixture, t *testing.T, ctx context.Context) {
		t.Helper()
		f.runStatus(t, "")
	},
}

// runStatus runs the command in the environment of the tmux server, as the
// status line does. searchPath replaces PATH if it is not empty.
func (f goToFixture) runStatus(t *testing.T, searchPath string) string {
	t.Helper()
	command := shellQuote(t, f.config.BinaryPath) + " tmux status"
	if searchPath != "" {
		command = "PATH=" + shellQuote(t, searchPath) + " " + command
	}
	return runTmux(t, f.socketPath, "run-shell", command)
}

// requireErrors checks the texts of all errors. The newest one is the first.
func (f goToFixture) requireErrors(t *testing.T, ctx context.Context, texts ...string) {
	t.Helper()
	listed, err := errorlog.New(f.store, noStatusLine{}).List(ctx, time.Now())
	require.NoError(t, err)
	var listedTexts []string
	for _, userFacingError := range listed {
		listedTexts = append(listedTexts, userFacingError.Text)
	}
	require.Equal(t, texts, listedTexts)
}

func forEachGoToReader(t *testing.T, test func(t *testing.T, ctx context.Context, f goToFixture, read func())) {
	t.Helper()
	for name, read := range goToReaders {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 2*popupWaitTimeout)
			defer cancel()
			f := newGoToFixture(t, ctx)
			test(t, ctx, f, func() {
				t.Helper()
				read(f, t, ctx)
			})
		})
	}
}

func TestGoToSessionShowsItsLiveSessionAndMarksItSeen(t *testing.T) {
	t.Parallel()
	forEachGoToReader(t, func(t *testing.T, ctx context.Context, f goToFixture, read func()) {
		for _, isSameTmuxSession := range []bool{false, true} {
			if isSameTmuxSession {
				caller := f.startUnread(t, ctx)
				f.instanceID, f.sessionID = caller.InstanceID, caller.ID
				f.showCaller(t, ctx)
			}
			target := f.startUnread(t, ctx)

			f.request(t, targetTicketID, time.Now())
			read()

			f.requireTerminalsShow(t, ctx, target.InstanceID)
			f.terminals[0].waitFor(t, "a hook marks the session seen", func() bool {
				return !f.loadSession(t, ctx, target.ID).IsUnread()
			})
			require.Equal(t, target.InstanceID, f.loadSession(t, ctx, target.ID).InstanceID)
			require.NoDirExists(t, filepath.Join(f.dataDir, pluginDirName), "no resume needs a launcher")
		}
	})
}

func TestGoToSessionResumesItsStoppedSession(t *testing.T) {
	t.Parallel()
	forEachGoToReader(t, func(t *testing.T, ctx context.Context, f goToFixture, read func()) {
		f.addStopped(t, ctx)

		f.request(t, targetTicketID, time.Now())
		read()

		resumed := f.loadSession(t, ctx, stoppedID)
		require.True(t, resumed.IsLive())
		require.False(t, resumed.IsUnread())
		f.requireTerminalsShow(t, ctx, resumed.InstanceID)
		flag, sessionID, err := sessionOf(f.waitForRecord(t, resumed.InstanceID).Arguments)
		require.NoError(t, err)
		require.Equal(t, launch.ResumeFlag, flag)
		require.Equal(t, string(stoppedID), sessionID)

		read()
		f.requireTerminalsShow(t, ctx, resumed.InstanceID)
		live, err := f.server.LiveInstances(ctx)
		require.NoError(t, err)
		require.Len(t, live, 2, "the request opens one window")
	})
}

func TestGoToSessionWithoutAnotherSessionGivesAnError(t *testing.T) {
	t.Parallel()
	forEachGoToReader(t, func(t *testing.T, ctx context.Context, f goToFixture, read func()) {
		f.request(t, targetTicketID, time.Now())
		read()
		f.requireErrors(t, ctx, "Cannot go to ticket PROJ-1234: it has no other session")
		f.requireTerminalsShow(t, ctx, f.instanceID)
	})
}

func (f goToFixture) requireNothingHappened(t *testing.T, ctx context.Context, shown string) {
	t.Helper()
	require.Equal(t, model.StateStopped, f.loadSession(t, ctx, stoppedID).State)
	for _, terminal := range f.terminals {
		require.Equal(t, shown, f.shownPane(t, terminal))
	}
	live, err := f.server.LiveInstances(ctx)
	require.NoError(t, err)
	require.Len(t, live, 1)
}

func TestOldOrHiddenGoToRequestMovesNoTerminal(t *testing.T) {
	t.Parallel()
	forEachGoToReader(t, func(t *testing.T, ctx context.Context, f goToFixture, read func()) {
		f.addStopped(t, ctx)
		f.request(t, targetTicketID, time.Now().Add(-6*time.Second))
		read()
		f.requireNothingHappened(t, ctx, f.paneID(t, ctx, f.instanceID))

		base := f.shownPane(t, f.bystander)
		for _, terminal := range f.terminals {
			runTmux(t, f.socketPath, "switch-client", "-c", terminal.clientName(t), "-t", base)
		}
		f.request(t, targetTicketID, time.Now())
		read()
		f.requireNothingHappened(t, ctx, base)
		f.requireErrors(t, ctx,
			"Cannot go to ticket PROJ-1234: the asking session was not on the screen",
			"Cannot go to ticket PROJ-1234: the request came too late",
		)
	})
}

func TestOpenPickerRefusesAGoToRequestWithAnError(t *testing.T) {
	t.Parallel()
	for _, isTargetLive := range []bool{false, true} {
		t.Run(fmt.Sprintf("live target %t", isTargetLive), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 2*popupWaitTimeout)
			defer cancel()
			f := newGoToFixture(t, ctx)
			targetID := stoppedID
			if isTargetLive {
				targetID = f.startUnread(t, ctx).ID
			} else {
				f.addStopped(t, ctx)
			}
			target := f.loadSession(t, ctx, targetID)
			live, err := f.server.LiveInstances(ctx)
			require.NoError(t, err)
			withPicker := f.terminals[0]
			withPicker.openPopup(t)

			f.request(t, targetTicketID, time.Now())

			withPicker.waitFor(t, "the picker refuses the request", func() bool {
				count, err := errorlog.New(f.store, noStatusLine{}).Count(ctx, time.Now())
				return err == nil && count > 0
			})
			f.requireErrors(t, ctx, "Cannot go to ticket PROJ-1234: the picker was open")
			withPicker.sendKeys(t, "-l", "no such row")
			withPicker.waitForTexts(t, "> no such row", popupBorderCorner)
			f.requireTerminalsShow(t, ctx, f.instanceID)

			withPicker.sendKeys(t, "Escape")
			withPicker.waitForClosedPopup(t)
			for _, read := range goToReaders {
				read(f, t, ctx)
			}
			f.requireTerminalsShow(t, ctx, f.instanceID)
			require.Equal(t, target, f.loadSession(t, ctx, targetID))
			liveAfter, err := f.server.LiveInstances(ctx)
			require.NoError(t, err)
			require.Equal(t, live, liveAfter)
		})
	}
}

func TestErrorPopupRefusesAGoToRequestAndShowsItsError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 2*popupWaitTimeout)
	defer cancel()
	f := newGoToFixture(t, ctx)
	f.addStopped(t, ctx)
	f.request(t, targetTicketID, time.Now())
	terminal := f.terminals[0]
	terminal.openErrors(t, oneErrorTitle, "Cannot go to ticket PROJ-1234: the list of errors was open")
	f.requireNothingHappened(t, ctx, f.paneID(t, ctx, f.instanceID))
	terminal.sendKeys(t, "Enter")
	terminal.waitForClosedPopup(t)
	f.requireErrors(t, ctx)
	f.requireNothingHappened(t, ctx, f.paneID(t, ctx, f.instanceID))
}

func newBinDirWithOnlyTmux(t *testing.T) string {
	t.Helper()
	tmuxPath, err := exec.LookPath("tmux")
	require.NoError(t, err)
	binDir := t.TempDir()
	require.NoError(t, os.Symlink(tmuxPath, filepath.Join(binDir, "tmux")))
	return binDir
}

func TestGoToSessionWithoutTheInstanceProgramFailsCleanly(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 2*popupWaitTimeout)
	defer cancel()
	f := newGoToFixture(t, ctx)
	f.addStopped(t, ctx)
	binDir := newBinDirWithOnlyTmux(t)
	broken := f.launchFixture
	broken.config.StartCommand = startCommandOf(t, []string{"no-such-program"})
	for missing, read := range map[string]func(){
		"no-such-program": func() { require.NoError(t, runBackgroundWork(ctx, broken, f.server, 9)) },
		instanceProgram:   func() { require.Contains(t, f.runStatus(t, binDir), "asking") },
	} {
		stopped := f.loadSession(t, ctx, stoppedID)
		f.request(t, targetTicketID, time.Now())
		read()
		listed, err := errorlog.New(f.store, noStatusLine{}).List(ctx, time.Now())
		require.NoError(t, err)
		require.Equal(t, "Cannot go to ticket PROJ-1234: the program "+missing+" is missing", listed[0].Text)
		require.Equal(t, stopped, f.loadSession(t, ctx, stoppedID))
		f.requireNothingHappened(t, ctx, f.paneID(t, ctx, f.instanceID))
	}

	target := f.startUnread(t, ctx)
	f.request(t, targetTicketID, time.Now())
	require.NoError(t, runBackgroundWork(ctx, broken, f.server, 9))
	f.requireTerminalsShow(t, ctx, target.InstanceID)
}

func TestGoToSessionWhoseDirectoryIsGoneNamesTheDirectory(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 2*popupWaitTimeout)
	defer cancel()
	f := newGoToFixture(t, ctx)
	f.addStopped(t, ctx)
	workDir := f.loadSession(t, ctx, stoppedID).WorkDir
	require.NoError(t, os.Remove(workDir))
	f.request(t, targetTicketID, time.Now())
	require.NoError(t, runBackgroundWork(ctx, f.launchFixture, f.server, 9))
	f.requireErrors(t, ctx, "Cannot go to ticket PROJ-1234: the directory "+workDir+" does not exist")
	f.requireNothingHappened(t, ctx, f.paneID(t, ctx, f.instanceID))
}

func TestSwitchToAMissingWindowSaysSo(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 2*popupWaitTimeout)
	defer cancel()
	f := newGoToFixture(t, ctx)
	require.ErrorIs(t, navigator{server: f.server}.SwitchClients(ctx, f.instanceID, "gone"), track.ErrWindowGone)
}

// droppingNavigator drops each request to go to another session.
type droppingNavigator struct{}

func (droppingNavigator) Resume(context.Context, model.SessionID, time.Time) (model.InstanceID, error) {
	return "", nil
}

func (droppingNavigator) SwitchClients(context.Context, model.InstanceID, model.InstanceID) error {
	return nil
}

type noStatusLine struct{}

func (noStatusLine) Redraw(context.Context) error {
	return nil
}
