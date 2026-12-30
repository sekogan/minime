package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/track"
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

func TestEndLineWithAStateDoesNotStopTheRefreshOfOtherInstances(t *testing.T) {
	t.Parallel()
	const badInstance, goodInstance = model.InstanceID("k3f9"), model.InstanceID("m2x7")
	ctx := context.Background()
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	modelStore, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	require.NoError(t, modelStore.AddInstance(ctx, model.Instance{ID: badInstance}))
	require.NoError(t, modelStore.AddSession(ctx, model.Session{ID: "stopped", State: model.StateStopped, StateSince: start}))
	session, instance, err := model.NewSession("other", "/work", model.NoTicket, "", goodInstance, start)
	require.NoError(t, err)
	require.NoError(t, modelStore.Update(ctx, func() error {
		return errors.Join(modelStore.AddInstance(ctx, instance), modelStore.AddSession(ctx, session))
	}))
	root := bridge.NewRoot(filepath.Join(dir, bridgesDirName))
	for instanceID, text := range map[model.InstanceID]string{
		badInstance:  `{"time":"2026-12-10T10:01:00Z","session":"stopped","event":"end","state":"ready","in-turn":false}`,
		goodInstance: `{"time":"2026-12-10T10:01:00Z","session":"other","event":"prompt","state":"working","in-turn":true}`,
	} {
		bridgeDir, err := root.CreateBridge(instanceID)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(bridgeDir, bridge.LogFileName), []byte(text+"\n"), 0o600))
	}
	windows := &fakeWindows{live: map[model.InstanceID]model.TicketID{badInstance: model.NoTicket, goodInstance: model.NoTicket}}
	require.NoError(t, track.New(modelStore, root, windows, newSessionRequests(nil, defaultMaxPending), droppingNavigator{}, discardingSink{}).Refresh(ctx, start.Add(time.Hour)))
	for id, want := range map[model.SessionID]model.SessionState{"stopped": model.StateStopped, "other": model.StateWorking} {
		stored, err := modelStore.SessionByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, want, stored.State, id)
	}
}

func TestClearKeepsTheLastNameAndDropsAnEmptySession(t *testing.T) {
	t.Parallel()
	const instanceID = model.InstanceID("k3f9")
	ctx := context.Background()
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	modelStore, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	session, instance, err := model.NewSession("renamed", "/work", model.NoTicket, "", instanceID, start)
	require.NoError(t, err)
	require.NoError(t, modelStore.Update(ctx, func() error {
		return errors.Join(modelStore.AddInstance(ctx, instance), modelStore.AddSession(ctx, session))
	}))
	bridges := bridge.NewRoot(t.TempDir())
	bridgeDir, err := bridges.CreateBridge(instanceID)
	require.NoError(t, err)
	transcriptPath := filepath.Join(dir, "renamed.jsonl")
	require.NoError(t, os.WriteFile(transcriptPath, []byte(`{"type":"custom-title","customTitle":"design layout"}`+"\n"), 0o600))
	windows := &fakeWindows{live: map[model.InstanceID]model.TicketID{instanceID: model.NoTicket}}
	tracker := track.New(modelStore, bridges, windows, newSessionRequests(nil, defaultMaxPending), droppingNavigator{}, discardingSink{})

	for i, hook := range []string{
		`{"hook_event_name":"SessionStart","session_id":"renamed","source":"startup"}`,
		`{"hook_event_name":"UserPromptSubmit","session_id":"renamed","prompt":"go on"}`,
		`{"hook_event_name":"SessionEnd","session_id":"renamed","reason":"clear","transcript_path":"` + transcriptPath + `"}`,
		`{"hook_event_name":"SessionStart","session_id":"empty","source":"clear"}`,
		`{"hook_event_name":"SessionEnd","session_id":"empty","reason":"clear","transcript_path":"` + filepath.Join(dir, "empty.jsonl") + `"}`,
		`{"hook_event_name":"SessionStart","session_id":"last","source":"clear"}`,
	} {
		now := start.Add(time.Duration(i+1) * time.Minute)
		require.NoError(t, reportHook(bridgeDir, strings.NewReader(hook), now))
		require.NoError(t, tracker.Refresh(ctx, now))
	}

	renamed, err := modelStore.SessionByID(ctx, "renamed")
	require.NoError(t, err)
	require.Equal(t, model.StateStopped, renamed.State)
	require.Equal(t, "design layout", renamed.Name)
	_, err = modelStore.SessionByID(ctx, "empty")
	require.ErrorIs(t, err, model.ErrNotFound)
	last, err := modelStore.ForegroundSession(ctx, instanceID)
	require.NoError(t, err)
	require.Equal(t, model.SessionID("last"), last.ID)
	require.Equal(t, "/work", last.WorkDir)
}

func TestHookProcessesThatRunAtOnceLoseNoDialog(t *testing.T) {
	t.Parallel()
	const agents = 12
	programPath := buildProgram(t)
	dir := t.TempDir()
	report := func(fields string) error {
		command := exec.CommandContext(context.Background(), programPath, "bridge", "report", dir)
		command.Stdin = strings.NewReader(`{"session_id":"2ab00538",` + fields + `}`)
		output, err := command.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %w: %s", fields, err, output)
		}
		return nil
	}
	require.NoError(t, report(`"hook_event_name":"UserPromptSubmit","prompt":"go on"`))
	for _, step := range []struct{ hook, want string }{{"PermissionRequest", "asking"}, {"PostToolBatch", "working"}} {
		errs := make([]error, agents)
		var group sync.WaitGroup
		for i := range agents {
			group.Go(func() { errs[i] = report(fmt.Sprintf(`"hook_event_name":%q,"agent_id":"agent-%d"`, step.hook, i)) })
		}
		group.Wait()
		for _, err := range errs {
			require.NoError(t, err)
		}
		text, err := os.ReadFile(filepath.Join(dir, bridge.LogFileName))
		require.NoError(t, err)
		lines := strings.Split(strings.TrimSpace(string(text)), "\n")
		var last map[string]any
		require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &last))
		require.Equal(t, step.want, last["state"])
	}
}
