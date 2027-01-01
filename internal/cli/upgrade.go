package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/sekogan/minime/internal/store"
)

var storeUpgradeCommand = command{
	topic:   "store",
	word:    "upgrade",
	summary: "Upgrade the database of an older version and keep a copy",
	run:     runStoreUpgrade,
}

func runStoreUpgrade(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	dataDir, err := readDataDir(os.LookupEnv)
	if err != nil {
		return err
	}
	return upgradeStore(ctx, os.Stdout, dataDir)
}

func upgradeStore(ctx context.Context, stdout io.Writer, dataDir string) error {
	backupPath, err := store.Upgrade(ctx, dataDir, time.Now())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "The database is upgraded. The old database is in %s.\n", backupPath)
	return err
}
