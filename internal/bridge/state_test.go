package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	capturedHookInputsDir = "testdata/captured"

	otherSession model.SessionID = "2ab00538-0000-4000-8000-000000000002"

	startHook     = `"hook_event_name":"SessionStart","source":"startup"`
	clearHook     = `"hook_event_name":"SessionStart","source":"clear"`
	compactHook   = `"hook_event_name":"SessionStart","source":"compact"`
	promptHook    = `"hook_event_name":"UserPromptSubmit","prompt":"go on"`
	interruptHook = `"hook_event_name":"Interrupt"`
)

func dialogHook(agentID string) string {
	return fmt.Sprintf(`"hook_event_name":"PermissionRequest","tool_name":"Bash","agent_id":%q`, agentID)
}

func batchHook(agentID string) string {
	return fmt.Sprintf(`"hook_event_name":"PostToolBatch","agent_id":%q`, agentID)
}

func stopHook(message string, runningAgentIDs ...string) string {
	tasks := []string{}
	for _, agentID := range runningAgentIDs {
		tasks = append(tasks, fmt.Sprintf(`{"id":%q,"type":"subagent"}`, agentID))
	}
	return stopHookWithTasks(message, strings.Join(tasks, ","))
}

func stopHookWithTasks(message, tasks string) string {
	return fmt.Sprintf(`"hook_event_name":"Stop","last_assistant_message":%q,"background_tasks":[%s]`, message, tasks)
}

func (l reportedLog) reportFields(t *testing.T, sessionID model.SessionID, fields string) {
	t.Helper()
	input := fmt.Sprintf(`{"session_id":%q,%s}`, sessionID, fields)
	require.NoError(t, NewReporter(l.path).Report(strings.NewReader(input), at(1)), fields)
}

func (l reportedLog) statePath() string {
	return filepath.Join(filepath.Dir(l.path), stateFileName)
}

func (l reportedLog) temporaryStatePath() string {
	return filepath.Join(filepath.Dir(l.path), temporaryStateFileName)
}

// lastHeader returns the header of the last line that has a state.
func (l reportedLog) lastHeader(t *testing.T) model.EventHeader {
	t.Helper()
	var last model.EventHeader
	for _, event := range l.events(t) {
		var header model.EventHeader
		switch typed := event.(type) {
		case model.SessionStartedEvent:
			header = typed.EventHeader
		case model.PromptSubmittedEvent:
			header = typed.EventHeader
		case model.StateChangedEvent:
			header = typed.EventHeader
		case model.TurnEndedEvent:
			header = typed.EventHeader
		}
		if header.State != "" {
			last = header
		}
	}
	return last
}

// step is one hook and the state of the session after it.
type step struct {
	fields   string
	want     model.SessionState
	isInTurn bool
}

func requireSteps(t *testing.T, log reportedLog, steps []step) {
	t.Helper()
	for i, step := range steps {
		log.reportFields(t, testSession, step.fields)
		last := log.lastHeader(t)
		require.Equal(t, step.want, last.State, "step %d: %s", i, step.fields)
		require.Equal(t, step.isInTurn, last.IsInTurn, "step %d: %s", i, step.fields)
	}
}

func TestSessionAsksWhileAnyAgentHasAnOpenDialog(t *testing.T) {
	t.Parallel()
	const (
		asking, working = model.StateAsking, model.StateWorking
		ready, waiting  = model.StateReady, model.StateWaiting
	)
	for name, steps := range map[string][]step{
		"answer to the main agent": {
			{promptHook, working, true}, {dialogHook(mainAgentID), asking, true}, {batchHook(mainAgentID), working, true},
		},
		"no or Escape to the main agent": {
			{promptHook, working, true}, {dialogHook(mainAgentID), asking, true}, {interruptHook, ready, false},
		},
		"prompt after a dialog of the main agent": {
			{promptHook, working, true}, {dialogHook(mainAgentID), asking, true}, {promptHook, working, true},
		},
		"interrupt keeps the dialog of a subagent": {
			{promptHook, working, true}, {dialogHook("a"), asking, true}, {dialogHook(mainAgentID), asking, true},
			{interruptHook, asking, false}, {batchHook("a"), ready, false},
		},
		"turns of the main agent under a dialog": {
			{promptHook, working, true}, {stopHook("Started.", "a", "b"), waiting, false}, {dialogHook("a"), asking, false},
			{promptHook, asking, true}, {stopHook("Noted.", "a"), asking, false}, {batchHook("a"), waiting, false},
		},
		"answer during a turn of the main agent": {
			{promptHook, working, true}, {stopHook("Started.", "a"), waiting, false}, {dialogHook("a"), asking, false},
			{promptHook, asking, true}, {batchHook("a"), working, true},
		},
		"two subagents": {
			{stopHook("Started.", "a", "b"), waiting, false}, {dialogHook("a"), asking, false}, {dialogHook("b"), asking, false},
			{batchHook("a"), asking, false}, {batchHook("b"), waiting, false},
		},
		"two dialogs of one agent end at once": {
			{promptHook, working, true}, {dialogHook("a"), asking, true}, {dialogHook("a"), asking, true}, {batchHook("a"), working, true},
		},
		"batch of an agent without a dialog": {
			{promptHook, working, true}, {dialogHook("a"), asking, true}, {batchHook("b"), asking, true}, {batchHook(mainAgentID), asking, true},
		},
		"single tool under a dialog of its agent": {
			{promptHook, working, true}, {dialogHook("a"), asking, true}, {`"hook_event_name":"PostToolUse","agent_id":"a"`, asking, true},
		},
		"stopped subagent": {
			{promptHook, working, true}, {dialogHook("a"), asking, true}, {dialogHook("b"), asking, true},
			{stopHook("Stopped a.", "b"), asking, false}, {promptHook, asking, true}, {stopHook("Stopped b."), ready, false},
		},
		"question under a dialog": {
			{promptHook, working, true}, {dialogHook("a"), asking, true}, {stopHook("Shall I go on?", "a"), asking, false}, {batchHook("a"), asking, false},
			{promptHook, working, true},
		},
		"compaction during a dialog": {
			{promptHook, working, true}, {dialogHook("a"), asking, true}, {compactHook, asking, true}, {batchHook("a"), working, true}, {compactHook, working, true},
		},
		"start during a dialog": {
			{promptHook, working, true}, {dialogHook("a"), asking, true}, {`"hook_event_name":"SessionStart","source":"resume"`, ready, false},
			{promptHook, working, true},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			log := newReportedLog(t)
			requireSteps(t, log, append([]step{{startHook, ready, false}}, steps...))
		})
	}
}

func TestTurnEndDropsAStoppedSubagentOnlyIfAllTasksAreKnown(t *testing.T) {
	t.Parallel()
	const shell = `{"id":"b1","type":"shell","status":"running"}`
	for tasks, want := range map[string]model.SessionState{
		``:                                       model.StateReady,
		shell:                                    model.StateWaiting,
		shell + `,{"id":"m1","type":"monitor"}`:  model.StateWaiting,
		`{"id":"b","type":"subagent"}`:           model.StateWaiting,
		`{"id":"a","type":"subagent"},` + shell:  model.StateAsking,
		`{"id":"w1","type":"workflow"}`:          model.StateAsking,
		shell + `,{"id":"t1","type":"teammate"}`: model.StateAsking,
		`{"type":"subagent"}`:                    model.StateAsking,
		`"b"`:                                    model.StateAsking,
		`{"id":"b","type":"subagent"},{"id":"other"}`: model.StateAsking,
	} {
		log := newReportedLog(t)
		log.reportFields(t, testSession, promptHook)
		log.reportFields(t, testSession, dialogHook("a"))
		log.reportFields(t, testSession, stopHookWithTasks("Done.", tasks))
		require.Equal(t, want, log.lastHeader(t).State, "%s", tasks)
	}
	log := newReportedLog(t)
	log.reportFields(t, testSession, dialogHook("a"))
	log.reportFields(t, testSession, `"hook_event_name":"Stop","last_assistant_message":"Done."`)
	require.Equal(t, model.StateAsking, log.lastHeader(t).State, "no list")
}

func TestStateAtTheEndOfATurnFollowsThePrecedence(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		message   string
		isWaiting bool
		want      model.SessionState
	}{
		"question":                         {"Shall I go on?", false, model.StateAsking},
		"question with space after it":     {"Shall I go on?\n", false, model.StateAsking},
		"question while the agent waits":   {"Shall I go on?", true, model.StateAsking},
		"agent waits":                      {"Started.", true, model.StateWaiting},
		"no question and nothing to wake":  {"Done.", false, model.StateReady},
		"question mark inside the message": {"Why? Because.", false, model.StateReady},
		"empty message":                    {"", false, model.StateReady},
	} {
		require.Equal(t, test.want, stateAtEndOfTurn(test.message, test.isWaiting), name)
	}
}

func TestHookWritesNoLineIfTheHostSeesNoChange(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.reportFields(t, testSession, batchHook(mainAgentID))
	require.Empty(t, log.rawLines(t))
	log.reportFields(t, testSession, promptHook)
	log.reportFields(t, testSession, batchHook(mainAgentID))
	require.Len(t, log.rawLines(t), 1)
	log.reportFields(t, testSession, dialogHook("a"))
	line := log.rawLines(t)[1]
	delete(line, "time")
	require.Equal(t, map[string]any{"session": string(testSession), "event": "state", "state": "asking", "in-turn": true}, line)
	log.reportFields(t, testSession, dialogHook("b"))
	log.reportFields(t, testSession, batchHook("a"))
	require.Len(t, log.rawLines(t), 2)
	log.reportFields(t, testSession, batchHook("b"))
	require.Len(t, log.rawLines(t), 3)
}

func TestLineOfACommandHasNoStateAndKeepsTheDialog(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1", Title: "dialog", Type: "Bug", Kind: model.TicketKindBug, CreatedAt: at(0), UpdatedAt: at(1)}
	for name, run := range map[string]func(*Reporter) error{
		"priority": func(r *Reporter) error { return r.SetPriority(testSession, model.PriorityMinor, at(2)) },
		"link":     func(r *Reporter) error { return r.LinkTicket(testSession, ticket.ID, at(2)) },
		"go to":    func(r *Reporter) error { return r.GoToSession(testSession, ticket.ID, at(2)) },
		"unlink":   func(r *Reporter) error { return r.UnlinkTicket(testSession, at(2)) },
		"sync":     func(r *Reporter) error { return r.SyncTicket(testSession, ticket, at(2)) },
	} {
		for _, agentID := range []string{mainAgentID, "a"} {
			log := newReportedLog(t)
			log.reportFields(t, testSession, promptHook)
			log.reportFields(t, testSession, dialogHook(agentID))
			before, err := os.ReadFile(log.statePath())
			require.NoError(t, err)
			require.NoError(t, run(log.reporter), name)
			after, err := os.ReadFile(log.statePath())
			require.NoError(t, err)
			require.Equal(t, before, after, name)
			line := log.rawLines(t)[2]
			require.NotContains(t, line, "state", name)
			require.NotContains(t, line, "in-turn", name)
			log.reportFields(t, testSession, batchHook(agentID))
			require.Equal(t, model.StateWorking, log.lastHeader(t).State, name)
		}
	}
}

func TestSubagentThatRunsOverAClearAsksInTheNewSession(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.reportFields(t, otherSession, promptHook)
	log.reportFields(t, otherSession, stopHook("Started.", "a"))
	log.reportFields(t, otherSession, `"hook_event_name":"SessionEnd","reason":"clear"`)
	requireSteps(t, log, []step{
		{clearHook, model.StateReady, false},
		{dialogHook("a"), model.StateAsking, false},
		{promptHook, model.StateAsking, true},
		{stopHook("Hi.", "a"), model.StateAsking, false},
		{batchHook("a"), model.StateWaiting, false},
	})
}

func TestOpenDialogOfARunningSubagentStaysOverASwitch(t *testing.T) {
	t.Parallel()
	const ready, asking = model.StateReady, model.StateAsking
	for name, test := range map[string]struct {
		before []string
		want   model.SessionState
	}{
		"running subagent":               {[]string{dialogHook("a"), stopHook("Started.", "a")}, asking},
		"question":                       {[]string{dialogHook("a"), stopHook("Go on?", "a")}, asking},
		"stopped subagent":               {[]string{dialogHook("a"), stopHook("Started.", "b")}, ready},
		"question and no subagent":       {[]string{dialogHook("a"), stopHook("Go on?")}, ready},
		"interrupt that ends a subagent": {[]string{dialogHook("a"), dialogHook(mainAgentID), interruptHook}, ready},
		"no turn end":                    {[]string{dialogHook("a")}, ready},
	} {
		for _, source := range []string{"clear", "resume", "fork"} {
			t.Run(name+", "+source, func(t *testing.T) {
				t.Parallel()
				log := newReportedLog(t)
				log.reportFields(t, otherSession, promptHook)
				for _, fields := range test.before {
					log.reportFields(t, otherSession, fields)
				}
				requireSteps(t, log, []step{{`"hook_event_name":"SessionStart","source":"` + source + `"`, test.want, false}})
				log.reportFields(t, testSession, batchHook("a"))
				require.Equal(t, ready, log.lastHeader(t).State)
			})
		}
	}
}

func TestLateHookOfAnotherSessionKeepsTheStateOfThePresentOne(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]struct {
		fields    string
		wantState model.SessionState
	}{
		"turn end":   {stopHook("Done."), model.StateReady},
		"interrupt":  {interruptHook, model.StateReady},
		"dialog":     {dialogHook("b"), model.StateAsking},
		"tool batch": {fields: batchHook("a")},
		"compaction": {compactHook, model.StateWorking},
		"end":        {fields: `"hook_event_name":"SessionEnd","reason":"other"`},
	} {
		log := newReportedLog(t)
		log.reportFields(t, otherSession, promptHook)
		log.reportFields(t, testSession, clearHook)
		log.reportFields(t, testSession, dialogHook("a"))
		log.reportFields(t, otherSession, late.fields)
		if late.wantState != "" {
			last := log.lastHeader(t)
			require.Equal(t, otherSession, last.SessionID, name)
			require.Equal(t, late.wantState, last.State, name)
		}
		log.reportFields(t, testSession, batchHook("a"))
		last := log.lastHeader(t)
		require.Equal(t, testSession, last.SessionID, name)
		require.Equal(t, model.StateReady, last.State, name)
	}
}

func TestDamagedPrivateFileIsRepairedByLaterHooks(t *testing.T) {
	t.Parallel()
	write := func(text string) func(*testing.T, reportedLog) {
		return func(t *testing.T, log reportedLog) {
			t.Helper()
			require.NoError(t, os.WriteFile(log.statePath(), []byte(text), 0o600))
		}
	}
	for name, damage := range map[string]func(*testing.T, reportedLog){
		"missing": func(t *testing.T, log reportedLog) {
			t.Helper()
			require.NoError(t, os.Remove(log.statePath()))
		},
		"truncated": func(t *testing.T, log reportedLog) {
			t.Helper()
			require.NoError(t, os.Truncate(log.statePath(), 20))
		},
		"empty":            write(""),
		"garbage":          write("\x00\xff{{"),
		"another type":     write(`["working"]`),
		"null":             write("null"),
		"no session":       write(`{"main-agent":"ready","dialogs":["z"]}`),
		"impossible state": write(`{"session":"` + string(testSession) + `","main-agent":"stopped","dialogs":[]}`),
		"stale agent":      write(`{"session":"` + string(testSession) + `","main-agent":"ready","dialogs":["a","z"]}`),
		"another session":  write(`{"session":"` + string(otherSession) + `","main-agent":"ready","dialogs":["z"]}`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, next := range []string{promptHook, batchHook("a"), batchHook(mainAgentID), dialogHook("b"), stopHook("Done.", "a"), compactHook} {
				log := newReportedLog(t)
				log.reportFields(t, testSession, promptHook)
				log.reportFields(t, testSession, stopHook("Started.", "a"))
				log.reportFields(t, testSession, dialogHook("a"))
				damage(t, log)
				log.reportFields(t, testSession, next)
				log.reportFields(t, testSession, promptHook)
				require.Equal(t, eventPrompt, log.rawLines(t)[len(log.rawLines(t))-1]["event"], next)
				requireSteps(t, log, []step{
					{stopHook("Done."), model.StateReady, false},
					{promptHook, model.StateWorking, true},
					{dialogHook("c"), model.StateAsking, true},
					{batchHook("c"), model.StateWorking, true},
				})
			}
		})
	}
}

func TestHookWritesItsLineIfThePrivateFileCannotBeWritten(t *testing.T) {
	t.Parallel()
	for name, obstruct := range map[string]func(*testing.T, reportedLog){
		"file is a directory": func(t *testing.T, log reportedLog) {
			t.Helper()
			require.NoError(t, os.Mkdir(log.statePath(), 0o700))
		},
		"new file is a directory": func(t *testing.T, log reportedLog) {
			t.Helper()
			require.NoError(t, os.Mkdir(log.temporaryStatePath(), 0o700))
		},
		"read-only directory": func(t *testing.T, log reportedLog) {
			t.Helper()
			appendText(t, log.path, nil)
			require.NoError(t, os.Chmod(filepath.Dir(log.path), 0o500))
			t.Cleanup(func() { require.NoError(t, os.Chmod(filepath.Dir(log.path), 0o700)) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			log := newReportedLog(t)
			obstruct(t, log)
			requireSteps(t, log, []step{
				{startHook, model.StateReady, false},
				{promptHook, model.StateWorking, true},
				{dialogHook("a"), model.StateAsking, true},
				{stopHook("Done."), model.StateReady, false},
			})
			require.Len(t, log.rawLines(t), 4)
		})
	}
}

func TestLineAfterAKillBetweenTheTwoWritesHasTheRightState(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.reportFields(t, testSession, stopHook("Started.", "a", "b"))
	size := logSize(t, log.path)
	log.reportFields(t, testSession, dialogHook("a"))
	require.NoError(t, os.Truncate(log.path, int64(size)))
	require.Equal(t, model.StateWaiting, log.lastHeader(t).State)
	log.reportFields(t, testSession, promptHook)
	require.Equal(t, model.StateAsking, log.lastHeader(t).State)

	size = logSize(t, log.path)
	log.reportFields(t, testSession, batchHook("a"))
	require.NoError(t, os.Truncate(log.path, int64(size)))
	log.reportFields(t, testSession, stopHook("Noted.", "a", "b"))
	require.Equal(t, model.StateWaiting, log.lastHeader(t).State)
}

func TestHooksThatRunAtOnceLoseNoDialog(t *testing.T) {
	t.Parallel()
	const agents = 16
	log := newReportedLog(t)
	log.reportFields(t, testSession, promptHook)
	reportAll := func(hookOf func(string) string) {
		t.Helper()
		errs := make([]error, 2*agents)
		var group sync.WaitGroup
		for i := range agents {
			group.Go(func() {
				input := fmt.Sprintf(`{"session_id":%q,%s}`, testSession, hookOf(fmt.Sprint("agent-", i)))
				errs[2*i] = NewReporter(log.path).Report(strings.NewReader(input), at(2))
			})
			group.Go(func() { errs[2*i+1] = NewReporter(log.path).SetPriority(testSession, model.PriorityMinor, at(2)) })
		}
		group.Wait()
		for _, err := range errs {
			require.NoError(t, err)
		}
	}
	for range 10 {
		reportAll(dialogHook)
		require.Equal(t, model.StateAsking, log.lastHeader(t).State)
		require.Len(t, readReporterState(log.statePath()).DialogAgentIDs, agents)
		reportAll(batchHook)
		require.Equal(t, model.StateWorking, log.lastHeader(t).State)
	}
	require.Len(t, log.rawLines(t), 1+10*2*(1+agents), "only the first dialog and the last answer change the state")
}

// capturedStep is one hook and the state of the session after it.
type capturedStep struct {
	hook, agentID string
	state         model.SessionState
}

// replayCapture returns one step for each hook input of the named capture.
func replayCapture(t *testing.T, name string) []capturedStep {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(capturedHookInputsDir, name+".jsonl"))
	require.NoError(t, err)
	log := newReportedLog(t)
	firstInput, _, _ := bytes.Cut(text, []byte{lineSeparator})
	sessionID := model.SessionID(hookField(t, firstInput, "session_id").(string))
	session, instance, err := model.NewSession(sessionID, "/work", model.NoTicket, "", testInstance, at(0))
	require.NoError(t, err)
	var steps []capturedStep
	for input := range bytes.Lines(text) {
		require.NoError(t, log.reporter.Report(bytes.NewReader(input), at(len(steps))))
		events, badLines, next, err := readEvents(log.root, testInstance, instance.LogOffset)
		require.NoError(t, err)
		require.Empty(t, badLines)
		require.NoError(t, instance.AdvanceLog(next))
		for _, event := range events {
			changes, err := model.ApplyEvent(instance, []model.Session{session}, event, nil, nil, nil, at(59))
			require.NoError(t, err)
			session = changes.Sessions[0]
		}
		var hook struct {
			Name    string `json:"hook_event_name"`
			AgentID string `json:"agent_id"`
		}
		require.NoError(t, json.Unmarshal(input, &hook))
		steps = append(steps, capturedStep{hook: hook.Name, agentID: hook.AgentID, state: session.State})
	}
	return steps
}

func TestCapturedSessionAsksWhileADialogIsOpen(t *testing.T) {
	t.Parallel()
	const (
		firstAsking      = "af2fea967a192a3a1"
		secondAsking     = "aa6f0e7695aa23e24"
		notAsking        = "a4ccc3f44f9906f5d"
		stopped          = "acd876f2c34723e8a"
		stopHelper       = "a5b1189be3fce8c8b"
		besideMainDialog = "a9e68c274069089e6"
		workflowAgent    = "aa449c5ac56740d79"
		besideWorkflow   = "a7ebf9e6e0abbfb02"
		besideMonitor    = "a9510ad835db37561"
	)
	for name, want := range map[string][]capturedStep{
		"two-subagent-dialogs": {
			{hookSessionStart, "", model.StateReady},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookPostToolBatch, "", model.StateWorking},
			{hookPermissionRequest, firstAsking, model.StateAsking},
			{hookStop, "", model.StateAsking},
			{hookPermissionRequest, secondAsking, model.StateAsking},
			{hookPostToolBatch, notAsking, model.StateAsking},
			{hookUserPromptSubmit, "", model.StateAsking},
			{hookStop, "", model.StateAsking},
			{hookPostToolBatch, firstAsking, model.StateAsking},
			{hookUserPromptSubmit, "", model.StateAsking},
			{hookStop, "", model.StateAsking},
			{hookPostToolBatch, secondAsking, model.StateWaiting},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookStop, "", model.StateReady},
		},
		"stopped-subagent": {
			{hookSessionStart, "", model.StateReady},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookPostToolBatch, "", model.StateWorking},
			{hookPermissionRequest, stopped, model.StateAsking},
			{hookStop, "", model.StateAsking},
			{hookPostToolBatch, stopHelper, model.StateAsking},
			{hookUserPromptSubmit, "", model.StateAsking},
			{hookPostToolBatch, "", model.StateAsking},
			{hookPostToolBatch, "", model.StateAsking},
			{hookUserPromptSubmit, "", model.StateAsking},
			{hookStop, "", model.StateReady},
		},
		"denied-main-dialog": {
			{hookSessionStart, "", model.StateReady},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookPostToolBatch, "", model.StateWorking},
			{hookPermissionRequest, "", model.StateAsking},
			{hookPostToolBatch, besideMainDialog, model.StateAsking},
			{hookPermissionRequest, besideMainDialog, model.StateAsking},
			{hookInterrupt, "", model.StateAsking},
			{hookPostToolBatch, besideMainDialog, model.StateReady},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookStop, "", model.StateReady},
		},
		"monitor": {
			{hookSessionStart, "", model.StateReady},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookPostToolBatch, "", model.StateWorking},
			{hookPostToolBatch, "", model.StateWorking},
			{hookPermissionRequest, besideMonitor, model.StateAsking},
			{hookPostToolBatch, "", model.StateAsking},
			{hookStop, "", model.StateWaiting},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookStop, "", model.StateWaiting},
		},
		"workflow": {
			{hookSessionStart, "", model.StateReady},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookPermissionRequest, "", model.StateAsking},
			{hookPostToolBatch, "", model.StateWorking},
			{hookStop, "", model.StateWaiting},
			{hookPermissionRequest, workflowAgent, model.StateAsking},
			{hookPostToolBatch, besideWorkflow, model.StateAsking},
			{hookUserPromptSubmit, "", model.StateAsking},
			{hookStop, "", model.StateAsking},
			{hookPostToolBatch, workflowAgent, model.StateWaiting},
			{hookUserPromptSubmit, "", model.StateWorking},
			{hookStop, "", model.StateReady},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, want, replayCapture(t, name))
		})
	}
}
