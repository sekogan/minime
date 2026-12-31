package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/dirs"
	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/track"
)

const (
	programName    = "mm"
	bridgesDirName = "bridges"
)

var errWrongArgumentCount = errors.New("wrong number of arguments")

func runTmuxSetup(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	settings, err := readConfig(os.LookupEnv)
	if err != nil {
		return err
	}
	return setupTmux(ctx, tmux.New(settings.tmuxServer), os.Executable, settings)
}

// setupTmux sets up the server. It does nothing in a terminal or a
// "run-shell" of another tmux server.
func setupTmux(ctx context.Context, server *tmux.Server, executable func() (string, error), settings config) error {
	err := server.CheckTerminal(ctx)
	if errors.Is(err, tmux.ErrOtherServer) {
		return nil
	}
	if err != nil {
		return err
	}
	programPath, err := executable()
	if err != nil {
		return fmt.Errorf("path of %q: %w", programName, err)
	}
	setup, err := newSetupConfig(programPath, settings.isBackgroundWatcherOn, settings.modTime)
	if err != nil {
		return err
	}
	return server.Setup(ctx, setup)
}

// newSetupConfig returns the config of the tmux setup. Its version changes
// with each edit of the config file and with each installation of the
// program.
func newSetupConfig(programPath string, isBackgroundWatcherOn bool, configModTime time.Time) (tmux.SetupConfig, error) {
	info, err := os.Stat(programPath)
	if err != nil {
		return tmux.SetupConfig{}, err
	}
	return tmux.SetupConfig{
		ProgramPath:           programPath,
		IsBackgroundWatcherOn: isBackgroundWatcherOn,
		Version:               fmt.Sprintf("%d %d", configModTime.UnixNano(), info.ModTime().UnixNano()),
	}, nil
}

func runTmuxMarkSeen(ctx context.Context, args []string) (err error) {
	if len(args) != 1 {
		return fmt.Errorf("%w: expected one instance ID, got %q", errWrongArgumentCount, args)
	}
	instanceID := model.InstanceID(args[0])
	if instanceID == "" {
		return nil
	}
	dataDir, err := readDataDir(os.LookupEnv)
	if err != nil {
		return err
	}
	settings, err := readConfig(os.LookupEnv)
	if err != nil {
		return err
	}
	server := tmux.New(settings.tmuxServer)
	modelStore, err := store.Open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	wasUnread, err := newTracker(modelStore, dataDir, settings.allowedDirs, settings.maxPending, server, newLazyNavigator(modelStore, dataDir, settings.startCommand, server), errorlog.New(modelStore, statusLine{server: server})).MarkSeen(ctx, instanceID, time.Now())
	if err != nil || !wasUnread {
		return err
	}
	return server.RefreshStatus(ctx)
}

func runTmuxStatus(ctx context.Context, args []string) (err error) {
	if len(args) > 1 {
		return fmt.Errorf("%w: expected at most one instance ID, got %q", errWrongArgumentCount, args)
	}
	excludedID := model.InstanceID("")
	if len(args) == 1 {
		excludedID = model.InstanceID(args[0])
	}
	dataDir, err := readDataDir(os.LookupEnv)
	if err != nil {
		return err
	}
	settings, err := readConfig(os.LookupEnv)
	if err != nil {
		return err
	}
	server := tmux.New(settings.tmuxServer)
	modelStore, err := store.Open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	errorLog := errorlog.New(modelStore, statusLine{server: server})
	tracker := newTracker(modelStore, dataDir, settings.allowedDirs, settings.maxPending, server, newLazyNavigator(modelStore, dataDir, settings.startCommand, server), errorLog)
	now := time.Now()
	refreshErr := deadlineRefresher{tracker: tracker}.Refresh(ctx, now)
	counts, err := countAttention(ctx, modelStore, excludedID)
	if err != nil {
		return errors.Join(refreshErr, err)
	}
	errorCount, countErr := errorLog.Count(ctx, now)
	_, err = io.WriteString(os.Stdout, tmux.StatusText(errorCount, counts))
	return errors.Join(refreshErr, countErr, err)
}

// countAttention leaves out the foreground session of the excluded
// instance. An empty ID excludes none.
func countAttention(ctx context.Context, modelStore *store.Store, excludedID model.InstanceID) (model.AttentionCounts, error) {
	sessions, err := modelStore.LiveSessions(ctx)
	if err != nil {
		return model.AttentionCounts{}, err
	}
	foreground, err := modelStore.ForegroundSession(ctx, excludedID)
	if errors.Is(err, model.ErrNotFound) {
		return model.CountAttention(sessions), nil
	}
	if err != nil {
		return model.AttentionCounts{}, err
	}
	return model.CountAttention(sessions, foreground.ID), nil
}

const redrawTimeout = 2 * time.Second

// statusLine is the status line of a tmux server.
type statusLine struct {
	server *tmux.Server
}

// Redraw works even if ctx has ended.
func (s statusLine) Redraw(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), redrawTimeout)
	defer cancel()
	return s.server.RefreshStatus(ctx)
}

// newTracker needs the allowed directories and the most pending sessions for
// every refresh. A refresh reads each request of an agent only once.
func newTracker(modelStore *store.Store, dataDir string, allowedDirs []string, maxPending int, panes track.Panes, navigator track.Navigator, errorLog track.ErrorLog) *track.Tracker {
	logs := bridge.NewRoot(filepath.Join(dataDir, bridgesDirName))
	return track.New(modelStore, logs, panes, newSessionRequests(allowedDirs, maxPending), navigator, errorLog)
}

func newSessionRequests(allowedDirs []string, maxPending int) track.SessionRequests {
	return track.SessionRequests{
		Directories:      allowedDirectories(allowedDirs),
		MaxPending:       maxPending,
		SessionIDFromKey: launch.SessionIDFromKey,
		NewSession:       launch.NewRequestedSession,
	}
}

// allowedDirectories are the directories in which an agent can add a
// session.
type allowedDirectories []string

func (d allowedDirectories) ResolveAllowed(path string) (string, error) {
	resolvedDir, err := dirs.ResolveAllowed(path, d)
	switch {
	case errors.Is(err, dirs.ErrNotAllowed):
		return "", fmt.Errorf("%w: %w", track.ErrDirectoryNotAllowed, err)
	case errors.Is(err, dirs.ErrNotDirectory):
		return "", &track.MissingDirectoryError{Dir: path, Err: err}
	}
	return resolvedDir, err
}
