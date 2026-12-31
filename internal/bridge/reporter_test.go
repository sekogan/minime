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
	"time"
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
	events, badLines, _, err := readEvents(l.root, testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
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
	old, instance, err := model.NewSession(oldID, "/work", ticketID, "", testInstance, at(0))
	require.NoError(t, err)
	sessionByID := func(model.SessionID) (model.Session, error) { return model.Session{}, model.ErrNotFound }

	log := newReportedLog(t)
	log.report(t, "session-start-startup", 1)
	log.report(t, "session-end-resume", 2)
	log.report(t, "session-start-fork", 3)
	var changes model.SessionChanges
	for _, event := range log.events(t) {
		changes, err = model.ApplyEvent(instance, []model.Session{old}, event, sessionByID, nil, nil, at(3))
		require.NoError(t, err)
	}

	require.Len(t, changes.Sessions, 2)
	require.Len(t, changes.Instances, 1)
	branch, previous := changes.Sessions[0], changes.Sessions[1]
	require.Equal(t, branchID, branch.ID)
	require.Equal(t, branchID, changes.Instances[0].ForegroundSessionID)
	require.Equal(t, ticketID, branch.TicketID)
	require.Equal(t, "build logs (Branch)", branch.Name)
	require.Equal(t, oldID, previous.ID)
	require.Equal(t, model.StateStopped, previous.State)
	require.Equal(t, ticketID, previous.TicketID)
}

func TestStartLineCarriesTheSessionTitle(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "session-start-named", 1)
	line, _ := log.onlyLine(t, eventStart)
	require.Equal(t, hookField(t, readHookInput(t, "session-start-named"), "session_title"), line["name"])
}

func TestPromptLineForEveryPrompt(t *testing.T) {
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
		line, _ := log.onlyLine(t, eventPrompt)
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
	_, event := log.onlyLine(t, eventPrompt)
	head := event.(model.PromptSubmittedEvent).PromptHead
	require.NotContains(t, head, "\n")
	require.LessOrEqual(t, utf8.RuneCountInString(head), model.MaxPromptHeadRunes)
	require.NotEmpty(t, head)
	firstLine := strings.TrimSpace(strings.Split(strings.TrimSpace(prompt), "\n")[0])
	require.Greater(t, utf8.RuneCountInString(firstLine), model.MaxPromptHeadRunes)
	require.True(t, strings.HasPrefix(firstLine, head))
}

func TestPromptLineCarriesTheSessionTitle(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.report(t, "user-prompt-submit-named", 1)
	line, _ := log.onlyLine(t, eventPrompt)
	require.Equal(t, hookField(t, readHookInput(t, "user-prompt-submit-named"), "session_title"), line["name"])
}

func TestTurnEndLineForStopAndInterrupt(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]model.SessionState{
		"stop-plain":                  model.StateReady,
		"stop-question":               model.StateAsking,
		"stop-background-shell":       model.StateWaiting,
		"stop-background-subagent":    model.StateWaiting,
		"stop-session-cron":           model.StateWaiting,
		"stop-question-and-shell":     model.StateAsking,
		"interrupt-stop":              model.StateReady,
		"interrupt-permission-denied": model.StateReady,
	} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		line, event := log.onlyLine(t, eventTurnEnd)
		require.Equal(t, string(want), line["state"], name)
		require.Equal(t, false, line["in-turn"], name)
		message, _ := hookField(t, readHookInput(t, name), "last_assistant_message").(string)
		if message != "" {
			require.Equal(t, message, event.(model.TurnEndedEvent).TranscriptTail[0].Text, name)
		}
	}
}

func sessionEndHook(reason, transcriptPath string) string {
	return fmt.Sprintf(`"hook_event_name":"SessionEnd","reason":%q,"transcript_path":%q`, reason, transcriptPath)
}

func (l reportedLog) lastStart(t *testing.T) model.SessionStartedEvent {
	t.Helper()
	events := l.events(t)
	require.NotEmpty(t, events)
	started, ok := events[len(events)-1].(model.SessionStartedEvent)
	require.True(t, ok)
	return started
}

func TestStartLineDescribesTheSessionThatLeftTheWindow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	renamedPath := filepath.Join(dir, "renamed.jsonl")
	require.NoError(t, os.WriteFile(renamedPath, []byte(`{"type":"custom-title","customTitle":"design layout"}`+"\n"), 0o600))
	missingPath := filepath.Join(dir, "missing.jsonl")
	for _, reasons := range []struct{ end, source string }{{"clear", "clear"}, {"resume", "resume"}, {"resume", "fork"}} {
		for name, test := range map[string]struct {
			before         []string
			transcriptPath string
			want           model.PreviousSession
		}{
			"renamed after a turn": {[]string{startHook, promptHook, stopHook("Done.")}, renamedPath, model.PreviousSession{ID: otherSession, Name: "design layout"}},
			"empty":                {[]string{startHook}, missingPath, model.PreviousSession{ID: otherSession, HasNoTranscript: true}},
			"no private file":      {nil, renamedPath, model.PreviousSession{ID: otherSession, Name: "design layout"}},
		} {
			log := newReportedLog(t)
			for _, fields := range test.before {
				log.reportFields(t, otherSession, fields)
			}
			log.reportFields(t, otherSession, sessionEndHook(reasons.end, test.transcriptPath))
			log.reportFields(t, testSession, `"hook_event_name":"SessionStart","source":"`+reasons.source+`"`)
			require.Equal(t, test.want, log.lastStart(t).Previous, "%s, %s", name, reasons.source)
		}
	}
}

func TestStartLineHasNoPreviousSessionWithoutItsEnd(t *testing.T) {
	t.Parallel()
	missingPath := filepath.Join(t.TempDir(), "missing.jsonl")
	for name, before := range map[string][]string{
		"no end":              {startHook, promptHook},
		"prompt after an end": {startHook, sessionEndHook("resume", missingPath), promptHook},
		"start after an end":  {startHook, sessionEndHook("resume", missingPath), startHook},
	} {
		log := newReportedLog(t)
		for _, fields := range before {
			log.reportFields(t, otherSession, fields)
		}
		log.reportFields(t, testSession, clearHook)
		require.Empty(t, log.lastStart(t).Previous, name)
	}
}

func TestSessionThatReturnsToItsOwnWindowIsNotItsPreviousSession(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	log.reportFields(t, testSession, startHook)
	log.reportFields(t, testSession, sessionEndHook("resume", ""))
	log.reportFields(t, testSession, `"hook_event_name":"SessionStart","source":"resume"`)
	require.Empty(t, log.lastStart(t).Previous)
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
	for _, name := range []string{"pre-tool-use", "post-tool-use", "notification", "subagent-stop"} {
		log := newReportedLog(t)
		log.report(t, name, 1)
		require.Empty(t, log.rawLines(t), name)
	}
}

func TestLinkTicketWritesOnlyTheTicketID(t *testing.T) {
	t.Parallel()
	for _, ticketID := range []model.TicketID{"PROJ-1234", "group/project#5", "a b", `it's "x"`} {
		log := newReportedLog(t)
		require.NoError(t, log.reporter.LinkTicket(testSession, ticketID, at(1)))
		line, event := log.onlyLine(t, eventLinkTicket)
		delete(line, "time")
		require.Equal(t, map[string]any{"session": string(testSession), "event": "link-ticket", "ticket": string(ticketID)}, line)
		require.Equal(t, model.TicketLinkedEvent{EventHeader: header(1), TicketID: ticketID}, event)
	}
}

func TestGoToSessionWritesOnlyTheTicketID(t *testing.T) {
	t.Parallel()
	for _, ticketID := range []model.TicketID{"PROJ-1234", "group/project#5", `#(id) "x"`} {
		log := newReportedLog(t)
		require.NoError(t, log.reporter.GoToSession(testSession, ticketID, at(1)))
		line, event := log.onlyLine(t, eventGoToSession)
		delete(line, "time")
		require.Equal(t, map[string]any{"session": string(testSession), "event": "goto-session", "ticket": string(ticketID)}, line)
		require.Equal(t, model.GoToSessionRequestedEvent{EventHeader: header(1), TicketID: ticketID}, event)
	}
}

func TestSyncTicketKeepsEachPriority(t *testing.T) {
	t.Parallel()
	for _, priority := range append([]model.Priority{model.NoPriority}, model.Priorities...) {
		log := newReportedLog(t)
		ticket := model.Ticket{ID: "PROJ-1234", Title: "Login timeout on retry", Type: "Bug", Kind: model.TicketKindBug, Priority: priority, CreatedAt: at(0), UpdatedAt: at(1)}
		require.NoError(t, log.reporter.SyncTicket(testSession, ticket, at(1)))
		_, event := log.onlyLine(t, eventSyncTicket)
		require.Equal(t, ticket, event.(model.TicketSyncedEvent).Ticket)
	}
}

func TestSyncTicketWritesTheTimesInUTCAndRefusesAnIncompleteTicket(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	zone := time.FixedZone("", 60*60)
	ticket := model.Ticket{
		ID: "PROJ-1234", Title: "Login timeout on retry", Type: "Bug", Kind: model.TicketKindBug,
		CreatedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, zone), UpdatedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, zone),
	}
	require.NoError(t, log.reporter.SyncTicket(testSession, ticket, at(1)))
	line, _ := log.onlyLine(t, eventSyncTicket)
	require.Equal(t, "2026-12-01T08:00:00Z", line["created"])
	require.Equal(t, "2026-12-02T08:00:00Z", line["updated"])

	ticket.UpdatedAt = time.Time{}
	require.ErrorIs(t, log.reporter.SyncTicket(testSession, ticket, at(1)), model.ErrMissingInput)
	require.Len(t, log.rawLines(t), 1)
}

func TestAddSessionWritesTheRequestAndRefusesABadOne(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	request := model.SessionRequest{Key: "PROJ-1234 fix", WorkDir: "/work/a", InitialPrompt: "fix it\nnow", TicketID: "PROJ-1234"}
	require.NoError(t, log.reporter.AddSession(testSession, request, at(1)))
	_, event := log.onlyLine(t, eventAddSession)
	require.Equal(t, model.SessionRequestedEvent{EventHeader: header(1), Request: request}, event)

	request.WorkDir = "work"
	require.ErrorIs(t, log.reporter.AddSession(testSession, request, at(1)), model.ErrInvalidRequest)
	require.Len(t, log.rawLines(t), 1)
}

func TestUnlinkTicketWritesTheUnlinkTicketLine(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	require.NoError(t, log.reporter.UnlinkTicket(testSession, at(1)))
	_, event := log.onlyLine(t, eventUnlinkTicket)
	require.Equal(t, model.TicketUnlinkedEvent{EventHeader: header(1)}, event)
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
		_, badLines, _, err := readEvents(log.root, testInstance, 0)
		require.NoError(t, err)
		require.Len(t, badLines, 1, "%q", priority)
		require.ErrorIs(t, badLines[0], errBadLine, "%q", priority)
	}
}

func TestLinkTicketAndGoToSessionNeedATicket(t *testing.T) {
	t.Parallel()
	log := newReportedLog(t)
	require.ErrorIs(t, log.reporter.LinkTicket(testSession, model.NoTicket, at(1)), model.ErrMissingInput)
	require.ErrorIs(t, log.reporter.GoToSession(testSession, model.NoTicket, at(1)), model.ErrMissingInput)
	require.Empty(t, log.rawLines(t))
}

func TestBadHookInputIsAnErrorAndWritesNothing(t *testing.T) {
	t.Parallel()
	for name, input := range map[string]string{
		"not JSON":              `SessionStart`,
		"no hook name":          `{"session_id":"s","source":"startup"}`,
		"no session":            `{"hook_event_name":"SessionStart","source":"startup"}`,
		"start without source":  `{"hook_event_name":"SessionStart","session_id":"s"}`,
		"prompt without prompt": `{"hook_event_name":"UserPromptSubmit","session_id":"s"}`,
		"end without reason":    `{"hook_event_name":"SessionEnd","session_id":"s"}`,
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
	require.ErrorIs(t, NewReporter("").LinkTicket(testSession, "PROJ-1", at(1)), errMissingPath)
	require.ErrorIs(t, NewReporter("").UnlinkTicket(testSession, at(1)), errMissingPath)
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
	events, badLines, next, err := readEvents(log.root, testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Len(t, events, writers*linesPerWriter)
	require.Equal(t, logSize(t, log.path), next)
}
