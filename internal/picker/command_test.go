package picker

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var commandTicket = model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}

// parseCommands returns the session commands of the values. A value is
// "name=prompt". The name ends at the first "=".
func parseCommands(t *testing.T, values ...string) []SessionCommand {
	t.Helper()
	entries := make([]SessionCommandEntry, 0, len(values))
	for _, value := range values {
		name, prompt, found := strings.Cut(value, "=")
		require.True(t, found, "%q", value)
		entries = append(entries, SessionCommandEntry{Name: name, Prompt: prompt})
	}
	commands, err := NewSessionCommands(entries)
	require.NoError(t, err)
	return commands
}

// commandFixture returns a fixture whose picker and list have the session
// commands of the values.
func commandFixture(t *testing.T, values ...string) fixture {
	t.Helper()
	f := newFixture(t, []model.Ticket{commandTicket}, nil)
	commands := parseCommands(t, values...)
	f.picker.commands = commands
	f.list.commands = commands
	return f
}

func TestSessionCommandPromptGetsTheTicketIDForEachPlaceholder(t *testing.T) {
	t.Parallel()
	commands := parseCommands(t, "develop=/start-ticket-dev {ticket} then {ticket} }y{")
	require.Equal(t, "/start-ticket-dev PROJ-1 then PROJ-1 }y{", commands[0].promptFor("PROJ-1"))
}

func TestSessionCommandKeepsItsNameAndPrompt(t *testing.T) {
	t.Parallel()
	commands, err := NewSessionCommands([]SessionCommandEntry{{Name: "a=b", Prompt: "/start {ticket} a=b\n"}})
	require.NoError(t, err)
	require.Equal(t, "a=b", commands[0].Name())
	require.Equal(t, "/start PROJ-1 a=b\n", commands[0].promptFor("PROJ-1"))

	commands = parseCommands(t, "develop=read {ticket};")
	require.Equal(t, "read PROJ-1;", commands[0].promptFor("PROJ-1"))
}

func TestSessionCommandsKeepTheOrderOfTheEntries(t *testing.T) {
	t.Parallel()
	commands, err := NewSessionCommands([]SessionCommandEntry{{Name: "b", Prompt: "x"}, {Name: "a", Prompt: "y"}, {Name: "c", Prompt: "z"}})
	require.NoError(t, err)
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		names = append(names, command.Name())
	}
	require.Equal(t, []string{"b", "a", "c"}, names)

	commands, err = NewSessionCommands(nil)
	require.NoError(t, err)
	require.Empty(t, commands)
}

func TestBadSessionCommandIsAnErrorWithItsIndex(t *testing.T) {
	t.Parallel()
	good := SessionCommandEntry{Name: "good", Prompt: "go"}
	for _, entry := range []SessionCommandEntry{
		{Name: "", Prompt: ""},
		{Name: "develop", Prompt: ""},
		{Name: "", Prompt: "prompt"},
		{Name: "develop", Prompt: "a {title}"},
		{Name: "develop", Prompt: "a {}"},
		{Name: "develop", Prompt: "go", ShowIn: new("")},
		{Name: "develop", Prompt: "go", ShowIn: new("both")},
		{Name: "develop", Prompt: "go", ShowIn: new("Ticket")},
	} {
		_, err := NewSessionCommands([]SessionCommandEntry{good, entry})
		require.ErrorIs(t, err, errBadSessionCommand, "%+v", entry)
		var bad *BadSessionCommandError
		require.ErrorAs(t, err, &bad, "%+v", entry)
		require.Equal(t, 1, bad.Index, "%+v", entry)
	}
}

func TestUnknownPlaceOfACommandIsAnErrorWithTheAllowedValues(t *testing.T) {
	t.Parallel()
	_, err := NewSessionCommands([]SessionCommandEntry{{Name: "develop", Prompt: "go", ShowIn: new("both")}})
	for _, text := range []string{"both", "develop", string(ticketPlace), string(sessionsPlace)} {
		require.ErrorContains(t, err, strconv.Quote(text))
	}
}

func TestCommandsOfDifferentListsMustNotShareAName(t *testing.T) {
	t.Parallel()
	_, err := NewSessionCommands([]SessionCommandEntry{
		{Name: "a", Prompt: "b", ShowIn: new("ticket")},
		{Name: "a", Prompt: "c", ShowIn: new("sessions")},
	})
	require.ErrorIs(t, err, errRepeatedCommandName)
}

func TestRepeatedSessionCommandNameIsAnError(t *testing.T) {
	t.Parallel()
	_, err := NewSessionCommands([]SessionCommandEntry{{Name: "a", Prompt: "b"}, {Name: "c", Prompt: "d"}, {Name: "a", Prompt: "e"}})
	require.ErrorIs(t, err, errRepeatedCommandName)
	var bad *BadSessionCommandError
	require.ErrorAs(t, err, &bad)
	require.Equal(t, 2, bad.Index)
	require.ErrorContains(t, err, "entry 0")
}

func TestStartPromptedSessionRowIDKeepsAnyNameApartFromTheTicket(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"develop", "a/b", "a%2Fb", "a:b", "a b", "a=b", "/", "%", ";", "ü\t;"} {
		for _, wantTicketID := range []model.TicketID{commandTicket.ID, model.NoTicket} {
			id := startPromptedSessionRowID(wantTicketID, name)
			require.NotContains(t, string(id), FieldSeparator)
			require.NotContains(t, string(id), " ")
			kind, value, err := parseRowID(id)
			require.NoError(t, err, "%q", name)
			require.Equal(t, startPromptedSessionRow, kind)
			ticketID, parsed, err := parsePromptedValue(value)
			require.NoError(t, err, "%q", name)
			require.Equal(t, wantTicketID, ticketID, "%q", name)
			require.Equal(t, name, parsed)
		}
	}
	for _, value := range []string{"", "/", "PROJ-1188", "PROJ-1188/", "proj/develop", "PROJ-1188x/develop"} {
		_, _, err := parsePromptedValue(value)
		require.ErrorIs(t, err, errBadRow, "%q", value)
	}
}

func TestCommandRowsPrecedeTheCreateRowInTheirOrder(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}", "explore=read {ticket}")
	rows := printRows(t, f.list, ticketListOf(commandTicket.ID))
	require.Equal(t, []RowID{
		startPromptedSessionRowID(commandTicket.ID, "develop"),
		startPromptedSessionRowID(commandTicket.ID, "explore"),
		startTicketSessionRowID(commandTicket.ID),
		updateTicketRowID(commandTicket.ID),
		forgetTicketRowID(commandTicket.ID),
	}, rowIDs(rows))
	require.Contains(t, findRow(t, rows, startPromptedSessionRowID(commandTicket.ID, "explore")).text, "explore")
}

func TestCommandRowsStandBetweenTheSessionsAndTheCreateRowInTheSessionsView(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}", "explore=look around")
	stopped := stoppedSession("stopped")
	f.store.sessions[stopped.ID] = stopped
	rows := printRows(t, f.list, sessionsMenu)
	require.Equal(t, []RowID{
		sessionRowID(stopped.ID),
		startPromptedSessionRowID(model.NoTicket, "develop"),
		startPromptedSessionRowID(model.NoTicket, "explore"),
		startFreeSessionRowID(),
	}, rowIDs(rows))
}

func TestEachListShowsTheCommandsOfItsPlaceInTheirOrder(t *testing.T) {
	t.Parallel()
	f := commandFixture(t)
	commands, err := NewSessionCommands([]SessionCommandEntry{
		{Name: "d", Prompt: "go", ShowIn: new("ticket")},
		{Name: "c", Prompt: "go"},
		{Name: "b", Prompt: "go", ShowIn: new("sessions")},
		{Name: "a", Prompt: "go"},
	})
	require.NoError(t, err)
	f.list.commands = commands
	require.Equal(t, []RowID{
		startPromptedSessionRowID(model.NoTicket, "c"),
		startPromptedSessionRowID(model.NoTicket, "b"),
		startPromptedSessionRowID(model.NoTicket, "a"),
		startFreeSessionRowID(),
	}, rowIDs(printRows(t, f.list, sessionsMenu)))
	require.Equal(t, []RowID{
		startPromptedSessionRowID(commandTicket.ID, "d"),
		startPromptedSessionRowID(commandTicket.ID, "c"),
		startPromptedSessionRowID(commandTicket.ID, "a"),
		startTicketSessionRowID(commandTicket.ID),
		updateTicketRowID(commandTicket.ID),
		forgetTicketRowID(commandTicket.ID),
	}, rowIDs(printRows(t, f.list, ticketListOf(commandTicket.ID))))
}

func TestCreateRowsHaveTheSameTextInBothLists(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}")
	free := printRows(t, f.list, sessionsMenu)
	linked := printRows(t, f.list, ticketListOf(commandTicket.ID))
	require.Equal(t,
		findRow(t, linked, startPromptedSessionRowID(commandTicket.ID, "develop")).text,
		findRow(t, free, startPromptedSessionRowID(model.NoTicket, "develop")).text)
	require.Equal(t,
		findRow(t, linked, startTicketSessionRowID(commandTicket.ID)).text,
		findRow(t, free, startFreeSessionRowID()).text)
}

func TestCommandRowShowsACleanName(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "dev\x1b[31m\nop=go")
	rows := printRows(t, f.list, ticketListOf(commandTicket.ID))
	text := findRow(t, rows, startPromptedSessionRowID(commandTicket.ID, "dev\x1b[31m\nop")).text
	require.NotContains(t, withoutColors(text), "\x1b")
	require.NotContains(t, text, "\n")
}

func TestPreviewOfACommandRowShowsThePromptForTheTicket(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}\x07")
	lines := previewOf(t, f, startPromptedSessionRowID(commandTicket.ID, "develop"), testWidth)
	require.Contains(t, lines[0], "Choose a directory")
	require.Contains(t, lines, "/start-ticket-dev PROJ-1188")

	err := f.list.WritePreview(context.Background(), &bytes.Buffer{}, startPromptedSessionRowID(commandTicket.ID, "gone"), testWidth, testHeight, testNow)
	require.ErrorIs(t, err, errUnknownSessionCommand)
}

func TestPreviewOfACommandRowOfAFreeSessionNamesNoTicketAndKeepsThePlaceholder(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "triage=look at {ticket}")
	lines := previewOf(t, f, startPromptedSessionRowID(model.NoTicket, "triage"), testWidth)
	require.Contains(t, lines[0], "Choose a directory")
	require.NotContains(t, lines[0], "ticket")
	require.Equal(t, "look at {ticket}", lines[len(lines)-1])
}

func TestCommandRowOfTheSessionsViewStartsAFreeSessionWithItsPrompt(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "explore=look around")
	require.NoError(t, f.open(
		accept("", startPromptedSessionRowID(model.NoTicket, "explore")),
		accept("", directoryRowID("/src/project")),
	))
	require.Equal(t, []startCall{{workDir: "/src/project", ticketID: model.NoTicket, prompt: "look around"}}, f.launcher.starts)
	require.Len(t, f.screen.shown, 1)
}

func TestCommandThatNeedsATicketIsAnErrorInTheSessionsViewAndStartsNothing(t *testing.T) {
	t.Parallel()
	for _, showIn := range []*string{nil, new("sessions")} {
		f := commandFixture(t)
		commands, err := NewSessionCommands([]SessionCommandEntry{{Name: "triage", Prompt: "look at {ticket}", ShowIn: showIn}})
		require.NoError(t, err)
		f.picker.commands = commands
		err = f.open(accept("", startPromptedSessionRowID(model.NoTicket, "triage")))
		require.ErrorIs(t, err, errBadSessionCommand)
		require.ErrorContains(t, err, ticketPlaceholder)
		require.ErrorContains(t, err, `"triage"`)
		require.Empty(t, f.laterRuns(), "the directory menu does not open")
		require.Empty(t, f.launcher.starts)
	}
}

func TestCommandRowStartsASessionWithItsPromptAfterTheDirectoryMenu(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}", "explore=read {ticket}")
	prompted := directoryMenu(commandTicket.ID)
	prompted.FirstMessage = "read PROJ-1188"
	require.NoError(t, f.open(
		switchMode,
		accept("", ticketRowID(commandTicket.ID)),
		accept("", startPromptedSessionRowID(commandTicket.ID, "explore")),
		switchMode,
		switchMode,
		accept("", directoryRowID("/src/project")),
	))
	runs := menusOf(f.laterRuns())
	require.Equal(t, prompted, runs[2])
	for _, run := range runs[2:] {
		require.Equal(t, "read PROJ-1188", run.FirstMessage)
	}
	require.Equal(t, []startCall{{workDir: "/src/project", ticketID: commandTicket.ID, prompt: "read PROJ-1188"}}, f.launcher.starts)
	require.Len(t, f.screen.shown, 1)
}

func TestPlainCreateRowStartsWithoutAPrompt(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}")
	require.NoError(t, f.open(
		switchMode,
		accept("", ticketRowID(commandTicket.ID)),
		accept("", startTicketSessionRowID(commandTicket.ID)),
		accept("~/src", ""),
	))
	require.Equal(t, []startCall{{workDir: testHomeDir + "/src", ticketID: commandTicket.ID}}, f.launcher.starts)
}

func TestUnknownCommandNameIsAnErrorAndStartsNothing(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=go")
	err := f.open(switchMode, accept("", ticketRowID(commandTicket.ID)), accept("", startPromptedSessionRowID(commandTicket.ID, "gone")))
	require.ErrorIs(t, err, errUnknownSessionCommand)
	require.Empty(t, f.launcher.starts)
}
