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
