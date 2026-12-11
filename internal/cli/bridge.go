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

const containerBridgeDirectory = "/minime"

var errUnexpectedArguments = errors.New("unexpected arguments")

func runBridgeReport(_ context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	return reportHook(containerBridgeDirectory, os.Stdin, time.Now())
}

func reportHook(bridgeDirectory string, hook io.Reader, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDirectory, bridge.LogFileName))
	return reporter.Report(hook, now)
}
