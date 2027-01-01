package picker

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var commandTicket = model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}

// parseCommands returns the session commands of the values. A value is
// "title=prompt". The title ends at the first "=".
func parseCommands(t *testing.T, values ...string) []SessionCommand {
	t.Helper()
	entries := make([]SessionCommandEntry, 0, len(values))
	for _, value := range values {
		title, prompt, found := strings.Cut(value, "=")
		require.True(t, found, "%q", value)
		entries = append(entries, SessionCommandEntry{Title: title, Prompt: prompt})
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

func TestSessionCommandKeepsItsTitleAndPrompt(t *testing.T) {
	t.Parallel()
	commands, err := NewSessionCommands([]SessionCommandEntry{{Title: "a=b", Prompt: "/start {ticket} a=b\n"}})
	require.NoError(t, err)
	require.Equal(t, "a=b", commands[0].Title())
	require.Equal(t, "/start PROJ-1 a=b\n", commands[0].promptFor("PROJ-1"))

	commands = parseCommands(t, "develop=read {ticket};")
	require.Equal(t, "read PROJ-1;", commands[0].promptFor("PROJ-1"))
}

func TestSessionCommandsKeepTheOrderOfTheEntries(t *testing.T) {
	t.Parallel()
	commands, err := NewSessionCommands([]SessionCommandEntry{{Title: "b", Prompt: "x"}, {Title: "a", Prompt: "y"}, {Title: "c", Prompt: "z"}})
	require.NoError(t, err)
	titles := make([]string, 0, len(commands))
	for _, command := range commands {
		titles = append(titles, command.Title())
	}
	require.Equal(t, []string{"b", "a", "c"}, titles)

	commands, err = NewSessionCommands(nil)
	require.NoError(t, err)
	require.Empty(t, commands)
}

func TestBadSessionCommandIsAnErrorWithItsIndex(t *testing.T) {
	t.Parallel()
	good := SessionCommandEntry{Title: "good", Prompt: "go"}
	for _, entry := range []SessionCommandEntry{
		{Title: "", Prompt: ""},
		{Title: "develop", Prompt: ""},
		{Title: "", Prompt: "prompt"},
		{Title: " \n", Prompt: "prompt"},
		{Title: "develop", Prompt: "a {title}"},
		{Title: "develop", Prompt: "a {}"},
		{Title: "develop", Prompt: "go", ShowIn: new("")},
		{Title: "develop", Prompt: "go", ShowIn: new("both")},
		{Title: "develop", Prompt: "go", ShowIn: new("Ticket")},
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
	_, err := NewSessionCommands([]SessionCommandEntry{{Title: "develop", Prompt: "go", ShowIn: new("both")}})
	for _, text := range []string{"both", "develop", string(ticketPlace), string(sessionsPlace)} {
		require.ErrorContains(t, err, strconv.Quote(text))
	}
}

func TestCommandsOfDifferentListsMustNotShareATitle(t *testing.T) {
	t.Parallel()
	_, err := NewSessionCommands([]SessionCommandEntry{
		{Title: "a", Prompt: "b", ShowIn: new("ticket")},
		{Title: "a", Prompt: "c", ShowIn: new("sessions")},
	})
	require.ErrorIs(t, err, errRepeatedCommandTitle)
}

func TestRepeatedSessionCommandTitleIsAnError(t *testing.T) {
	t.Parallel()
	_, err := NewSessionCommands([]SessionCommandEntry{{Title: "a", Prompt: "b"}, {Title: "c", Prompt: "d"}, {Title: "a", Prompt: "e"}})
	require.ErrorIs(t, err, errRepeatedCommandTitle)
	var bad *BadSessionCommandError
	require.ErrorAs(t, err, &bad)
	require.Equal(t, 2, bad.Index)
	require.ErrorContains(t, err, "entry 0")
}

func TestSessionCommandRowIDKeepsAnyTitleApartFromTheTicket(t *testing.T) {
	t.Parallel()
	for _, title := range []string{"develop", "a/b", "a%2Fb", "a:b", "a b", "a=b", "/", "%", ";", "ü\t;"} {
		for _, wantTicketID := range []model.TicketID{commandTicket.ID, "group/project#5", "a{q}b", "a%2Fb", "/", model.NoTicket} {
			id := sessionCommandRowID(wantTicketID, title)
			require.NotContains(t, string(id), FieldSeparator)
			require.NotContains(t, string(id), " ")
			kind, value, err := parseRowID(id)
			require.NoError(t, err, "%q", title)
			require.Equal(t, sessionCommandRow, kind)
			ticketID, parsed, err := parseSessionCommandValue(value)
			require.NoError(t, err, "%q", title)
			require.Equal(t, wantTicketID, ticketID, "%q", title)
			require.Equal(t, title, parsed)
		}
	}
	for _, value := range []string{"", "PROJ-1188", "%zz/develop"} {
		_, _, err := parseSessionCommandValue(value)
		require.ErrorIs(t, err, errBadRow, "%q", value)
	}
}

func TestSessionCommandRowsPrecedeTheCreateCommandInTheirOrder(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}", "explore=read {ticket}")
	rows := printRows(t, f.list, ticketListOf(commandTicket.ID))
	require.Equal(t, []RowID{
		sessionCommandRowID(commandTicket.ID, "develop"),
		sessionCommandRowID(commandTicket.ID, "explore"),
		startTicketSessionRowID(commandTicket.ID),
		showRemovedSessionsRowID(),
	}, rowIDs(rows))
	require.Contains(t, findRow(t, rows, sessionCommandRowID(commandTicket.ID, "explore")).text, "explore")
}

func TestSessionCommandRowsStandBetweenTheSessionsAndTheCreateCommandInTheSessionsView(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}", "explore=look around")
	stopped := stoppedSession("stopped")
	f.store.sessions[stopped.ID] = stopped
	rows := printRows(t, f.list, sessionsMenu)
	require.Equal(t, []RowID{
		sessionRowID(stopped.ID),
		sessionCommandRowID(model.NoTicket, "develop"),
		sessionCommandRowID(model.NoTicket, "explore"),
		startFreeSessionRowID(),
		showRemovedSessionsRowID(),
	}, rowIDs(rows))
}

func TestEachListShowsTheCommandsOfItsPlaceInTheirOrder(t *testing.T) {
	t.Parallel()
	f := commandFixture(t)
	commands, err := NewSessionCommands([]SessionCommandEntry{
		{Title: "d", Prompt: "go", ShowIn: new("ticket")},
		{Title: "c", Prompt: "go"},
		{Title: "b", Prompt: "go", ShowIn: new("sessions")},
		{Title: "a", Prompt: "go"},
	})
	require.NoError(t, err)
	f.list.commands = commands
	require.Equal(t, []RowID{
		sessionCommandRowID(model.NoTicket, "c"),
		sessionCommandRowID(model.NoTicket, "b"),
		sessionCommandRowID(model.NoTicket, "a"),
		startFreeSessionRowID(),
		showRemovedSessionsRowID(),
	}, rowIDs(printRows(t, f.list, sessionsMenu)))
	require.Equal(t, []RowID{
		sessionCommandRowID(commandTicket.ID, "d"),
		sessionCommandRowID(commandTicket.ID, "c"),
		sessionCommandRowID(commandTicket.ID, "a"),
		startTicketSessionRowID(commandTicket.ID),
		showRemovedSessionsRowID(),
	}, rowIDs(printRows(t, f.list, ticketListOf(commandTicket.ID))))
}

func TestCreateCommandsHaveTheSameTextInBothLists(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}")
	free := printRows(t, f.list, sessionsMenu)
	linked := printRows(t, f.list, ticketListOf(commandTicket.ID))
	require.Equal(t,
		findRow(t, linked, sessionCommandRowID(commandTicket.ID, "develop")).text,
		findRow(t, free, sessionCommandRowID(model.NoTicket, "develop")).text)
	require.Equal(t,
		findRow(t, linked, startTicketSessionRowID(commandTicket.ID)).text,
		findRow(t, free, startFreeSessionRowID()).text)
}

func TestSessionCommandRowShowsExactlyItsCleanTitle(t *testing.T) {
	t.Parallel()
	for _, title := range []string{"Triage a ticket", "Triage a ticket...", "dev\x1b[31m\nop"} {
		f := commandFixture(t, title+"=go")
		for ticketID, menu := range map[model.TicketID]Menu{model.NoTicket: sessionsMenu, commandTicket.ID: ticketListOf(commandTicket.ID)} {
			text := findRow(t, printRows(t, f.list, menu), sessionCommandRowID(ticketID, title)).text
			require.Equal(t, "^ "+cleanLine(title), withoutColors(text))
			require.NotContains(t, withoutColors(text), "\x1b")
			require.NotContains(t, text, "\n")
		}
	}
}

func TestPreviewOfASessionCommandRowShowsThePromptForTheTicket(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}\x07")
	lines := previewOf(t, f, sessionCommandRowID(commandTicket.ID, "develop"), testWidth)
	require.Contains(t, lines[0], "Choose a directory")
	require.Contains(t, lines, "/start-ticket-dev PROJ-1188")

	err := f.list.WritePreview(context.Background(), &bytes.Buffer{}, sessionCommandRowID(commandTicket.ID, "gone"), testWidth, testHeight, false, testNow)
	require.ErrorIs(t, err, errUnknownSessionCommand)
}

func TestPreviewOfASessionCommandRowOfTheSessionsViewNamesEachStep(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "triage=look at {ticket}", "explore=look around")
	lines := previewOf(t, f, triageRow, testWidth)
	require.Equal(t, "Choose a ticket. Then choose a directory.", lines[0])
	require.Equal(t, "look at {ticket}", lines[len(lines)-1])
	lines = previewOf(t, f, sessionCommandRowID(model.NoTicket, "explore"), testWidth)
	require.Contains(t, lines[0], "Choose a directory")
	require.NotContains(t, lines[0], "ticket")
	require.Equal(t, "look around", lines[len(lines)-1])
}

func TestSessionCommandRowOfTheSessionsViewStartsAFreeSessionWithItsPrompt(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "explore=look around")
	require.NoError(t, f.open(
		accept("", sessionCommandRowID(model.NoTicket, "explore")),
		accept("", directoryRowID("/src/project")),
	))
	require.Equal(t, []startCall{{workDir: "/src/project", ticketID: model.NoTicket, prompt: "look around"}}, f.launcher.starts)
	require.Len(t, f.screen.shown, 1)
}

var triageRow = sessionCommandRowID(model.NoTicket, "triage")

func ticketMenu(prompt string) Menu {
	return Menu{Kind: TicketMenu, FirstMessage: prompt}
}

func TestCommandWithATicketAsksForTheTicketAndThenForTheDirectory(t *testing.T) {
	t.Parallel()
	for _, choice := range []Choice{
		accept("export", ticketRowID(commandTicket.ID)),
		accept(" PROJ-1188 ", ""),
	} {
		f := commandFixture(t, "triage=look at {ticket}")
		require.NoError(t, f.open(accept("tri", triageRow), choice, accept("", directoryRowID("/src/project"))))
		directories := directoryMenu(commandTicket.ID)
		directories.FirstMessage = "look at PROJ-1188"
		require.Equal(t, []chooserRun{
			{prompt: ticketMenuPrompt, menu: ticketMenu("look at {ticket}")},
			{prompt: "PROJ-1188 " + directoryPrompt, menu: directories},
		}, f.laterRuns())
		require.Equal(t, []startCall{{workDir: "/src/project", ticketID: commandTicket.ID, prompt: "look at PROJ-1188"}}, f.launcher.starts)
	}
}

func TestUnknownTicketStartsAFreeSessionWithTheTypedTextInTheMessage(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"PROJ-9", "proj-1188", "PROJ-118", "https://example.com/browse/PROJ-1188", "group/project#5", "a{q}b"} {
		f := commandFixture(t, "triage=look at {ticket}")
		require.NoError(t, f.open(accept("tri", triageRow), accept(" "+query+"\t", ""), switchMode, accept("~/src", "")), "%q", query)
		require.Equal(t, []startCall{{workDir: testHomeDir + "/src", ticketID: model.NoTicket, prompt: "look at " + query}}, f.launcher.starts)
		for _, run := range f.laterRuns()[1:] {
			require.Equal(t, query+" "+directoryPrompt, run.prompt)
			require.Equal(t, []string{"Unknown ticket."}, run.header)
			require.Equal(t, model.NoTicket, run.menu.TicketID)
		}
		require.Equal(t, []model.Ticket{commandTicket}, f.store.allTickets(), "%q", query)
	}
}

func TestAltEnterTakesTheTypedTicketAlthoughARowMatches(t *testing.T) {
	t.Parallel()
	for typed, linkedID := range map[string]model.TicketID{"PROJ-118": model.NoTicket, string(commandTicket.ID): commandTicket.ID} {
		f := commandFixture(t, "triage=look at {ticket}")
		longer := model.TicketID("PROJ-11888")
		f.store.tickets[longer] = model.Ticket{ID: longer}
		require.NoError(t, f.open(accept("tri", triageRow), acceptText(typed, ticketRowID(longer)), accept("/src", "")))
		require.Equal(t, []startCall{{workDir: "/src", ticketID: linkedID, prompt: "look at " + typed}}, f.launcher.starts)
	}
}

func TestBadTypedTicketKeepsTheTicketMenuOpen(t *testing.T) {
	t.Parallel()
	for query, want := range map[string]error{"": model.ErrMissingInput, "  ": model.ErrMissingInput, "a\x1bb": model.ErrInvalidTicketID} {
		f := commandFixture(t, "triage=look at {ticket}")
		require.Contains(t, f.openWithFailure(t, accept("tri", triageRow), accept(query, "")), want.Error(), "%q", query)
	}
	f := commandFixture(t, "triage=look at {ticket}")
	require.Contains(t, f.openWithFailure(t, accept("tri", triageRow), accept("", sessionRowID("a"))), errBadRow.Error())
}

func TestEscGoesBackThroughTheDirectoryMenuAndTheTicketMenu(t *testing.T) {
	t.Parallel()
	for _, choice := range []Choice{accept("PROJ-9", ""), at(4, accept("PROJ", ticketRowID(commandTicket.ID)))} {
		f := commandFixture(t, "triage=look at {ticket}")
		require.NoError(t, f.open(at(2, accept("tri", triageRow)), choice, switchMode, back, back, back))
		menus := menusOf(f.chooser.runs)
		first := withQuery(sessionsMenu, "tri")
		first.Position, first.Row = 2, triageRow
		require.Equal(t, []Menu{reopenedMenu(ticketMenu("look at {ticket}"), choice), first}, menus[len(menus)-2:])
	}
}

func TestBuiltInCommandForATicketShowsOnlyInTheSessionsViewAfterTheOtherCommands(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "explore=look around")
	f.list.commands = append(f.list.commands, NewTicketCommand("/link"))
	rows := printRows(t, f.list, sessionsMenu)
	builtInRow := sessionCommandRowID(model.NoTicket, ticketCommandTitle)
	require.Equal(t, []RowID{sessionCommandRowID(model.NoTicket, "explore"), startFreeSessionRowID(), builtInRow, showRemovedSessionsRowID()}, rowIDs(rows))
	require.Contains(t, findRow(t, rows, builtInRow).text, "^ create a new session for a ticket...")
	require.NotContains(t, rowIDs(printRows(t, f.list, ticketListOf(commandTicket.ID))), sessionCommandRowID(commandTicket.ID, ticketCommandTitle))
	lines := previewOf(t, f, builtInRow, testWidth)
	require.Equal(t, "/link {ticket}", lines[len(lines)-1])
	require.Contains(t, strings.Join(lines, " "), "unknown ticket")
}

func TestBuiltInCommandSendsItsMessageOnlyForAnUnknownTicket(t *testing.T) {
	t.Parallel()
	f := commandFixture(t)
	f.picker.commands = []SessionCommand{NewTicketCommand("/link")}
	require.NoError(t, f.open(pressAltT("", ""), accept("PROJ-9", ""), accept("/src", "")))
	require.Equal(t, []startCall{{workDir: "/src", ticketID: model.NoTicket, prompt: "/link PROJ-9"}}, f.launcher.starts)
}

func TestAltTWithAStoredTicketDoesTheSameAsAltNInTheListOfTheTicket(t *testing.T) {
	t.Parallel()
	inTicketList := commandFixture(t)
	require.NoError(t, inTicketList.open(switchMode, accept("", ticketRowID(commandTicket.ID)), pressAltN("", ""), accept("/src", "")))
	wantRun := inTicketList.chooser.runs[len(inTicketList.chooser.runs)-1]
	for _, choice := range []Choice{
		accept("export", ticketRowID(commandTicket.ID)),
		accept(string(commandTicket.ID), ""),
		acceptText(string(commandTicket.ID), ""),
	} {
		f := commandFixture(t)
		f.picker.commands = []SessionCommand{NewTicketCommand("/link")}
		require.NoError(t, f.open(pressAltT("", ""), choice, accept("/src", "")))
		require.Equal(t, wantRun, f.chooser.runs[len(f.chooser.runs)-1])
		require.Equal(t, inTicketList.launcher.starts, f.launcher.starts)
	}
}

func TestEveryStoredTicketWorksInEachMenu(t *testing.T) {
	t.Parallel()
	for _, id := range []model.TicketID{"group/project#5", "a{q}b", "https://example.com/browse/PROJ-1?a=b"} {
		f := commandFixture(t, "triage=look at {ticket}")
		f.store.tickets[id] = model.Ticket{ID: id}
		row := sessionCommandRowID(id, "triage")
		require.Contains(t, rowIDs(printRows(t, f.list, ticketListOf(id))), row)
		lines := previewOf(t, f, row, testWidth)
		require.Equal(t, "look at "+string(id), lines[len(lines)-1])
		start := []startCall{{workDir: "/src", ticketID: id, prompt: "look at " + string(id)}}

		require.NoError(t, f.open(switchMode, accept("", ticketRowID(id)), accept("", row), accept("/src", "")))
		require.Equal(t, start, f.launcher.starts, "%q", id)

		f.launcher.starts, f.chooser.choices = nil, nil
		require.NoError(t, f.open(accept("", triageRow), accept(string(id), ""), accept("/src", "")))
		require.Equal(t, start, f.launcher.starts, "%q", id)
	}
}

func TestPromptCutsALongTypedTicket(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "triage=look at {ticket}")
	long := strings.Repeat("x", 3*maxPromptTicketWidth)
	require.NoError(t, f.open(accept("", triageRow), accept(long, ""), accept("/src", "")))
	require.Len(t, []rune(f.laterRuns()[1].prompt), maxPromptTicketWidth+len(" "+directoryPrompt))
	require.Equal(t, "look at "+long, f.launcher.starts[0].prompt)
}

func TestSessionCommandRowStartsASessionWithItsPromptAfterTheDirectoryMenu(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=/start-ticket-dev {ticket}", "explore=read {ticket}")
	prompted := directoryMenu(commandTicket.ID)
	prompted.FirstMessage = "read PROJ-1188"
	require.NoError(t, f.open(
		switchMode,
		accept("", ticketRowID(commandTicket.ID)),
		accept("", sessionCommandRowID(commandTicket.ID, "explore")),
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

func TestPlainCreateCommandStartsWithoutAPrompt(t *testing.T) {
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

func TestUnknownCommandTitleIsAnErrorAndStartsNothing(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "develop=go")
	shown := f.openWithFailure(t, switchMode, accept("", ticketRowID(commandTicket.ID)), accept("", sessionCommandRowID(commandTicket.ID, "gone")))
	require.Contains(t, shown, errUnknownSessionCommand.Error())
	require.Empty(t, f.launcher.starts)
}

func pressAltN(query string, row RowID) Choice {
	return Choice{Key: KeyAltN, Query: query, Row: row}
}

func TestAltNCreatesASessionOfTheListWhateverTheRowAndTheText(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		list     Menu
		opening  []Choice
		ticketID model.TicketID
	}{
		{list: sessionsMenu, ticketID: model.NoTicket},
		{
			list:     ticketListOf(commandTicket.ID),
			opening:  []Choice{switchMode, accept("", ticketRowID(commandTicket.ID))},
			ticketID: commandTicket.ID,
		},
	} {
		for _, pressed := range []Choice{
			pressAltN("nothing matches", ""),
			at(1, pressAltN("text", sessionCommandRowID(test.ticketID, "explore"))),
			at(2, pressAltN("", sessionRowID("other"))),
		} {
			f := commandFixture(t, "explore=look around")
			require.NoError(t, f.open(append(slices.Clone(test.opening), pressed, back, pressed, accept("/src", ""))...))
			menus := menusOf(f.chooser.runs)
			require.Equal(t, []Menu{
				test.list,
				directoryMenu(test.ticketID),
				reopenedMenu(test.list, pressed),
				directoryMenu(test.ticketID),
			}, menus[len(menus)-4:])
			require.Equal(t, []startCall{{workDir: "/src", ticketID: test.ticketID}}, f.launcher.starts)
		}
	}
}

func pressAltT(query string, row RowID) Choice {
	return Choice{Key: KeyAltT, Query: query, Row: row}
}

func TestAltTAsksForTheTicketWhateverTheRowAndTheText(t *testing.T) {
	t.Parallel()
	linked := session("linked", commandTicket.ID, model.StateStopped, time.Hour, false)
	for _, pressed := range []Choice{
		pressAltT("nothing matches", ""),
		at(1, pressAltT("text", sessionRowID(linked.ID))),
		at(2, pressAltT("", startFreeSessionRowID())),
	} {
		f := newFixture(t, []model.Ticket{commandTicket, {ID: "PROJ-7"}}, []model.Session{linked})
		f.picker.commands = []SessionCommand{NewTicketCommand("/link")}
		require.NoError(t, f.open(pressed, back, pressed, accept("", ticketRowID("PROJ-7")), accept("/src", "")))
		asksForTicket := ticketMenu("/link {ticket}")
		asksForTicket.UnknownTicketOnly = true
		require.Equal(t, []Menu{
			sessionsMenu,
			asksForTicket,
			reopenedMenu(sessionsMenu, pressed),
			asksForTicket,
			directoryMenu("PROJ-7"),
		}, menusOf(f.chooser.runs))
		require.Equal(t, []startCall{{workDir: "/src", ticketID: "PROJ-7"}}, f.launcher.starts)
	}
}

func TestOnlyTheBuiltInCreateCommandsShowTheirKeys(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "explore=look around")
	f.list.commands = append(f.list.commands, NewTicketCommand("/link"))
	texts := map[RowID]string{
		startFreeSessionRowID():                                 "^ create a new session... (Alt-N)",
		startTicketSessionRowID(commandTicket.ID):               "^ create a new session... (Alt-N)",
		sessionCommandRowID(model.NoTicket, ticketCommandTitle): "^ create a new session for a ticket... (Alt-T)",
	}
	for _, menu := range []Menu{sessionsMenu, ticketListOf(commandTicket.ID)} {
		for _, row := range printRows(t, f.list, menu) {
			if text, ok := texts[row.id]; ok {
				require.Equal(t, text, withoutColors(row.text))
				require.NotContains(t, textOutside(row.text, quietColor), "Alt-")
				continue
			}
			require.NotContains(t, row.text, "Alt-")
		}
	}
}

const commandDir = "/srv/inbox"

// commandInDirFixture returns a fixture with one command "triage" in
// commandDir.
func commandInDirFixture(t *testing.T, prompt string) fixture {
	t.Helper()
	f := commandFixture(t)
	commands, err := NewSessionCommands([]SessionCommandEntry{{Title: "triage", Prompt: prompt, Dir: commandDir}})
	require.NoError(t, err)
	f.picker.commands = commands
	f.list.commands = commands
	return f
}

func TestCommandWithADirectoryStartsWithoutTheDirectoryMenu(t *testing.T) {
	t.Parallel()
	ticketRow := accept("", ticketRowID(commandTicket.ID))
	listRow := accept("", sessionCommandRowID(commandTicket.ID, "triage"))
	for name, test := range map[string]struct {
		prompt  string
		choices []Choice
		want    startCall
	}{
		"session list": {"go", []Choice{accept("tri", triageRow)}, startCall{prompt: "go"}},
		"ticket list": {
			"see {ticket}",
			[]Choice{switchMode, ticketRow, listRow},
			startCall{ticketID: commandTicket.ID, prompt: "see PROJ-1188"},
		},
		"ticket list without a placeholder": {
			"go",
			[]Choice{switchMode, ticketRow, listRow},
			startCall{ticketID: commandTicket.ID, prompt: "go"},
		},
		"chosen ticket": {
			"see {ticket}",
			[]Choice{accept("tri", triageRow), ticketRow},
			startCall{ticketID: commandTicket.ID, prompt: "see PROJ-1188"},
		},
		"typed stored ticket": {
			"see {ticket}",
			[]Choice{accept("tri", triageRow), accept("PROJ-1188", "")},
			startCall{ticketID: commandTicket.ID, prompt: "see PROJ-1188"},
		},
		"unknown ticket": {
			"see {ticket}",
			[]Choice{accept("tri", triageRow), accept("PROJ-9", "")},
			startCall{prompt: "see PROJ-9"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := commandInDirFixture(t, test.prompt)
			f.directories.links[commandDir] = "/srv/target"
			require.NoError(t, f.open(test.choices...))
			require.Len(t, f.chooser.runs, len(test.choices))
			test.want.workDir = "/srv/target"
			require.Equal(t, []startCall{test.want}, f.launcher.starts)
			require.Len(t, f.screen.shown, 1)
		})
	}
}

func TestMissingDirectoryOfACommandKeepsTheMenuOpen(t *testing.T) {
	t.Parallel()
	ticketRow := accept("export", ticketRowID(commandTicket.ID))
	for _, test := range []struct {
		prompt  string
		choices []Choice
	}{
		{"go", []Choice{at(2, accept("tri", triageRow))}},
		{"go", []Choice{switchMode, ticketRow, accept("tri", sessionCommandRowID(commandTicket.ID, "triage"))}},
		{"see {ticket}", []Choice{accept("tri", triageRow), accept("PROJ-9", "")}},
		{"see {ticket}", []Choice{accept("tri", triageRow), ticketRow}},
	} {
		f := commandInDirFixture(t, test.prompt)
		f.directories.missing[commandDir] = true
		require.Contains(t, f.openWithFailure(t, test.choices...), ErrNotDirectory.Error())
		require.Empty(t, f.launcher.starts)
	}
}

func TestCommandWithADirectoryStartsNothingForARemovedTicket(t *testing.T) {
	t.Parallel()
	f := commandInDirFixture(t, "see {ticket}")
	f.openWithFailure(t, accept("tri", triageRow), accept("", ticketRowID("PROJ-404")))
	require.Empty(t, f.launcher.starts)
}

func TestFailedStartOfACommandWithADirectoryEndsThePicker(t *testing.T) {
	t.Parallel()
	f := commandInDirFixture(t, "go")
	f.launcher.err = errFake
	require.ErrorIs(t, f.open(accept("tri", triageRow)), errFake)
	require.Len(t, f.chooser.runs, 1)
}

func TestPreviewOfACommandWithADirectoryNamesTheDirectoryAndOnlyTheRealSteps(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		prompt        string
		ticketID      model.TicketID
		asksForTicket bool
	}{
		{prompt: "go", ticketID: model.NoTicket},
		{prompt: "see {ticket}", ticketID: model.NoTicket, asksForTicket: true},
		{prompt: "see {ticket}", ticketID: commandTicket.ID},
	} {
		f := commandInDirFixture(t, test.prompt)
		lines := previewOf(t, f, sessionCommandRowID(test.ticketID, "triage"), testWidth)
		text := strings.Join(lines, "\n")
		require.Contains(t, text, commandDir)
		require.NotContains(t, strings.ToLower(text), "choose a directory")
		require.Equal(t, test.asksForTicket, strings.Contains(text, "Choose a ticket"))
		if test.ticketID != model.NoTicket {
			require.Contains(t, text, string(test.ticketID))
		}
	}
}
