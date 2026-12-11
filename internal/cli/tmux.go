package cli

import (
	"context"
	"errors"
	"fmt"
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
	programName      = "mm"
	bridgesDirectory = "bridges"
)

var errWrongArgumentCount = errors.New("wrong number of arguments")

func runTmuxSetup(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	return setupTmux(ctx, tmux.New(), os.Executable)
}

func setupTmux(ctx context.Context, server *tmux.Server, executable func() (string, error)) error {
	program, err := executable()
	if err != nil {
		return fmt.Errorf("path of %q: %w", programName, err)
	}
	return server.Setup(ctx, program)
}

func runTmuxMarkSeen(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: want one instance ID, got %q", errWrongArgumentCount, args)
	}
	instance := model.InstanceID(args[0])
	if instance == "" {
		return nil
	}
	dataDirectory, err := requiredVariable(os.LookupEnv, dataDirectoryVariable)
	if err != nil {
		return err
	}
	tracker, err := newTracker(dataDirectory, tmux.New())
	if err != nil {
		return err
	}
	return tracker.MarkSeen(ctx, instance, time.Now())
}

func newTracker(dataDirectory string, panes *tmux.Server) (*track.Tracker, error) {
	modelStore, err := store.New(dataDirectory)
	if err != nil {
		return nil, err
	}
	logs := bridge.NewRoot(filepath.Join(dataDirectory, bridgesDirectory))
	return track.New(modelStore, logs, panes), nil
}
