package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStoreUpgradeRejectsArgumentsAndAMissingDatabase(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, storeUpgradeCommand.run(context.Background(), []string{"x"}), errUnexpectedArguments)
	var stdout bytes.Buffer
	require.Error(t, upgradeStore(context.Background(), &stdout, t.TempDir()))
	require.Empty(t, stdout.String())
}
