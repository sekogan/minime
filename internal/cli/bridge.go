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
	"github.com/sekogan/minime/internal/tmux"
)

var (
	errUnexpectedArguments = errors.New("unexpected arguments")
	errRelativeDirectory   = errors.New("the bridge directory is not an absolute path")
)

func runBridgeReport(_ context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: want the bridge directory, got %q", errWrongArgumentCount, args)
	}
	bridgeDirectory := args[0]
	if !filepath.IsAbs(bridgeDirectory) {
		return fmt.Errorf("%w: %q", errRelativeDirectory, bridgeDirectory)
	}
	return reportHook(bridgeDirectory, os.Stdin, time.Now())
}

func reportHook(bridgeDirectory string, hook io.Reader, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDirectory, bridge.LogFileName))
	return reporter.Report(hook, now)
}

// runBridgeCheck prints the ID of each instance whose bridge log holds
// lines that the model lacks, one per line. It also prints the instance
// of a live session without a bridge directory. It prints nothing when the
// model is up to date. It does not wait for a running change of the model.
// A read of the store that takes longer than lockedTmuxTimeout is an
// error.
func runBridgeCheck(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	dataDirectory, err := readDataDirectory(os.LookupEnv)
	if err != nil {
		return err
	}
	tracker, err := newTracker(dataDirectory, tmux.New())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	pending, err := tracker.PendingInstances(ctx)
	if err != nil {
		return err
	}
	for _, instanceID := range pending {
		_, err = fmt.Println(instanceID)
		if err != nil {
			return err
		}
	}
	return nil
}
