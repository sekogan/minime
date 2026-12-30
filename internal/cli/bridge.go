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
	"github.com/sekogan/minime/internal/launch"
)

var (
	errUnexpectedArguments = errors.New("unexpected arguments")
	errRelativeDirectory   = errors.New("the bridge directory is not an absolute path")
)

// readBridgeDir returns the bridge directory of the instance in which this
// "mm" runs.
func readBridgeDir(lookupEnv func(string) (string, bool)) (string, error) {
	bridgeDir, err := requiredVariable(lookupEnv, launch.BridgeDirVariable)
	if err != nil {
		return "", fmt.Errorf("the bridge directory of the session is unknown: %w", err)
	}
	if !filepath.IsAbs(bridgeDir) {
		return "", fmt.Errorf("%w: %s is %q", errRelativeDirectory, launch.BridgeDirVariable, bridgeDir)
	}
	return bridgeDir, nil
}

func runBridgeReport(_ context.Context, args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("%w: expected no arguments, got %q", errWrongArgumentCount, args)
	}
	bridgeDir, err := readBridgeDir(os.LookupEnv)
	if err != nil {
		return err
	}
	return reportHook(bridgeDir, os.Stdin, time.Now())
}

func reportHook(bridgeDir string, hook io.Reader, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	return reporter.Report(hook, now)
}
