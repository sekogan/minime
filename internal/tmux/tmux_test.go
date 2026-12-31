package tmux

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	commandTimeout     = 10 * time.Second
	waitTimeout        = 5 * time.Second
	waitInterval       = 20 * time.Millisecond
	testInstance       = model.InstanceID("k3f9")
	otherInstance      = model.InstanceID("m2x7")
	testTicket         = model.TicketID("PROJ-1234")
	otherTicket        = model.TicketID("PROJ-5678")
	testSessionName    = "mm-PROJ-1234"
	otherSessionName   = "mm-PROJ-5678"
	freeSessionName    = "mm-free-1"
	baseSessionName    = "base"
	showMarker         = "minime-tmux-show"
	showResultFileName = "show-result"
	showResultOK       = "ok"
	visibleMarker      = "minime-tmux-visible"
)

var longCommand = []string{"sleep", "300"}

// TestMain runs the test binary as a helper when its first argument is
// the show marker or the visible marker. The show helper calls Show
// outside tmux in its own terminal. The visible helper stands in for
// "mm" in the hooks.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == showMarker {
		os.Exit(showHelper(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == visibleMarker {
		os.Exit(visibleHelper(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// visibleHelper takes the socket, the report path and the arguments of
// "mm tmux mark-seen". For a non-empty tag it calls IsVisible. It
// appends one line to the report. The line has the tag, the result and
// the error, separated by spaces.
func visibleHelper(args []string) int {
	if len(args) != 5 {
		return 2
	}
	socketPath, reportPath, instanceID := args[0], args[1], model.InstanceID(args[4])
	if instanceID == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	server, err := NewOnSocket(socketPath)
	isVisibleNow := false
	if err == nil {
		isVisibleNow, err = server.IsVisible(ctx, instanceID)
	}
	report, openErr := os.OpenFile(reportPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if openErr != nil {
		return 1
	}
	_, err = fmt.Fprintln(report, instanceID, isVisibleNow, err)
	if report.Close() != nil || err != nil {
		return 1
	}
	return 0
}

// showHelper takes the socket, the instance and the result path. It
// writes the error of Show, or "ok", into the result file. The rename
// makes the file appear whole.
func showHelper(args []string) int {
	if len(args) != 3 {
		return 2
	}
	socketPath, instanceID, resultPath := args[0], model.InstanceID(args[1]), args[2]
	server, err := NewOnSocket(socketPath)
	if err == nil {
		err = server.Show(context.Background(), instanceID)
	}
	result := showResultOK
	if err != nil {
		result = err.Error()
	}
	if os.WriteFile(resultPath+".new", []byte(result), 0o600) != nil || os.Rename(resultPath+".new", resultPath) != nil {
		return 1
	}
	return 0
}

type testServer struct {
	*Server
	t              *testing.T
	testSocketPath string
}

func startServer(t *testing.T) testServer {
	t.Helper()
	server := newStoppedServer(t)
	server.tmux("-f", os.DevNull, "new-session", "-d", "-s", baseSessionName, placeholderCommand)
	return server
}

func newStoppedServer(t *testing.T) testServer {
	t.Helper()
	_, err := exec.LookPath(tmuxProgram)
	require.NoError(t, err, "the tests need tmux")
	socketPath := filepath.Join(t.TempDir(), "tmux")
	t.Cleanup(func() {
		stopServer(socketPath)
		waitForNoProcess(t, socketPath)
	})
	server, err := NewOnSocket(socketPath)
	require.NoError(t, err)
	return testServer{Server: server, t: t, testSocketPath: socketPath}
}

func stopServer(socketPath string) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, tmuxProgram, "-S", socketPath, "kill-server").Run()
}

// waitForNoProcess waits until the tmux server on the socket and all that it
// started end. tmux does not stop the command of a hook when it ends. So such
// a command may still write into the directory of a test. The wait reads
// "/proc" and works on Linux only.
func waitForNoProcess(t *testing.T, socketPath string) {
	t.Helper()
	require.Eventually(t, func() bool {
		paths, err := filepath.Glob("/proc/[0-9]*")
		require.NoError(t, err)
		return !slices.ContainsFunc(paths, func(path string) bool {
			commandLine, _ := os.ReadFile(filepath.Join(path, "cmdline"))
			environment, _ := os.ReadFile(filepath.Join(path, "environ"))
			return bytes.Contains(commandLine, []byte(socketPath+"\x00")) ||
				bytes.Contains(environment, []byte(insideTmuxVariable+"="+socketPath+","))
		})
	}, commandTimeout, waitInterval, "the processes of the tmux server end")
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

func (s testServer) tmux(args ...string) string {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, tmuxProgram, append([]string{"-S", s.testSocketPath}, args...)...).CombinedOutput()
	require.NoError(s.t, err, "tmux %q: %s", args, output)
	return strings.TrimSpace(string(output))
}

func (s testServer) open(instanceID model.InstanceID, ticketID model.TicketID, command ...string) {
	s.t.Helper()
	require.NoError(s.t, s.OpenWindow(testContext(s.t), Window{
		InstanceID: instanceID,
		TicketID:   ticketID,
		WorkDir:    s.t.TempDir(),
		Command:    command,
	}))
}

func (s testServer) pane(instanceID model.InstanceID) Pane {
	s.t.Helper()
	pane, found, err := s.FindPane(testContext(s.t), instanceID)
	require.NoError(s.t, err)
	require.True(s.t, found, "no pane carries the tag %q", instanceID)
	return pane
}

func (s testServer) windowCount(sessionName string) int {
	s.t.Helper()
	return len(outputLines(s.tmux("list-windows", "-t", sessionTarget(sessionName), "-F", "#{window_id}")))
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	t.Cleanup(cancel)
	return ctx
}

func TestOpenWindowTagsThePaneOfTheInstance(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)

	pane := server.pane(testInstance)
	require.Equal(t, freeSessionName, pane.SessionName)
	require.False(t, pane.IsDead)
	require.Equal(t, string(testInstance), server.tmux("show-options", "-p", "-v", "-t", pane.ID, tagOption))

	_, found, err := server.FindPane(testContext(t), otherInstance)
	require.NoError(t, err)
	require.False(t, found)

	live, err := server.LiveInstances(testContext(t))
	require.NoError(t, err)
	require.Equal(t, map[model.InstanceID]model.TicketID{testInstance: model.NoTicket}, live)
}

func TestPaneStartsInAWorkDirectoryWithSpecialCharacters(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	for _, window := range []struct {
		instanceID model.InstanceID
		ticketID   model.TicketID
	}{
		{instanceID: testInstance, ticketID: model.NoTicket},
		{instanceID: otherInstance, ticketID: testTicket},
		{instanceID: "p5w2", ticketID: testTicket},
	} {
		instanceID, ticketID := window.instanceID, window.ticketID
		workDir := filepath.Join(t.TempDir(), "a#b ##c #{session_name} #S;")
		require.NoError(t, os.Mkdir(workDir, 0o700))
		require.NoError(t, server.OpenWindow(testContext(t), Window{
			InstanceID: instanceID,
			TicketID:   ticketID,
			WorkDir:    workDir,
			Command:    longCommand,
		}))

		pid := server.tmux("display-message", "-p", "-t", server.pane(instanceID).ID, "#{pane_pid}")
		currentDir, err := os.Readlink(filepath.Join("/proc", pid, "cwd"))
		require.NoError(t, err)
		wantedDir, err := filepath.EvalSymlinks(workDir)
		require.NoError(t, err)
		require.Equal(t, wantedDir, currentDir, "ticket %q", ticketID)
	}
}

func TestCommandArgumentsReachTheProgramUnchanged(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	arguments := []string{"read {ticket}", "#{session_name}", "a#b ##c #S", "--", "-x", "$HOME ~", "a;b", "{}"}
	server.requireArgumentsArrive(testInstance, model.NoTicket, arguments)
}

func TestLongestInitialPromptReachesTheProgramUnchanged(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	line := "it's \"long\" $HOME `id` #S;\n"
	prompt := strings.Repeat(line, model.MaxInitialPromptBytes/len(line)+1)[:model.MaxInitialPromptBytes]
	for index, ticketID := range []model.TicketID{model.NoTicket, testTicket, testTicket} {
		server.requireArgumentsArrive(model.InstanceID(fmt.Sprintf("long-%d", index)), ticketID, []string{prompt})
	}
}

func TestCommandArgumentThatEndsInASeparatorReachesTheProgramUnchanged(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	for index, argument := range []string{";", `\;`, "a;", `a\;`, `a\\;`, ";;"} {
		ticketID := model.TicketID(fmt.Sprintf("PROJ-%d", index+1))
		for _, window := range []string{"first", "second"} {
			instanceID := model.InstanceID(fmt.Sprintf("%s-%d", window, index))
			server.requireArgumentsArrive(instanceID, ticketID, []string{argument, "between", argument})
			require.Equal(t, "mm-"+string(ticketID), server.pane(instanceID).SessionName, "%q", argument)
		}
		require.Equal(t, 2, server.windowCount("mm-"+string(ticketID)), "%q", argument)
	}
}

// requireArgumentsArrive opens a window whose program gets the arguments
// and waits until the program runs with exactly these arguments.
func (s testServer) requireArgumentsArrive(instanceID model.InstanceID, ticketID model.TicketID, arguments []string) {
	s.t.Helper()
	command := append([]string{"sh", "-c", "sleep 300; :", "sh"}, arguments...)
	s.open(instanceID, ticketID, command...)

	pid := s.tmux("display-message", "-p", "-t", s.pane(instanceID).ID, "#{pane_pid}")
	require.Eventually(s.t, func() bool {
		cmdline, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		return err == nil && slices.Equal(command, strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00"))
	}, commandTimeout, 10*time.Millisecond, "the program did not get the arguments %q", arguments)
}

func TestWorkDirectoryThatIsMissingOrAFileOpensNoWindow(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	filePath := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(filePath, nil, 0o600))
	for _, workDir := range []string{filepath.Join(t.TempDir(), "missing"), filePath} {
		err := server.OpenWindow(testContext(t), Window{
			InstanceID: testInstance,
			TicketID:   model.NoTicket,
			WorkDir:    workDir,
			Command:    longCommand,
		})
		require.Error(t, err, workDir)
		require.ErrorContains(t, err, workDir)
		_, found, err := server.FindPane(testContext(t), testInstance)
		require.NoError(t, err)
		require.False(t, found, workDir)
		require.Equal(t, baseSessionName, server.tmux("list-sessions", "-F", "#{session_name}"), workDir)
	}
}

func TestWindowsOfOneTicketShareTheTmuxSessionOfTheTicket(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, testTicket, longCommand...)

	require.Equal(t, testSessionName, server.pane(testInstance).SessionName)
	require.Equal(t, testSessionName, server.pane(otherInstance).SessionName)
	require.Equal(t, 2, server.windowCount(testSessionName))

	live, err := server.LiveInstances(testContext(t))
	require.NoError(t, err)
	require.Equal(t, map[model.InstanceID]model.TicketID{testInstance: testTicket, otherInstance: testTicket}, live)
}

func TestEachFreeInstanceGetsATmuxSessionWithTheSmallestUnusedNumber(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.tmux("new-session", "-d", "-s", "mm-free-10", placeholderCommand)
	for index, instanceID := range []model.InstanceID{"a1", "a2", "a3"} {
		server.open(instanceID, model.NoTicket, longCommand...)
		require.Equal(t, fmt.Sprintf("mm-free-%d", index+1), server.pane(instanceID).SessionName)
	}

	server.tmux("kill-pane", "-t", server.pane("a2").ID)
	server.open("a4", model.NoTicket, longCommand...)
	require.Equal(t, "mm-free-2", server.pane("a4").SessionName)
	for _, instanceID := range []model.InstanceID{"a1", "a3", "a4"} {
		require.Equal(t, 1, server.windowCount(server.pane(instanceID).SessionName))
	}
}

func TestDeadPaneOrWindowOfTheUserKeepsTheNumberOfAFreeSession(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open("a1", model.NoTicket, "sh", "-c", "exit 3")
	require.Eventually(t, func() bool {
		return server.pane("a1").IsDead
	}, waitTimeout, waitInterval)
	server.open("a2", model.NoTicket, longCommand...)
	server.tmux("new-window", "-d", "-t", sessionTarget("mm-free-2"), placeholderCommand)
	server.tmux("kill-pane", "-t", server.pane("a2").ID)

	server.open("a3", model.NoTicket, longCommand...)
	require.Equal(t, "mm-free-3", server.pane("a3").SessionName)
}

func TestUnlinkedWindowGetsANewTmuxSessionAndStaysThere(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(otherInstance, model.NoTicket, longCommand...)
	server.open(testInstance, testTicket, longCommand...)

	for range 2 {
		require.NoError(t, server.MoveToTicket(testContext(t), testInstance, model.NoTicket))
		require.NoError(t, server.MoveToTicket(testContext(t), otherInstance, model.NoTicket))
		require.Equal(t, "mm-free-2", server.pane(testInstance).SessionName)
		require.Equal(t, freeSessionName, server.pane(otherInstance).SessionName)
	}
}

func TestOpenWindowSetsItsOptionsOnlyOnItsOwnWindowAndSession(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	pane := server.pane(testInstance)

	require.Equal(t, "failed", server.tmux("show-options", "-w", "-v", "-t", pane.ID, "remain-on-exit"))
	require.Equal(t, "off", server.tmux("show-options", "-v", "-t", sessionTarget(testSessionName), "detach-on-destroy"))
	require.Empty(t, server.tmux("show-options", "-v", "-t", sessionTarget(baseSessionName), "detach-on-destroy"))
	require.Empty(t, server.tmux("show-options", "-w", "-v", "-t", sessionTarget(baseSessionName), "remain-on-exit"))
	require.Equal(t, "on", server.tmux("show-options", "-g", "-v", "detach-on-destroy"))
	require.Equal(t, "off", server.tmux("show-options", "-g", "-w", "-v", "remain-on-exit"))
}

func TestWindowNameFollowsThePaneTitle(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	for _, window := range []struct {
		instanceID model.InstanceID
		ticketID   model.TicketID
		title      string
	}{
		{instanceID: testInstance, ticketID: model.NoTicket, title: "free title"},
		{instanceID: otherInstance, ticketID: testTicket, title: "ticket title"},
	} {
		server.open(window.instanceID, window.ticketID, "sh", "-c", `printf '\033]2;%s\033\\' "$1"; exec sleep 300`, "sh", window.title)
		paneID := server.pane(window.instanceID).ID

		require.Eventually(t, func() bool {
			return server.tmux("display-message", "-p", "-t", paneID, "#{window_name}") == window.title
		}, waitTimeout, waitInterval, "ticket %q", window.ticketID)
	}
}

func TestPaneTitlesHoldEveryLivePaneAndNoDeadOne(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	titles, err := server.PaneTitles(testContext(t))
	require.NoError(t, err)
	require.Empty(t, titles)

	server.open(testInstance, model.NoTicket, "sh", "-c", `printf '\033]2;%s\033\\' "$1"; exec sleep 300`, "sh", "two words")
	server.open(otherInstance, testTicket, "sh", "-c", `printf '\033]2;\033\\'; exec sleep 300`)
	server.open("p5w2", testTicket, "sh", "-c", "exit 1")
	require.Eventually(t, func() bool {
		return server.pane("p5w2").IsDead
	}, waitTimeout, waitInterval)

	require.Eventually(t, func() bool {
		titles, err = server.PaneTitles(testContext(t))
		require.NoError(t, err)
		return titles[testInstance] == "two words" && titles[otherInstance] == ""
	}, waitTimeout, waitInterval)
	require.Len(t, titles, 2)
	require.Contains(t, titles, otherInstance, "an empty title has an entry")
}

func TestWindowNamesAreTheTmuxSessionsOfTheLivePanes(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	names, err := server.WindowNames(testContext(t))
	require.NoError(t, err)
	require.Empty(t, names)

	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, model.NoTicket, longCommand...)
	names, err = server.WindowNames(testContext(t))
	require.NoError(t, err)
	require.Equal(t, map[model.InstanceID]string{testInstance: testSessionName, otherInstance: freeSessionNamePrefix + "1"}, names)
}

func TestCommandThatFailsAtOnceLeavesADeadPane(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, "sh", "-c", "exit 3")

	require.Eventually(t, func() bool {
		return server.pane(testInstance).IsDead
	}, waitTimeout, waitInterval)
	live, err := server.LiveInstances(testContext(t))
	require.NoError(t, err)
	require.Empty(t, live)
}

func (s testServer) waitForDeadPane(instanceID model.InstanceID) {
	s.t.Helper()
	require.Eventually(s.t, func() bool {
		isDead, err := s.HasDeadPane(testContext(s.t), instanceID)
		require.NoError(s.t, err)
		return isDead
	}, waitTimeout, waitInterval)
}

func TestOpenWindowStartsAgainInTheDeadPane(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, "sh", "-c", "exit 3")
	server.waitForDeadPane(testInstance)
	dead := server.pane(testInstance)
	options := server.tmux("show-options", "-w", "-t", dead.ID) + server.tmux("show-options", "-p", "-t", dead.ID)

	workDir := filepath.Join(t.TempDir(), "a#b ##c #{session_name} #S;")
	require.NoError(t, os.Mkdir(workDir, 0o700))
	command := []string{"sh", "-c", "sleep 300; :", "sh", "#{session_name}", "a;"}
	require.NoError(t, server.OpenWindow(testContext(t), Window{InstanceID: testInstance, TicketID: testTicket, WorkDir: workDir, Command: command}))

	want := dead
	want.IsDead = false
	require.Equal(t, want, server.pane(testInstance))
	require.Equal(t, 1, server.windowCount(testSessionName))
	require.Equal(t, options, server.tmux("show-options", "-w", "-t", dead.ID)+server.tmux("show-options", "-p", "-t", dead.ID))
	pid := server.tmux("display-message", "-p", "-t", dead.ID, "#{pane_pid}")
	currentDir, err := os.Readlink(filepath.Join("/proc", pid, "cwd"))
	require.NoError(t, err)
	wantedDir, err := filepath.EvalSymlinks(workDir)
	require.NoError(t, err)
	require.Equal(t, wantedDir, currentDir)
	require.Eventually(t, func() bool {
		commandLine, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		return err == nil && string(commandLine) == strings.Join(command, "\x00")+"\x00"
	}, waitTimeout, waitInterval)
}

func TestSecondFailureLeavesTheDeadPaneToo(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	reportPath := filepath.Join(t.TempDir(), "report")
	for count := range 3 {
		server.open(testInstance, model.NoTicket, "sh", "-c", `echo started >>"$0"; exit 3`, reportPath)
		waitForReportLines(t, reportPath, count+1)
		server.waitForDeadPane(testInstance)
	}
	require.Equal(t, 1, server.windowCount(freeSessionName))
}

func TestOpenWindowRejectsATagThatALivePaneCarries(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	pid := server.tmux("display-message", "-p", "-t", server.pane(testInstance).ID, "#{pane_pid}")
	err := server.OpenWindow(testContext(t), Window{
		InstanceID: testInstance,
		TicketID:   testTicket,
		WorkDir:    t.TempDir(),
		Command:    longCommand,
	})
	require.ErrorIs(t, err, errTagInUse)
	pane := server.pane(testInstance)
	require.Equal(t, freeSessionName, pane.SessionName, "no second window")
	require.Equal(t, pid, server.tmux("display-message", "-p", "-t", pane.ID, "#{pane_pid}"), "the program still runs")
}

func TestOnlyAFailedProgramLeavesADeadPane(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	for instanceID, test := range map[model.InstanceID]struct {
		script   string
		wantDead bool
	}{
		"good":   {"exit 0", false},
		"failed": {"exit 3", true},
		"killed": {"kill -9 $$", true},
	} {
		server.open(instanceID, model.NoTicket, "sh", "-c", test.script)
		require.Eventually(t, func() bool {
			live, err := server.LiveInstances(testContext(t))
			require.NoError(t, err)
			_, isLive := live[instanceID]
			return !isLive
		}, waitTimeout, waitInterval, instanceID)
		isDead, err := server.HasDeadPane(testContext(t), instanceID)
		require.NoError(t, err)
		require.Equal(t, test.wantDead, isDead, instanceID)
	}
	server.open(testInstance, model.NoTicket, longCommand...)
	isDead, err := server.HasDeadPane(testContext(t), testInstance)
	require.NoError(t, err)
	require.False(t, isDead, "the program runs")
}

func TestTerminalStaysOnTheWindowThatStartsAgain(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, "sh", "-c", "exit 3")
	server.waitForDeadPane(testInstance)
	pane := server.pane(testInstance)
	terminal := attachClient(t, server, freeSessionName)
	require.Equal(t, pane.ID, server.shownPane(terminal))

	server.open(testInstance, model.NoTicket, longCommand...)
	require.Equal(t, pane.ID, server.shownPane(terminal))
	require.True(t, isVisible(t, server, testInstance))
}

func TestCommandThatEndsWellClosesItsWindow(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(otherInstance, model.NoTicket, longCommand...)
	server.open(testInstance, model.NoTicket, "sh", "-c", "exit 0")

	require.Eventually(t, func() bool {
		_, found, err := server.FindPane(testContext(t), testInstance)
		require.NoError(t, err)
		return !found
	}, waitTimeout, waitInterval)
	live, err := server.LiveInstances(testContext(t))
	require.NoError(t, err)
	require.Equal(t, map[model.InstanceID]model.TicketID{otherInstance: model.NoTicket}, live)
}

func TestLiveInstancesReturnTheRecordedTicketWhereverTheWindowIs(t *testing.T) {
	t.Parallel()
	const elsewhere = "my own windows"
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.open(otherInstance, testTicket, longCommand...)
	server.open("p5w2", testTicket, longCommand...)
	server.tmux("new-session", "-d", "-s", elsewhere, placeholderCommand)
	server.tmux("move-window", "-d", "-s", server.pane("p5w2").ID, "-t", sessionTarget(elsewhere))
	server.tmux("set-option", "-p", "-t", sessionTarget(elsewhere), tagOption, "q8r1")

	live, err := server.LiveInstances(testContext(t))
	require.NoError(t, err)
	require.Equal(t, map[model.InstanceID]model.TicketID{
		testInstance:  model.NoTicket,
		otherInstance: testTicket,
		"p5w2":        testTicket,
		"q8r1":        model.NoTicket,
	}, live)
}

func TestTwoLivePanesWithOneTagAreAnError(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.tmux("set-option", "-p", "-t", sessionTarget(baseSessionName), tagOption, string(testInstance))

	_, err := server.LiveInstances(testContext(t))
	require.ErrorIs(t, err, errSharedTag)
	_, err = server.PaneTitles(testContext(t))
	require.ErrorIs(t, err, errSharedTag)
}

func TestMoveToTicketCreatesTheTmuxSessionAndKeepsTheProgram(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	before := server.pane(testInstance)
	pid := server.tmux("display-message", "-p", "-t", before.ID, "#{pane_pid}")

	for range 2 {
		require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
		after := server.pane(testInstance)
		require.Equal(t, before.ID, after.ID)
		require.Equal(t, testSessionName, after.SessionName)
		require.False(t, after.IsDead)
		require.Equal(t, pid, server.tmux("display-message", "-p", "-t", after.ID, "#{pane_pid}"))
		require.Equal(t, 1, server.windowCount(testSessionName))
	}
	require.Equal(t, "off", server.tmux("show-options", "-v", "-t", sessionTarget(testSessionName), "detach-on-destroy"))
}

func TestMoveToTicketJoinsAnExistingTmuxSession(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, otherTicket, longCommand...)

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, otherTicket))
	require.Equal(t, otherSessionName, server.pane(testInstance).SessionName)
	require.Equal(t, 2, server.windowCount(otherSessionName))

	require.NoError(t, server.MoveToTicket(testContext(t), otherInstance, model.NoTicket))
	require.Equal(t, freeSessionName, server.pane(otherInstance).SessionName)
}

func TestWindowThatTheUserMovedStaysUntilItsTicketChanges(t *testing.T) {
	t.Parallel()
	const elsewhere = "my own windows"
	server := startServer(t)
	server.tmux("new-session", "-d", "-s", elsewhere, placeholderCommand)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, model.NoTicket, longCommand...)
	for _, step := range []struct {
		instanceID model.InstanceID
		current    model.TicketID
		next       model.TicketID
		wantName   string
	}{
		{instanceID: testInstance, current: testTicket, next: model.NoTicket, wantName: "mm-free-2"},
		{instanceID: otherInstance, current: model.NoTicket, next: testTicket, wantName: testSessionName},
		{instanceID: otherInstance, current: testTicket, next: otherTicket, wantName: otherSessionName},
	} {
		server.tmux("move-window", "-d", "-s", server.pane(step.instanceID).ID, "-t", sessionTarget(elsewhere))
		require.NoError(t, server.MoveToTicket(testContext(t), step.instanceID, step.current))
		require.Equal(t, elsewhere, server.pane(step.instanceID).SessionName)

		require.NoError(t, server.MoveToTicket(testContext(t), step.instanceID, step.next))
		require.Equal(t, step.wantName, server.pane(step.instanceID).SessionName)
		require.Equal(t, step.next, server.pane(step.instanceID).TicketID)
	}
}

func TestWindowStaysInATmuxSessionThatTheUserRenamed(t *testing.T) {
	t.Parallel()
	const renamed = "my name"
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.tmux("rename-session", "-t", sessionTarget(testSessionName), renamed)

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
	require.Equal(t, renamed, server.pane(testInstance).SessionName)
}

func TestMoveToTicketOnlyRecordsTheTicketOfAWindowInTheRightPlace(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, otherTicket, longCommand...)
	server.tmux("move-window", "-d", "-s", server.pane(testInstance).ID, "-t", sessionTarget(otherSessionName)+"7")

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, otherTicket))
	pane := server.pane(testInstance)
	require.Equal(t, otherTicket, pane.TicketID)
	require.Equal(t, "7", server.tmux("display-message", "-p", "-t", pane.ID, "#{window_index}"))
}

func TestFailedMoveRecordsNoTicket(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.tmux("set-option", "-s", "command-alias[100]", "move-window=has-session -t =missing: ; move-window")

	require.ErrorContains(t, server.MoveToTicket(testContext(t), testInstance, testTicket), "missing")
	pane := server.pane(testInstance)
	require.Equal(t, model.NoTicket, pane.TicketID)
	require.Equal(t, freeSessionName, pane.SessionName)

	server.tmux("set-option", "-s", "-u", "command-alias[100]")
	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
	require.Equal(t, testSessionName, server.pane(testInstance).SessionName)
}

var oddTicketIDs = []model.TicketID{
	"group/project#5", "a.b:c", "a b", "50%", "%2F", "/", "#{session_name}", "#S", "=x", "$1", "@1", "-x", "a;", `a\`,
	"it's", `"q"`, "a,b}", "задача-1", "a\nb", "a\tb", "\xff", "proj-1", "PROJ-1",
}

func TestAnyTicketIDSurvivesAnOpenAMoveAndARead(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	client := attachClient(t, server, freeSessionName)
	paneID := server.pane(testInstance).ID
	sessionNames := map[string]bool{}
	for index, ticketID := range oddTicketIDs {
		openedID := model.InstanceID(fmt.Sprintf("opened-%d", index))
		server.open(openedID, ticketID, longCommand...)
		require.NoError(t, server.MoveToTicket(testContext(t), testInstance, ticketID), "%q", ticketID)

		opened, moved := server.pane(openedID), server.pane(testInstance)
		require.Equal(t, ticketID, opened.TicketID)
		require.Equal(t, ticketID, moved.TicketID)
		require.Equal(t, opened.SessionName, moved.SessionName, "%q", ticketID)
		require.Equal(t, paneID, server.shownPane(client), "%q", ticketID)
		require.False(t, sessionNames[moved.SessionName], "%q shares its tmux session", ticketID)
		sessionNames[moved.SessionName] = true

		live, err := server.LiveInstances(testContext(t))
		require.NoError(t, err)
		require.Equal(t, ticketID, live[openedID])
		require.Equal(t, ticketID, live[testInstance])
	}
}

func TestMoveCreatesTheTmuxSessionOfAnyTicketID(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	for _, ticketID := range oddTicketIDs {
		require.NoError(t, server.MoveToTicket(testContext(t), testInstance, ticketID), "%q", ticketID)
		pane := server.pane(testInstance)
		require.Equal(t, ticketID, pane.TicketID)
		require.Equal(t, 1, server.windowCount(pane.SessionName), "%q", ticketID)
	}
}

func TestTmuxSessionNameEscapesTheTicketID(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, "group/project#5", longCommand...)
	require.Equal(t, "mm-group%2Fproject%235", server.pane(testInstance).SessionName)
}

func TestBadRecordedTicketReadsAsNoTicketUntilTheNextMove(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	for _, recorded := range []string{"50%", "%zz", "a b", "a\nb", "group/project#5"} {
		server.tmux("set-option", "-p", "-t", server.pane(testInstance).ID, ticketOption, recorded)
		live, err := server.LiveInstances(testContext(t))
		require.NoError(t, err, "%q", recorded)
		require.Equal(t, map[model.InstanceID]model.TicketID{testInstance: model.NoTicket}, live, "%q", recorded)
		pane := server.pane(testInstance)
		require.Equal(t, model.NoTicket, pane.TicketID, "%q", recorded)
		require.Equal(t, testSessionName, pane.SessionName, "%q", recorded)

		require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
		require.Equal(t, testTicket, server.pane(testInstance).TicketID, "%q", recorded)
	}
}

func TestMoveToTicketOfAnInstanceWithoutPaneDoesNothing(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
	require.Contains(t, server.tmux("list-sessions", "-F", "#{session_name}"), baseSessionName)
	require.NotContains(t, server.tmux("list-sessions", "-F", "#{session_name}"), testSessionName)
}

// shownPane returns the ID of the pane that the client in the terminal
// shows. It is empty if the client is gone. terminal is a result of
// attachClient.
func (s testServer) shownPane(terminal testServer) string {
	s.t.Helper()
	client := terminal.tmux("display-message", "-p", "#{pane_tty}")
	return s.tmux("list-clients", "-f", "#{==:#{client_name},"+client+"}", "-F", "#{pane_id}")
}

func TestClientsFollowTheMovedWindowAndClientsOfOtherTmuxSessionsStay(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.open(otherInstance, otherTicket, longCommand...)
	paneID := server.pane(testInstance).ID
	followers := []testServer{attachClient(t, server, freeSessionName), attachClient(t, server, freeSessionName)}
	bystander := attachClient(t, server, baseSessionName)
	basePaneID := server.shownPane(bystander)

	for _, ticketID := range []model.TicketID{otherTicket, testTicket, model.NoTicket} {
		require.NoError(t, server.MoveToTicket(testContext(t), testInstance, ticketID))
		for _, follower := range followers {
			require.Equal(t, paneID, server.shownPane(follower), "ticket %q", ticketID)
		}
		require.Equal(t, basePaneID, server.shownPane(bystander), "ticket %q", ticketID)
	}
}

func TestClientOfTheTargetTmuxSessionShowsTheMovedWindowToo(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.open(otherInstance, testTicket, longCommand...)
	follower := attachClient(t, server, freeSessionName)
	other := attachClient(t, server, testSessionName)

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
	paneID := server.pane(testInstance).ID
	require.Equal(t, paneID, server.shownPane(follower))
	require.Equal(t, paneID, server.shownPane(other))
}

func TestMoveKeepsTheActivePaneAndTheZoomOfTheWindow(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.open(otherInstance, otherTicket, longCommand...)
	shellPaneID := server.tmux("split-window", "-P", "-F", "#{pane_id}", "-t", server.pane(testInstance).ID, placeholderCommand)
	server.tmux("resize-pane", "-Z", "-t", shellPaneID)
	client := attachClient(t, server, freeSessionName)

	for _, ticketID := range []model.TicketID{testTicket, otherTicket, model.NoTicket} {
		require.NoError(t, server.MoveToTicket(testContext(t), testInstance, ticketID))
		require.Equal(t, shellPaneID, server.shownPane(client), "ticket %q", ticketID)
		require.Equal(t, "1", server.tmux("display-message", "-p", "-t", shellPaneID, "#{window_zoomed_flag}"), "ticket %q", ticketID)
	}
}

func TestClientThatShowsAnotherWindowOfTheTmuxSessionStays(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, testTicket, longCommand...)
	otherPaneID := server.pane(otherInstance).ID
	server.tmux("select-window", "-t", otherPaneID)
	client := attachClient(t, server, testSessionName)

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, otherTicket))
	require.Equal(t, otherPaneID, server.shownPane(client))
}

func TestClientFollowsOutOfATmuxSessionOfTheUserThatTheMoveEnds(t *testing.T) {
	t.Parallel()
	const elsewhere = "elsewhere"
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	paneID := server.pane(testInstance).ID
	placeholder := server.tmux("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", elsewhere, placeholderCommand)
	server.tmux("move-window", "-d", "-s", paneID, "-t", sessionTarget(elsewhere))
	server.tmux("kill-pane", "-t", placeholder)
	client := attachClient(t, server, elsewhere)

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
	require.Equal(t, paneID, server.shownPane(client))
	require.NotContains(t, server.tmux("list-sessions", "-F", "#{session_name}"), elsewhere)
}

func TestClientThatIsGoneStopsNeitherTheMoveNorTheOtherClients(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	client := attachClient(t, server, freeSessionName)
	server.tmux("set-option", "-s", "command-alias[100]", "list-clients=display-message -p /dev/gone ; list-clients")

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
	server.tmux("set-option", "-s", "-u", "command-alias[100]")
	pane := server.pane(testInstance)
	require.Equal(t, testTicket, pane.TicketID)
	require.Equal(t, testSessionName, pane.SessionName)
	require.Equal(t, pane.ID, server.shownPane(client))
}

func TestSwitchClientsMovesOnlyTheClientsThatShowTheWindow(t *testing.T) {
	t.Parallel()
	for name, targetTicket := range map[string]model.TicketID{"other tmux session": otherTicket, "same tmux session": testTicket} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := startServer(t)
			server.open(testInstance, testTicket, longCommand...)
			server.open(otherInstance, targetTicket, longCommand...)
			terminals := []testServer{attachClient(t, server, testSessionName), attachClient(t, server, testSessionName)}
			bystander := attachClient(t, server, baseSessionName)
			basePaneID := server.shownPane(bystander)

			require.NoError(t, server.SwitchClients(testContext(t), testInstance, otherInstance))
			for _, terminal := range terminals {
				require.Equal(t, server.pane(otherInstance).ID, server.shownPane(terminal))
			}
			require.Equal(t, basePaneID, server.shownPane(bystander))
		})
	}
}

func TestSwitchClientsLeavesAClientOnAnotherWindowOfTheTmuxSession(t *testing.T) {
	t.Parallel()
	const thirdInstance = model.InstanceID("p5w2")
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, otherTicket, longCommand...)
	server.open(thirdInstance, testTicket, longCommand...)
	thirdPaneID := server.pane(thirdInstance).ID
	server.tmux("select-window", "-t", thirdPaneID)
	client := attachClient(t, server, testSessionName)

	require.NoError(t, server.SwitchClients(testContext(t), testInstance, otherInstance))
	require.Equal(t, thirdPaneID, server.shownPane(client))
}

func TestSwitchClientsSkipsAClientThatIsGone(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, otherTicket, longCommand...)
	client := attachClient(t, server, testSessionName)
	server.tmux("set-option", "-s", "command-alias[100]", "list-clients=display-message -p /dev/gone ; list-clients")

	require.NoError(t, server.SwitchClients(testContext(t), testInstance, otherInstance))
	server.tmux("set-option", "-s", "-u", "command-alias[100]")
	require.Equal(t, server.pane(otherInstance).ID, server.shownPane(client))
}

func TestSwitchClientsNeedsThePaneOfTheTarget(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	client := attachClient(t, server, testSessionName)

	require.ErrorIs(t, server.SwitchClients(testContext(t), testInstance, otherInstance), ErrNoPane)
	require.Equal(t, server.pane(testInstance).ID, server.shownPane(client))
	require.NoError(t, server.SwitchClients(testContext(t), otherInstance, testInstance))
}

func TestMoveShowsNoOtherWindowToTheHooks(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, testTicket, longCommand...)
	attachClient(t, server, testSessionName)
	reportPath := setupVisibleProgram(t, server)

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, model.NoTicket))
	require.Eventually(t, func() bool {
		text, err := os.ReadFile(reportPath)
		return err == nil && strings.Contains(string(text), string(testInstance)+" true <nil>") &&
			strings.Contains(string(text), string(otherInstance)+" ")
	}, waitTimeout, waitInterval, "both hooks ran")
	require.NotContains(t, strings.Join(waitForReportLines(t, reportPath, 2), "\n"), string(otherInstance)+" true")
}

func TestMoveToTicketDoesNotWaitForAHookJob(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.tmux("new-window", "-d", "-t", sessionTarget(freeSessionName), placeholderCommand)
	attachClient(t, server, freeSessionName)

	dir := t.TempDir()
	startedPath := filepath.Join(dir, "started")
	endedPath := filepath.Join(dir, "ended")
	releasePath := filepath.Join(dir, "release")
	jobPath := filepath.Join(dir, "job")
	script := fmt.Sprintf("#!/bin/sh\necho $$ >> '%s'\nwhile [ ! -e '%s' ]; do sleep 0.05; done\necho $$ >> '%s'\n", startedPath, releasePath, endedPath)
	writeProgram(t, jobPath, script)
	server.tmux("set-hook", "-g", "session-window-changed", "run-shell "+jobPath)
	t.Cleanup(func() {
		server.tmux("set-hook", "-g", "-u", "session-window-changed")
		require.NoError(t, os.WriteFile(releasePath, nil, 0o600))
		require.Eventually(t, func() bool {
			return lineCount(t, startedPath) == lineCount(t, endedPath)
		}, waitTimeout, waitInterval, "every hook job ends before its directory goes")
	})

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	require.NoError(t, server.MoveToTicket(ctx, testInstance, testTicket))
	require.Eventually(t, func() bool {
		_, err := os.Stat(startedPath)
		return err == nil
	}, waitTimeout, waitInterval, "the move fires the hook")
	require.NoError(t, server.MoveToTicket(ctx, testInstance, model.NoTicket))
}

func lineCount(t *testing.T, path string) int {
	t.Helper()
	text, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	return len(outputLines(string(text)))
}

func TestServerThatDoesNotRunHasNoInstance(t *testing.T) {
	t.Parallel()
	neverStarted := newStoppedServer(t)
	stopped := startServer(t)
	stopped.tmux("kill-server")
	for _, server := range []testServer{neverStarted, stopped} {
		live, err := server.LiveInstances(testContext(t))
		require.NoError(t, err)
		require.Empty(t, live)
		_, found, err := server.FindPane(testContext(t), testInstance)
		require.NoError(t, err)
		require.False(t, found)
		isVisible, err := server.IsVisible(testContext(t), testInstance)
		require.NoError(t, err)
		require.False(t, isVisible)
		require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
	}
}

func TestBadInputIsAnError(t *testing.T) {
	t.Parallel()
	server := newStoppedServer(t)
	ctx := testContext(t)
	window := Window{InstanceID: testInstance, WorkDir: t.TempDir(), Command: longCommand}

	for _, instanceID := range []model.InstanceID{"", "a b", "a}", "a:b", "a,b", "a'b"} {
		bad := window
		bad.InstanceID = instanceID
		require.ErrorIs(t, server.OpenWindow(ctx, bad), errBadInstance, "%q", instanceID)
		_, _, err := server.FindPane(ctx, instanceID)
		require.ErrorIs(t, err, errBadInstance, "%q", instanceID)
	}
	bad := window
	bad.WorkDir = ""
	require.ErrorIs(t, server.OpenWindow(ctx, bad), model.ErrMissingInput)
	bad = window
	bad.Command = nil
	require.ErrorIs(t, server.OpenWindow(ctx, bad), model.ErrMissingInput)
	for _, programPath := range []string{"", "my mm", `mm"`, "mm;", "$HOME/mm"} {
		require.ErrorIs(t, server.Setup(ctx, SetupConfig{ProgramPath: programPath, IsBackgroundWatcherOn: true}), errBadProgram, "%q", programPath)
	}
	_, err := NewOnSocket("")
	require.ErrorIs(t, err, model.ErrMissingInput)
}

func hookLines(server testServer, hook string) []string {
	var found []string
	for _, line := range outputLines(server.tmux("show-hooks", "-g", hook)) {
		if strings.HasPrefix(line, hook+"[") {
			found = append(found, line)
		}
	}
	return found
}

func TestSetupUsesOneSlotOfEachHookAndKeepsTheOthers(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	userHooks := map[string]string{}
	for _, hook := range hookNames {
		server.tmux("set-hook", "-g", hook+"[0]", "display-message user")
		userHooks[hook] = hookLines(server, hook)[0]
	}

	missingProgramPath := filepath.Join(t.TempDir(), "mm")
	for range 2 {
		require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: missingProgramPath, IsBackgroundWatcherOn: true}))
	}

	for _, hook := range hookNames {
		lines := hookLines(server, hook)
		require.Len(t, lines, 2, "%q", lines)
		require.Contains(t, lines, userHooks[hook])
		var ours []string
		for _, line := range lines {
			if strings.Contains(line, "mm tmux mark-seen") {
				ours = append(ours, line)
			}
		}
		require.Len(t, ours, 1, "%q", lines)
		require.Contains(t, ours[0], "#{"+tagOption+"}")
	}
	for key, command := range map[string]string{"j": "mm picker open", "e": "mm errors show"} {
		binding := server.tmux("list-keys", "-T", "prefix", key)
		require.Contains(t, binding, command)
		require.Contains(t, binding, "-EE", "the popup must stay open after an error")
		require.Contains(t, binding, "-s bg=terminal", "the popup must not take the background of popup-style")
		require.Contains(t, binding, "-S bg=terminal", "the popup border must not take the background of popup-border-style")
	}
}

func TestSetupUsesOneSlotOfTheTitleHookAndKeepsTheOthers(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.tmux("set-hook", "-g", titleHookName+"[0]", "display-message user")
	userHook := hookLines(server, titleHookName)[0]

	missingProgramPath := filepath.Join(t.TempDir(), "mm")
	for range 2 {
		require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: missingProgramPath, IsBackgroundWatcherOn: true}))
	}

	lines := hookLines(server, titleHookName)
	require.Len(t, lines, 2, "%q", lines)
	require.Contains(t, lines, userHook)
}

func TestChooserShowsThePaneTitleOnlyForWindowsWithoutTag(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	missingProgramPath := filepath.Join(t.TempDir(), "mm")
	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: missingProgramPath, IsBackgroundWatcherOn: true}))
	printTitle := `printf '\033]2;%s\033\\' "$1"; exec sleep 300`
	server.open(testInstance, model.NoTicket, "sh", "-c", printTitle, "sh", "tagged-title")
	server.tmux("new-window", "-d", "-t", sessionTarget(freeSessionName), "-n", "untagged", "sh", "-c", printTitle, "sh", "untagged-title")
	require.Eventually(t, func() bool {
		return server.tmux("display-message", "-p", "-t", server.pane(testInstance).ID, "#{window_name}") == "tagged-title"
	}, waitTimeout, waitInterval)

	for key := range chooserKeys {
		outer := newStoppedServer(t)
		attach := strings.Join([]string{"env", "-u", "TMUX", tmuxProgram, "-S", server.testSocketPath, "attach-session", "-t", sessionTarget(freeSessionName)}, " ")
		outer.tmux("-f", os.DevNull, "new-session", "-d", "-x", "120", "-y", "30", attach)
		var client string
		require.Eventually(t, func() bool {
			client = server.tmux("list-clients", "-F", "#{client_name}")
			return client != ""
		}, waitTimeout, waitInterval)
		if key == "s" {
			server.tmux("send-keys", "-K", "-c", client, "C-b", key, "Right")
		} else {
			server.tmux("send-keys", "-K", "-c", client, "C-b", key)
		}

		var screen string
		require.Eventually(t, func() bool {
			screen = outer.tmux("capture-pane", "-p")
			return strings.Contains(screen, "untagged-title")
		}, waitTimeout, waitInterval, "key %q", key)
		taggedLines := 0
		for line := range strings.SplitSeq(screen, "\n") {
			isWindowLine := strings.Contains(line, "→ + ") || strings.Contains(line, "→ - ")
			if isWindowLine && strings.Contains(line, "tagged-title") && !strings.Contains(line, "untagged") {
				taggedLines++
				require.Equal(t, 1, strings.Count(line, "tagged-title"), "key %q: %q", key, line)
			}
		}
		require.Equal(t, 1, taggedLines, "key %q: %s", key, screen)
		server.tmux("detach-client", "-t", client)
	}
}

const (
	kittyQueryStep = "query"
	// titleWriterScript reads one step per line. The step "query" prints
	// the Kitty graphics query. Any other step prints an OSC 0 title.
	// After each step it prints "step N." with the number of the step.
	titleWriterScript = `step=0
while IFS= read -r line; do
	if [ "$line" = query ]; then
		printf '\033_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\033\\'
	else
		printf '\033]0;%s\007' "$line"
	fi
	step=$((step + 1))
	printf 'step %d.\n' "$step"
done`
)

// writeTitles opens a pane that runs titleWriterScript and sends the steps
// to it. It returns the pane ID and the title that tmux took at the last
// title step. The title is "" if no step is a title.
func writeTitles(t *testing.T, server testServer, instanceID model.InstanceID, steps []string) (string, string) {
	t.Helper()
	server.open(instanceID, model.NoTicket, "sh", "-c", titleWriterScript)
	paneID := server.pane(instanceID).ID
	lastTakenTitle := ""
	for index, step := range steps {
		server.tmux("send-keys", "-t", paneID, "-l", step)
		server.tmux("send-keys", "-t", paneID, "Enter")
		marker := fmt.Sprintf("step %d.", index+1)
		require.Eventually(t, func() bool {
			return strings.Contains(server.tmux("capture-pane", "-p", "-t", paneID), marker)
		}, waitTimeout, waitInterval, "the pane prints %q", marker)
		if step == kittyQueryStep {
			continue
		}
		lastTakenTitle = server.paneTitle(paneID)
		require.Eventually(t, func() bool {
			return server.tmux("display-message", "-p", "-t", paneID, "#{"+lastGoodTitleOption+"}") == lastTakenTitle
		}, waitTimeout, waitInterval, "the hook saves %q", lastTakenTitle)
	}
	return paneID, lastTakenTitle
}

func (s testServer) paneTitle(paneID string) string {
	s.t.Helper()
	return s.tmux("display-message", "-p", "-t", paneID, "#{pane_title}")
}

func TestTitleHookRestoresTheTitleThatTheKittyQueryReplaced(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: filepath.Join(t.TempDir(), "mm"), IsBackgroundWatcherOn: true}))
	unsafeTitle := `a"b'c #{y} $HOME ; ls`

	for index, check := range []struct {
		steps     []string
		wantTitle string
	}{
		{steps: []string{"Claude Code", kittyQueryStep}, wantTitle: "Claude Code"},
		{steps: []string{"one", kittyQueryStep, "renamed", kittyQueryStep}, wantTitle: "renamed"},
		{steps: []string{unsafeTitle, kittyQueryStep}, wantTitle: unsafeTitle},
		{steps: []string{kittyQueryStep}, wantTitle: ""},
		{steps: []string{"Gi=7 is a title"}, wantTitle: "Gi=7 is a title"},
	} {
		paneID, _ := writeTitles(t, server, model.InstanceID(fmt.Sprintf("title%d", index)), check.steps)

		require.Eventually(t, func() bool {
			return server.paneTitle(paneID) == check.wantTitle
		}, waitTimeout, waitInterval, "steps %q", check.steps)
	}
}

func TestTitleHookRunsNoCommandFromTheTitle(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: filepath.Join(t.TempDir(), "mm"), IsBackgroundWatcherOn: true}))
	resultPath := filepath.Join(t.TempDir(), "ran")
	commandTitle := "#(touch " + resultPath + ") $(touch " + resultPath + ")"

	paneID, takenTitle := writeTitles(t, server, testInstance, []string{commandTitle, kittyQueryStep})

	require.Eventually(t, func() bool {
		return server.paneTitle(paneID) == takenTitle
	}, waitTimeout, waitInterval)
	require.NoFileExists(t, resultPath)
}

// setupReportingProgram sets up the hooks with a script in place of
// "mm". The script reports the arguments of each "mm tmux mark-seen". The
// status line runs the script too. The script does not report those runs.
func setupReportingProgram(t *testing.T, server testServer) string {
	t.Helper()
	return setupScriptProgram(t, server, "[ \"$2\" = mark-seen ] || exit 0\nprintf '[%s]' \"$@\" >> \"$report\"\necho >> \"$report\"\n")
}

// setupScriptProgram sets up the hooks with a shell script in place of
// "mm". The script runs body with the report path in "$report". It
// returns the report path.
func setupScriptProgram(t *testing.T, server testServer, body string) string {
	t.Helper()
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "report")
	programPath := filepath.Join(dir, "mm")
	script := fmt.Sprintf("#!/bin/sh\nreport='%s'\n%s", reportPath, body)
	writeProgram(t, programPath, script)
	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath, IsBackgroundWatcherOn: true}))
	return reportPath
}

func TestSetupStartsTheBackgroundWatcherOnlyIfItIsOn(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	dir := t.TempDir()
	reportPath, programPath := filepath.Join(dir, "report"), filepath.Join(dir, "mm")
	writeProgram(t, programPath, "#!/bin/sh\n[ \"$1\" = watcher ] && echo \"$2\" >> '"+reportPath+"'\n")
	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath}))
	server.tmux("run-shell", "true")
	require.NotContains(t, server.tmux("show-hooks", "-g"), "watcher")
	require.NoFileExists(t, reportPath)

	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath, IsBackgroundWatcherOn: true}))
	requireReportEndsWith(t, reportPath, "loop\n")
	require.Contains(t, server.tmux("show-hooks", "-g"), programPath+" watcher wake")
}

func TestSetupWithoutTheBackgroundWatcherRemovesOnlyTheHooksOfMM(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	programPath := filepath.Join(t.TempDir(), "mm")
	userHooks := map[string][]string{}
	for _, hook := range paneEndHookNames {
		server.tmux("set-hook", "-g", hook+"[0]", "display-message user")
		userHooks[hook] = hookLines(server, hook)
	}
	requireUserHooks := func() {
		t.Helper()
		for _, hook := range paneEndHookNames {
			require.Equal(t, userHooks[hook], hookLines(server, hook))
		}
	}
	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath}))
	requireUserHooks()

	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath, IsBackgroundWatcherOn: true}))
	for _, hook := range paneEndHookNames {
		require.Len(t, hookLines(server, hook), 2, hook)
	}
	for range 2 {
		require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath}))
		requireUserHooks()
	}

	wakeLoop := fmt.Sprintf(wakeLoopFormat, "/old/mm")
	statusRight := "first\n" + paneEndHookNames[0] + "[42] " + wakeLoop
	server.tmux("set-option", "-g", "status-right", statusRight)
	for _, command := range []string{
		"display-message slot",
		"display-message \"run mm watcher wake\"",
		"display-message \"a\n" + paneEndHookNames[1] + "[42] b\"\ndisplay-message c",
		wakeLoop + " ; display-message mine",
		"display-message mine ; " + wakeLoop,
	} {
		for _, hook := range paneEndHookNames {
			server.tmux("set-hook", "-g", fmt.Sprintf("%s[%d]", hook, hookSlot), command)
			userHooks[hook] = hookLines(server, hook)
			require.Len(t, userHooks[hook], 2, "%s: %q", hook, command)
		}
		require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath}))
		requireUserHooks()
		require.Equal(t, statusCounter+statusRight, server.tmux("show-options", "-gv", "status-right"))
	}

	for _, hook := range paneEndHookNames[1:] {
		server.tmux("set-hook", "-g", fmt.Sprintf("%s[%d]", hook, hookSlot), wakeLoop)
	}
	require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath}))
	require.Equal(t, userHooks[paneEndHookNames[0]], hookLines(server, paneEndHookNames[0]))
	for _, hook := range paneEndHookNames[1:] {
		require.Len(t, hookLines(server, hook), 1, hook)
	}
}

func requireReportEndsWith(t *testing.T, reportPath string, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		text, err := os.ReadFile(reportPath)
		return err == nil && strings.HasSuffix(string(text), want)
	}, waitTimeout, waitInterval)
}

func TestHookReportsTheTagOfThePaneThatBecomesCurrent(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	reportPath := setupReportingProgram(t, server)

	server.open(testInstance, model.NoTicket, longCommand...)
	untagged := server.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", sessionTarget(freeSessionName), placeholderCommand)
	server.tmux("select-window", "-t", untagged)
	server.tmux("select-window", "-t", server.pane(testInstance).ID)

	requireReportEndsWith(t, reportPath, "[tmux][mark-seen][]\n[tmux][mark-seen]["+string(testInstance)+"]\n")
}

func TestHookReportsTheTagWhenTheClientSwitchesTmuxSession(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	reportPath := setupReportingProgram(t, server)
	server.tmux("set-hook", "-g", "-u", fmt.Sprintf("session-window-changed[%d]", hookSlot))
	server.open(testInstance, model.NoTicket, longCommand...)

	attachClient(t, server, baseSessionName)
	requireReportEndsWith(t, reportPath, "[tmux][mark-seen][]\n")
	server.tmux("switch-client", "-t", sessionTarget(freeSessionName))
	requireReportEndsWith(t, reportPath, "[tmux][mark-seen][]\n[tmux][mark-seen]["+string(testInstance)+"]\n")
}

// attachClient attaches a client of the server to the tmux session. The
// client runs in a pane of another private server. It returns that
// other server.
func attachClient(t *testing.T, server testServer, sessionName string) testServer {
	t.Helper()
	outer := newStoppedServer(t)
	attach := "env -u TMUX " + tmuxProgram + " -S " + server.testSocketPath + " attach-session -t " + sessionTarget(sessionName)
	outer.tmux("-f", os.DevNull, "new-session", "-d", "-x", "100", "-y", "30", attach)
	require.Eventually(t, func() bool {
		client := outer.tmux("display-message", "-p", "#{pane_tty}") + " " + sessionName
		return slices.Contains(outputLines(server.tmux("list-clients", "-F", "#{client_name} #{client_session}")), client)
	}, waitTimeout, waitInterval)
	return outer
}

// setupVisibleProgram sets up the hooks with a script in place of "mm".
// The script runs the visible helper for "mark-seen" with a non-empty
// tag. It returns the report path.
func setupVisibleProgram(t *testing.T, server testServer) string {
	t.Helper()
	helperPath, err := os.Executable()
	require.NoError(t, err)
	body := fmt.Sprintf("[ \"$2\" = mark-seen ] && [ -n \"$3\" ] || exit 0\nexec '%s' %s '%s' \"$report\" \"$@\"\n", helperPath, visibleMarker, server.testSocketPath)
	return setupScriptProgram(t, server, body)
}

func waitForReportLines(t *testing.T, reportPath string, count int) []string {
	t.Helper()
	var lines []string
	require.Eventually(t, func() bool {
		text, err := os.ReadFile(reportPath)
		lines = outputLines(string(text))
		return err == nil && len(lines) >= count
	}, waitTimeout, waitInterval, "the hooks ran the helper %d times", count)
	return lines
}

func TestHookSeesTheWindowThatBecomesCurrentAsVisible(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	reportPath := setupVisibleProgram(t, server)
	server.open(testInstance, model.NoTicket, longCommand...)
	tagged := server.pane(testInstance).ID
	untagged := server.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", sessionTarget(freeSessionName), placeholderCommand)
	attachClient(t, server, baseSessionName)

	server.tmux("switch-client", "-t", tagged)
	waitForReportLines(t, reportPath, 1)
	server.tmux("select-window", "-t", untagged)
	server.tmux("select-window", "-t", tagged)

	for _, line := range waitForReportLines(t, reportPath, 2) {
		require.Equal(t, string(testInstance)+" true <nil>", line)
	}
}

func insideTmux(server testServer) *Server {
	return calledFrom(server.Server, server.tmux("display-message", "-p", "#{socket_path},#{pid},0"))
}

// calledFrom returns the server for a caller with this "TMUX" variable.
func calledFrom(server *Server, callerTerminal string) *Server {
	called := *server
	called.callerTerminal = callerTerminal
	return &called
}

func TestIsRunningTellsWhetherTheServerAnswers(t *testing.T) {
	t.Parallel()
	running := startServer(t)
	isRunning, err := running.IsRunning(testContext(t))
	require.NoError(t, err)
	require.True(t, isRunning)

	isRunning, err = newStoppedServer(t).IsRunning(testContext(t))
	require.NoError(t, err)
	require.False(t, isRunning)
}

func TestCallerIsInsideTheServerOfItsTerminalOnAnySocketPath(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	linkPath := filepath.Join(t.TempDir(), "link,1,0")
	require.NoError(t, os.Symlink(filepath.Dir(server.testSocketPath), linkPath))
	linked, err := NewOnSocket(filepath.Join(linkPath, filepath.Base(server.testSocketPath)))
	require.NoError(t, err)
	callerTerminal := server.tmux("run-shell", "echo $TMUX")
	_, pidAndSession, _ := strings.Cut(callerTerminal, ",")

	for _, inside := range []*Server{
		insideTmux(server),
		calledFrom(server.Server, callerTerminal),
		calledFrom(linked, callerTerminal),
		calledFrom(server.Server, linked.name+","+pidAndSession),
	} {
		require.NoError(t, inside.CheckTerminal(testContext(t)), "%+v", inside)
	}
}

func TestCallerOutsideTmuxPassesTheCheckOfTheTerminal(t *testing.T) {
	t.Parallel()
	for _, server := range []testServer{startServer(t), newStoppedServer(t)} {
		require.NoError(t, server.CheckTerminal(testContext(t)))
	}
}

func TestCallerInsideAnotherServerIsAnError(t *testing.T) {
	t.Parallel()
	server, other, stopped := startServer(t), startServer(t), newStoppedServer(t)
	otherTerminal := insideTmux(other).callerTerminal
	server.open(testInstance, model.NoTicket, longCommand...)
	for _, inside := range []*Server{
		calledFrom(server.Server, otherTerminal),
		calledFrom(server.Server, "no-commas"),
		calledFrom(stopped.Server, otherTerminal),
	} {
		err := inside.CheckTerminal(testContext(t))
		require.ErrorIs(t, err, ErrOtherServer)
		require.ErrorContains(t, err, inside.name)
	}
	inside := calledFrom(server.Server, otherTerminal)
	require.ErrorIs(t, inside.Show(testContext(t), testInstance), ErrOtherServer)
	_, err := inside.CurrentInstance(testContext(t))
	require.ErrorIs(t, err, ErrOtherServer)
}

func TestEveryNamePassesTheServerToTmux(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"default", "minime", "my_server-2"} {
		name, err := ParseServerName(text)
		require.NoError(t, err)
		require.Equal(t, []string{"-L", text, "list-panes"}, New(name).arguments("list-panes"))
	}
}

func TestBadServerNameIsAnError(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", ".", "..", "a/b", "/tmp/socket", "a b", "a\n"} {
		_, err := ParseServerName(text)
		require.ErrorIs(t, err, errBadName, "%q", text)
	}
}

func TestShowInsideTmuxSwitchesTheClientToThePane(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.open(otherInstance, testTicket, longCommand...)
	attachClient(t, server, baseSessionName)

	for _, instanceID := range []model.InstanceID{testInstance, otherInstance} {
		require.NoError(t, insideTmux(server).Show(testContext(t), instanceID))
		require.Equal(t, server.pane(instanceID).ID, server.tmux("list-clients", "-F", "#{pane_id}"))
		require.True(t, isVisible(t, server, instanceID))
	}
}

func TestShowInAPopupSwitchesOnlyTheClientOfThePopup(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, otherTicket, longCommand...)
	withPopup, other := attachClient(t, server, testSessionName), attachClient(t, server, testSessionName)
	caller := insideTmux(server)

	caller.callerClient = withPopup.tmux("display-message", "-p", "#{pane_tty}")
	require.NoError(t, caller.Show(testContext(t), otherInstance))
	require.Equal(t, server.pane(otherInstance).ID, server.shownPane(withPopup))
	require.Equal(t, server.pane(testInstance).ID, server.shownPane(other))

	caller.callerClient = "/dev/gone"
	require.Error(t, caller.Show(testContext(t), otherInstance))
	require.Equal(t, server.pane(testInstance).ID, server.shownPane(other))
}

func TestShowOutsideTmuxAttachesTheTerminalToThePane(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	programPath, err := os.Executable()
	require.NoError(t, err)
	resultPath := filepath.Join(t.TempDir(), showResultFileName)

	outer := newStoppedServer(t)
	show := strings.Join([]string{"env", "-u", "TMUX", programPath, showMarker, server.testSocketPath, string(testInstance), resultPath}, " ")
	outer.tmux("-f", os.DevNull, "new-session", "-d", "-x", "100", "-y", "30", show)
	require.Eventually(t, func() bool {
		return server.tmux("list-clients", "-F", "#{pane_id}") == server.pane(testInstance).ID
	}, waitTimeout, waitInterval, "the terminal of the caller attaches to the pane")
	require.True(t, isVisible(t, server, testInstance))

	server.tmux("detach-client", "-s", sessionTarget(testSessionName))
	require.Eventually(t, func() bool {
		_, err := os.Stat(resultPath)
		return err == nil
	}, waitTimeout, waitInterval, "Show returns after the detach")
	result, err := os.ReadFile(resultPath)
	require.NoError(t, err)
	require.Equal(t, showResultOK, string(result))
}

func TestShowAndCaptureFailForAnInstanceWithoutPane(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	require.ErrorIs(t, server.Show(testContext(t), testInstance), ErrNoPane)
	_, err := server.Capture(testContext(t), testInstance)
	require.ErrorIs(t, err, ErrNoPane)
}

func TestCaptureReturnsTheTextOfThePane(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, "sh", "-c", "echo captured-text; exec cat")

	require.Eventually(t, func() bool {
		text, err := server.Capture(testContext(t), testInstance)
		require.NoError(t, err)
		return strings.Contains(text, "captured-text")
	}, waitTimeout, waitInterval)
}

func TestCaptureRefusesADeadPane(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, "sh", "-c", "echo last words; exit 3")
	require.Eventually(t, func() bool {
		return server.pane(testInstance).IsDead
	}, waitTimeout, waitInterval)

	_, err := server.Capture(testContext(t), testInstance)
	require.ErrorIs(t, err, errDeadPane)
}

func TestCurrentInstanceIsTheTagOfThePaneThatTheClientShows(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	attachClient(t, server, baseSessionName)
	inside := insideTmux(server)

	current, err := inside.CurrentInstance(testContext(t))
	require.NoError(t, err)
	require.Empty(t, current)

	require.NoError(t, inside.Show(testContext(t), testInstance))
	current, err = inside.CurrentInstance(testContext(t))
	require.NoError(t, err)
	require.Equal(t, testInstance, current)

	current, err = server.CurrentInstance(testContext(t))
	require.NoError(t, err)
	require.Empty(t, current, "a caller outside tmux has no current pane")
}

func isVisible(t *testing.T, server testServer, instanceID model.InstanceID) bool {
	t.Helper()
	visible, err := server.IsVisible(testContext(t), instanceID)
	require.NoError(t, err)
	return visible
}

func TestIsVisibleNeedsAClientThatShowsTheWindow(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, testTicket, longCommand...)
	require.False(t, isVisible(t, server, testInstance))

	attachClient(t, server, baseSessionName)
	require.False(t, isVisible(t, server, testInstance))
	require.False(t, isVisible(t, server, otherInstance))

	server.tmux("switch-client", "-t", server.pane(testInstance).ID)
	require.True(t, isVisible(t, server, testInstance))
	require.False(t, isVisible(t, server, otherInstance))

	server.tmux("select-window", "-t", server.pane(otherInstance).ID)
	require.False(t, isVisible(t, server, testInstance))
	require.True(t, isVisible(t, server, otherInstance))
}

func TestStatusTextHidesACountOfZero(t *testing.T) {
	t.Parallel()
	require.Empty(t, StatusText(0, model.AttentionCounts{}))

	both := StatusText(0, model.AttentionCounts{Asking: 2, UnreadReady: 1})
	require.Contains(t, both, "2 asking")
	require.Contains(t, both, "1 unread")

	asking := StatusText(0, model.AttentionCounts{Asking: 3})
	require.Contains(t, asking, "3 asking")
	require.NotContains(t, asking, "unread")

	unread := StatusText(0, model.AttentionCounts{UnreadReady: 4})
	require.Contains(t, unread, "4 unread")
	require.NotContains(t, unread, "asking")
}

func TestStatusTextWithoutErrorsHoldsNoTmuxStyle(t *testing.T) {
	t.Parallel()
	for _, counts := range []model.AttentionCounts{
		{Asking: 2, UnreadReady: 1},
		{Asking: 3},
		{UnreadReady: 4},
	} {
		require.NotContains(t, StatusText(0, counts), "#[")
	}
}

func TestStatusTextStartsWithTheStyledNumberOfErrors(t *testing.T) {
	t.Parallel()
	const style = "#[bg=colour160,fg=colour231]"
	for count, text := range map[int]string{1: " 1 error", 2: " 2 errors"} {
		status := StatusText(count, model.AttentionCounts{})
		require.True(t, strings.HasPrefix(status, style+text), "%q", status)
		require.True(t, strings.HasSuffix(status, " #[default] "), "%q", status)
	}
	counts := model.AttentionCounts{Asking: 2, UnreadReady: 1}
	require.Equal(t, StatusText(2, model.AttentionCounts{})+StatusText(0, counts), StatusText(2, counts))
}

func TestStatusLineNamesThePrefixKeyNextToTheErrors(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	status := StatusText(5, model.AttentionCounts{Asking: 2})
	setupScriptProgram(t, server, "[ \"$2\" = status ] || exit 0\nprintf '%s' '"+status+"'\n")
	server.tmux("set-option", "-g", "status-interval", "0")
	terminal := attachClient(t, server, baseSessionName)
	requireStatusShows(t, terminal, " 5 errors (C-b e)  2 asking ")
	for _, prefix := range []string{"C-a", "#", "M-#", "%", ",", "}", "'", "(", ")", "["} {
		server.tmux("set-option", "-g", "prefix", prefix)
		requireStatusShows(t, terminal, " 5 errors ("+prefix+" e)  2 asking ")
	}
	server.tmux("set-option", "-g", "prefix", "None")
	requireStatusShows(t, terminal, " 5 errors  2 asking ")
	server.tmux("set-option", "-t", sessionTarget(baseSessionName), "prefix", "C-x")
	requireStatusShows(t, terminal, " 5 errors (C-x e)  2 asking ")
}

func TestSetupPutsTheCounterOnceInFrontOfStatusRight(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	userRight := "#{pane_title} user-right;"
	server.tmux("set-option", "-g", "status-right", `#{pane_title} user-right\;`)

	for _, programPath := range []string{"/old/mm", "/new/mm"} {
		for range 2 {
			require.NoError(t, server.Setup(testContext(t), SetupConfig{ProgramPath: programPath, IsBackgroundWatcherOn: true}))
		}
	}

	statusRight := server.tmux("show-options", "-gv", "status-right")
	require.Equal(t, 1, strings.Count(statusRight, statusOption), "%q", statusRight)
	require.True(t, strings.HasPrefix(statusRight, statusCounter), "%q", statusRight)
	require.True(t, strings.HasSuffix(statusRight, userRight), "%q", statusRight)
	require.Equal(t, "#(/new/mm tmux status '#{"+tagOption+"}')", server.tmux("show-options", "-gv", statusOption))
	require.Equal(t, statusInterval, server.tmux("show-options", "-gv", "status-interval"))
}

func requireStatusShows(t *testing.T, terminal testServer, text string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return strings.Contains(terminal.tmux("capture-pane", "-p"), text)
	}, waitTimeout, waitInterval, "the status line shows %q", text)
}

func TestCounterOfEachClientGetsTheTagOfThePaneThatTheClientShows(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	setupScriptProgram(t, server, "[ \"$2\" = status ] || exit 0\nprintf '[%s:%s]' \"$#\" \"$3\"\n")
	server.tmux("set-option", "-g", "status-interval", "0")
	server.open(testInstance, model.NoTicket, longCommand...)
	plain := attachClient(t, server, baseSessionName)
	tagged := attachClient(t, server, freeSessionName)

	requireStatusShows(t, plain, "[3:]")
	requireStatusShows(t, tagged, "[3:"+string(testInstance)+"]")

	other := server.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", sessionTarget(baseSessionName), placeholderCommand)
	server.tmux("set-option", "-p", "-t", other, tagOption, string(otherInstance))
	server.tmux("select-window", "-t", other)

	requireStatusShows(t, plain, "[3:"+string(otherInstance)+"]")
	requireStatusShows(t, tagged, "[3:"+string(testInstance)+"]")
}

func TestStatusLineShowsTheOutputOfAFailingCounterCommand(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	setupScriptProgram(t, server, "[ \"$2\" = status ] || exit 0\nprintf 'counter-text'\necho 'mm: error text' >&2\nexit 1\n")
	outer := attachClient(t, server, baseSessionName)

	requireStatusShows(t, outer, "counter-text")
	require.NotContains(t, outer.tmux("capture-pane", "-p"), "error text")
}

func TestRefreshStatusRunsTheCommandsOfTheStatusLineAgain(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	reportPath := setupScriptProgram(t, server, "[ \"$2\" = status ] || exit 0\necho run >> \"$report\"\n")
	server.tmux("set-option", "-g", "status-interval", "0")
	attachClient(t, server, baseSessionName)
	before := len(waitForReportLines(t, reportPath, 1))

	require.NoError(t, server.RefreshStatus(testContext(t)))

	waitForReportLines(t, reportPath, before+1)
}

func TestRefreshStatusWithoutClientOrServerDoesNothing(t *testing.T) {
	t.Parallel()
	require.NoError(t, startServer(t).RefreshStatus(testContext(t)))
	require.NoError(t, newStoppedServer(t).RefreshStatus(testContext(t)))
}

func TestDeadlineEndsACallToAServerThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	serverPID, err := strconv.Atoi(server.tmux("display-message", "-p", "#{pid}"))
	require.NoError(t, err)
	require.NoError(t, syscall.Kill(serverPID, syscall.SIGSTOP))
	defer func() { require.NoError(t, syscall.Kill(serverPID, syscall.SIGCONT)) }()
	ctx, cancel := context.WithTimeout(testContext(t), 100*time.Millisecond)
	defer cancel()

	started := time.Now()
	_, err = server.LiveInstances(ctx)
	require.Error(t, err)
	require.Less(t, time.Since(started), waitTimeout)
}

// dropPopupKeys removes settings of Setup. They come back only if Setup runs
// again.
func (s testServer) dropPopupKeys() {
	s.t.Helper()
	s.tmux("bind-key", "j", "display-message", "dropped")
	s.tmux("unbind-key", "e")
}

// hasPopupKeys fails the test if the server has only one of the two keys.
func (s testServer) hasPopupKeys() bool {
	s.t.Helper()
	bindings := s.tmux("list-keys", "-T", "prefix")
	hasPicker, hasErrors := strings.Contains(bindings, "picker open"), strings.Contains(bindings, "errors show")
	require.Equal(s.t, hasPicker, hasErrors, "%s", bindings)
	return hasPicker
}

func TestSetupUnlessDoneRunsOncePerServerAndConfig(t *testing.T) {
	t.Parallel()
	config := SetupConfig{ProgramPath: "/new/mm", IsBackgroundWatcherOn: true, Version: "1"}
	for range 2 {
		server := startServer(t)
		require.NoError(t, server.SetupUnlessDone(testContext(t), config))
		require.True(t, server.hasPopupKeys())
		for range 5 {
			server.dropPopupKeys()
			require.NoError(t, server.SetupUnlessDone(testContext(t), config))
			require.False(t, server.hasPopupKeys())
		}

		require.NoError(t, server.Setup(testContext(t), config))
		require.True(t, server.hasPopupKeys())
	}
	require.NoError(t, newStoppedServer(t).SetupUnlessDone(testContext(t), config))
}

func TestSetupUnlessDoneRunsAfterAChangeOfTheConfig(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	done := SetupConfig{ProgramPath: "/new/mm", IsBackgroundWatcherOn: true, Version: "1"}
	for name, config := range map[string]SetupConfig{
		"program": {ProgramPath: "/old/mm", IsBackgroundWatcherOn: true, Version: "1"},
		"watcher": {ProgramPath: "/new/mm", Version: "1"},
		"version": {ProgramPath: "/new/mm", IsBackgroundWatcherOn: true, Version: "2"},
	} {
		require.NoError(t, server.Setup(testContext(t), done))
		server.dropPopupKeys()
		require.NoError(t, server.SetupUnlessDone(testContext(t), config))
		require.True(t, server.hasPopupKeys(), name)
	}
}

func TestSetupUnlessDoneRunsAfterTheSetupOfAnotherVersionWithTheSameConfig(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	config := SetupConfig{ProgramPath: "/new/mm", Version: "1"}
	otherCommands := slices.DeleteFunc(setupCommands(config), func(command []string) bool {
		return slices.Equal(command[:2], []string{"bind-key", "e"})
	})
	server.tmux("set-option", "-g", setupMarkOption, setupMark(otherCommands, config.Version))
	require.NoError(t, server.SetupUnlessDone(testContext(t), config))
	require.True(t, server.hasPopupKeys())
}

func TestSetupUnlessDoneRunsAfterASetupThatFailedHalfway(t *testing.T) {
	t.Parallel()
	config := SetupConfig{ProgramPath: "/new/mm", IsBackgroundWatcherOn: true}
	for name, prepare := range map[string]func(server testServer){
		"first setup": func(testServer) {},
		"later setup": func(server testServer) { require.NoError(t, server.Setup(testContext(t), config)) },
	} {
		server := startServer(t)
		prepare(server)
		server.dropPopupKeys()
		server.tmux("set-option", "-s", "command-alias[100]", "set-hook=send-keys -t =missing: --")
		require.Error(t, server.Setup(testContext(t), config), name)
		require.True(t, server.hasPopupKeys(), "%s: a part of the setup runs", name)

		server.tmux("set-option", "-s", "-u", "command-alias[100]")
		server.dropPopupKeys()
		require.NoError(t, server.SetupUnlessDone(testContext(t), config))
		require.True(t, server.hasPopupKeys(), name)
	}
}
