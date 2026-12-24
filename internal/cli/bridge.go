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
	"github.com/sekogan/minime/internal/store"
)

var (
	errUnexpectedArguments = errors.New("unexpected arguments")
	errRelativeDirectory   = errors.New("the bridge directory is not an absolute path")
)

func runBridgeReport(_ context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: want the bridge directory, got %q", errWrongArgumentCount, args)
	}
	bridgeDir := args[0]
	if !filepath.IsAbs(bridgeDir) {
		return fmt.Errorf("%w: %q", errRelativeDirectory, bridgeDir)
	}
	return reportHook(bridgeDir, os.Stdin, time.Now())
}

func reportHook(bridgeDir string, hook io.Reader, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	return reporter.Report(hook, now)
}

// runBridgeCheck prints the ID of each instance whose bridge log holds
// lines that the model lacks, one per line. It also prints each instance
// of the model without a bridge directory. It prints nothing when the
// model is up to date. It does not wait for a running change of the model.
// A read of the store that takes longer than lockedTmuxTimeout is an
// error.
func runBridgeCheck(ctx context.Context, args []string) (err error) {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	dataDir, err := readDataDir(os.LookupEnv)
	if err != nil {
		return err
	}
	server, err := readTmuxServer(os.LookupEnv)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	modelStore, err := store.Open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	pending, err := newTracker(modelStore, dataDir, server).PendingInstances(ctx)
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
