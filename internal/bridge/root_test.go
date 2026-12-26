package bridge

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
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
		model.SessionStartedEvent{EventHeader: header(1), Source: model.StartSourceStartup, SessionName: "build logs"},
		model.SessionStartedEvent{EventHeader: headerWithState(1, model.StateReady, false), Source: "compact"},
		model.PromptSubmittedEvent{EventHeader: headerWithState(2, model.StateWorking, true), SessionName: "build logs", PromptHead: "triage the build logs"},
		model.StateChangedEvent{EventHeader: headerWithState(3, model.StateAsking, true)},
		model.StateChangedEvent{EventHeader: headerWithState(3, model.StateAsking, false)},
		model.TurnEndedEvent{EventHeader: headerWithState(4, model.StateWaiting, false)},
		model.TurnEndedEvent{EventHeader: headerWithState(5, model.StateReady, false), TranscriptTail: []model.TranscriptMessage{
			{Role: model.MessageRoleUser, Text: "fix it\nnow"},
			{Role: model.MessageRoleAssistant, Text: "Done."},
		}},
		model.TicketLinkedEvent{EventHeader: header(6), Ticket: model.Ticket{ID: "PROJ-1234", Title: "Fix timeout", Type: "Bug", Kind: model.TicketKindBug}},
		model.TicketLinkedEvent{EventHeader: header(6), Ticket: model.Ticket{ID: "PROJ-1234", Title: "Fix timeout", Type: "Bug", Kind: model.TicketKindBug, UpdatedAt: at(5)}},
		model.TicketSyncedEvent{EventHeader: header(6), Ticket: model.Ticket{ID: "any text", Title: "Fix timeout", Type: "Defect", Kind: model.TicketKindOther, CreatedAt: at(1), UpdatedAt: at(5)}},
		model.TicketSyncedEvent{EventHeader: header(6), Ticket: model.Ticket{ID: "PROJ-1234", Title: "Fix timeout", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityMinor, CreatedAt: at(1), UpdatedAt: at(5)}},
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
		"no time":    model.SessionEndedEvent{EventHeader: model.EventHeader{SessionID: testSession}},
		"no session": model.SessionEndedEvent{EventHeader: model.EventHeader{Time: at(1)}},
		"no source":  model.SessionStartedEvent{EventHeader: header(1)},
		"no state":   model.StateChangedEvent{EventHeader: header(1)},
		"no ticket":  model.TicketLinkedEvent{EventHeader: header(1)},
		"no kind":    model.TicketSyncedEvent{EventHeader: header(1), Ticket: model.Ticket{ID: "PROJ-1", Title: "t", Type: "Bug", CreatedAt: at(1), UpdatedAt: at(1)}},
	} {
		_, err := encodeLine(event)
		require.ErrorIs(t, err, model.ErrMissingInput, name)
	}
}

func TestLineThatIsNotAValidEventIsAnError(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"empty":                  ``,
		"not JSON":               `start`,
		"two objects":            `{"time":"2026-12-10T10:31:07Z","session":"s","event":"end"}{}`,
		"no time":                `{"session":"s","event":"end"}`,
		"no session":             `{"time":"2026-12-10T10:31:07Z","event":"end"}`,
		"no event":               `{"time":"2026-12-10T10:31:07Z","session":"s"}`,
		"unknown event":          `{"time":"2026-12-10T10:31:07Z","session":"s","event":"pause"}`,
		"unknown field":          `{"time":"2026-12-10T10:31:07Z","session":"s","event":"end","color":"red"}`,
		"start, no source":       `{"time":"2026-12-10T10:31:07Z","session":"s","event":"start"}`,
		"state, no state":        `{"time":"2026-12-10T10:31:07Z","session":"s","event":"state"}`,
		"state, stopped":         `{"time":"2026-12-10T10:31:07Z","session":"s","event":"state","state":"stopped","in-turn":false}`,
		"prompt, pending":        `{"time":"2026-12-10T10:31:07Z","session":"s","event":"prompt","state":"pending","in-turn":false}`,
		"turn-end, unknown":      `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","state":"sleeping","in-turn":false}`,
		"turn-end, no in-turn":   `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","state":"ready"}`,
		"turn-end, no state":     `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","in-turn":true}`,
		"turn-end, odd in-turn":  `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","state":"ready","in-turn":"yes"}`,
		"end, state":             `{"time":"2026-12-10T10:31:07Z","session":"s","event":"end","state":"ready","in-turn":false}`,
		"priority, state":        `{"time":"2026-12-10T10:31:07Z","session":"s","event":"priority","priority":"minor","state":"ready","in-turn":false}`,
		"link-ticket, state":     `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","ticket":"PROJ-1","state":"ready","in-turn":false}`,
		"unlink-ticket, state":   `{"time":"2026-12-10T10:31:07Z","session":"s","event":"unlink-ticket","state":"ready","in-turn":false}`,
		"old dialog":             `{"time":"2026-12-10T10:31:07Z","session":"s","event":"dialog","tool":"Bash"}`,
		"tail, odd role":         `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","transcript-tail":[{"role":"tool","text":"x"}]}`,
		"tail, odd field":        `{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","transcript-tail":[{"role":"user","color":"red"}]}`,
		"link-ticket, no ID":     `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","title":"t","type":"Bug"}`,
		"link-ticket, odd kind":  `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","ticket":"PROJ-1","kind":"chore"}`,
		"link-ticket, odd time":  `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","ticket":"PROJ-1","updated":"yesterday"}`,
		"link-ticket, no zone":   `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","ticket":"PROJ-1","updated":"2026-12-10T10:31:07"}`,
		"link-ticket, odd level": `{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","ticket":"PROJ-1","priority":"urgent"}`,
	} {
		_, err := decodeLine([]byte(text))
		require.ErrorIs(t, err, errBadLine, name)
	}
}

func TestOldTurnEndLineGivesItsTranscriptTailAndNoState(t *testing.T) {
	t.Parallel()
	for _, oldField := range []string{`"waiting":true`, `"waits-for":[{"type":"remote"},7,null]`} {
		decoded, err := decodeLine([]byte(`{"time":"2026-12-10T10:31:07Z","session":"s","event":"turn-end","message":"Go on?",` + oldField + `,"transcript-tail":[{"role":"assistant","text":"Go on?"}]}`))
		require.NoError(t, err, oldField)
		ended := decoded.(model.TurnEndedEvent)
		require.Empty(t, ended.State, oldField)
		require.Equal(t, []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Go on?"}}, ended.TranscriptTail, oldField)
	}
}

func TestOldEventNamesLinkAndUnlinkATicket(t *testing.T) {
	t.Parallel()
	linked, err := decodeLine([]byte(`{"time":"2026-12-10T10:31:07Z","session":"s","event":"ticket","ticket":"PROJ-1","title":"t","type":"Bug"}`))
	require.NoError(t, err)
	require.Equal(t, model.TicketID("PROJ-1"), linked.(model.TicketLinkedEvent).Ticket.ID)
	unlinked, err := decodeLine([]byte(`{"time":"2026-12-10T10:31:07Z","session":"s","event":"untie"}`))
	require.NoError(t, err)
	require.IsType(t, model.TicketUnlinkedEvent{}, unlinked)
}

func TestOldWorkingLineIsAPrompt(t *testing.T) {
	t.Parallel()
	prompt, err := decodeLine([]byte(`{"time":"2026-12-10T10:31:07Z","session":"s","event":"working","name":"a name","prompt":"fix it"}`))
	require.NoError(t, err)
	require.Equal(t, "fix it", prompt.(model.PromptSubmittedEvent).PromptHead)
	require.Equal(t, "a name", prompt.(model.PromptSubmittedEvent).SessionName)
}

func TestLinkTicketLineWithoutAKindGivesTheOtherKind(t *testing.T) {
	t.Parallel()
	decoded, err := decodeLine([]byte(`{"time":"2026-12-10T10:31:07Z","session":"s","event":"link-ticket","ticket":"PROJ-1","title":"t","type":"Bug"}`))
	require.NoError(t, err)
	require.Equal(t, model.TicketKindOther, decoded.(model.TicketLinkedEvent).Ticket.Kind)
}

func TestLinkTicketLineHasTheUpdateTimeInUTCOnlyIfItIsKnown(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1", Kind: model.TicketKindBug}
	text, err := encodeLine(model.TicketLinkedEvent{EventHeader: header(1), Ticket: ticket})
	require.NoError(t, err)
	require.NotContains(t, string(text), "updated")
	decoded, err := decodeLine(text)
	require.NoError(t, err)
	require.True(t, decoded.(model.TicketLinkedEvent).Ticket.UpdatedAt.IsZero())

	ticket.UpdatedAt = time.Date(2026, 12, 10, 12, 30, 0, 0, time.FixedZone("", 2*60*60))
	text, err = encodeLine(model.TicketLinkedEvent{EventHeader: header(1), Ticket: ticket})
	require.NoError(t, err)
	require.Contains(t, string(text), `"updated":"2026-12-10T10:30:00Z"`)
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
	} {
		require.Contains(t, text, change[0])
		_, err := decodeLine([]byte(strings.Replace(text, change[0], change[1], 1)))
		require.ErrorIs(t, err, errBadLine, "%q", change)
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

	read, badLines, next, err := root.Events(testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, events, read)
	require.Equal(t, end, next)

	read, badLines, next, err = root.Events(testInstance, middle)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, events[2:], read)
	require.Equal(t, end, next)

	read, badLines, next, err = root.Events(testInstance, end)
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

	read, badLines, next, err := root.Events(testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, events[:1], read)
	require.Equal(t, complete, next)

	appendText(t, path, text[len(text)-1:])
	read, badLines, next, err = root.Events(testInstance, next)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, events[1:2], read)
	require.Equal(t, logSize(t, path), next)
}

func TestEventsSkipsAndNamesTheLinesItDoesNotUnderstand(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	events := oneEventOfEachType()
	badTexts := []string{`{"time":"2026-12-10T10:31:07Z","session":"s","event":"pause"}`, `not JSON`}
	appendEvents(t, path, events[0])
	var badOffsets []model.LogOffset
	for i, badText := range badTexts {
		badOffsets = append(badOffsets, logSize(t, path))
		appendText(t, path, []byte(badText+"\n"))
		appendEvents(t, path, events[i+1])
	}

	read, badLines, next, err := root.Events(testInstance, 0)
	require.NoError(t, err)
	require.Equal(t, events[:3], read)
	require.Equal(t, logSize(t, path), next)
	require.Len(t, badLines, len(badTexts))
	for i, badLine := range badLines {
		require.ErrorIs(t, badLine, errBadLine)
		require.ErrorContains(t, badLine, strconv.Quote(badTexts[i]))
		require.ErrorContains(t, badLine, "offset "+strconv.FormatInt(int64(badOffsets[i]), 10))
		require.ErrorContains(t, badLine, path)
	}
}

func TestEventsRejectsAnOffsetOutsideTheLog(t *testing.T) {
	t.Parallel()
	root, path := newBridgeDir(t)
	appendEvents(t, path, oneEventOfEachType()[0])
	for _, offset := range []model.LogOffset{-1, logSize(t, path) + 1} {
		_, _, _, err := root.Events(testInstance, offset)
		require.ErrorIs(t, err, errBadOffset, offset)
	}
}

func TestEventsFailsWithoutALog(t *testing.T) {
	t.Parallel()
	root, _ := newBridgeDir(t)
	_, _, _, err := root.Events(testInstance, 0)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestEventsRejectsAnInstanceThatIsNotADirectoryName(t *testing.T) {
	t.Parallel()
	root, _ := newBridgeDir(t)
	for _, instanceID := range []model.InstanceID{"", ".", "..", "a/b", "../k3v9"} {
		_, _, _, err := root.Events(instanceID, 0)
		require.ErrorIs(t, err, errBadInstance, instanceID)
	}
}

func TestEventsNeedsARoot(t *testing.T) {
	t.Parallel()
	_, _, _, err := NewRoot("").Events(testInstance, 0)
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
	events, badLines, next, err := root.Events(testInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Empty(t, events)
	require.Equal(t, model.LogOffset(0), next)

	appendEvents(t, filepath.Join(dir, LogFileName), oneEventOfEachType()...)
	events, badLines, _, err = root.Events(testInstance, 0)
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
