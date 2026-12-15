package picker

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var promptTicket = model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}

func parsePrompts(t *testing.T, values ...string) []SessionPrompt {
	t.Helper()
	prompts := make([]SessionPrompt, 0, len(values))
	for _, value := range values {
		prompt, err := ParseSessionPrompt(value)
		require.NoError(t, err)
		prompts = append(prompts, prompt)
	}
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

func TestSessionPromptSplitsAtTheFirstEqualSign(t *testing.T) {
	t.Parallel()
	prompt, err := ParseSessionPrompt("develop=/start {ticket} a=b")
	require.NoError(t, err)
	require.Equal(t, "develop", prompt.Name())
	require.Equal(t, "/start PROJ-1 a=b", prompt.textFor("PROJ-1"))
}

func TestBadSessionPromptIsAnError(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"", "develop", "=text", "develop=", "develop=a {title}", "develop=a {}", "develop=a {ticket};"} {
		_, err := ParseSessionPrompt(value)
		require.ErrorIs(t, err, errBadSessionPrompt, "%q", value)
	}
}

func TestPromptedRowIDKeepsAnyNameApartFromTheTicket(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"develop", "a/b", "a%2Fb", "a:b", "a b", "a=b", "/", "%", ";", "ü\t;"} {
		id := promptedRowID(promptTicket.ID, name)
		require.NotContains(t, string(id), FieldSeparator)
		require.NotContains(t, string(id), " ")
		kind, value, err := parseRowID(id)
		require.NoError(t, err, "%q", name)
		require.Equal(t, promptedRow, kind)
		ticket, parsed, err := parsePromptedValue(value)
		require.NoError(t, err, "%q", name)
		require.Equal(t, promptTicket.ID, ticket, "%q", name)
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
		promptedRowID(promptTicket.ID, "develop"),
		promptedRowID(promptTicket.ID, "explore"),
		newSessionRowID(promptTicket.ID),
		updateTicketRowID(promptTicket.ID),
		forgetTicketRowID(promptTicket.ID),
	}, rowIDs(rows))
	require.Contains(t, findRow(t, rows, promptedRowID(promptTicket.ID, "explore")).text, "explore")
	for _, row := range printRows(t, f.list, sessionsMenu) {
		kind, _, err := parseRowID(row.id)
		require.NoError(t, err)
		require.NotEqual(t, promptedRow, kind, "a free session has no prompt rows")
	}
}

func TestPromptRowShowsACleanName(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "dev\x1b[31m\nop=go")
	rows := printRows(t, f.list, ticketListOf(promptTicket.ID))
	text := findRow(t, rows, promptedRowID(promptTicket.ID, "dev\x1b[31m\nop")).text
	require.NotContains(t, withoutColors(text), "\x1b")
	require.NotContains(t, text, "\n")
}

func TestPreviewOfAPromptRowShowsTheTextForTheTicket(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "develop=/start-ticket-dev {ticket}\x07")
	lines := previewOf(t, f, promptedRowID(promptTicket.ID, "develop"), testWidth)
	require.Contains(t, lines[0], "Choose a directory")
	require.Contains(t, lines, "/start-ticket-dev PROJ-1188")

	err := f.list.Preview(context.Background(), &bytes.Buffer{}, promptedRowID(promptTicket.ID, "gone"), testWidth, testHeight, testNow)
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
		accept("", promptedRowID(promptTicket.ID, "explore")),
		switchMode,
		switchMode,
		accept("", directoryRowID("/src/project")),
	))
	runs := menusOf(f.laterRuns())
	require.Equal(t, prompted, runs[2])
	for _, run := range runs[2:] {
		require.Equal(t, "read PROJ-1188", run.FirstMessage)
	}
	require.Equal(t, []startCall{{workDir: "/src/project", ticket: promptTicket.ID, prompt: "read PROJ-1188"}}, f.launcher.starts)
	require.Len(t, f.screen.shown, 1)
}

func TestPlainCreateRowStartsWithoutAPrompt(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "develop=/start-ticket-dev {ticket}")
	require.NoError(t, f.open(
		switchMode,
		accept("", ticketRowID(promptTicket.ID)),
		accept("", newSessionRowID(promptTicket.ID)),
		accept("~/src", ""),
	))
	require.Equal(t, []startCall{{workDir: testHomeDir + "/src", ticket: promptTicket.ID}}, f.launcher.starts)
}

func TestUnknownPromptNameIsAnErrorAndStartsNothing(t *testing.T) {
	t.Parallel()
	f := promptFixture(t, "develop=go")
	err := f.open(switchMode, accept("", ticketRowID(promptTicket.ID)), accept("", promptedRowID(promptTicket.ID, "gone")))
	require.ErrorIs(t, err, errUnknownSessionPrompt)
	require.Empty(t, f.launcher.starts)
}
