package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/process"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/watch"
)

const parallelStarts = 20

const backgroundWatcherOffConfig = minimalConfigText + "background-watcher: false\n"

func TestBackgroundWatcherIsOnUnlessTheConfigTurnsItOff(t *testing.T) {
	t.Parallel()
	require.True(t, mustParseConfig(t, minimalConfigText).isBackgroundWatcherOn)
	require.True(t, mustParseConfig(t, minimalConfigText+"background-watcher: true\n").isBackgroundWatcherOn)
	require.False(t, mustParseConfig(t, backgroundWatcherOffConfig).isBackgroundWatcherOn)
	_, err := parseConfigText(minimalConfigText + "background-watcher:\n")
	require.ErrorIs(t, err, errMissingConfigKey)
	for _, value := range []string{"maybe", "1", "[true]"} {
		_, err = parseConfigText(minimalConfigText + "background-watcher: " + value + "\n")
		require.ErrorContains(t, err, "bool", value)
	}
}

func (h serverHost) loopPIDs(t *testing.T) []int {
	t.Helper()
	var pids []int
	for _, dir := range processDirs(t, h.dataHomeDir) {
		commandLine, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil || !bytes.HasSuffix(commandLine, []byte("\x00watcher\x00loop\x00")) {
			continue
		}
		pid, err := strconv.Atoi(filepath.Base(dir))
		require.NoError(t, err)
		pids = append(pids, pid)
	}
	return pids
}

func (h serverHost) waitForLoops(t *testing.T, count int) []int {
	t.Helper()
	var pids []int
	require.Eventually(t, func() bool {
		pids = h.loopPIDs(t)
		return len(pids) == count
	}, tmuxTimeout, recordWaitPeriod, "%d loops run", count)
	return pids
}

func (h serverHost) lockPath() string {
	return filepath.Join(h.dataHomeDir, dataDirName, loopLockFileName)
}

func (h serverHost) waitForLock(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		content, err := os.ReadFile(h.lockPath())
		return err == nil && len(content) > 0
	}, tmuxTimeout, recordWaitPeriod)
}

func (h serverHost) wake(t *testing.T) {
	t.Helper()
	output, err := h.run(t, nil, h.programPath, "watcher", "wake")
	require.NoError(t, err, output)
}

func (h serverHost) replaceProgram(t *testing.T) {
	t.Helper()
	content, err := os.ReadFile(h.programPath)
	require.NoError(t, err)
	writeProgram(t, h.programPath+".new", string(content))
	require.NoError(t, os.Rename(h.programPath+".new", h.programPath))
}

func (h serverHost) removeTmuxConf(t *testing.T) {
	t.Helper()
	require.NoError(t, os.Remove(filepath.Join(h.homeDir, ".tmux.conf")))
}

func TestOneOfManyLoopsStays(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.startServer(t, defaultTmuxServer)
	first := h.waitForLoops(t, 1)
	h.waitForLock(t)

	var starts sync.WaitGroup
	for range parallelStarts {
		starts.Go(func() {
			output, err := h.run(t, nil, h.programPath, "watcher", "loop")
			if err != nil || output != "" {
				t.Errorf("a second loop ends with %q: %v", output, err)
			}
		})
	}
	starts.Wait()
	require.Equal(t, first, h.loopPIDs(t))

	require.NoError(t, syscall.Kill(first[0], syscall.SIGKILL))
	h.waitForLoops(t, 0)
	h.tmux(t, defaultTmuxServer, "run-shell", "-b", h.programPath+" tmux setup")
	h.waitForLoops(t, 1)
}

func TestLoopEndsWithTheTmuxServer(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	for _, end := range []func(serverPID int){
		func(int) { h.tmux(t, defaultTmuxServer, "kill-server") },
		func(serverPID int) { require.NoError(t, syscall.Kill(serverPID, syscall.SIGKILL)) },
		func(int) { h.tmux(t, defaultTmuxServer, "kill-session") },
	} {
		h.startServer(t, defaultTmuxServer)
		h.waitForLoops(t, 1)
		serverPID, err := strconv.Atoi(h.tmux(t, defaultTmuxServer, "display-message", "-p", "#{pid}"))
		require.NoError(t, err)

		end(serverPID)
		h.waitForLoops(t, 0)
	}
}

func TestLoopRunsTheNewProgramAfterASwapOfTheFile(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.startServer(t, defaultTmuxServer)
	pid := h.waitForLoops(t, 1)[0]
	runsInstalledProgram := func() bool {
		path, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
		return err == nil && path == h.programPath
	}
	require.True(t, runsInstalledProgram())
	h.replaceProgram(t)
	require.False(t, runsInstalledProgram())

	require.Eventually(t, func() bool {
		h.wake(t)
		return runsInstalledProgram()
	}, tmuxTimeout, recordWaitPeriod)
	require.Equal(t, []int{pid}, h.waitForLoops(t, 1))
}

func (h serverHost) configPath() string {
	return filepath.Join(h.configHomeDir, relativeConfigPath)
}

func (h serverHost) replaceConfig(t *testing.T, text string) {
	t.Helper()
	path := h.configPath()
	require.NoError(t, os.WriteFile(path+".new", []byte(text), 0o600))
	require.NoError(t, os.Rename(path+".new", path))
}

func (h serverHost) waitForLog(t *testing.T, text string) {
	t.Helper()
	require.Eventually(t, func() bool {
		content, err := os.ReadFile(filepath.Join(h.dataHomeDir, dataDirName, loopLogFileName))
		return err == nil && strings.Contains(string(content), text)
	}, tmuxTimeout, recordWaitPeriod, "the log holds %q", text)
}

func TestLoopEndsAtOnceWhenTheConfigDoesNotWantItAnyMore(t *testing.T) {
	t.Parallel()
	for _, config := range []string{tmuxServerConfig(otherServerName), backgroundWatcherOffConfig} {
		h := newServerHost(t, minimalConfigText)
		h.startServer(t, defaultTmuxServer)
		h.waitForLoops(t, 1)
		h.waitForLock(t)
		h.replaceConfig(t, config)
		h.waitForLoops(t, 0)
	}
}

func TestSetupStartsTheLoopOnlyIfTheConfigWantsIt(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, backgroundWatcherOffConfig)
	h.startServer(t, defaultTmuxServer)
	h.setupTmux(t)
	output, err := h.run(t, nil, h.programPath, "watcher", "loop")
	require.NoError(t, err, output)
	require.NoFileExists(t, filepath.Join(h.dataHomeDir, dataDirName, loopLockFileName))
	require.Contains(t, h.hooks(t, defaultTmuxServer), markSeenCommand)

	h.replaceConfig(t, minimalConfigText)
	h.setupTmux(t)
	h.waitForLoops(t, 1)
}

func TestLoopGoesOnAfterTheRepairOfABrokenConfig(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.startServer(t, defaultTmuxServer)
	pids := h.waitForLoops(t, 1)
	h.waitForLock(t)
	h.replaceConfig(t, minimalConfigText+"no-such-key: 1\n")
	h.waitForLog(t, "no-such-key")
	require.Equal(t, pids, h.loopPIDs(t))
	h.replaceConfig(t, backgroundWatcherOffConfig)
	h.waitForLoops(t, 0)
}

func TestLoopEndsAfterTheRemovalOfItsProgram(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.startServer(t, defaultTmuxServer)
	h.waitForLoops(t, 1)
	h.waitForLock(t)
	require.NoError(t, os.Remove(h.programPath))
	require.NoError(t, process.Touch(h.lockPath(), time.Now()))
	h.waitForLoops(t, 0)
}

func TestLoopWaitsForTheEndOfACopyForAnEarlierServer(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	require.NoError(t, os.MkdirAll(filepath.Dir(h.lockPath()), 0o700))
	earlier, _, err := process.TryLock(h.lockPath(), "earlier")
	require.NoError(t, err)
	require.NotNil(t, earlier)
	h.startServer(t, defaultTmuxServer)
	pids := h.waitForLoops(t, 1)
	time.Sleep(3 * lockRetryPeriod)
	require.Equal(t, pids, h.loopPIDs(t))

	require.NoError(t, earlier.Unlock())
	serverPID := h.tmux(t, defaultTmuxServer, "display-message", "-p", "#{pid}")
	require.Eventually(t, func() bool {
		owner, err := os.ReadFile(h.lockPath())
		return err == nil && string(owner) == serverPID+"\n"
	}, tmuxTimeout, recordWaitPeriod)
}

func TestLoopWritesTheTextOfItsCrashToTheLog(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.startServer(t, defaultTmuxServer)
	pid := h.waitForLoops(t, 1)[0]
	h.waitForLock(t)
	require.NoError(t, syscall.Kill(pid, syscall.SIGQUIT))
	h.waitForLog(t, "SIGQUIT")
}

func TestLoopWatchesTheConfigAgainAfterAReplacementOfItsDirectory(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.startServer(t, defaultTmuxServer)
	h.waitForLoops(t, 1)
	h.waitForLock(t)
	time.Sleep(watch.PassPause)
	configDir := filepath.Dir(h.configPath())
	require.NoError(t, os.Rename(configDir, configDir+".old"))
	require.NoError(t, os.Mkdir(configDir, 0o700))
	h.replaceConfig(t, minimalConfigText+"no-such-key: 1\n")
	h.wake(t)
	h.waitForLog(t, "no-such-key")
	h.replaceConfig(t, tmuxServerConfig(otherServerName))
	h.waitForLoops(t, 0)
}

func TestCommandsOfTheOldTimerAreUnknown(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"run", "install", "uninstall"} {
		_, _, err := findCommand([]string{"watcher", word})
		require.ErrorIs(t, err, errUnknownCommand, word)
	}
}

func TestFirstSessionStartsTheLoopWithoutTmuxConf(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.removeTmuxConf(t)
	binDir := installStandInAsCurb(t, []string{"sh", "-c", "exec sleep 100"})
	h.environment = append(h.environment, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := context.Background()
	modelStore, err := store.Open(ctx, filepath.Join(h.dataHomeDir, dataDirName))
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	session := model.Session{ID: "stopped", Name: "old topic", WorkDir: t.TempDir(), State: model.StateStopped, StateSince: time.Now(), LastSeenAt: time.Now()}
	require.NoError(t, modelStore.AddSession(ctx, session))

	t.Cleanup(func() { _, _ = h.run(t, nil, "tmux", "-L", defaultTmuxServer, "kill-server") })
	outerSocketPath := filepath.Join(t.TempDir(), "outer")
	t.Cleanup(func() { _, _ = h.run(t, nil, "tmux", "-S", outerSocketPath, "kill-server") })
	output, err := h.run(t, nil, "tmux", "-S", outerSocketPath, "-f", os.DevNull, "new-session", "-d", "-x", outerWindowWidth, "-y", outerWindowHeight, "env -u TMUX "+h.programPath+"; exec cat")
	require.NoError(t, err, output)
	require.Eventually(t, func() bool {
		return strings.Contains(runTmux(t, outerSocketPath, "capture-pane", "-p"), session.Name)
	}, popupWaitTimeout, recordWaitPeriod)
	require.Empty(t, h.loopPIDs(t))
	runTmux(t, outerSocketPath, "send-keys", "-l", session.Name)
	runTmux(t, outerSocketPath, "send-keys", "Enter")

	h.waitForLoops(t, 1)
	require.Contains(t, h.hooks(t, defaultTmuxServer), markSeenCommand)
	h.requireNextPickerSkipsSetup(t)
}

// openPicker runs "mm" with a program in place of fzf that fails. So the
// picker ends as soon as it shows its first menu.
func (h serverHost) openPicker(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	writeProgram(t, filepath.Join(binDir, "fzf"), "#!/bin/sh\nexit 2\n")
	output, err := h.run(t, []string{"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH")}, h.programPath)
	require.Error(t, err)
	require.Contains(t, output, "fzf: exit status 2")
}

func (h serverHost) setupTmux(t *testing.T) {
	t.Helper()
	output, err := h.run(t, nil, h.programPath, "tmux", "setup")
	require.NoError(t, err, output)
}

// requireNextPickerSkipsSetup leaves the server without a hook of the setup.
func (h serverHost) requireNextPickerSkipsSetup(t *testing.T) {
	t.Helper()
	h.tmux(t, defaultTmuxServer, "set-hook", "-g", "-u", "session-window-changed")
	h.openPicker(t)
	require.NotContains(t, h.hooks(t, defaultTmuxServer), markSeenCommand)
}

func TestPickerSetsUpEachServerOnce(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.removeTmuxConf(t)
	for range 2 {
		h.startServer(t, defaultTmuxServer)
		h.openPicker(t)
		require.Contains(t, h.hooks(t, defaultTmuxServer), markSeenCommand)
		h.waitForLoops(t, 1)
		h.requireNextPickerSkipsSetup(t)
		h.tmux(t, defaultTmuxServer, "kill-server")
		h.waitForLoops(t, 0)
	}
}

func TestTmuxSetupAlwaysRunsAndCountsForThePicker(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.removeTmuxConf(t)
	h.startServer(t, defaultTmuxServer)
	for range 2 {
		h.setupTmux(t)
		require.Contains(t, h.hooks(t, defaultTmuxServer), markSeenCommand)
		h.requireNextPickerSkipsSetup(t)
	}
}

func TestPickerStartsTheLoopAfterTwoEditsOfTheConfig(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.removeTmuxConf(t)
	h.startServer(t, defaultTmuxServer)
	h.openPicker(t)
	h.waitForLoops(t, 1)
	h.waitForLock(t)
	h.replaceConfig(t, backgroundWatcherOffConfig)
	h.waitForLoops(t, 0)
	h.replaceConfig(t, minimalConfigText)

	h.openPicker(t)
	h.waitForLoops(t, 1)
}

func TestPickerStartsTheLoopAfterANewInstallationOfTheSameProgram(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.removeTmuxConf(t)
	h.startServer(t, defaultTmuxServer)
	h.openPicker(t)
	h.waitForLoops(t, 1)
	h.waitForLock(t)
	content, err := os.ReadFile(h.programPath)
	require.NoError(t, err)
	require.NoError(t, os.Remove(h.programPath))
	require.NoError(t, process.Touch(h.lockPath(), time.Now()))
	h.waitForLoops(t, 0)
	writeProgram(t, h.programPath, string(content))

	h.openPicker(t)
	h.waitForLoops(t, 1)
}

func (h serverHost) sessionState(t *testing.T, modelStore *store.Store, id model.SessionID) model.SessionState {
	t.Helper()
	session, err := modelStore.SessionByID(context.Background(), id)
	require.NoError(t, err)
	return session.State
}

// requireLoopUsesDatabase adds a session without a window and waits until the
// loop stops it. The loop then has opened all files of the database.
func (h serverHost) requireLoopUsesDatabase(t *testing.T, dataDir string) {
	t.Helper()
	ctx := context.Background()
	modelStore, err := store.Open(ctx, dataDir)
	require.NoError(t, err)
	defer func() { require.NoError(t, modelStore.Close()) }()
	require.NoError(t, modelStore.Update(ctx, func() error {
		require.NoError(t, modelStore.AddInstance(ctx, model.Instance{ID: "k3f9", ForegroundSessionID: "live"}))
		return modelStore.AddSession(ctx, model.Session{ID: "live", InstanceID: "k3f9", WorkDir: "/work", State: model.StateReady, StateSince: time.Now()})
	}))
	h.wake(t)
	require.Eventually(t, func() bool {
		return h.sessionState(t, modelStore, "live") == model.StateStopped
	}, tmuxTimeout, recordWaitPeriod)
}

func TestLoopUsesANewDatabaseAfterAReplacement(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	dataDir := filepath.Join(h.dataHomeDir, dataDirName)
	h.startServer(t, defaultTmuxServer)
	h.waitForLock(t)
	h.requireLoopUsesDatabase(t, dataDir)
	databasePaths, err := filepath.Glob(filepath.Join(dataDir, "model.db*"))
	require.NoError(t, err)
	require.NotEmpty(t, databasePaths)
	for _, path := range databasePaths {
		require.NoError(t, os.Remove(path))
	}
	h.requireLoopUsesDatabase(t, dataDir)
}

// addLiveSession adds a session with the window "live" and with a bridge
// directory.
func (h serverHost) addLiveSession(t *testing.T, modelStore *store.Store) model.Session {
	t.Helper()
	ctx := context.Background()
	session := model.Session{ID: "live", InstanceID: "k3f9", WorkDir: "/work", State: model.StateReady, StateSince: time.Now()}
	require.NoError(t, modelStore.Update(ctx, func() error {
		require.NoError(t, os.MkdirAll(filepath.Join(h.dataHomeDir, dataDirName, bridgesDirName, string(session.InstanceID)), 0o700))
		h.tmux(t, defaultTmuxServer, "new-window", "-d", "-n", "live", "cat", ";", "set-option", "-p", "-t", ":live", "@minime-instance", string(session.InstanceID))
		require.NoError(t, modelStore.AddInstance(ctx, model.Instance{ID: session.InstanceID, ForegroundSessionID: session.ID}))
		return modelStore.AddSession(ctx, session)
	}))
	return session
}

func TestLoopStopsTheSessionOfAKilledWindowAtOnce(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	h.startServer(t, defaultTmuxServer)
	h.waitForLoops(t, 1)
	ctx := context.Background()
	dataDir := filepath.Join(h.dataHomeDir, dataDirName)
	modelStore, err := store.Open(ctx, dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	sessionID := h.addLiveSession(t, modelStore).ID
	time.Sleep(3 * watch.PassPause)
	require.Equal(t, model.StateReady, h.sessionState(t, modelStore, sessionID))

	h.tmux(t, defaultTmuxServer, "kill-window", "-t", ":live")
	require.Eventually(t, func() bool {
		return h.sessionState(t, modelStore, sessionID) == model.StateStopped
	}, tmuxTimeout, recordWaitPeriod)
}

func TestLoopStartsTheSessionThatAnAgentRequests(t *testing.T) {
	t.Parallel()
	h := newServerHost(t, minimalConfigText)
	binDir := installStandInAsCurb(t, []string{"sh", "-c", "exec sleep 100"})
	h.environment = append(h.environment, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	h.startServer(t, defaultTmuxServer)
	h.waitForLock(t)
	ctx := context.Background()
	dataDir := filepath.Join(h.dataHomeDir, dataDirName)
	modelStore, err := store.Open(ctx, dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	creator := h.addLiveSession(t, modelStore)
	allowedDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	reporter := bridge.NewReporter(filepath.Join(dataDir, bridgesDirName, string(creator.InstanceID), bridge.LogFileName))
	request := func(key string) {
		require.NoError(t, reporter.AddSession(creator.ID, model.SessionRequest{Key: key, WorkDir: allowedDir, InitialPrompt: "do it"}, time.Now()))
	}
	request("before the edit")
	require.Eventually(t, func() bool {
		instance, err := modelStore.InstanceByID(ctx, creator.InstanceID)
		return err == nil && instance.LogOffset > 0
	}, tmuxTimeout, recordWaitPeriod)

	h.replaceConfig(t, minimalConfigText+"allowed-directories: [\""+allowedDir+"\"]\n")
	require.Eventually(t, func() bool {
		request("after the edit")
		session, err := modelStore.SessionByID(ctx, launch.SessionIDFromKey("after the edit"))
		return err == nil && session.IsLive() && session.CreatorSessionID == creator.ID
	}, tmuxTimeout, recordWaitPeriod)
	_, err = modelStore.SessionByID(ctx, launch.SessionIDFromKey("before the edit"))
	require.ErrorIs(t, err, model.ErrNotFound)
}

func TestErrorLogStaysSmallWhileItIsOpen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), loopLogFileName)
	log, err := openErrorLog(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = log.Close() })
	const textSize = loopLogMaxSize / 4
	for i := range 20 {
		log.report(errors.New(strings.Repeat(strconv.Itoa(i%2), textSize)))
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Positive(t, info.Size())
		require.Less(t, info.Size(), int64(loopLogMaxSize+2*textSize))
	}
}

func TestErrorLogGetsOneEntryUntilAGoodPassOfTheSameKind(t *testing.T) {
	t.Parallel()
	config, refresh := errors.New("no config"), errors.New("no refresh")
	jira := errors.New("no Jira")
	type pass struct {
		err    error
		isFull bool
	}
	for name, test := range map[string]struct {
		passes []pass
		want   []error
	}{
		"repeated in both kinds":      {[]pass{{config, true}, {config, false}, {config, false}, {config, true}}, []error{config, config}},
		"back after a good pass":      {[]pass{{config, false}, {nil, false}, {config, false}}, []error{config, config}},
		"kept after a good full pass": {[]pass{{config, false}, {nil, true}, {config, false}}, []error{config}},
		"first in a full pass":        {[]pass{{config, true}, {nil, false}, {config, false}}, []error{config, config}},
		"found only by full passes":   {[]pass{{jira, true}, {nil, false}, {jira, true}, {nil, false}, {jira, true}}, []error{jira}},
		"back after a good Jira":      {[]pass{{jira, true}, {nil, false}, {nil, true}, {jira, true}}, []error{jira, jira}},
		"two that last":               {[]pass{{refresh, false}, {errors.Join(refresh, jira), true}, {refresh, false}, {errors.Join(refresh, jira), true}}, []error{refresh, errors.Join(refresh, jira)}},
		"another error in between":    {[]pass{{config, false}, {refresh, false}}, []error{config, refresh}},
		"good passes write nothing":   {[]pass{{nil, true}, {nil, false}}, nil},
	} {
		path := filepath.Join(t.TempDir(), loopLogFileName)
		log, err := openErrorLog(path)
		require.NoError(t, err)
		for _, pass := range test.passes {
			log.reportPass(pass.err, pass.isFull)
			log.report(nil)
		}
		require.NoError(t, log.Close())
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		var got, want []string
		for line := range strings.Lines(string(content)) {
			_, err := time.Parse(time.RFC3339, strings.Fields(line)[0])
			if err == nil {
				got = append(got, "")
				_, line, _ = strings.Cut(line, " ")
			}
			got[len(got)-1] += line
		}
		for _, err := range test.want {
			want = append(want, err.Error()+"\n")
		}
		require.Equal(t, want, got, name)
	}
}
