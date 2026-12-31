package cli

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/picker"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/track"
)

func runErrorsShow(ctx context.Context, args []string) (err error) {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM)
	defer cancel()
	programPath, settings, err := programAndSettings()
	if err != nil {
		return err
	}
	chooser, err := newFzfChooser(programPath)
	if err != nil {
		return err
	}
	modelStore, err := store.Open(ctx, settings.dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	server := tmux.New(settings.tmuxServer)
	errorLog := errorlog.New(modelStore, statusLine{server: server})
	viewer, err := picker.NewErrorViewer(picker.ErrorViewerParts{
		Store:     modelStore,
		Refresher: newRefresher(modelStore, settings, server, refusingNavigator{err: track.ErrErrorListOpen}, errorLog),
		Windows:   server,
		Chooser:   chooser,
		ErrorLog:  errorLog,
	})
	if err != nil {
		return err
	}
	return viewer.Open(ctx, time.Now)
}
