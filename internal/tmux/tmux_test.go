package tmux

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	commandTimeout  = 10 * time.Second
	waitTimeout     = 5 * time.Second
	waitInterval    = 20 * time.Millisecond
	testInstance    = model.InstanceID("k3f9")
	otherInstance   = model.InstanceID("m2x7")
	testTicket      = model.TicketID("PROJ-1234")
	otherTicket     = model.TicketID("PROJ-5678")
	baseSessionName = "base"
)

var longCommand = []string{"sleep", "300"}

type testServer struct {
	*Server
	t      *testing.T
	socket string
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
	socket := filepath.Join(t.TempDir(), "tmux")
	t.Cleanup(func() { stopServer(socket) })
	server, err := NewOnSocket(socket)
	require.NoError(t, err)
	return testServer{Server: server, t: t, socket: socket}
}

func stopServer(socket string) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, tmuxProgram, "-S", socket, "kill-server").Run()
}

func (s testServer) tmux(args ...string) string {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, tmuxProgram, append([]string{"-S", s.socket}, args...)...).CombinedOutput()
	require.NoError(s.t, err, "tmux %q: %s", args, output)
	return strings.TrimSpace(string(output))
}

func (s testServer) open(instance model.InstanceID, ticket model.TicketID, command ...string) {
	s.t.Helper()
	require.NoError(s.t, s.OpenWindow(testContext(s.t), Window{
		Instance: instance,
		Ticket:   ticket,
		WorkDir:  s.t.TempDir(),
		Command:  command,
	}))
}

func (s testServer) pane(instance model.InstanceID) Pane {
	s.t.Helper()
	pane, isFound, err := s.FindPane(testContext(s.t), instance)
	require.NoError(s.t, err)
	require.True(s.t, isFound, "no pane carries the tag %q", instance)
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

	_, isFound, err := server.FindPane(testContext(t), otherInstance)
	require.NoError(t, err)
	require.False(t, isFound)

	live, err := server.LiveInstances(testContext(t))
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{testInstance}, live)
}

func TestPaneStartsInAWorkDirectoryThatHoldsFormats(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	for _, window := range []struct {
		instance model.InstanceID
		ticket   model.TicketID
	}{
		{instance: testInstance, ticket: model.NoTicket},
		{instance: otherInstance, ticket: testTicket},
		{instance: "p5w2", ticket: testTicket},
	} {
		instance, ticket := window.instance, window.ticket
		workDir := filepath.Join(t.TempDir(), "a#b ##c #{session_name} #S")
		require.NoError(t, os.Mkdir(workDir, 0o700))
		require.NoError(t, server.OpenWindow(testContext(t), Window{
			Instance: instance,
			Ticket:   ticket,
			WorkDir:  workDir,
			Command:  longCommand,
		}))

		pid := server.tmux("display-message", "-p", "-t", server.pane(instance).ID, "#{pane_pid}")
		cwd, err := os.Readlink(filepath.Join("/proc", pid, "cwd"))
		require.NoError(t, err)
		wanted, err := filepath.EvalSymlinks(workDir)
		require.NoError(t, err)
		require.Equal(t, wanted, cwd, "ticket %q", ticket)
	}
}

func TestWorkDirectoryThatIsMissingOrAFileOpensNoWindow(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	for _, workDir := range []string{filepath.Join(t.TempDir(), "missing"), file} {
		err := server.OpenWindow(testContext(t), Window{
			Instance: testInstance,
			Ticket:   model.NoTicket,
			WorkDir:  workDir,
			Command:  longCommand,
		})
		require.Error(t, err, workDir)
		require.ErrorContains(t, err, workDir)
		_, isFound, err := server.FindPane(testContext(t), testInstance)
		require.NoError(t, err)
		require.False(t, isFound, workDir)
		hasSession, err := server.hasSession(testContext(t), freeSessionName)
		require.NoError(t, err)
		require.False(t, hasSession, workDir)
	}
}

func TestWindowsOfOneTicketShareTheTmuxSessionOfTheTicket(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, testTicket, longCommand...)

	require.Equal(t, string(testTicket), server.pane(testInstance).SessionName)
	require.Equal(t, string(testTicket), server.pane(otherInstance).SessionName)
	require.Equal(t, 2, server.windowCount(string(testTicket)))

	live, err := server.LiveInstances(testContext(t))
	require.NoError(t, err)
	require.ElementsMatch(t, []model.InstanceID{testInstance, otherInstance}, live)
}

func TestOpenWindowSetsItsOptionsOnlyOnItsOwnWindowAndSession(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	pane := server.pane(testInstance)

	require.Equal(t, "failed", server.tmux("show-options", "-w", "-v", "-t", pane.ID, "remain-on-exit"))
	require.Equal(t, "off", server.tmux("show-options", "-v", "-t", sessionTarget(string(testTicket)), "detach-on-destroy"))
	require.Empty(t, server.tmux("show-options", "-v", "-t", sessionTarget(baseSessionName), "detach-on-destroy"))
	require.Empty(t, server.tmux("show-options", "-w", "-v", "-t", sessionTarget(baseSessionName), "remain-on-exit"))
	require.Equal(t, "on", server.tmux("show-options", "-g", "-v", "detach-on-destroy"))
	require.Equal(t, "off", server.tmux("show-options", "-g", "-w", "-v", "remain-on-exit"))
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

func TestCommandThatEndsWellClosesItsWindow(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(otherInstance, model.NoTicket, longCommand...)
	server.open(testInstance, model.NoTicket, "sh", "-c", "exit 0")

	require.Eventually(t, func() bool {
		_, isFound, err := server.FindPane(testContext(t), testInstance)
		require.NoError(t, err)
		return !isFound
	}, waitTimeout, waitInterval)
	live, err := server.LiveInstances(testContext(t))
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{otherInstance}, live)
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
		require.Equal(t, string(testTicket), after.SessionName)
		require.False(t, after.IsDead)
		require.Equal(t, pid, server.tmux("display-message", "-p", "-t", after.ID, "#{pane_pid}"))
		require.Equal(t, 1, server.windowCount(string(testTicket)))
	}
	require.Equal(t, "off", server.tmux("show-options", "-v", "-t", sessionTarget(string(testTicket)), "detach-on-destroy"))
}

func TestMoveToTicketJoinsAnExistingTmuxSession(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, testTicket, longCommand...)
	server.open(otherInstance, otherTicket, longCommand...)

	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, otherTicket))
	require.Equal(t, string(otherTicket), server.pane(testInstance).SessionName)
	require.Equal(t, 2, server.windowCount(string(otherTicket)))

	require.NoError(t, server.MoveToTicket(testContext(t), otherInstance, model.NoTicket))
	require.Equal(t, freeSessionName, server.pane(otherInstance).SessionName)
}

func TestMoveToTicketOfAnInstanceWithoutPaneDoesNothing(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	require.NoError(t, server.MoveToTicket(testContext(t), testInstance, testTicket))
	require.Contains(t, server.tmux("list-sessions", "-F", "#{session_name}"), baseSessionName)
	require.NotContains(t, server.tmux("list-sessions", "-F", "#{session_name}"), string(testTicket))
}

func TestMoveToTicketDoesNotWaitForAHookJob(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.tmux("new-window", "-d", "-t", sessionTarget(freeSessionName), placeholderCommand)
	attachClient(t, server, freeSessionName)

	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	ended := filepath.Join(dir, "ended")
	release := filepath.Join(dir, "release")
	job := filepath.Join(dir, "job")
	script := fmt.Sprintf("#!/bin/sh\necho $$ >> '%s'\nwhile [ ! -e '%s' ]; do sleep 0.05; done\necho $$ >> '%s'\n", started, release, ended)
	require.NoError(t, os.WriteFile(job, []byte(script), 0o755))
	server.tmux("set-hook", "-g", "session-window-changed", "run-shell "+job)
	t.Cleanup(func() {
		server.tmux("set-hook", "-g", "-u", "session-window-changed")
		require.NoError(t, os.WriteFile(release, nil, 0o600))
		require.Eventually(t, func() bool {
			return lineCount(t, started) == lineCount(t, ended)
		}, waitTimeout, waitInterval, "every hook job ends before its directory goes")
	})

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	require.NoError(t, server.MoveToTicket(ctx, testInstance, testTicket))
	require.Eventually(t, func() bool {
		_, err := os.Stat(started)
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
		_, isFound, err := server.FindPane(testContext(t), testInstance)
		require.NoError(t, err)
		require.False(t, isFound)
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
	window := Window{Instance: testInstance, WorkDir: t.TempDir(), Command: longCommand}

	for _, instance := range []model.InstanceID{"", "a b", "a}", "a:b", "a,b", "a'b"} {
		bad := window
		bad.Instance = instance
		require.ErrorIs(t, server.OpenWindow(ctx, bad), errBadInstance, "%q", instance)
		_, _, err := server.FindPane(ctx, instance)
		require.ErrorIs(t, err, errBadInstance, "%q", instance)
	}
	bad := window
	bad.Ticket = "PROJ 1"
	require.ErrorIs(t, server.OpenWindow(ctx, bad), errBadTicket)
	require.ErrorIs(t, server.MoveToTicket(ctx, testInstance, "a:b"), errBadTicket)
	bad = window
	bad.WorkDir = ""
	require.ErrorIs(t, server.OpenWindow(ctx, bad), model.ErrMissingInput)
	bad = window
	bad.Command = nil
	require.ErrorIs(t, server.OpenWindow(ctx, bad), model.ErrMissingInput)
	bad = window
	bad.Command = []string{"sh", "-c", "true;"}
	require.ErrorIs(t, server.OpenWindow(ctx, bad), errBadCommand)
	for _, program := range []string{"", "my mm", `mm"`, "mm;", "$HOME/mm"} {
		require.ErrorIs(t, server.Setup(ctx, program), errBadProgram, "%q", program)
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

	for range 2 {
		require.NoError(t, server.Setup(testContext(t), "mm"))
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
	require.Contains(t, server.tmux("list-keys", "-T", "prefix", "j"), "mm picker open")
}

func setupReportingProgram(t *testing.T, server testServer) string {
	t.Helper()
	dir := t.TempDir()
	report := filepath.Join(dir, "report")
	program := filepath.Join(dir, "mm")
	script := "#!/bin/sh\nprintf '[%s]' \"$@\" >> " + report + "\necho >> " + report + "\n"
	require.NoError(t, os.WriteFile(program, []byte(script), 0o755))
	require.NoError(t, server.Setup(testContext(t), program))
	return report
}

func requireReportEndsWith(t *testing.T, report string, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		text, err := os.ReadFile(report)
		return err == nil && strings.HasSuffix(string(text), want)
	}, waitTimeout, waitInterval)
}

func TestHookReportsTheTagOfThePaneThatBecomesCurrent(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	report := setupReportingProgram(t, server)

	server.open(testInstance, model.NoTicket, longCommand...)
	untagged := server.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", sessionTarget(freeSessionName), placeholderCommand)
	server.tmux("select-window", "-t", untagged)
	server.tmux("select-window", "-t", server.pane(testInstance).ID)

	requireReportEndsWith(t, report, "[tmux][mark-seen][]\n[tmux][mark-seen]["+string(testInstance)+"]\n")
}

func TestHookReportsTheTagWhenTheClientSwitchesTmuxSession(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	report := setupReportingProgram(t, server)
	server.tmux("set-hook", "-g", "-u", fmt.Sprintf("session-window-changed[%d]", hookSlot))
	server.open(testInstance, model.NoTicket, longCommand...)

	attachClient(t, server, baseSessionName)
	requireReportEndsWith(t, report, "[tmux][mark-seen][]\n")
	server.tmux("switch-client", "-t", sessionTarget(freeSessionName))
	requireReportEndsWith(t, report, "[tmux][mark-seen][]\n[tmux][mark-seen]["+string(testInstance)+"]\n")
}

func attachClient(t *testing.T, server testServer, sessionName string) {
	t.Helper()
	outer := newStoppedServer(t)
	attach := "env -u TMUX " + tmuxProgram + " -S " + server.socket + " attach-session -t " + sessionTarget(sessionName)
	outer.tmux("-f", os.DevNull, "new-session", "-d", "-x", "100", "-y", "30", attach)
	require.Eventually(t, func() bool {
		return server.tmux("list-clients", "-F", "#{client_session}") == sessionName
	}, waitTimeout, waitInterval)
}

func isVisible(t *testing.T, server testServer, instance model.InstanceID) bool {
	t.Helper()
	visible, err := server.IsVisible(testContext(t), instance)
	require.NoError(t, err)
	return visible
}

func TestIsVisibleNeedsAClientThatShowsTheWindow(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.open(testInstance, model.NoTicket, longCommand...)
	server.open(otherInstance, model.NoTicket, longCommand...)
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
