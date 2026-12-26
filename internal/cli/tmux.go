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
	server, err := readTmuxServer(os.LookupEnv)
	if err != nil {
		return err
	}
	return setupTmux(ctx, server, os.Executable)
}

func readTmuxServer(lookupEnv func(string) (string, bool)) (*tmux.Server, error) {
	settings, err := readConfig(lookupEnv)
	if err != nil {
		return nil, err
	}
	return tmux.New(settings.tmuxServer), nil
}

// setupTmux sets up the server. It does nothing in a terminal or a
// "run-shell" of another tmux server.
func setupTmux(ctx context.Context, server *tmux.Server, executable func() (string, error)) error {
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
	return server.Setup(ctx, programPath)
}

func runTmuxMarkSeen(ctx context.Context, args []string) (err error) {
	if len(args) != 1 {
		return fmt.Errorf("%w: want one instance ID, got %q", errWrongArgumentCount, args)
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
	wasUnread, err := newTracker(modelStore, dataDir, settings.allowedDirs, server).MarkSeen(ctx, instanceID, time.Now())
	if err != nil || !wasUnread {
		return err
	}
	return server.RefreshStatus(ctx)
}

func runTmuxStatus(ctx context.Context, args []string) (err error) {
	if len(args) > 1 {
		return fmt.Errorf("%w: want at most one instance ID, got %q", errWrongArgumentCount, args)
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
	refreshErr := deadlineRefresher{tracker: newTracker(modelStore, dataDir, settings.allowedDirs, server)}.Refresh(ctx, time.Now())
	counts, err := countAttention(ctx, modelStore, excludedID)
	if err != nil {
		return errors.Join(refreshErr, err)
	}
	_, err = io.WriteString(os.Stdout, tmux.StatusText(counts))
	return errors.Join(refreshErr, err)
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

// newTracker needs the allowed directories for every refresh. A refresh
// reads each request of an agent only once.
func newTracker(modelStore *store.Store, dataDir string, allowedDirs []string, panes *tmux.Server) *track.Tracker {
	logs := bridge.NewRoot(filepath.Join(dataDir, bridgesDirName))
	return track.New(modelStore, logs, panes, newSessionRequests(allowedDirs), discardingSink{})
}

func newSessionRequests(allowedDirs []string) track.SessionRequests {
	return track.SessionRequests{
		Directories:      allowedDirectories(allowedDirs),
		SessionIDFromKey: launch.SessionIDFromKey,
		NewSession:       launch.NewRequestedSession,
	}
}

// allowedDirectories are the directories in which an agent can add a
// session.
type allowedDirectories []string

func (d allowedDirectories) ResolveAllowed(path string) (string, error) {
	return dirs.ResolveAllowed(path, d)
}

type discardingSink struct{}

func (discardingSink) Report(error) {}
