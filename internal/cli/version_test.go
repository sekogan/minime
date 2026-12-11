package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVersionOptionPrintsTheVersion(t *testing.T) {
	t.Parallel()
	require.Regexp(t, `^\d+\.\d+\.\d+$`, version)
	var output bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{versionOption}, &output))
	require.Equal(t, "minime "+version+"\n", output.String())
}

func TestHelpNamesTheVersionOption(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{helpOption}, &output))
	require.Contains(t, output.String(), versionOption)
}
