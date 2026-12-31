package bridge

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	testInstance model.InstanceID = "k3v9"
	testSession  model.SessionID  = "2ab00538-0000-4000-8000-000000000001"
)

func at(minute int) time.Time {
	return time.Date(2026, 12, 10, 10, minute, 7, 500, time.UTC)
}

func header(minute int) model.EventHeader {
	return model.EventHeader{Time: at(minute), SessionID: testSession}
}

func headerWithState(minute int, state model.SessionState, isInTurn bool) model.EventHeader {
	stated := header(minute)
	stated.State, stated.IsInTurn = state, isInTurn
	return stated
}

func oneEventOfEachType() []model.SessionEvent {
	return []model.SessionEvent{
		model.SessionStartedEvent{EventHeader: headerWithState(1, model.StateReady, false), Source: model.StartSourceStartup, SessionName: "build logs"},
		model.SessionStartedEvent{EventHeader: headerWithState(1, model.StateReady, false), Source: "compact"},
		model.SessionStartedEvent{EventHeader: headerWithState(1, model.StateReady, false), Source: model.StartSourceClear, Previous: model.PreviousSession{ID: "previous", Name: "build logs"}},
		model.SessionStartedEvent{EventHeader: headerWithState(1, model.StateReady, false), Source: model.StartSourceResume, Previous: model.PreviousSession{ID: "previous", HasNoTranscript: true}},
		model.PromptSubmittedEvent{EventHeader: headerWithState(2, model.StateWorking, true), SessionName: "build logs", PromptHead: "triage the build logs"},
		model.StateChangedEvent{EventHeader: headerWithState(3, model.StateAsking, true)},
		model.StateChangedEvent{EventHeader: headerWithState(3, model.StateAsking, false)},
		model.TurnEndedEvent{EventHeader: headerWithState(4, model.StateWaiting, false)},
		model.TurnEndedEvent{EventHeader: headerWithState(5, model.StateReady, false), TranscriptTail: []model.TranscriptMessage{
			{Role: model.MessageRoleUser, Text: "fix it\nnow"},
			{Role: model.MessageRoleAssistant, Text: "Done."},
		}},
		model.TicketLinkedEvent{EventHeader: header(6), TicketID: "group/project#5"},
		model.TicketSyncedEvent{EventHeader: header(6), Ticket: model.Ticket{ID: "any text", Title: "Fix timeout", Type: "Defect", Kind: model.TicketKindOther, CreatedAt: at(1), UpdatedAt: at(5)}},
		model.TicketSyncedEvent{EventHeader: header(6), Ticket: model.Ticket{ID: "PROJ-1234", Title: "Fix timeout", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityMinor, CreatedAt: at(1), UpdatedAt: at(5)}},
		model.SessionRequestedEvent{EventHeader: header(6), Request: model.SessionRequest{Key: "PROJ-1234 fix", WorkDir: "/work/a", InitialPrompt: "fix it\n\n\t# now", TicketID: "PROJ-1234"}},
		model.SessionRequestedEvent{EventHeader: header(6), Request: model.SessionRequest{Key: "logs", WorkDir: "/work/a", InitialPrompt: "read the logs"}},
		model.GoToSessionRequestedEvent{EventHeader: header(6), TicketID: "group/project#5"},
		model.TicketUnlinkedEvent{EventHeader: header(7)},
		model.SessionEndedEvent{EventHeader: header(8)},
		model.SessionEndedEvent{EventHeader: header(9), SessionName: "build logs", HasNoTranscript: true},
	}
}

func newBridgeDir(t *testing.T) (*Root, string) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, string(testInstance)), 0o755))
	return NewRoot(dir), filepath.Join(dir, string(testInstance), LogFileName)
}

func appendText(t *testing.T, path string, text []byte) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	require.NoError(t, err)
	_, err = file.Write(text)
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func appendEvents(t *testing.T, path string, events ...model.SessionEvent) {
	t.Helper()
	for _, event := range events {
		text, err := encodeLine(event)
		require.NoError(t, err)
		appendText(t, path, text)
	}
}

func logSize(t *testing.T, path string) model.LogOffset {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	return model.LogOffset(info.Size())
}

// readEvents returns the valid events and the errors of the other lines.
func readEvents(root *Root, instanceID model.InstanceID, from model.LogOffset) (events []model.SessionEvent, badLines []error, next model.LogOffset, err error) {
	lines, next, err := root.Lines(instanceID, from)
	for _, line := range lines {
		if line.Err != nil {
			badLines = append(badLines, line.Err)
		}
	}
	return model.ValidEvents(lines), badLines, next, err
}

func TestEveryEventTypeSurvivesItsLogLine(t *testing.T) {
	t.Parallel()
	for _, event := range oneEventOfEachType() {
		text, err := encodeLine(event)
		require.NoError(t, err)
		require.Equal(t, byte(lineSeparator), text[len(text)-1])
		require.Equal(t, 1, bytes.Count(text, []byte{lineSeparator}))
		decoded, err := decodeLine(text[:len(text)-1])
		require.NoError(t, err)
		require.Equal(t, event, decoded)
	}
}

func TestLineKeepsTheMomentOfTheEvent(t *testing.T) {
	t.Parallel()
	local := at(1).In(time.FixedZone("UTC+3", 3*60*60))
	text, err := encodeLine(model.SessionEndedEvent{EventHeader: model.EventHeader{Time: local, SessionID: testSession}})
	require.NoError(t, err)
	decoded, err := decodeLine(text[:len(text)-1])
	require.NoError(t, err)
	require.True(t, decoded.(model.SessionEndedEvent).Time.Equal(local))
}

func TestEventWithoutRequiredFieldGivesNoLine(t *testing.T) {
	t.Parallel()
	for name, event := range map[string]model.SessionEvent{
		"no time":                  model.SessionEndedEvent{EventHeader: model.EventHeader{SessionID: testSession}},
		"no session":               model.SessionEndedEvent{EventHeader: model.EventHeader{Time: at(1)}},
		"no source":                model.SessionStartedEvent{EventHeader: headerWithState(1, model.StateReady, false)},
		"start without a state":    model.SessionStartedEvent{EventHeader: header(1), Source: model.StartSourceStartup},
		"prompt without a state":   model.PromptSubmittedEvent{EventHeader: header(1)},
		"no state":                 model.StateChangedEvent{EventHeader: header(1)},
		"turn end without a state": model.TurnEndedEvent{EventHeader: header(1)},
		"no ticket":                model.TicketLinkedEvent{EventHeader: header(1)},
		"go to no ticket":          model.GoToSessionRequestedEvent{EventHeader: header(1)},
		"no kind":                  model.TicketSyncedEvent{EventHeader: header(1), Ticket: model.Ticket{ID: "PROJ-1", Title: "t", Type: "Bug", CreatedAt: at(1), UpdatedAt: at(1)}},
	} {
		_, err := encodeLine(event)
		require.ErrorIs(t, err, model.ErrMissingInput, name)
	}
}

func TestLineThatIsNotAValidEventIsAnError(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"empty":                 ``,
		"not JSON":              `start`,
		"two objects":           `{"time":"2026-12-10T10:31:07Z","session":"s","event":"end"}{}`,
		"no time":               `{"session":"s","event":"end"}`,
		"no session":            `{"time":"2026-12-10T10:31:07Z","event":"end"}`,
		"no event":              `{"time":"2026-12-10T10:31:07Z","session":"s"}`,
		"unknown event":         `{"time":"2026-12-10T10:31:07Z","session":"s","event":"pause"}`,
		"unknown field":         `{"time":"2026-12-10T10:31:07Z","session":"s","event":"end","color":"red"}`,
		"start, no source":      `{"time":"2026-12-10T10:31:07Z","session":"s","event":"start","state":"ready","in-turn":false}`,
		"start, no state":       `{"time":"2026-12-10T10:31:07Z","session":"s","event":"start","source":"startup"}`,
		"start, odd previous":   `{"time":"2026-12-10T10:31:07Z","session":"s","event":"start","state":"ready","in-turn":false,"source":"clear","previous":{"name":"x"}}`,
		"prompt, no state":      `{"time":"2026-12-10T10:31:07Z","session":"s","event":"prompt","prompt":"fix it"}`,
		"end, in-turn":          `{"time":"2026-12-10T10:31:07Z","session":"s","event":"end","in-turn":false}`,
		"state, no state":       `{"time":"2026-12-10T10:31:07Z","session":"s","event":"state"}`,
		"state, stopped":        `{"time":"2026-12-10T10:31:07Z","session":"s","event":"state","state":"stopped","in-turn":false}`,
		"prompt, pending":       `{"time":"2026-12-10T10:31:07Z","session":"s","event":"prompt","state":"pending","in-turn":false}`,
		"turn-end, unknown":     `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","state":"sleeping","in-turn":false}`,
		"turn-end, no in-turn":  `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","state":"ready"}`,
		"turn-end, no state":    `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","in-turn":true}`,
		"turn-end, odd in-turn": `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","state":"ready","in-turn":"yes"}`,
		"end, state":            `{"time":"2026-12-10T10:31:07Z","session":"s","event":"end","state":"ready","in-turn":false}`,
		"priority, state":       `{"time":"2026-12-10T10:31:07Z","session":"s","event":"priority","priority":"minor","state":"ready","in-turn":false}`,
		"link-ticket, state":    `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","ticket":"PROJ-1","state":"ready","in-turn":false}`,
		"goto, state":           `{"time":"2026-12-10T10:31:07Z","session":"s","event":"goto-session","ticket":"PROJ-1","state":"ready","in-turn":false}`,
		"goto, no ID":           `{"time":"2026-12-10T10:31:07Z","session":"s","event":"goto-session"}`,
		"goto, blank ID":        `{"time":"2026-12-10T10:31:07Z","session":"s","event":"goto-session","ticket":" "}`,
		"goto, invisible":       `{"time":"2026-12-10T10:31:07Z","session":"s","event":"goto-session","ticket":"PROJ\u200b-1"}`,
		"unlink-ticket, state":  `{"time":"2026-12-10T10:31:07Z","session":"s","event":"unlink-ticket","state":"ready","in-turn":false}`,
		"tail, odd role":        `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","state":"ready","in-turn":false,"transcript-tail":[{"role":"tool","text":"x"}]}`,
		"tail, odd field":       `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","state":"ready","in-turn":false,"transcript-tail":[{"role":"user","color":"red"}]}`,
		"link-ticket, no ID":    `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket"}`,
	} {
		_, err := decodeLine([]byte(text))
		require.ErrorIs(t, err, errBadLine, name)
	}
}

func TestSyncTicketLineWithoutARequiredFieldOrWithAnOddValueIsABadLine(t *testing.T) {
	t.Parallel()
	const text = `{"time":"2026-12-10T10:31:07Z","session":"s","event":"sync-ticket","ticket":"X 1","title":"t","type":"Bug","kind":"bug","created":"2026-12-01T00:00:00Z","updated":"2026-12-02T00:00:00Z"}`
	_, err := decodeLine([]byte(text))
	require.NoError(t, err)
	for _, change := range [][2]string{
		{`"ticket":"X 1",`, ``},
		{`"title":"t",`, ``},
		{`"type":"Bug",`, ``},
		{`"kind":"bug",`, ``},
		{`"kind":"bug"`, `"kind":""`},
		{`"kind":"bug"`, `"kind":"chore"`},
		{`"kind":"bug"`, `"kind":"bug","priority":"urgent"`},
		{`"created":"2026-12-01T00:00:00Z",`, ``},
		{`,"updated":"2026-12-02T00:00:00Z"`, ``},
		{`"2026-12-02T00:00:00Z"`, `"2026-12-02"`},
		{`"2026-12-02T00:00:00Z"`, `"2026-12-02T00:00:00"`},
		{`"2026-12-02T00:00:00Z"`, `"yesterday"`},
	} {
		require.Contains(t, text, change[0])
		_, err := decodeLine([]byte(strings.Replace(text, change[0], change[1], 1)))
		require.ErrorIs(t, err, errBadLine, "%q", change)
	}
}

func TestAddSessionLineWithoutARequiredFieldOrWithAnOddValueIsABadLine(t *testing.T) {
	t.Parallel()
	const text = `{"time":"2026-12-10T10:31:07Z","session":"s","event":"add-session","key":"k","directory":"/a","prompt":"p","ticket":" X 1 "}`
	event, err := decodeLine([]byte(text))
	require.NoError(t, err)
	require.Equal(t, model.SessionRequest{Key: "k", WorkDir: "/a", InitialPrompt: "p", TicketID: "X 1"}, event.(model.SessionRequestedEvent).Request)
	for _, change := range [][2]string{
		{`"key":"k",`, ``},
		{`"key":"k"`, `"key":"k\u0007"`},
		{`"key":"k"`, `"key":"` + strings.Repeat("k", model.MaxSessionKeyBytes+1) + `"`},
		{`"directory":"/a",`, ``},
		{`"directory":"/a"`, `"directory":"a"`},
		{`"prompt":"p",`, ``},
		{`"prompt":"p"`, `"prompt":"\u001b[31m"`},
		{`"prompt":"p"`, `"prompt":"` + strings.Repeat("p", model.MaxInitialPromptBytes+1) + `"`},
		{`" X 1 "`, `" "`},
		{`" X 1 "`, `"X\n1"`},
		{`"key":"k"`, `"key":"k","state":"ready","in-turn":false`},
	} {
		require.Contains(t, text, change[0])
		_, err := decodeLine([]byte(strings.Replace(text, change[0], change[1], 1)))
		require.ErrorIs(t, err, errBadLine, "%q", change)
	}
}

func TestTicketIDOfALineIsCheckedOnTheHost(t *testing.T) {
	t.Parallel()
	const link = `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","ticket":"ID"}`
	const sync = `{"time":"2026-12-10T10:31:07Z","session":"s","event":"sync-ticket","ticket":"ID","title":"t","type":"Bug","kind":"bug","created":"2026-12-01T00:00:00Z","updated":"2026-12-02T00:00:00Z"}`
	for _, text := range []string{link, sync} {
		root, path := newBridgeDir(t)
		for _, id := range []string{` `, `PROJ-1\nPROJ-2`, `PROJ-1\u001b[31m`, ` PROJ-1\t`} {
			appendText(t, path, []byte(strings.Replace(text, `"ID"`, `"`+id+`"`, 1)+"\n"))
		}
		events, badLines, next, err := readEvents(root, testInstance, 0)
		require.NoError(t, err)
		require.Equal(t, logSize(t, path), next)
		require.Len(t, badLines, 3)
		require.ErrorIs(t, badLines[0], model.ErrMissingInput)
		for _, badLine := range badLines {
			require.ErrorIs(t, badLine, errBadLine)
		}
		for _, badLine := range badLines[1:] {
			require.ErrorIs(t, badLine, model.ErrInvalidTicketID)
		}
		require.Len(t, events, 1, "a bad line does not hide the lines after it")
		switch event := events[0].(type) {
		case model.TicketLinkedEvent:
			require.Equal(t, model.TicketID("PROJ-1"), event.TicketID)
		case model.TicketSyncedEvent:
			require.Equal(t, model.TicketID("PROJ-1"), event.Ticket.ID)
		default:
			require.Fail(t, "unexpected event", "%T", event)
		}
	}
}

func TestEventsReturnsTheEventsFromTheOffsetAndTheNewOffset(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	events := oneEventOfEachType()
	appendEvents(t, path, events[:2]...)
	middle := logSize(t, path)
	appendEvents(t, path, events[2:]...)
	end := logSize(t, path)

	read, badLines, next, err := readEvents(root, testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, events, read)
	require.Equal(t, end, next)

	read, badLines, next, err = readEvents(root, testInstance, middle)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, events[2:], read)
	require.Equal(t, end, next)

	read, badLines, next, err = readEvents(root, testInstance, end)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Empty(t, read)
	require.Equal(t, end, next)
}

func TestEventsLeavesALineWithoutNewlineForLater(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	events := oneEventOfEachType()
	appendEvents(t, path, events[0])
	complete := logSize(t, path)
	text, err := encodeLine(events[1])
	require.NoError(t, err)
	appendText(t, path, text[:len(text)-1])

	read, badLines, next, err := readEvents(root, testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, events[:1], read)
	require.Equal(t, complete, next)

	appendText(t, path, text[len(text)-1:])
	read, badLines, next, err = readEvents(root, testInstance, next)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, events[1:2], read)
	require.Equal(t, logSize(t, path), next)
}

func TestLinesKeepTheirOrderAndTheirRawText(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	events := oneEventOfEachType()
	appendEvents(t, path, events[0])
	badTexts := []string{`{"time":"2026-12-10T10:31:07Z","session":"s","event":"pause"}`, "not JSON \xff", ``}
	for i, badText := range badTexts {
		appendText(t, path, []byte(badText+"\n"))
		appendEvents(t, path, events[i+1])
	}
	text, err := os.ReadFile(path)
	require.NoError(t, err)

	lines, next, err := root.Lines(testInstance, 0)
	require.NoError(t, err)
	require.Equal(t, logSize(t, path), next)
	require.Len(t, lines, 2*len(badTexts)+1)
	var rawTexts [][]byte
	for i, line := range lines {
		rawTexts = append(rawTexts, line.RawText)
		if i%2 == 0 {
			require.NoError(t, line.Err)
			require.Equal(t, events[i/2], line.Event)
			continue
		}
		require.ErrorIs(t, line.Err, errBadLine)
		require.Equal(t, badTexts[i/2], string(line.RawText))
	}
	require.Equal(t, string(text), string(bytes.Join(rawTexts, []byte("\n")))+"\n")
	require.Equal(t, events[:len(badTexts)+1], model.ValidEvents(lines))
}

func TestBadLineTellsWhatCouldBeRead(t *testing.T) {
	t.Parallel()
	bare := model.EventHeader{Time: time.Date(2026, 12, 10, 10, 31, 7, 0, time.UTC), SessionID: "s"}
	stated := bare
	stated.State = model.StateReady
	for name, test := range map[string]struct {
		fields string
		want   model.SessionEvent
		err    error
	}{
		"unknown field":   {`"event":"end","color":"red"`, model.UnreadableEvent{EventHeader: bare}, model.ErrDamagedLine},
		"wrong type":      {`"event":7`, model.UnreadableEvent{EventHeader: bare}, model.ErrDamagedLine},
		"no kind":         {`"ticket":"PROJ-1"`, model.UnreadableEvent{EventHeader: bare}, model.ErrIncompleteLine},
		"odd state":       {`"event":"goto-session","ticket":"PROJ-1","state":"ready","in-turn":false`, model.UnreadableEvent{EventHeader: bare}, model.ErrUnexpectedState},
		"no source":       {`"event":"start","state":"ready","in-turn":false`, model.SessionStartedEvent{EventHeader: stated}, model.ErrMissingInput},
		"no in-turn":      {`"event":"state","state":"ready"`, model.StateChangedEvent{EventHeader: stated}, model.ErrMissingInput},
		"link, bad ID":    {`"event":"link-ticket","ticket":"a\nb"`, model.TicketLinkedEvent{EventHeader: bare}, model.ErrInvalidTicketID},
		"goto, no ID":     {`"event":"goto-session"`, model.GoToSessionRequestedEvent{EventHeader: bare}, model.ErrMissingInput},
		"sync, no title":  {`"event":"sync-ticket","ticket":"PROJ-1"`, model.TicketSyncedEvent{EventHeader: bare, Ticket: model.Ticket{ID: "PROJ-1"}}, model.ErrMissingInput},
		"bad priority":    {`"event":"priority","priority":"urgent"`, model.PrioritySetEvent{EventHeader: bare, Priority: "urgent"}, model.ErrUnknownPriority},
		"add, bad ticket": {`"event":"add-session","key":"k","directory":"/a","prompt":"p","ticket":" "`, model.SessionRequestedEvent{EventHeader: bare, Request: model.SessionRequest{Key: "k", WorkDir: "/a", InitialPrompt: "p"}}, model.ErrMissingInput},
		"add, no prompt":  {`"event":"add-session","key":"k","directory":"/a"`, model.SessionRequestedEvent{EventHeader: bare, Request: model.SessionRequest{Key: "k", WorkDir: "/a"}}, model.ErrMissingInput},
	} {
		event, err := decodeLine([]byte(`{"time":"2026-12-10T10:31:07Z","session":"s",` + test.fields + `}`))
		require.ErrorIs(t, err, errBadLine, name)
		require.ErrorIs(t, err, test.err, name)
		require.Equal(t, test.want, event, name)
	}
	var unknown *model.UnknownEventError
	_, err := decodeLine([]byte(`{"time":"2026-12-10T10:31:07Z","session":"s","event":"pause","state":"ready"}`))
	require.ErrorAs(t, err, &unknown)
	require.Equal(t, "pause", unknown.Name)
}

func TestEventsRejectsAnOffsetOutsideTheLog(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	appendEvents(t, path, oneEventOfEachType()[0])
	for _, offset := range []model.LogOffset{-1, logSize(t, path) + 1} {
		_, _, _, err := readEvents(root, testInstance, offset)
		require.ErrorIs(t, err, errBadOffset, offset)
	}
}

func TestErrorOfATruncatedLogStaysTheSameWhileTheLogGrows(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	appendEvents(t, path, oneEventOfEachType()[0])
	const offset = model.LogOffset(1 << 20)
	_, _, _, before := readEvents(root, testInstance, offset)
	require.ErrorIs(t, before, errBadOffset)
	appendEvents(t, path, oneEventOfEachType()[0])
	_, _, _, after := readEvents(root, testInstance, offset)
	require.EqualError(t, after, before.Error())
}

func TestEventsFailsWithoutALog(t *testing.T) {
	t.Parallel()
	root, _ := newBridgeDir(t)
	_, _, _, err := readEvents(root, testInstance, 0)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestEventsRejectsAnInstanceThatIsNotADirectoryName(t *testing.T) {
	t.Parallel()
	root, _ := newBridgeDir(t)
	for _, instanceID := range []model.InstanceID{"", ".", "..", "a/b", "../k3v9"} {
		_, _, _, err := readEvents(root, instanceID, 0)
		require.ErrorIs(t, err, errBadInstance, instanceID)
	}
}

func TestEventsNeedsARoot(t *testing.T) {
	t.Parallel()
	_, _, _, err := readEvents(NewRoot(""), testInstance, 0)
	require.ErrorIs(t, err, errMissingPath)
}

func TestInstancesListsTheBridgeDirectories(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := NewRoot(dir)
	for _, name := range []string{"k3v9", "a1b2"} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o755))
	}
	instances, err := root.Instances()
	require.NoError(t, err)
	require.ElementsMatch(t, []model.InstanceID{"k3v9", "a1b2"}, instances)
}

func TestMissingRootHoldsNoInstance(t *testing.T) {
	t.Parallel()
	instances, err := NewRoot(filepath.Join(t.TempDir(), "bridges")).Instances()
	require.NoError(t, err)
	require.Empty(t, instances)
}

func TestFileInTheRootIsAnError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "stray"), nil, 0o644))
	_, err := NewRoot(dir).Instances()
	require.ErrorIs(t, err, errUnexpectedEntry)
	require.ErrorContains(t, err, "stray")
}

func TestRemoveBridgeRemovesTheDirectoryWithItsLog(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	appendEvents(t, path, oneEventOfEachType()...)
	require.NoError(t, root.RemoveBridge(testInstance))
	instances, err := root.Instances()
	require.NoError(t, err)
	require.Empty(t, instances)
	require.NoError(t, root.RemoveBridge(testInstance))
}

func TestRemoveBridgeRejectsAPathOutsideTheRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := NewRoot(filepath.Join(dir, "bridges"))
	for _, instanceID := range []model.InstanceID{"", ".", "..", "../bridges", "a/b"} {
		require.ErrorIs(t, root.RemoveBridge(instanceID), errBadInstance, "%q", instanceID)
	}
	_, err := os.Stat(dir)
	require.NoError(t, err)
}

func TestCreatedBridgeHasAnEmptyLogAndAMissingRootIsCreated(t *testing.T) {
	t.Parallel()
	root := NewRoot(filepath.Join(t.TempDir(), "data", "bridges"))
	dir, err := root.CreateBridge(testInstance)
	require.NoError(t, err)
	require.Equal(t, string(testInstance), filepath.Base(dir))

	instances, err := root.Instances()
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{testInstance}, instances)
	events, badLines, next, err := readEvents(root, testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Empty(t, events)
	require.Equal(t, model.LogOffset(0), next)

	appendEvents(t, filepath.Join(dir, LogFileName), oneEventOfEachType()...)
	events, badLines, _, err = readEvents(root, testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Len(t, events, len(oneEventOfEachType()))
}

func TestCreateBridgeKeepsAnExistingBridge(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	appendEvents(t, path, oneEventOfEachType()...)
	size := logSize(t, path)
	_, err := root.CreateBridge(testInstance)
	require.ErrorIs(t, err, fs.ErrExist)
	require.Equal(t, size, logSize(t, path))
}

func TestCreateBridgeRejectsAPathOutsideTheRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := NewRoot(filepath.Join(dir, "bridges"))
	for _, instanceID := range []model.InstanceID{"", ".", "..", "../bridges", "a/b"} {
		_, err := root.CreateBridge(instanceID)
		require.ErrorIs(t, err, errBadInstance, "%q", instanceID)
	}
	_, err := NewRoot("").CreateBridge(testInstance)
	require.ErrorIs(t, err, errMissingPath)
}

func TestInstancesNeedsARoot(t *testing.T) {
	t.Parallel()
	_, err := NewRoot("").Instances()
	require.ErrorIs(t, err, errMissingPath)
}
