package picker

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var promptTicket = model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}

// parsePrompts returns the session prompts of the values. A value is
// "name=text". The name ends at the first "=".
func parsePrompts(t *testing.T, values ...string) []SessionPrompt {
	t.Helper()
	entries := make([]SessionPromptEntry, 0, len(values))
	for _, value := range values {
		name, text, found := strings.Cut(value, "=")
		require.True(t, found, "%q", value)
		entries = append(entries, SessionPromptEntry{Name: name, Text: text})
	}
	prompts, err := NewSessionPrompts(entries)
	require.NoError(t, err)
	return prompts
}

// promptFixture returns a fixture whose picker and list have the session
// prompts of the values.
func promptFixture(t *testing.T, values ...string) fixture {
	t.Helper()
	f := newFixture(t, []model.Ticket{promptTicket}, nil)
	prompts := parsePrompts(t, values...)
	f.picker.prompts = prompts
	f.list.prompts = prompts
	return f
}

func TestSessionPromptTextGetsTheTicketIDForEachPlaceholder(t *testing.T) {
	t.Parallel()
	prompts := parsePrompts(t, "develop=/start-ticket-dev {ticket} then {ticket} }y{")
	require.Equal(t, "/start-ticket-dev PROJ-1 then PROJ-1 }y{", prompts[0].textFor("PROJ-1"))
}

func TestSessionPromptKeepsItsNameAndText(t *testing.T) {
	t.Parallel()
	prompts, err := NewSessionPrompts([]SessionPromptEntry{{Name: "a=b", Text: "/start {ticket} a=b\n"}})
	require.NoError(t, err)
	require.Equal(t, "a=b", prompts[0].Name())
	require.Equal(t, "/start PROJ-1 a=b\n", prompts[0].textFor("PROJ-1"))

	prompts = parsePrompts(t, "develop=read {ticket};")
	require.Equal(t, "read PROJ-1;", prompts[0].textFor("PROJ-1"))
}

func TestSessionPromptsKeepTheOrderOfTheEntries(t *testing.T) {
	t.Parallel()
	prompts, err := NewSessionPrompts([]SessionPromptEntry{{Name: "b", Text: "x"}, {Name: "a", Text: "y"}, {Name: "c", Text: "z"}})
	require.NoError(t, err)
	names := make([]string, 0, len(prompts))
	for _, prompt := range prompts {
		names = append(names, prompt.Name())
	}
	require.Equal(t, []string{"b", "a", "c"}, names)

	prompts, err = NewSessionPrompts(nil)
	require.NoError(t, err)
	require.Empty(t, prompts)
}

func TestBadSessionPromptIsAnErrorWithItsIndex(t *testing.T) {
	t.Parallel()
	good := SessionPromptEntry{Name: "good", Text: "go"}
	for _, entry := range []SessionPromptEntry{
		{Name: "", Text: ""},
		{Name: "develop", Text: ""},
		{Name: "", Text: "text"},
		{Name: "develop", Text: "a {title}"},
		{Name: "develop", Text: "a {}"},
	} {
		_, err := NewSessionPrompts([]SessionPromptEntry{good, entry})
		require.ErrorIs(t, err, errBadSessionPrompt, "%+v", entry)
		var bad *BadSessionPromptError
		require.ErrorAs(t, err, &bad, "%+v", entry)
		require.Equal(t, 1, bad.Index, "%+v", entry)
	}
}

func TestRepeatedSessionPromptNameIsAnError(t *testing.T) {
	t.Parallel()
	_, err := NewSessionPrompts([]SessionPromptEntry{{Name: "a", Text: "b"}, {Name: "c", Text: "d"}, {Name: "a", Text: "e"}})
	require.ErrorIs(t, err, errRepeatedPromptName)
	var bad *BadSessionPromptError
	require.ErrorAs(t, err, &bad)
	require.Equal(t, 2, bad.Index)
	require.ErrorContains(t, err, "entry 0")
}

func TestStartPromptedSessionRowIDKeepsAnyNameApartFromTheTicket(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"develop", "a/b", "a%2Fb", "a:b", "a b", "a=b", "/", "%", ";", "ü\t;"} {
		id := startPromptedSessionRowID(promptTicket.ID, name)
		require.NotContains(t, string(id), FieldSeparator)
		require.NotContains(t, string(id), " ")
		kind, value, err := parseRowID(id)
		require.NoError(t, err, "%q", name)
		require.Equal(t, startPromptedSessionRow, kind)
		ticketID, parsed, err := parsePromptedValue(value)
		require.NoError(t, err, "%q", name)
		require.Equal(t, promptTicket.ID, ticketID, "%q", name)
		require.Equal(t, name, parsed)
	}
	for _, value := range []string{"PROJ-1188", "PROJ-1188/", "/develop", "proj/develop", "PROJ-1188x/develop"} {
		_, _, err := parsePromptedValue(value)
		require.ErrorIs(t, err, errBadRow, "%q", value)
	}
}

func TestPromptRowsPrecedeTheCreateRowInTheirOrder(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "develop=/start-ticket-dev {ticket}", "explore=read {ticket}")
	rows := printRows(t, f.list, ticketListOf(promptTicket.ID))
	require.Equal(t, []RowID{
		startPromptedSessionRowID(promptTicket.ID, "develop"),
		startPromptedSessionRowID(promptTicket.ID, "explore"),
		startTicketSessionRowID(promptTicket.ID),
		updateTicketRowID(promptTicket.ID),
		forgetTicketRowID(promptTicket.ID),
	}, rowIDs(rows))
	require.Contains(t, findRow(t, rows, startPromptedSessionRowID(promptTicket.ID, "explore")).text, "explore")
	for _, row := range printRows(t, f.list, sessionsMenu) {
		kind, _, err := parseRowID(row.id)
		require.NoError(t, err)
		require.NotEqual(t, startPromptedSessionRow, kind, "a free session has no prompt rows")
	}
}

func TestPromptRowShowsACleanName(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "dev\x1b[31m\nop=go")
	rows := printRows(t, f.list, ticketListOf(promptTicket.ID))
	text := findRow(t, rows, startPromptedSessionRowID(promptTicket.ID, "dev\x1b[31m\nop")).text
	require.NotContains(t, withoutColors(text), "\x1b")
	require.NotContains(t, text, "\n")
}

func TestPreviewOfAPromptRowShowsTheTextForTheTicket(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "develop=/start-ticket-dev {ticket}\x07")
	lines := previewOf(t, f, startPromptedSessionRowID(promptTicket.ID, "develop"), testWidth)
	require.Contains(t, lines[0], "Choose a directory")
	require.Contains(t, lines, "/start-ticket-dev PROJ-1188")

	err := f.list.WritePreview(context.Background(), &bytes.Buffer{}, startPromptedSessionRowID(promptTicket.ID, "gone"), testWidth, testHeight, testNow)
	require.ErrorIs(t, err, errUnknownSessionPrompt)
}

func TestPromptRowStartsASessionWithItsTextAfterTheDirectoryMenu(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "develop=/start-ticket-dev {ticket}", "explore=read {ticket}")
	prompted := directoryMenu(promptTicket.ID)
	prompted.FirstMessage = "read PROJ-1188"
	require.NoError(t, f.open(
		switchMode,
		accept("", ticketRowID(promptTicket.ID)),
		accept("", startPromptedSessionRowID(promptTicket.ID, "explore")),
		switchMode,
		switchMode,
		accept("", directoryRowID("/src/project")),
	))
	runs := menusOf(f.laterRuns())
	require.Equal(t, prompted, runs[2])
	for _, run := range runs[2:] {
		require.Equal(t, "read PROJ-1188", run.FirstMessage)
	}
	require.Equal(t, []startCall{{workDir: "/src/project", ticketID: promptTicket.ID, prompt: "read PROJ-1188"}}, f.launcher.starts)
	require.Len(t, f.screen.shown, 1)
}

func TestPlainCreateRowStartsWithoutAPrompt(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "develop=/start-ticket-dev {ticket}")
	require.NoError(t, f.open(
		switchMode,
		accept("", ticketRowID(promptTicket.ID)),
		accept("", startTicketSessionRowID(promptTicket.ID)),
		accept("~/src", ""),
	))
	require.Equal(t, []startCall{{workDir: testHomeDir + "/src", ticketID: promptTicket.ID}}, f.launcher.starts)
}

func TestUnknownPromptNameIsAnErrorAndStartsNothing(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "develop=go")
	err := f.open(switchMode, accept("", ticketRowID(promptTicket.ID)), accept("", startPromptedSessionRowID(promptTicket.ID, "gone")))
	require.ErrorIs(t, err, errUnknownSessionPrompt)
	require.Empty(t, f.launcher.starts)
}
