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
	return setupTmux(ctx, tmux.New(), os.Executable)
}

func setupTmux(ctx context.Context, server *tmux.Server, executable func() (string, error)) error {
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
	modelStore, err := store.Open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	server := tmux.New()
	wasUnread, err := newTracker(modelStore, dataDir, server).MarkSeen(ctx, instanceID, time.Now())
	if err != nil || !wasUnread {
		return err
	}
	return server.RefreshStatus(ctx)
}

func runTmuxStatus(ctx context.Context, args []string) (err error) {
	if len(args) > 1 {
		return fmt.Errorf("%w: want at most one instance ID, got %q", errWrongArgumentCount, args)
	}
	var excluded []model.InstanceID
	if len(args) == 1 && args[0] != "" {
		excluded = []model.InstanceID{model.InstanceID(args[0])}
	}
	dataDir, err := readDataDir(os.LookupEnv)
	if err != nil {
		return err
	}
	modelStore, err := store.Open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	refreshErr := deadlineRefresher{tracker: newTracker(modelStore, dataDir, tmux.New())}.Refresh(ctx, time.Now())
	m, err := modelStore.Load(ctx)
	if err != nil {
		return errors.Join(refreshErr, err)
	}
	_, err = io.WriteString(os.Stdout, tmux.StatusText(m.AttentionCounts(excluded...)))
	return errors.Join(refreshErr, err)
}

func newTracker(modelStore *store.Store, dataDir string, panes *tmux.Server) *track.Tracker {
	logs := bridge.NewRoot(filepath.Join(dataDir, bridgesDirName))
	return track.New(modelStore, logs, panes)
}
