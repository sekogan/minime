package cli

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/store"
)

func TestStoreUpgradeRejectsArgumentsAndAMissingDatabase(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, storeUpgradeCommand.run(context.Background(), []string{"x"}), errUnexpectedArguments)
	var stdout bytes.Buffer
	require.Error(t, upgradeStore(context.Background(), &stdout, t.TempDir()))
	require.Empty(t, stdout.String())
}

func TestStoreUpgradeNamesTheCopyAndMakesTheDatabaseUsable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	schema, err := os.ReadFile("../store/testdata/schema11.sql")
	require.NoError(t, err)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "model.db"))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(schema))
	require.NoError(t, err)
	require.NoError(t, db.Close())
	_, err = store.Open(ctx, dir)
	require.ErrorContains(t, err, "mm "+storeUpgradeCommand.topic+" "+storeUpgradeCommand.word)

	var stdout bytes.Buffer
	require.NoError(t, upgradeStore(ctx, &stdout, dir))
	backupPaths, err := filepath.Glob(filepath.Join(dir, "model-*.db"))
	require.NoError(t, err)
	require.Len(t, backupPaths, 1)
	require.Contains(t, stdout.String(), backupPaths[0])
	modelStore, err := store.Open(ctx, dir)
	require.NoError(t, err)
	require.NoError(t, modelStore.Close())
}
