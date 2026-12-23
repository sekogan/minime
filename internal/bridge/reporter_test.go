package bridge

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const rebuiltHookInputsDir = "testdata/rebuilt"

type reportedLog struct {
	reporter *Reporter
	root     *Root
	path     string
}

func newReportedLog(t *testing.T) reportedLog {
	t.Helper()
	root, path := newBridgeDir(t)
	return reportedLog{reporter: NewReporter(path), root: root, path: path}
}

func readHookInput(t *testing.T, name string) []byte {
	t.Helper()
	input, err := os.ReadFile(filepath.Join(rebuiltHookInputsDir, name+".json"))
	require.NoError(t, err)
	return input
}

func hookField(t *testing.T, input []byte, field string) any {
	t.Helper()
	var fields map[string]any
	require.NoError(t, json.Unmarshal(input, &fields))
	return fields[field]
}

func (l reportedLog) report(t *testing.T, name string, minute int) {
	t.Helper()
	require.NoError(t, l.reporter.Report(bytes.NewReader(readHookInput(t, name)), at(minute)))
}

func (l reportedLog) rawLines(t *testing.T) []map[string]any {
	t.Helper()
	text, err := os.ReadFile(l.path)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var lines []map[string]any
	for rawLine := range strings.Lines(string(text)) {
		require.True(t, strings.HasSuffix(rawLine, "\n"))
		var fields map[string]any
		require.NoError(t, json.Unmarshal([]byte(rawLine), &fields))
		lines = append(lines, fields)
	}
	return lines
}

func (l reportedLog) events(t *testing.T) []model.SessionEvent {
	t.Helper()
	events, _, err := l.root.Events(testInstance, 0)
	require.NoError(t, err)
	return events
}

func (l reportedLog) onlyLine(t *testing.T, event string) (map[string]any, model.SessionEvent) {
	t.Helper()
	lines := l.rawLines(t)
	require.Len(t, lines, 1)
	require.Equal(t, event, lines[0]["event"])
	events := l.events(t)
	require.Len(t, events, 1)
	return lines[0], events[0]
}

func TestStartLineForEverySource(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"session-start-startup", "session-start-clear", "session-start-resume", "session-start-compact",
	} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		input := readHookInput(t, name)
		line, event := log.onlyLine(t, eventStart)
		require.Equal(t, hookField(t, input, "source"), line["source"], name)
		require.Equal(t, hookField(t, input, "session_id"), line["session"], name)
		require.NotContains(t, line, "name", name)
		started, ok := event.(model.SessionStartedEvent)
		require.True(t, ok, name)
		require.Equal(t, at(1), started.Time, name)
	}
}

func TestHooksOfABranchReplaceTheSessionInTheModel(t *testing.T) {
	t.Parallel()
	const ticketID model.TicketID = "PROJ-1"
	oldID := model.SessionID(hookField(t, readHookInput(t, "session-end-resume"), "session_id").(string))
	branchID := model.SessionID(hookField(t, readHookInput(t, "session-start-fork"), "session_id").(string))
	m, err := model.New([]model.Ticket{{ID: ticketID}}, nil, nil)
	require.NoError(t, err)
	require.NoError(t, m.StartSession(oldID, "/work", ticketID, "", testInstance, at(0)))

	log := newReportedLog(t)
	log.report(t, "session-start-startup", 1)
	log.report(t, "session-end-resume", 2)
	log.report(t, "session-start-fork", 3)
	for _, event := range log.events(t) {
		require.NoError(t, m.Apply(testInstance, event))
	}

	branch, found := m.ForegroundSession(testInstance)
	require.True(t, found)
	require.Equal(t, branchID, branch.ID)
	require.Equal(t, ticketID, branch.TicketID)
	require.Equal(t, "build logs (Branch)", branch.Name)
	old, found := m.Session(oldID)
	require.True(t, found)
	require.Equal(t, model.StateStopped, old.State)
	require.Equal(t, ticketID, old.TicketID)
}

func TestStartLineCarriesTheSessionTitle(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "session-start-named", 1)
	line, _ := log.onlyLine(t, eventStart)
	require.Equal(t, hookField(t, readHookInput(t, "session-start-named"), "session_title"), line["name"])
}

func TestWorkingLineForEveryPrompt(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"user-prompt-submit-typed",
		"user-prompt-submit-task-notification",
		"user-prompt-submit-agent-message",
		"user-prompt-submit-wakeup",
	} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		prompt := hookField(t, readHookInput(t, name), "prompt").(string)
		line, _ := log.onlyLine(t, eventWorking)
		head, ok := line["prompt"].(string)
		require.True(t, ok, name)
		require.NotEmpty(t, head, name)
		require.True(t, strings.HasPrefix(prompt, head), "%s: %q is not the start of the prompt", name, head)
		require.NotContains(t, line, "name", name)
	}
}

func TestPromptHeadIsTheFirstLineCutShort(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "user-prompt-submit-long", 1)
	prompt := hookField(t, readHookInput(t, "user-prompt-submit-long"), "prompt").(string)
	_, event := log.onlyLine(t, eventWorking)
	head := event.(model.WorkStartedEvent).PromptHead
	require.NotContains(t, head, "\n")
	require.LessOrEqual(t, utf8.RuneCountInString(head), maxPromptHeadRunes)
	require.NotEmpty(t, head)
	firstLine := strings.TrimSpace(strings.Split(strings.TrimSpace(prompt), "\n")[0])
	require.Greater(t, utf8.RuneCountInString(firstLine), maxPromptHeadRunes)
	require.True(t, strings.HasPrefix(firstLine, head))
}

func TestPromptHeadCutsWholeCharacters(t *testing.T) {
	t.Parallel()
	head := promptHead(strings.Repeat("ё", maxPromptHeadRunes+5))
	require.True(t, utf8.ValidString(head))
	require.Equal(t, maxPromptHeadRunes, utf8.RuneCountInString(head))
}

func TestWorkingLineCarriesTheSessionTitle(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "user-prompt-submit-named", 1)
	line, _ := log.onlyLine(t, eventWorking)
	require.Equal(t, hookField(t, readHookInput(t, "user-prompt-submit-named"), "session_title"), line["name"])
}

func TestDialogLineNamesTheTool(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"permission-request-ask-user-question", "permission-request-exit-plan-mode", "permission-request-bash",
	} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		line, _ := log.onlyLine(t, eventDialog)
		require.Equal(t, hookField(t, readHookInput(t, name), "tool_name"), line["tool"], name)
	}
}

func TestToolHookRightAfterADialogOfItsAgentWritesDialogEnd(t *testing.T) {
	t.Parallel()
	for name, dialog := range map[string]string{
		"post-tool-use":                   "permission-request-bash",
		"post-tool-batch":                 "permission-request-bash",
		"post-tool-use-subagent":          "permission-request-bash-subagent",
		"post-tool-batch-subagent":        "permission-request-bash-subagent",
		"post-tool-batch-subagent-denied": "permission-request-bash-subagent",
	} {
		log := newReportedLog(t)
		log.report(t, dialog, 1)
		log.report(t, name, 2)
		lines := log.rawLines(t)
		require.Len(t, lines, 2, name)
		require.Equal(t, eventDialogEnd, lines[1]["event"], name)
		require.Equal(t, lines[0]["agent"], lines[1]["agent"], name)

		log.report(t, name, 3)
		require.Len(t, log.rawLines(t), 2, name)
	}
}

func TestToolHookWithoutADialogWritesNoLine(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"post-tool-use", "post-tool-batch"} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		require.Empty(t, log.rawLines(t), name)

		log.report(t, "user-prompt-submit-typed", 2)
		log.report(t, name, 3)
		require.Len(t, log.rawLines(t), 1, name)
	}
}

func TestDialogLineOfASubagentNamesTheAgent(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "permission-request-bash-subagent", 1)
	line, _ := log.onlyLine(t, eventDialog)
	require.Equal(t, hookField(t, readHookInput(t, "permission-request-bash-subagent"), "agent_id"), line["agent"])
}

func TestDialogLineOfTheMainAgentNamesNoAgent(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "permission-request-bash", 1)
	line, _ := log.onlyLine(t, eventDialog)
	require.NotContains(t, line, "agent")
}

func TestToolHookAfterTheDialogOfAnotherAgentWritesNoLine(t *testing.T) {
	t.Parallel()
	subagent, ok := hookField(t, readHookInput(t, "permission-request-bash-subagent"), "agent_id").(string)
	require.True(t, ok)
	for _, testCase := range []struct{ hook, dialogAgent string }{
		{hook: "post-tool-use", dialogAgent: subagent},
		{hook: "post-tool-batch", dialogAgent: subagent},
		{hook: "post-tool-use-subagent", dialogAgent: ""},
		{hook: "post-tool-batch-subagent", dialogAgent: ""},
		{hook: "post-tool-use-subagent", dialogAgent: "another-agent"},
		{hook: "post-tool-batch-subagent", dialogAgent: "another-agent"},
	} {
		session, ok := hookField(t, readHookInput(t, testCase.hook), "session_id").(string)
		require.True(t, ok, testCase.hook)
		log := newReportedLog(t)
		appendEvents(t, log.path, model.DialogOpenedEvent{
			EventHeader: model.EventHeader{Time: at(1), SessionID: model.SessionID(session)}, Tool: "Bash", AgentID: testCase.dialogAgent,
		})
		log.report(t, testCase.hook, 2)
		require.Len(t, log.rawLines(t), 1, testCase)
	}
}

func TestToolHookAfterTheDialogOfAnotherSessionWritesNoLine(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "session-start-clear", 1)
	appendEvents(t, log.path, model.DialogOpenedEvent{
		EventHeader: model.EventHeader{Time: at(2), SessionID: "another"}, Tool: "Bash",
	})
	log.report(t, "post-tool-use", 3)
	require.Len(t, log.rawLines(t), 2)
}

func TestToolHookFindsADialogAfterALongLine(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	appendEvents(t, log.path, model.TicketTiedEvent{
		EventHeader: header(1),
		Ticket:      model.Ticket{ID: "PROJ-1", Title: strings.Repeat("long title ", 2*lastLineReadSize)},
	})
	log.report(t, "permission-request-bash", 2)
	log.report(t, "post-tool-use", 3)
	events := log.events(t)
	require.Len(t, events, 3)
	require.IsType(t, model.DialogClosedEvent{}, events[2])
}

func TestReadLastLineSkipsALineWithoutNewline(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "permission-request-bash", 1)
	appendText(t, log.path, []byte(strings.Repeat("x", 3*lastLineReadSize)))
	last, err := readLastLine(log.path)
	require.NoError(t, err)
	event, err := decodeLine(last)
	require.NoError(t, err)
	require.IsType(t, model.DialogOpenedEvent{}, event)
}

func TestTurnEndLineForStopAndInterrupt(t *testing.T) {
	t.Parallel()
	for name, wantIsWaiting := range map[string]bool{
		"stop-plain":                  false,
		"stop-question":               false,
		"stop-background-shell":       true,
		"stop-background-subagent":    true,
		"stop-session-cron":           true,
		"stop-question-and-shell":     true,
		"interrupt-stop":              false,
		"interrupt-permission-denied": false,
	} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		line, event := log.onlyLine(t, eventTurnEnd)
		require.Contains(t, line, "message", name)
		require.Contains(t, line, "waiting", name)
		ended := event.(model.TurnEndedEvent)
		require.Equal(t, wantIsWaiting, ended.IsWaiting, name)
		message, _ := hookField(t, readHookInput(t, name), "last_assistant_message").(string)
		require.True(t, strings.HasSuffix(strings.TrimSpace(message), ended.ResponseTail), name)
		require.LessOrEqual(t, utf8.RuneCountInString(ended.ResponseTail), maxResponseTailRunes, name)
	}
}

func TestResponseTailOfALongResponseKeepsTheQuestionMark(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "stop-question", 1)
	message := hookField(t, readHookInput(t, "stop-question"), "last_assistant_message").(string)
	require.Greater(t, utf8.RuneCountInString(message), maxResponseTailRunes)
	require.False(t, strings.HasSuffix(message, "?"))
	_, event := log.onlyLine(t, eventTurnEnd)
	require.True(t, strings.HasSuffix(event.(model.TurnEndedEvent).ResponseTail, "?"))
}

func TestTurnEndWaitsWhenAnyTaskOrCronIsSet(t *testing.T) {
	t.Parallel()
	for lists, wantIsWaiting := range map[string]bool{
		`"background_tasks":[],"session_crons":[]`:                             false,
		`"background_tasks":[{"id":"m1","type":"monitor","status":"running"}]`: true,
		`"session_crons":[]`: false,
	} {
		input := `{"hook_event_name":"Stop","session_id":"s","last_assistant_message":"ok",` + lists + `}`
		log := newReportedLog(t)
		require.NoError(t, log.reporter.Report(strings.NewReader(input), at(1)), lists)
		_, event := log.onlyLine(t, eventTurnEnd)
		require.Equal(t, wantIsWaiting, event.(model.TurnEndedEvent).IsWaiting, lists)
	}
}

func TestEndLineForEveryReasonButClearAndResume(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"session-end-prompt-input-exit", "session-end-other"} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		line, _ := log.onlyLine(t, eventEnd)
		require.Equal(t, hookField(t, readHookInput(t, name), "session_id"), line["session"], name)
	}
	for _, name := range []string{"session-end-clear", "session-end-resume"} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		require.Empty(t, log.rawLines(t), name)
	}
}

func reportEndWithTranscript(t *testing.T, transcript string) (map[string]any, model.SessionEvent) {
	t.Helper()
	transcriptPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	require.NoError(t, os.WriteFile(transcriptPath, []byte(transcript), 0o600))
	return reportEndWithTranscriptPath(t, transcriptPath)
}

func reportEndWithTranscriptPath(t *testing.T, transcriptPath string) (map[string]any, model.SessionEvent) {
	t.Helper()
	var fields map[string]any
	require.NoError(t, json.Unmarshal(readHookInput(t, "session-end-other"), &fields))
	fields["transcript_path"] = transcriptPath
	input, err := json.Marshal(fields)
	require.NoError(t, err)
	log := newReportedLog(t)
	require.NoError(t, log.reporter.Report(bytes.NewReader(input), at(1)))
	return log.onlyLine(t, eventEnd)
}

func TestEndLineCarriesTheLastRenameOfTheTranscript(t *testing.T) {
	t.Parallel()
	line, event := reportEndWithTranscript(t, strings.Join([]string{
		`{"type":"custom-title","customTitle":"first name","sessionId":"2ab00538"}`,
		`{"type":"user","message":{"content":"the type is custom-title"}}`,
		`{"type":"custom-title","customTitle":"last name","sessionId":"2ab00538"}`,
		`{"type":"last-prompt"}`,
		"",
	}, "\n"))
	require.Equal(t, "last name", line["name"])
	ended, ok := event.(model.SessionEndedEvent)
	require.True(t, ok)
	require.Equal(t, "last name", ended.SessionName)
}

func TestEndLineCarriesARenameOverAGeneratedTitle(t *testing.T) {
	t.Parallel()
	line, _ := reportEndWithTranscript(t, strings.Join([]string{
		`{"type":"ai-title","aiTitle":"generated title","sessionId":"2ab00538"}`,
		`{"type":"custom-title","customTitle":"user name","sessionId":"2ab00538"}`,
		`{"type":"ai-title","aiTitle":"generated title","sessionId":"2ab00538"}`,
		"",
	}, "\n"))
	require.Equal(t, "user name", line["name"])
}

func TestEndLineCarriesTheLastGeneratedTitleWithoutARename(t *testing.T) {
	t.Parallel()
	line, _ := reportEndWithTranscript(t, strings.Join([]string{
		`{"type":"ai-title","aiTitle":"first title","sessionId":"2ab00538"}`,
		`{"type":"user","message":{"content":"the type is ai-title"}}`,
		`{"type":"ai-title","aiTitle":"last title","sessionId":"2ab00538"}`,
		"",
	}, "\n"))
	require.Equal(t, "last title", line["name"])
}

func TestEndLineHasNoNameWithoutAReadableTitle(t *testing.T) {
	t.Parallel()
	transcripts := map[string]string{
		"no rename":      `{"type":"user","message":{"content":"go on"}}` + "\n",
		"not JSON":       "custom-title\n",
		"empty":          "",
		"another format": `{"type":"custom-title","title":"moved"}` + "\n",
		"another title":  `{"type":"ai-title","title":"moved"}` + "\n",
	}
	for name, transcript := range transcripts {
		line, _ := reportEndWithTranscript(t, transcript)
		require.NotContains(t, line, "name", name)
	}
}

func TestEndLineSaysWhetherTheTranscriptIsMissing(t *testing.T) {
	t.Parallel()
	line, event := reportEndWithTranscript(t, "")
	require.NotContains(t, line, "no-transcript")
	require.False(t, event.(model.SessionEndedEvent).HasNoTranscript)

	for name, transcriptPath := range map[string]string{
		"missing file": filepath.Join(t.TempDir(), "transcript.jsonl"),
		"no path":      "",
	} {
		_, event := reportEndWithTranscriptPath(t, transcriptPath)
		require.Equal(t, transcriptPath != "", event.(model.SessionEndedEvent).HasNoTranscript, name)
	}
}

func TestEndLineIsWrittenWithoutATranscript(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "session-end-other", 1)
	line, _ := log.onlyLine(t, eventEnd)
	require.NotContains(t, line, "name")
}

func TestHookWithoutEventWritesNoLine(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pre-tool-use", "notification", "subagent-stop"} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		require.Empty(t, log.rawLines(t), name)
	}
}

func TestTieWritesTheTicketLine(t *testing.T) {
	t.Parallel()
	for _, priority := range append([]model.Priority{model.NoPriority}, model.Priorities...) {
		log := newReportedLog(t)
		ticket := model.Ticket{ID: "PROJ-1234", Title: "Login timeout on retry", Type: "Bug", Kind: model.TicketKindBug, Priority: priority}
		require.NoError(t, log.reporter.Tie(testSession, ticket, at(1)))
		line, event := log.onlyLine(t, eventTicket)
		require.Equal(t, string(ticket.ID), line["ticket"])
		require.Equal(t, ticket, event.(model.TicketTiedEvent).Ticket)
	}
}

func TestTicketLineWithoutAPriorityHasNoPriority(t *testing.T) {
	t.Parallel()
	decoded, err := decodeLine([]byte(`{"time":"2026-12-10T10:31:07Z","session":"s","event":"ticket","ticket":"PROJ-1","title":"t","type":"Bug"}`))
	require.NoError(t, err)
	require.Equal(t, model.NoPriority, decoded.(model.TicketTiedEvent).Ticket.Priority)
}

func TestUntieWritesTheUntieLine(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	require.NoError(t, log.reporter.Untie(testSession, at(1)))
	_, event := log.onlyLine(t, eventUntie)
	require.Equal(t, model.TicketUntiedEvent{EventHeader: header(1)}, event)
}

func TestSetPriorityWritesThePriorityLine(t *testing.T) {
	t.Parallel()
	for _, priority := range model.Priorities {
		log := newReportedLog(t)
		require.NoError(t, log.reporter.SetPriority(testSession, priority, at(1)))
		line, event := log.onlyLine(t, eventPriority)
		require.Equal(t, string(priority), line["priority"])
		require.Equal(t, model.PrioritySetEvent{EventHeader: header(1), Priority: priority}, event)
	}
}

func TestSetPriorityNeedsAPriority(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	require.ErrorIs(t, log.reporter.SetPriority(testSession, model.NoPriority, at(1)), model.ErrMissingInput)
	require.Empty(t, log.rawLines(t))
}

func TestPriorityLineWithoutAKnownPriorityIsABadLine(t *testing.T) {
	t.Parallel()
	for _, priority := range []string{``, `,"priority":"urgent"`} {
		log := newReportedLog(t)
		log.report(t, "session-start-startup", 1)
		file, err := os.OpenFile(log.path, os.O_WRONLY|os.O_APPEND, 0)
		require.NoError(t, err)
		_, err = file.WriteString(`{"time":"2026-12-10T10:31:07Z","session":"x","event":"priority"` + priority + "}\n")
		require.NoError(t, err)
		require.NoError(t, file.Close())
		_, err = log.reporter.CurrentSession()
		require.ErrorIs(t, err, errBadLine, "%q", priority)
	}
}

func TestCurrentSessionIsTheSessionOfTheLastStart(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "session-start-startup", 1)
	log.report(t, "user-prompt-submit-typed", 2)
	sessionID, err := log.reporter.CurrentSession()
	require.NoError(t, err)
	require.Equal(t, hookField(t, readHookInput(t, "session-start-startup"), "session_id"), string(sessionID))

	cleared := readHookInput(t, "session-start-clear")
	clearedSession := hookField(t, cleared, "session_id")
	require.NotEqual(t, string(sessionID), clearedSession)
	log.report(t, "session-start-clear", 3)
	log.report(t, "stop-plain", 4)
	sessionID, err = log.reporter.CurrentSession()
	require.NoError(t, err)
	require.Equal(t, clearedSession, string(sessionID))
}

func TestCurrentSessionIgnoresALineWithoutNewline(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "session-start-startup", 1)
	file, err := os.OpenFile(log.path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = file.WriteString(`{"time":"2026-12-10T10:31:07Z","session":"other","event":"start","source":"clear"}`)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	sessionID, err := log.reporter.CurrentSession()
	require.NoError(t, err)
	require.Equal(t, hookField(t, readHookInput(t, "session-start-startup"), "session_id"), string(sessionID))
}

func TestCurrentSessionFailsWithoutAStart(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	_, err := log.reporter.CurrentSession()
	require.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, os.WriteFile(log.path, nil, 0o600))
	_, err = log.reporter.CurrentSession()
	require.ErrorIs(t, err, errNoSession)

	require.NoError(t, log.reporter.Tie(testSession, model.Ticket{ID: "PROJ-1"}, at(1)))
	_, err = log.reporter.CurrentSession()
	require.ErrorIs(t, err, errNoSession)
}

func TestCurrentSessionFailsOnABadLine(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	require.NoError(t, os.WriteFile(log.path, []byte("not a line\n"), 0o600))
	_, err := log.reporter.CurrentSession()
	require.ErrorIs(t, err, errBadLine)
	require.ErrorContains(t, err, "not a line")

	_, err = NewReporter("").CurrentSession()
	require.ErrorIs(t, err, errMissingPath)
}

func TestTieNeedsATicket(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	require.ErrorIs(t, log.reporter.Tie(testSession, model.Ticket{}, at(1)), model.ErrMissingInput)
	require.Empty(t, log.rawLines(t))
}

func TestBadHookInputIsAnErrorAndWritesNothing(t *testing.T) {
	t.Parallel()
	for name, input := range map[string]string{
		"not JSON":                `SessionStart`,
		"no hook name":            `{"session_id":"s","source":"startup"}`,
		"no session":              `{"hook_event_name":"SessionStart","source":"startup"}`,
		"start without source":    `{"hook_event_name":"SessionStart","session_id":"s"}`,
		"prompt without prompt":   `{"hook_event_name":"UserPromptSubmit","session_id":"s"}`,
		"permission without tool": `{"hook_event_name":"PermissionRequest","session_id":"s"}`,
		"end without reason":      `{"hook_event_name":"SessionEnd","session_id":"s"}`,
	} {
		log := newReportedLog(t)
		err := log.reporter.Report(strings.NewReader(input), at(1))
		require.ErrorIs(t, err, errBadHookInput, name)
		require.Empty(t, log.rawLines(t), name)
	}
}

func TestReporterNeedsALogPath(t *testing.T) {
	t.Parallel()
	input := readHookInput(t, "session-start-startup")
	require.ErrorIs(t, NewReporter("").Report(bytes.NewReader(input), at(1)), errMissingPath)
	require.ErrorIs(t, NewReporter("").Tie(testSession, model.Ticket{ID: "PROJ-1"}, at(1)), errMissingPath)
	require.ErrorIs(t, NewReporter("").Untie(testSession, at(1)), errMissingPath)
}

func TestReporterNeedsTheBridgeDirectory(t *testing.T) {
	t.Parallel()
	reporter := NewReporter(filepath.Join(t.TempDir(), "missing", LogFileName))
	err := reporter.Report(bytes.NewReader(readHookInput(t, "session-start-startup")), at(1))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestConcurrentReportsLoseNoLine(t *testing.T) {
	t.Parallel()
	const writers = 16
	const linesPerWriter = 20
	log := newReportedLog(t)
	input := readHookInput(t, "user-prompt-submit-long")
	errs := make(chan error, writers*linesPerWriter)
	var group sync.WaitGroup
	for range writers {
		group.Go(func() {
			for range linesPerWriter {
				errs <- NewReporter(log.path).Report(bytes.NewReader(input), at(1))
			}
		})
	}
	group.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	events, next, err := log.root.Events(testInstance, 0)
	require.NoError(t, err)
	require.Len(t, events, writers*linesPerWriter)
	require.Equal(t, logSize(t, log.path), next)
}
