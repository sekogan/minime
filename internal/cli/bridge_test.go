package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
)

func TestBridgeReportTakesExactlyOneDirectory(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"bridge", "report"},
		{"bridge", "report", "/minime", "Stop"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
		require.ErrorContains(t, err, "bridge report")
	}
}

func TestBridgeReportRejectsARelativeDirectory(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", "minime", "./minime"} {
		err := Run(context.Background(), []string{"bridge", "report", dir}, &bytes.Buffer{})
		require.ErrorIs(t, err, errRelativeDirectory, "%q", dir)
	}
}

func TestReportHookAppendsTheLineOfTheHookInput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	input := `{"hook_event_name":"SessionStart","session_id":"2ab00538","source":"startup"}`
	require.NoError(t, reportHook(dir, strings.NewReader(input), time.Now()))

	text, err := os.ReadFile(filepath.Join(dir, bridge.LogFileName))
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(text), "\n"))
	var line map[string]any
	require.NoError(t, json.Unmarshal(text, &line))
	require.Equal(t, "start", line["event"])
	require.Equal(t, "2ab00538", line["session"])
}

func TestBridgeReportPrintsNothing(t *testing.T) {
	t.Parallel()
	programPath := buildProgram(t)
	inputPaths, err := filepath.Glob(filepath.Join("..", "bridge", "testdata", "rebuilt", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, inputPaths)
	for _, inputPath := range inputPaths {
		t.Run(filepath.Base(inputPath), func(t *testing.T) {
			t.Parallel()
			stdout, err := reportHookInput(programPath, t.TempDir(), inputPath, "2ab00538")
			require.NoError(t, err)
			require.Empty(t, stdout)
		})
	}
}
