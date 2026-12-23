package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVersionFlagPrintsTheVersion(t *testing.T) {
	t.Parallel()
	require.Regexp(t, `^\d+\.\d+\.\d+$`, version)
	var output bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{versionFlag}, &output))
	require.Equal(t, "minime "+version+"\n", output.String())
}

func TestHelpNamesTheVersionFlag(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{helpFlag}, &output))
	require.Contains(t, output.String(), versionFlag)
}
