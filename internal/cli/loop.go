package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/sekogan/minime/internal/notify"
	"github.com/sekogan/minime/internal/process"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/watch"
)

const (
	loopLockFileName = "watcher.lock"
	loopLogFileName  = "watcher.log"
	loopLogPerm      = 0o600
	loopLogMaxSize   = 1 << 20
	lockRetryPeriod  = 100 * time.Millisecond
)

func runWatcherWake(_ context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	dataDir, err := readDataDir(os.LookupEnv)
	if err != nil {
		return err
	}
	return process.Touch(filepath.Join(dataDir, loopLockFileName), time.Now())
}

func runWatcherLoop(ctx context.Context, args []string) (err error) {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	dataDir, err := readDataDir(os.LookupEnv)
	if err != nil {
		return err
	}
	log, err := openErrorLog(filepath.Join(dataDir, loopLogFileName))
	if err != nil {
		return err
	}
	defer func() {
		log.report(err)
		err = errors.Join(err, log.Close())
	}()
	err = debug.SetCrashOutput(log.file, debug.CrashOptions{})
	if err != nil {
		return err
	}
	programPath, settings, err := programAndSettings()
	if err != nil || !settings.isBackgroundWatcherOn {
		return err
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	server := tmux.New(settings.tmuxServer)
	err = server.CheckTerminal(ctx)
	if errors.Is(err, tmux.ErrOtherServer) {
		return nil
	}
	if err != nil {
		return err
	}
	serverPID, found, err := server.PID(ctx)
	if err != nil || !found {
		return err
	}
	serverProcess, err := process.Find(serverPID)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if err != nil {
		return err
	}
	go func() {
		log.report(serverProcess.Wait(ctx))
		cancel()
	}()
	lockPath := filepath.Join(dataDir, loopLockFileName)
	lock, err := lockLoop(ctx, lockPath, strconv.Itoa(serverPID))
	if err != nil || lock == nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()
	configPath, err := readConfigPath(os.LookupEnv)
	if err != nil {
		return err
	}
	changes, err := notify.New(notify.Config{
		RootDir:   filepath.Join(dataDir, bridgesDirName),
		TouchPath: lockPath,
		EditPath:  configPath,
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, changes.Close()) }()
	l := &loop{programPath: programPath, serverName: settings.tmuxServer, configPath: configPath, changes: changes, end: cancel}
	defer func() { err = errors.Join(err, l.close()) }()
	watch.Loop(ctx, changes.Changes(), time.After, func(ctx context.Context, isFull bool) {
		err := l.pass(ctx, isFull)
		if ctx.Err() == nil {
			log.reportPass(err, isFull)
		}
		debug.FreeOSMemory()
	})
	return nil
}

// lockLoop returns nil if a copy for the same tmux server holds the lock or
// if the context ends. A copy for an earlier server is about to end.
// lockLoop waits for that.
func lockLoop(ctx context.Context, path, serverPID string) (*process.Lock, error) {
	for {
		lock, currentPID, err := process.TryLock(path, serverPID)
		if err != nil || lock != nil || currentPID == serverPID {
			return lock, err
		}
		select {
		case <-ctx.Done():
			return nil, nil
		case <-time.After(lockRetryPeriod):
		}
	}
}

// loop is the state of "mm watcher loop" between two passes.
type loop struct {
	programPath string
	serverName  tmux.ServerName
	configPath  string
	changes     *notify.Watcher
	end         context.CancelFunc

	// store is nil while the config or the database cannot be used.
	store      *store.Store
	watchers   watcherSet
	configInfo os.FileInfo
}

func (l *loop) pass(ctx context.Context, isFull bool) error {
	isReplaced, programErr := process.IsReplaced(l.programPath)
	if isReplaced {
		return errors.Join(l.close(), process.Restart(l.programPath))
	}
	if errors.Is(programErr, os.ErrNotExist) {
		l.end()
		return nil
	}
	rescanErr := l.changes.Rescan()
	err := errors.Join(programErr, l.reopen(ctx))
	if err == nil && l.store != nil {
		err = l.watchers.run(ctx, isFull)
	}
	return errors.Join(rescanErr, err)
}

// reopen reads the config and opens the store if one of them changed since
// the last pass. It ends the loop if the config turns the background watcher
// off or names another tmux server.
func (l *loop) reopen(ctx context.Context) error {
	configInfo, err := os.Stat(l.configPath)
	if err != nil {
		return errors.Join(err, l.close())
	}
	if l.store != nil {
		isReplaced, err := l.store.IsReplaced()
		if err != nil {
			return err
		}
		if !isReplaced && isSameContent(l.configInfo, configInfo) {
			return nil
		}
	}
	err = l.close()
	if err != nil {
		return err
	}
	settings, err := readPickerSettings(os.LookupEnv, l.programPath)
	if err != nil {
		return err
	}
	if !settings.isBackgroundWatcherOn || settings.tmuxServer != l.serverName {
		l.end()
		return nil
	}
	modelStore, err := store.Open(ctx, settings.dataDir)
	if err != nil {
		return err
	}
	server := tmux.New(settings.tmuxServer)
	watchers, err := newWatcherSet(modelStore, settings, server, http.DefaultTransport)
	if err != nil {
		return errors.Join(err, modelStore.Close())
	}
	l.store, l.watchers, l.configInfo = modelStore, watchers, configInfo
	return nil
}

func (l *loop) close() error {
	if l.store == nil {
		return nil
	}
	err := l.store.Close()
	l.store = nil
	return err
}

func isSameContent(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

// errorLog is a file with one entry per error. An entry starts with its
// time in RFC 3339. The file also gets the text of a crash of the background
// watcher.
type errorLog struct {
	file  *os.File
	mutex sync.Mutex
	// lastQuick and lastFull are the results of the last pass of each kind.
	lastQuick error
	lastFull  error
}

func openErrorLog(path string) (*errorLog, error) {
	err := os.MkdirAll(filepath.Dir(path), configDirPerm)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, loopLogPerm)
	if err != nil {
		return nil, err
	}
	return &errorLog{file: file}, nil
}

// report does nothing if the error is nil.
func (l *errorLog) report(err error) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.write(err)
}

// reportPass writes the error of a pass, but not if the last pass of the
// same kind had the same one. An error of both kinds gets two entries.
func (l *errorLog) reportPass(err error, isFull bool) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	last := &l.lastQuick
	if isFull {
		last = &l.lastFull
	}
	if !isSameError(err, *last) {
		l.write(err)
	}
	*last = err
}

func isSameError(first, second error) bool {
	return first != nil && second != nil && first.Error() == second.Error()
}

func (l *errorLog) write(err error) {
	if err == nil {
		return
	}
	info, statErr := l.file.Stat()
	if statErr == nil && info.Size() > loopLogMaxSize {
		_ = l.file.Truncate(0)
	}
	_, _ = fmt.Fprintf(l.file, "%s %s\n", time.Now().Format(time.RFC3339), err)
}

func (l *errorLog) Close() error {
	return l.file.Close()
}
