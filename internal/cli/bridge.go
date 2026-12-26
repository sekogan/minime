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
