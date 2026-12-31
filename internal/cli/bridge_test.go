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
	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/track"
)

func TestBridgeReportTakesNoArguments(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"bridge", "report", "/data/bridge"}, &bytes.Buffer{})
	require.ErrorIs(t, err, errWrongArgumentCount)
	require.ErrorContains(t, err, "bridge report")
}

func TestBridgeDirectoryIsAnAbsolutePathInTheEnvironment(t *testing.T) {
	t.Parallel()
	dir, err := readBridgeDir(lookupIn(map[string]string{launch.BridgeDirVariable: "/data/bridge"}))
	require.NoError(t, err)
	require.Equal(t, "/data/bridge", dir)
	for _, environment := range []map[string]string{nil, {launch.BridgeDirVariable: ""}} {
		_, err = readBridgeDir(lookupIn(environment))
		require.ErrorIs(t, err, errUnsetVariable)
		require.ErrorContains(t, err, launch.BridgeDirVariable)
	}
	for _, dir := range []string{"bridge", "./bridge"} {
		_, err = readBridgeDir(lookupIn(map[string]string{launch.BridgeDirVariable: dir}))
		require.ErrorIs(t, err, errRelativeDirectory, "%q", dir)
		require.ErrorContains(t, err, launch.BridgeDirVariable)
	}
}

func TestCommandsOfAnAgentWriteToTheBridgeDirectoryOfTheEnvironment(t *testing.T) {
	t.Parallel()
	programPath := buildProgram(t)
	for name, test := range map[string]struct {
		args  []string
		input string
	}{
		"bridge report":         {args: []string{"bridge", "report"}, input: `{"hook_event_name":"SessionStart","session_id":"2ab00538","source":"startup"}`},
		"session link-ticket":   {args: []string{"session", "link-ticket", "PROJ-1234"}},
		"session unlink-ticket": {args: []string{"session", "unlink-ticket"}},
		"session goto":          {args: []string{"session", "goto", "--ticket", "PROJ-1234"}},
		"session priority":      {args: []string{"session", "priority", "major"}},
		"session add":           {args: []string{"session", "add", "--directory", "/work", "--prompt", "do it"}},
		"ticket sync": {args: []string{
			"ticket", "sync", "PROJ-1234", "--title", "Fix timeout", "--type", "Bug", "--kind", "bug",
			"--created", "2026-01-31T09:18:00Z", "--updated", "2026-01-31T09:18:00Z",
		}},
	} {
		dir := t.TempDir()
		logPath := filepath.Join(dir, bridge.LogFileName)
		run := func(environment ...string) (string, error) {
			command := exec.CommandContext(t.Context(), programPath, test.args...)
			command.Env = append([]string{sessionIDVariable + "=2ab00538"}, environment...)
			command.Stdin = strings.NewReader(test.input)
			output, err := command.CombinedOutput()
			return string(output), err
		}
		output, err := run()
		require.Error(t, err, name)
		require.Contains(t, output, launch.BridgeDirVariable, name)
		require.NoFileExists(t, logPath, name)
		output, err = run(launch.BridgeDirVariable + "=" + dir)
		require.NoError(t, err, "%s: %s", name, output)
		require.FileExists(t, logPath, name)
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
	require.NoError(t, track.New(modelStore, root, windows, newSessionRequests(nil, defaultMaxPending), droppingNavigator{}, errorlog.New(modelStore), discardingSink{}).Refresh(ctx, start.Add(time.Hour)))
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
	tracker := track.New(modelStore, bridges, windows, newSessionRequests(nil, defaultMaxPending), droppingNavigator{}, errorlog.New(modelStore), discardingSink{})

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
		command := exec.CommandContext(context.Background(), programPath, "bridge", "report")
		command.Env = append(os.Environ(), launch.BridgeDirVariable+"="+dir)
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
