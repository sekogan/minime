package picker

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

type printedRow struct {
	id    RowID
	label string
	text  string
}

// testWidth is the width of the tables in most tests.
const testWidth = 120

// testHeight is the height of the preview in most tests.
const testHeight = 40

// printTable returns the header line and the rows that Rows prints for
// the width.
func printTable(t *testing.T, list *List, ticket model.TicketID, width int) (printedRow, []printedRow) {
	t.Helper()
	var output bytes.Buffer
	require.NoError(t, list.Rows(context.Background(), &output, ticket, width, testNow))
	require.True(t, strings.HasSuffix(output.String(), "\n"))
	rows := parseRows(t, output.String())
	return rows[0], rows[1:]
}

// parseRows returns the rows of the printed lines. It fails on a line
// without three fields and on no lines.
func parseRows(t *testing.T, output string) []printedRow {
	t.Helper()
	var rows []printedRow
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
		fields := strings.Split(line, FieldSeparator)
		require.Len(t, fields, 3, "%q", line)
		rows = append(rows, printedRow{id: RowID(fields[0]), label: fields[1], text: fields[2]})
	}
	require.NotEmpty(t, rows)
	return rows
}

// tableLines returns the header and the object rows that Rows prints for
// the width. It leaves out the action rows and the colors.
func tableLines(t *testing.T, list *List, ticket model.TicketID, width int) []string {
	t.Helper()
	header, rows := printTable(t, list, ticket, width)
	lines := []string{header.text}
	for _, row := range rows {
		text := withoutColors(row.text)
		if !strings.HasPrefix(text, actionMark) {
			lines = append(lines, text)
		}
	}
	return lines
}

// printRows returns the rows that Rows prints after the header line.
func printRows(t *testing.T, list *List, ticket model.TicketID) []printedRow {
	t.Helper()
	_, rows := printTable(t, list, ticket, testWidth)
	return rows
}

var ownColors = strings.NewReplacer(
	actionColor, "", askingColor, "", workingColor, "", waitingColor, "",
	idleColor, "", unreadColor, "", quietColor, "", promptColor, "", blockerColor, "",
	criticalColor, "", colorReset, "",
)

func withoutColors(text string) string {
	return ownColors.Replace(text)
}

// cells returns one rune for each terminal cell of the text. A glyph of
// a state or of a ticket fills glyphWidth cells.
func cells(text string) []rune {
	var result []rune
	for _, r := range text {
		result = append(result, r)
		if isGlyph(r) {
			result = append(result, slices.Repeat([]rune{r}, glyphWidth-1)...)
		}
	}
	return result
}

func isGlyph(r rune) bool {
	if isTicketGlyph(string(r)) {
		return true
	}
	for _, style := range stateStyles {
		if string(r) == style.glyph {
			return true
		}
	}
	return false
}

func isTicketGlyph(glyph string) bool {
	return glyph == otherTicketGlyph || slices.Contains(slices.Collect(maps.Values(kindGlyphs)), glyph)
}

func rowIDs(rows []printedRow) []RowID {
	ids := make([]RowID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.id)
	}
	return ids
}

func findRow(t *testing.T, rows []printedRow, id RowID) printedRow {
	t.Helper()
	index := slices.Index(rowIDs(rows), id)
	require.GreaterOrEqual(t, index, 0, "no row %q", id)
	return rows[index]
}

const (
	unreadTicket  = model.TicketID("PROJ-1207")
	stoppedTicket = model.TicketID("PROJ-1188")
	emptyTicket   = model.TicketID("PROJ-1301")
)

// orderFixture holds the objects of every sort group. Inside a group the
// objects are listed latest activity first. The activity of each group
// overlaps that of the next group.
func orderFixture(t *testing.T) fixture {
	t.Helper()
	tickets := []model.Ticket{
		{ID: unreadTicket, Title: "Notes of the restart", Type: "Technical task", Kind: model.TicketKindTask},
		{ID: stoppedTicket, Title: "Add export to CSV", Type: "Task", Kind: model.TicketKindTask},
		{ID: emptyTicket, Title: "Login timeout on retry", Type: "Bug", Kind: model.TicketKindBug},
	}
	sessions := []model.Session{
		session("asking-new", model.NoTicket, model.StateAsking, time.Minute, true),
		session("unread-idle", model.NoTicket, model.StateIdle, 2*time.Minute, true),
		session("tied-unread", unreadTicket, model.StateIdle, 3*time.Minute, true),
		session("asking-read", unreadTicket, model.StateAsking, 30*time.Minute, false),
		session("asking-old", model.NoTicket, model.StateAsking, time.Hour, true),
		session("working", model.NoTicket, model.StateWorking, 30*time.Second, false),
		session("read-idle", model.NoTicket, model.StateIdle, 5*time.Minute, false),
		session("waiting", model.NoTicket, model.StateWaiting, 10*time.Minute, false),
		session("tied-stopped", stoppedTicket, model.StateStopped, 7*time.Minute, false),
		session("stopped-old", model.NoTicket, model.StateStopped, 72*time.Hour, false),
	}
	return newFixture(t, tickets, sessions)
}

// The rows of orderFixture in each group, latest activity first. The
// ticket row of stoppedTicket has the activity of "tied-stopped".
var (
	needsActionRows = []RowID{
		sessionRowID("asking-new"),
		sessionRowID("unread-idle"),
		sessionRowID("tied-unread"),
		sessionRowID("asking-read"),
		sessionRowID("asking-old"),
	}
	activeRows = []RowID{
		sessionRowID("working"),
		sessionRowID("read-idle"),
		sessionRowID("waiting"),
	}
	pastRows = []RowID{
		ticketRowID(unreadTicket),
		sessionRowID("tied-stopped"),
		sessionRowID("stopped-old"),
		ticketRowID(emptyTicket),
	}
)

func indexOf(t *testing.T, rows []printedRow, id RowID) int {
	t.Helper()
	index := slices.Index(rowIDs(rows), id)
	require.GreaterOrEqual(t, index, 0, "no row %q", id)
	return index
}

func requireOrder(t *testing.T, rows []printedRow, ids ...RowID) {
	t.Helper()
	for i := 1; i < len(ids); i++ {
		require.Less(t, indexOf(t, rows, ids[i-1]), indexOf(t, rows, ids[i]), "%q before %q", ids[i-1], ids[i])
	}
}

// requireAllBefore checks that every row of earlier comes before every
// row of later.
func requireAllBefore(t *testing.T, rows []printedRow, earlier, later []RowID) {
	t.Helper()
	for _, first := range earlier {
		for _, second := range later {
			requireOrder(t, rows, first, second)
		}
	}
}

func TestMainListHoldsEverySessionEveryTicketAndTwoActions(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, model.NoTicket)

	require.Len(t, rows, len(f.store.model.Sessions())+len(f.store.model.Tickets())+2)
	for _, s := range f.store.model.Sessions() {
		findRow(t, rows, sessionRowID(s.ID))
	}
	for _, ticket := range f.store.model.Tickets() {
		findRow(t, rows, ticketRowID(ticket.ID))
	}
	findRow(t, rows, newFreeRowID())
	findRow(t, rows, newFreeInRowID())
}

func TestAskingSessionNeedsActionWhetherReadOrNot(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	requireAllBefore(t, rows, []RowID{sessionRowID("asking-read"), sessionRowID("asking-old")}, activeRows)
}

func TestUnreadIdleSessionNeedsAction(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	requireAllBefore(t, rows, []RowID{sessionRowID("unread-idle"), sessionRowID("tied-unread")}, activeRows)
}

func TestAskingIsNotRankedAboveIdleInsideNeedsAction(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("unread-idle"), sessionRowID("asking-read"))
}

func TestReadIdleWorkingAndWaitingSessionsAreActive(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	requireAllBefore(t, rows, needsActionRows, activeRows)
	requireAllBefore(t, rows, activeRows, pastRows)
}

func TestTicketsAndStoppedSessionsArePast(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	requireAllBefore(t, rows, activeRows, append(slices.Clone(pastRows), ticketRowID(stoppedTicket)))
}

func TestEveryGroupPutsTheLatestActivityFirst(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	for _, group := range [][]RowID{needsActionRows, activeRows, pastRows} {
		requireOrder(t, rows, group...)
	}
}

func TestTicketIsNeverUnreadAndSortsByTheActivityOfItsSessions(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	requireOrder(t, rows, ticketRowID(unreadTicket), sessionRowID("tied-stopped"))
	require.Equal(t, indexOf(t, rows, sessionRowID("tied-stopped"))+1, indexOf(t, rows, ticketRowID(stoppedTicket)),
		"a ticket has the last activity of its sessions")
	for _, row := range rows {
		if kind, _, err := parseRowID(row.id); err == nil && kind == ticketRow {
			require.NotContains(t, row.text, unreadMark, "%q", row.text)
		}
	}
}

func TestActionRowsAreLast(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	require.Equal(t, []RowID{newFreeRowID(), newFreeInRowID()}, rowIDs(rows[len(rows)-2:]))
}

func TestGroupWinsOverTheOrderOfIDsAndOverActivity(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		session("z-asking", model.NoTicket, model.StateAsking, time.Hour, false),
		session("a-working", model.NoTicket, model.StateWorking, time.Second, false),
	})
	rows := printRows(t, f.list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("z-asking"), sessionRowID("a-working"))
}

func TestTicketListUsesTheSameGroups(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		session("stopped", ticket.ID, model.StateStopped, 10*time.Second, false),
		session("working", ticket.ID, model.StateWorking, 20*time.Second, false),
		session("read-idle", ticket.ID, model.StateIdle, time.Minute, false),
		session("unread-idle", ticket.ID, model.StateIdle, 2*time.Minute, true),
		session("asking-read", ticket.ID, model.StateAsking, time.Hour, false),
	})
	rows := printRows(t, f.list, ticket.ID)
	requireOrder(t, rows,
		sessionRowID("unread-idle"),
		sessionRowID("asking-read"),
		sessionRowID("working"),
		sessionRowID("read-idle"),
		sessionRowID("stopped"),
		newSessionRowID(ticket.ID),
	)
}

// withPriority returns the session with the session priority.
func withPriority(s model.Session, priority model.Priority) model.Session {
	s.Priority = priority
	return s
}

func TestHigherPriorityComesFirstInsideNeedsAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("old-blocker", model.NoTicket, model.StateAsking, time.Hour, true), model.PriorityBlocker),
		withPriority(session("new-major", model.NoTicket, model.StateIdle, time.Minute, true), model.PriorityMajor),
	})
	rows := printRows(t, f.list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("old-blocker"), sessionRowID("new-major"))
}

func TestHigherPriorityComesFirstAmongActiveSessions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("old-blocker", model.NoTicket, model.StateWaiting, time.Hour, false), model.PriorityBlocker),
		withPriority(session("new-major", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityMajor),
	})
	rows := printRows(t, f.list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("old-blocker"), sessionRowID("new-major"))
}

func TestLatestActivityBreaksATieOfPriority(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("old-asking", model.NoTicket, model.StateAsking, time.Hour, true), model.PriorityCritical),
		withPriority(session("new-asking", model.NoTicket, model.StateAsking, time.Minute, true), model.PriorityCritical),
		withPriority(session("old-working", model.NoTicket, model.StateWorking, time.Hour, false), model.PriorityCritical),
		withPriority(session("new-working", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityCritical),
	})
	rows := printRows(t, f.list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("new-asking"), sessionRowID("old-asking"))
	requireOrder(t, rows, sessionRowID("new-working"), sessionRowID("old-working"))
}

func TestGroupWinsOverPriority(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("active-blocker", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityBlocker),
		withPriority(session("asking-minor", model.NoTicket, model.StateAsking, time.Hour, false), model.PriorityMinor),
	})
	rows := printRows(t, f.list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("asking-minor"), sessionRowID("active-blocker"))
}

func TestPriorityDoesNotOrderThePastGroup(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("old-blocker", model.NoTicket, model.StateStopped, time.Hour, false), model.PriorityBlocker),
		withPriority(session("new-minor", model.NoTicket, model.StateStopped, time.Minute, false), model.PriorityMinor),
	})
	rows := printRows(t, f.list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("new-minor"), sessionRowID("old-blocker"))
}

func TestTicketListSortsByPriorityToo(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		withPriority(session("old-blocker", ticket.ID, model.StateWorking, time.Hour, false), model.PriorityBlocker),
		withPriority(session("new-minor", ticket.ID, model.StateWorking, time.Minute, false), model.PriorityMinor),
		session("new-default", ticket.ID, model.StateWorking, time.Second, false),
	})
	rows := printRows(t, f.list, ticket.ID)
	requireOrder(t, rows, sessionRowID("old-blocker"), sessionRowID("new-default"), sessionRowID("new-minor"))
}

func TestTiedSessionSortsByTheTicketPriority(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Priority: model.PriorityBlocker}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		withPriority(session("old-tied-minor", ticket.ID, model.StateWorking, time.Hour, false), model.PriorityMinor),
		withPriority(session("new-free-critical", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityCritical),
	})
	rows := printRows(t, f.list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("old-tied-minor"), sessionRowID("new-free-critical"))
}

func TestSessionRowShowsStateTicketNameAgeAndMark(t *testing.T) {
	t.Parallel()
	named := session("named", unreadTicket, model.StateIdle, 2*time.Minute, true)
	named.Name = "app-restart-notes"
	free := session("free", model.NoTicket, model.StateWorking, 3*time.Hour, false)
	f := newFixture(t, []model.Ticket{{ID: unreadTicket, Title: "T", Type: "Task"}}, []model.Session{named, free})
	rows := printRows(t, f.list, model.NoTicket)

	namedText := findRow(t, rows, sessionRowID(named.ID)).text
	for _, part := range []string{"idle", string(unreadTicket), named.Name, "2m", unreadMark} {
		require.Contains(t, namedText, part)
	}
	require.NotContains(t, namedText, named.PromptHead, "a name wins over the prompt")

	freeText := findRow(t, rows, sessionRowID(free.ID)).text
	for _, part := range []string{"working", noTicketMark, free.PromptHead, "3h"} {
		require.Contains(t, freeText, part)
	}
	require.NotContains(t, freeText, unreadMark)
}

var allStates = []model.SessionState{
	model.StateAsking, model.StateWorking, model.StateWaiting, model.StateIdle, model.StateStopped,
}

func TestEveryStateHasItsOwnGlyphAndEveryLiveStateItsOwnColor(t *testing.T) {
	t.Parallel()
	glyphs := map[string]bool{}
	for _, kind := range model.TicketKinds {
		_, hasGlyph := kindGlyphs[kind]
		require.Equal(t, kind != model.TicketKindOther, hasGlyph, "%q", kind)
		word, hasWord := kindWords[kind]
		require.Equal(t, hasGlyph, hasWord, "%q", kind)
		require.Regexp(t, `^[a-z]*$`, word, "%q", kind)
	}
	for _, glyph := range append(slices.Collect(maps.Values(kindGlyphs)), otherTicketGlyph) {
		require.Equal(t, 1, utf8.RuneCountInString(glyph), "%q", glyph)
		require.False(t, glyphs[glyph], "%q is shared", glyph)
		glyphs[glyph] = true
	}
	colors := map[string]bool{}
	for _, state := range allStates {
		style, exists := stateStyles[state]
		require.True(t, exists, "%q", state)
		require.Equal(t, 1, utf8.RuneCountInString(style.glyph), "%q", state)
		require.False(t, glyphs[style.glyph], "%q shares its glyph", state)
		glyphs[style.glyph] = true
		if state == model.StateStopped {
			continue
		}
		require.NotEmpty(t, style.color, "%q", state)
		require.False(t, colors[style.color], "%q shares its color", state)
		colors[style.color] = true
	}
}

func TestSessionRowStartsWithTheGlyphAndTheWordOfItsState(t *testing.T) {
	t.Parallel()
	var sessions []model.Session
	for _, state := range allStates {
		sessions = append(sessions, session(string(state), unreadTicket, state, time.Minute, false))
	}
	f := newFixture(t, []model.Ticket{{ID: unreadTicket, Title: "T", Type: "Task"}}, sessions)
	for _, list := range []model.TicketID{model.NoTicket, unreadTicket} {
		rows := printRows(t, f.list, list)
		for _, state := range allStates {
			text := withoutColors(findRow(t, rows, sessionRowID(model.SessionID(state))).text)
			require.True(t, strings.HasPrefix(text, stateStyles[state].glyph+" "+string(state)), "%q", text)
		}
	}
}

func TestUnreadMarkStandsInItsOwnColorBetweenTheStateAndTheAge(t *testing.T) {
	t.Parallel()
	unread := session("unread", unreadTicket, model.StateIdle, time.Minute, true)
	f := newFixture(t, []model.Ticket{{ID: unreadTicket, Title: "T", Type: "Task"}}, []model.Session{unread})
	rows := printRows(t, f.list, model.NoTicket)
	text := findRow(t, rows, sessionRowID(unread.ID)).text
	require.Contains(t, text, unreadColor+unreadMark+colorReset)
	plain := withoutColors(text)
	require.Less(t, strings.Index(plain, string(model.StateIdle)), strings.Index(plain, unreadMark), "%q", plain)
	require.Less(t, strings.Index(plain, unreadMark), strings.Index(plain, age(unread.StateSince, testNow)), "%q", plain)
	header := headerText(mainColumns(f.store.model, testWidth))
	headerColumn := len(cells(header[:strings.Index(header, "TICKET")]))
	rowColumn := len(cells(plain[:strings.Index(plain, string(unreadTicket))]))
	require.Equal(t, headerColumn, rowColumn, "%q", plain)
}

func TestRowsThatNeedNothingAreQuietAndLiveRowsAreNot(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, model.NoTicket)
	quietRows := []RowID{sessionRowID("stopped-old"), sessionRowID("tied-stopped")}
	for _, ticket := range f.store.model.Tickets() {
		quietRows = append(quietRows, ticketRowID(ticket.ID))
	}
	for _, id := range quietRows {
		text := findRow(t, rows, id).text
		outside := strings.TrimSpace(textOutside(text, quietColor))
		require.True(t, isTicketGlyph(outside) || outside == stateStyles[model.StateStopped].glyph, "%q", text)
	}
	for _, id := range []model.SessionID{"asking-new", "working", "read-idle"} {
		text := findRow(t, rows, sessionRowID(id)).text
		require.NotEmpty(t, strings.TrimSpace(withoutColors(textOutside(text, quietColor))), "%q", text)
		live, _ := f.store.model.Session(id)
		quietPart, _, isClosed := strings.Cut(text[strings.Index(text, quietColor):], colorReset)
		require.True(t, isClosed, "%q: the age is quiet", text)
		require.Equal(t, age(live.StateSince, testNow), strings.TrimSpace(withoutColors(quietPart)), "%q: the age is quiet", text)
	}
}

// textOutside returns the text without the parts painted in the color.
func textOutside(text, color string) string {
	var outside strings.Builder
	for {
		before, painted, isFound := strings.Cut(text, color)
		outside.WriteString(before)
		if !isFound {
			return outside.String()
		}
		_, text, _ = strings.Cut(painted, colorReset)
	}
}

func TestLiveSessionRowShowsThePaneTitleAsItIs(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task"}
	titled := session("titled", ticket.ID, model.StateIdle, time.Minute, false)
	titled.Name = "name-of-titled"
	untitled := session("untitled", ticket.ID, model.StateIdle, time.Minute, false)
	untitled.Name = "name-of-untitled"
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{titled, untitled})
	f.screen.titles[titled.InstanceID] = "✳ pane title"
	f.screen.titles[untitled.InstanceID] = ""

	for _, list := range []model.TicketID{model.NoTicket, ticket.ID} {
		rows := printRows(t, f.list, list)
		titledText := findRow(t, rows, sessionRowID(titled.ID)).text
		require.Contains(t, titledText, "✳ pane title")
		require.NotContains(t, titledText, titled.Name)
		untitledText := findRow(t, rows, sessionRowID(untitled.ID)).text
		require.NotContains(t, untitledText, untitled.Name, "an empty pane title stays empty")
		require.NotContains(t, untitledText, untitled.PromptHead)
	}
}

func TestSessionRowWithoutALivePaneShowsTheDisplayName(t *testing.T) {
	t.Parallel()
	paneless := session("paneless", model.NoTicket, model.StateIdle, time.Minute, false)
	paneless.Name = "name-of-paneless"
	stopped := session("stopped", model.NoTicket, model.StateStopped, time.Minute, false)
	stopped.Name = "name-of-stopped"
	f := newFixture(t, nil, []model.Session{paneless, stopped})

	rows := printRows(t, f.list, model.NoTicket)
	require.Contains(t, findRow(t, rows, sessionRowID(paneless.ID)).text, paneless.Name)
	require.Contains(t, findRow(t, rows, sessionRowID(stopped.ID)).text, stopped.Name)
}

func TestTicketRowStartsWithTheGlyphAndTheWordOfItsKindThenShowsItsIDAndTitle(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, model.NoTicket)
	for _, ticket := range f.store.model.Tickets() {
		text := withoutColors(findRow(t, rows, ticketRowID(ticket.ID)).text)
		require.True(t, strings.HasPrefix(text, kindGlyphs[ticket.Kind]+" "+kindWords[ticket.Kind]), "%q", text)
		for _, part := range []string{string(ticket.ID), ticket.Title} {
			require.Contains(t, text, part)
		}
	}
}

func TestTicketOfTheOtherKindShowsItsTypeAndALongTypeIsCutInPlace(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Improvement of everything", Kind: model.TicketKindOther}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		session("free", model.NoTicket, model.StateWorking, time.Minute, false),
	})
	rows := printRows(t, f.list, model.NoTicket)
	text := withoutColors(findRow(t, rows, ticketRowID(ticket.ID)).text)
	require.True(t, strings.HasPrefix(text, otherTicketGlyph+" improv"), "%q", text)
	require.Contains(t, text, ellipsis)
	sessionText := withoutColors(findRow(t, rows, sessionRowID("free")).text)
	require.Len(t, cells(text), len(cells(sessionText)), "%q", text)
}

func TestActionRowStartsWithAPlusAndHasItsOwnColor(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	for _, ticket := range []model.TicketID{model.NoTicket, stoppedTicket} {
		for _, row := range printRows(t, f.list, ticket) {
			kind, _, err := parseRowID(row.id)
			require.NoError(t, err)
			if kind == sessionRow || kind == ticketRow {
				require.NotContains(t, withoutColors(row.text), actionMark, "%q", row.text)
				continue
			}
			require.True(t, strings.HasPrefix(row.text, actionColor+"+ "), "%q", row.text)
			require.True(t, strings.HasSuffix(row.text, colorReset), "%q", row.text)
		}
	}
}

func TestLongTicketIDIsNeverCutAndTheColumnsStayAligned(t *testing.T) {
	t.Parallel()
	long := model.Ticket{ID: "VERYLONGPROJECT-1234567", Title: "Long key", Type: "Task"}
	f := newFixture(t, []model.Ticket{long}, []model.Session{
		session("tied", long.ID, model.StateIdle, time.Minute, false),
		session("free", model.NoTicket, model.StateWorking, time.Minute, false),
	})
	rows := printRows(t, f.list, model.NoTicket)
	for _, id := range []RowID{sessionRowID("tied"), ticketRowID(long.ID)} {
		require.Contains(t, findRow(t, rows, id).text, string(long.ID))
	}
	lines := tableLines(t, f.list, model.NoTicket, testWidth)
	nameStart := utf8.RuneCountInString(lines[0][:strings.Index(lines[0], nameHeader)])
	for _, line := range lines[1:] {
		runes := cells(line)
		require.Equal(t, ' ', runes[nameStart-1], "%q", line)
		require.NotEqual(t, ' ', runes[nameStart], "%q", line)
	}
}

func TestStatusColumnsComeFirstAndTheNameComesLast(t *testing.T) {
	t.Parallel()
	unread := session("unread", unreadTicket, model.StateIdle, time.Minute, true)
	unread.Name = "app-restart-notes"
	f := newFixture(t, []model.Ticket{{ID: unreadTicket, Title: "T", Type: "Task"}}, []model.Session{unread})
	for list, middle := range map[model.TicketID][]column{
		model.NoTicket: mainColumns(f.store.model, testWidth),
		unreadTicket:   ticketListColumns(testWidth),
	} {
		require.Equal(t, nameHeader, middle[len(middle)-1].name, "%q", list)
		header, rows := printTable(t, f.list, list, testWidth)
		names := []string{stateHeader, unreadMark, priorityHeader, ageHeader}
		for _, c := range middle {
			names = append(names, c.name)
		}
		for i := 1; i < len(names); i++ {
			require.Less(t, strings.Index(header.text, names[i-1]), strings.Index(header.text, names[i]), "%q", header.text)
		}
		text := withoutColors(findRow(t, rows, sessionRowID(unread.ID)).text)
		parts := []string{unreadMark, age(unread.StateSince, testNow), unread.Name}
		for i := 1; i < len(parts); i++ {
			require.Less(t, strings.Index(text, parts[i-1]), strings.Index(text, parts[i]), "%q", text)
		}
		require.True(t, strings.HasSuffix(strings.TrimRight(text, " "), columnGap+unread.Name), "%q", text)
	}
}

func TestRowsStartWithAHeaderThatNamesTheColumns(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	for _, list := range []model.TicketID{model.NoTicket, unreadTicket, emptyTicket} {
		header, _ := printTable(t, f.list, list, testWidth)
		for _, name := range []string{stateHeader, priorityHeader, nameHeader, ageHeader} {
			require.Contains(t, header.text, name, "%q", list)
		}
	}
}

func TestTicketListHoldsTheSessionsOfTheTicketAndItsActions(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, unreadTicket)
	require.Equal(t, []RowID{
		sessionRowID("tied-unread"), sessionRowID("asking-read"),
		newSessionRowID(unreadTicket), newSessionInRowID(unreadTicket), updateTicketRowID(unreadTicket),
	}, rowIDs(rows))
	askingText := findRow(t, rows, sessionRowID("asking-read")).text
	require.Contains(t, askingText, "prompt of asking-read")
	require.NotContains(t, askingText, string(unreadTicket))

	rows = printRows(t, f.list, emptyTicket)
	require.Equal(t, []RowID{newSessionRowID(emptyTicket), newSessionInRowID(emptyTicket), updateTicketRowID(emptyTicket), forgetTicketRowID(emptyTicket)}, rowIDs(rows),
		"only a ticket without sessions can be forgotten")

	rows = printRows(t, f.list, stoppedTicket)
	require.Contains(t, rowIDs(rows), updateTicketRowID(stoppedTicket))
	require.NotContains(t, rowIDs(rows), forgetTicketRowID(stoppedTicket), "a stopped session still holds its ticket")

	err := f.list.Rows(context.Background(), &bytes.Buffer{}, "PROJ-9999", testWidth, testNow)
	require.ErrorIs(t, err, model.ErrUnknownTicket)
}

func TestSessionRowsAreLabeledWithTheirDirectoryAndOtherRowsAreNot(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	nested := session("nested", ticket.ID, model.StateIdle, time.Minute, false)
	nested.WorkDir = "/home/user/src/minime"
	slashed := session("slashed", model.NoTicket, model.StateStopped, time.Hour, false)
	slashed.WorkDir = "/home/user/my project/"
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{nested, slashed})

	for _, list := range []model.TicketID{model.NoTicket, ticket.ID} {
		header, rows := printTable(t, f.list, list, testWidth)
		require.Empty(t, header.label, "%q", list)
		for _, row := range rows {
			kind, _, err := parseRowID(row.id)
			require.NoError(t, err)
			if kind != sessionRow {
				require.Empty(t, row.label, "%q", row.id)
			}
		}
	}
	rows := printRows(t, f.list, model.NoTicket)
	require.Equal(t, "directory: minime/", findRow(t, rows, sessionRowID(nested.ID)).label)
	require.Equal(t, "directory: my project/", findRow(t, rows, sessionRowID(slashed.ID)).label)
	require.Equal(t, "directory: minime/", findRow(t, printRows(t, f.list, ticket.ID), sessionRowID(nested.ID)).label)
}

func TestTextFromOutsideCannotBreakARow(t *testing.T) {
	t.Parallel()
	const hostile = "a\tb\nc\r\x1b[31md\x1b]0;e\x07\x00f\xe2\x80\xaeg h\x9bi"
	ticket := model.Ticket{ID: "PROJ-1\t2", Title: hostile, Type: model.TicketType(hostile)}
	named := session("named\tid\n", ticket.ID, model.StateIdle, time.Minute, true)
	named.Name = hostile
	prompted := session("prompted", model.NoTicket, model.StateAsking, time.Minute, false)
	prompted.PromptHead = hostile
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{named, prompted})

	for _, list := range []model.TicketID{model.NoTicket, ticket.ID} {
		rows := printRows(t, f.list, list)
		texts := ticketHeader(ticket, testHomeDir, false)
		for _, row := range rows[:len(rows)-1] {
			texts = append(texts, row.text)
		}
		for _, text := range texts {
			for _, r := range withoutColors(text) {
				require.Falsef(t, r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == rightToLeftOverride || r == lineSeparator, "%q keeps %U", text, r)
			}
		}
		_, value, err := parseRowID(rows[0].id)
		require.NoError(t, err)
		require.Contains(t, []string{string(named.ID), string(prompted.ID)}, value)
	}
	prompt := ticketPrompt(ticket.ID, directoryPrompt)
	require.NotContains(t, prompt, "\n")
	require.NotContains(t, prompt, "\x1b")
	require.NotContains(t, prompt, FieldSeparator)
}

// tableFixture holds sessions and tickets with long texts and a long
// ticket ID. Every name is cut in a narrow table.
func tableFixture(t *testing.T) (fixture, model.TicketID) {
	t.Helper()
	long := model.Ticket{ID: "VERYLONGPROJECT-1234567", Title: strings.Repeat("long title ", 30), Type: "Improvement of everything"}
	named := session("named", long.ID, model.StateWaiting, time.Minute, true)
	named.Name = strings.Repeat("long name ", 30)
	base := orderFixture(t).store.model
	return newFixture(t, append(base.Tickets(), long), append(base.Sessions(), named)), long.ID
}

func TestHeaderAndObjectRowsFillTheWidthAboveTheMinimum(t *testing.T) {
	t.Parallel()
	f, long := tableFixture(t)
	for _, list := range []model.TicketID{model.NoTicket, long, unreadTicket} {
		minimum := 0
		for _, width := range []int{0, 30, 75, 100, 160, 250} {
			lines := tableLines(t, f.list, list, width)
			if width == 0 {
				minimum = len(cells(lines[0]))
			}
			for _, line := range lines {
				require.Len(t, cells(line), max(width, minimum), "width %d: %q", width, line)
			}
		}
	}
}

func TestNameIsNeverNarrowerThanItsMinimum(t *testing.T) {
	t.Parallel()
	f, long := tableFixture(t)
	named, _ := f.store.model.Session("named")
	for _, list := range []model.TicketID{model.NoTicket, long} {
		_, narrow := printTable(t, f.list, list, 0)
		text := withoutColors(findRow(t, narrow, sessionRowID(named.ID)).text)
		require.True(t, strings.HasSuffix(text, columnGap+cut(named.Name, minimumNameWidth)), "%q", text)
		require.NotContains(t, text, cut(named.Name, minimumNameWidth+1), "%q", text)
	}
}

func TestAgeUsesTheLargestWholeUnit(t *testing.T) {
	t.Parallel()
	for elapsed, unit := range map[time.Duration]string{
		10 * time.Second: "s",
		90 * time.Second: "m",
		90 * time.Minute: "h",
		50 * time.Hour:   "d",
		-time.Minute:     "s",
	} {
		text := strings.TrimSpace(age(testNow.Add(-elapsed), testNow))
		require.True(t, strings.HasSuffix(text, unit), "%v: %q", elapsed, text)
		require.LessOrEqual(t, len(age(testNow.Add(-elapsed), testNow)), ageWidth)
	}
	require.Equal(t, noTicketMark, strings.TrimSpace(age(time.Time{}, testNow)))
}

// frameColumn is a column of a table as a test sees it. The frame and
// the middle columns are all frameColumns. The gap comes before the
// column. The first column has no gap.
type frameColumn struct {
	name           string
	width          int
	gap            string
	isRightAligned bool
}

// tableColumns returns every column of a table with the middle columns.
func tableColumns(middle []column) []frameColumn {
	all := []frameColumn{
		{name: stateHeader, width: stateWordWidth},
		{name: unreadMark, width: markWidth, gap: markGap},
		{name: priorityHeader, width: priorityWidth, gap: markGap},
		{name: ageHeader, width: ageWidth, gap: markGap, isRightAligned: true},
	}
	for _, c := range middle {
		all = append(all, frameColumn{name: c.name, width: c.width, gap: columnGap})
	}
	return all
}

// columnStarts returns the first cell of each column. The glyph and one
// space come before the first column.
func columnStarts(all []frameColumn) []int {
	starts := make([]int, 0, len(all))
	start := glyphWidth + 1
	for i, c := range all {
		if i > 0 {
			start += all[i-1].width + len(c.gap)
		}
		starts = append(starts, start)
	}
	return starts
}

func TestHeaderAndObjectRowsOfBothTablesShareTheColumnBoundaries(t *testing.T) {
	t.Parallel()
	long := model.Ticket{ID: "VERYLONGPROJECT-1234567", Title: "Long key", Type: "Improvement of everything"}
	base := orderFixture(t).store.model
	f := newFixture(t, append(base.Tickets(), long), append(append(base.Sessions(),
		session("long-unread", long.ID, model.StateWaiting, time.Minute, true),
		session("long-stopped", long.ID, model.StateStopped, time.Hour, false),
	), sessionsOfEveryPriority(long.ID)...))
	for list, middle := range map[model.TicketID][]column{
		model.NoTicket: mainColumns(f.store.model, testWidth),
		long.ID:        ticketListColumns(testWidth),
		unreadTicket:   ticketListColumns(testWidth),
	} {
		lines := tableLines(t, f.list, list, testWidth)
		all := tableColumns(middle)
		starts := columnStarts(all)
		lastColumn := len(all) - 1
		for _, line := range lines {
			runes := cells(line)
			require.Len(t, runes, starts[lastColumn]+all[lastColumn].width, "%q", line)
			for i, c := range all[1:] {
				start := starts[i+1]
				require.Equal(t, c.gap, string(runes[start-len(c.gap):start]), "%q", line)
			}
		}
		header := cells(lines[0])
		for i, c := range all {
			nameWidth := utf8.RuneCountInString(c.name)
			nameStart := starts[i]
			if c.isRightAligned {
				nameStart += c.width - nameWidth
			}
			require.Equal(t, c.name, string(header[nameStart:nameStart+nameWidth]), "%q", c.name)
		}
	}
}

func TestEveryStateWordAndKindWordFitsTheStateColumn(t *testing.T) {
	t.Parallel()
	for state := range stateStyles {
		require.LessOrEqual(t, utf8.RuneCountInString(string(state)), stateWordWidth, "%q", state)
	}
	for kind := range kindGlyphs {
		_, word := ticketStyle(model.Ticket{ID: "PROJ-1", Kind: kind})
		require.LessOrEqual(t, utf8.RuneCountInString(word), stateWordWidth, "%q", word)
	}
}

var allPriorities = append([]model.Priority{model.NoPriority}, model.Priorities...)

// sessionsOfEveryPriority returns a live and a stopped session of each
// priority. Each is tied to the ticket.
func sessionsOfEveryPriority(ticket model.TicketID) []model.Session {
	var sessions []model.Session
	for _, priority := range allPriorities {
		name := "priority-" + string(priority)
		sessions = append(sessions,
			withPriority(session(name+"-live", ticket, model.StateWorking, time.Minute, true), priority),
			withPriority(session(name+"-stopped", ticket, model.StateStopped, time.Hour, false), priority),
		)
	}
	return sessions
}

// priorityCellText returns the text of the priority cell as a row shows it.
func priorityCellText(priority model.Priority) string {
	style := priorityStyles[priority]
	return paint(style.color, fit(style.symbol, priorityWidth))
}

// priorityCell returns the priority cell of a row without its color.
func priorityCell(text string) string {
	all := tableColumns(nil)
	start := columnStarts(all)[slices.IndexFunc(all, func(c frameColumn) bool { return c.name == priorityHeader })]
	return string(cells(withoutColors(text))[start : start+priorityWidth])
}

func TestEveryPriorityHasItsOwnCellText(t *testing.T) {
	t.Parallel()
	texts := map[string]model.Priority{}
	for _, priority := range allPriorities {
		text := priorityCellText(priority)
		if other, isShared := texts[text]; isShared {
			require.ElementsMatch(t, []model.Priority{model.NoPriority, model.PriorityMajor}, []model.Priority{other, priority})
			require.Empty(t, strings.TrimSpace(text))
			continue
		}
		texts[text] = priority
	}
	for _, priority := range model.Priorities {
		_, exists := priorityStyles[priority]
		require.True(t, exists, "%q", priority)
	}
}

func TestMajorShowsABlankCell(t *testing.T) {
	t.Parallel()
	require.Empty(t, priorityStyles[model.PriorityMajor].symbol)
}

func TestEveryPrioritySymbolFitsItsCell(t *testing.T) {
	t.Parallel()
	for priority, style := range priorityStyles {
		require.LessOrEqual(t, utf8.RuneCountInString(style.symbol), priorityWidth, "%q", priority)
	}
}

func TestNoPrioritySymbolUsesTheUnreadColor(t *testing.T) {
	t.Parallel()
	for priority, style := range priorityStyles {
		require.NotEqual(t, unreadColor, style.color, "%q", priority)
	}
}

func TestPriorityCellStandsBetweenTheMarkAndTheAge(t *testing.T) {
	t.Parallel()
	blocker := withPriority(session("blocker", model.NoTicket, model.StateIdle, time.Minute, true), model.PriorityBlocker)
	f := newFixture(t, nil, []model.Session{blocker})
	plain := withoutColors(findRow(t, printRows(t, f.list, model.NoTicket), sessionRowID(blocker.ID)).text)
	symbol := priorityStyles[model.PriorityBlocker].symbol
	require.Less(t, strings.Index(plain, unreadMark), strings.Index(plain, symbol), "%q", plain)
	require.Less(t, strings.Index(plain, symbol), strings.Index(plain, age(blocker.StateSince, testNow)), "%q", plain)
}

func TestRowsWithPrioritiesKeepTheFullWidth(t *testing.T) {
	t.Parallel()
	var tickets []model.Ticket
	for _, priority := range allPriorities {
		tickets = append(tickets, model.Ticket{ID: model.TicketID("PROJ-" + string(priority)), Title: "T", Type: "Task", Priority: priority})
	}
	f := newFixture(t, tickets, sessionsOfEveryPriority(tickets[0].ID))
	for _, list := range []model.TicketID{model.NoTicket, tickets[0].ID} {
		minimum := 0
		for _, width := range []int{0, 75, 160} {
			lines := tableLines(t, f.list, list, width)
			if width == 0 {
				minimum = len(cells(lines[0]))
			}
			for _, line := range lines {
				require.Len(t, cells(line), max(width, minimum), "width %d: %q", width, line)
			}
		}
	}
}

func TestTiedSessionShowsTheTicketPriority(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Priority: model.PriorityCritical}
	tied := withPriority(session("tied", ticket.ID, model.StateWorking, time.Minute, false), model.PriorityMinor)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{tied})
	for _, list := range []model.TicketID{model.NoTicket, ticket.ID} {
		text := findRow(t, printRows(t, f.list, list), sessionRowID(tied.ID)).text
		require.Equal(t, priorityStyles[model.PriorityCritical].symbol, priorityCell(text), "%q", text)
	}
}

func TestFreeSessionShowsItsOwnPriority(t *testing.T) {
	t.Parallel()
	free := withPriority(session("free", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityBlocker)
	f := newFixture(t, nil, []model.Session{free})
	text := findRow(t, printRows(t, f.list, model.NoTicket), sessionRowID(free.ID)).text
	require.Equal(t, priorityStyles[model.PriorityBlocker].symbol, priorityCell(text), "%q", text)
}

func TestTicketRowShowsTheTicketPriority(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Priority: model.PriorityCritical}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	text := findRow(t, printRows(t, f.list, model.NoTicket), ticketRowID(ticket.ID)).text
	require.Equal(t, priorityStyles[model.PriorityCritical].symbol, priorityCell(text), "%q", text)
}

func TestTicketWithoutPriorityShowsABlankCell(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	text := findRow(t, printRows(t, f.list, model.NoTicket), ticketRowID(ticket.ID)).text
	require.Equal(t, " ", priorityCell(text), "%q", text)
}

func TestQuietRowKeepsTheColorOfItsSymbol(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "Title of the ticket", Type: "Task", Priority: model.PriorityCritical}
	stopped := withPriority(session("stopped", model.NoTicket, model.StateStopped, time.Minute, false), model.PriorityBlocker)
	stopped.Name = "name-of-stopped"
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{stopped})
	rows := printRows(t, f.list, model.NoTicket)
	for id, quiet := range map[RowID]struct {
		priority model.Priority
		name     string
	}{
		sessionRowID(stopped.ID): {model.PriorityBlocker, stopped.Name},
		ticketRowID(ticket.ID):   {model.PriorityCritical, ticket.Title},
	} {
		text := findRow(t, rows, id).text
		require.Contains(t, text, priorityCellText(quiet.priority), "%q", text)
		require.Contains(t, text, quiet.name, "%q", text)
		require.NotContains(t, textOutside(text, quietColor), quiet.name, "%q: the name stays dim", text)
	}
}

func TestTicketHeaderShowsTheKindThePriorityAndTheTitleThenABlankLine(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "Checkout drops a promo code", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityCritical}
	header := ticketHeader(ticket, testHomeDir, false)
	require.Len(t, header, 3)
	style, word := ticketStyle(ticket)
	facts := withoutColors(header[0])
	require.True(t, strings.HasPrefix(facts, style.glyph+" "+word), "%q", facts)
	require.Less(t, strings.Index(facts, word), strings.Index(facts, string(ticket.Priority)), "%q", facts)
	require.NotContains(t, facts, string(ticket.ID), "the prompt names the ticket")
	require.Equal(t, ticket.Title, header[1])
	require.Empty(t, header[2])
}

func TestTicketHeaderShowsThePriorityInTheColorOfItsCell(t *testing.T) {
	t.Parallel()
	for _, priority := range model.Priorities {
		ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Kind: model.TicketKindTask, Priority: priority}
		style := priorityStyles[priority]
		text := strings.TrimSpace(style.symbol + " " + string(priority))
		require.Contains(t, ticketHeader(ticket, testHomeDir, false)[0], paint(style.color, text), "%q", priority)
	}
}

func TestTicketHeaderWithoutPriorityShowsOnlyTheKind(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Kind: model.TicketKindTask}
	style, word := ticketStyle(ticket)
	require.Equal(t, style.glyph+" "+word, ticketHeader(ticket, testHomeDir, false)[0])
}

func TestTicketHeaderOfTheOtherKindShowsItsType(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Incident", Kind: model.TicketKindOther}
	facts := ticketHeader(ticket, testHomeDir, false)[0]
	require.True(t, strings.HasPrefix(facts, otherTicketGlyph+" incident"), "%q", facts)
}

func TestTicketHeaderShowsTheDirectoryAfterThePriorityWithHomeAsTilde(t *testing.T) {
	t.Parallel()
	for workDir, wanted := range map[string]string{
		testHomeDir + "/src/project": "~/src/project",
		testHomeDir:                  "~",
		"/opt/tools":                 "/opt/tools",
		testHomeDir + "x/src":        testHomeDir + "x/src",
	} {
		ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Kind: model.TicketKindTask, Priority: model.PriorityCritical, WorkDir: workDir}
		facts := withoutColors(ticketHeader(ticket, testHomeDir, false)[0])
		require.True(t, strings.HasSuffix(facts, columnGap+wanted), "%q", facts)
		require.Less(t, strings.Index(facts, string(ticket.Priority)), strings.LastIndex(facts, wanted), "%q", facts)
		require.NotContains(t, facts, missingMark)
	}
}

func TestTicketHeaderCutsALongDirectoryAtItsStart(t *testing.T) {
	t.Parallel()
	end := "/the-end-of-the-path"
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Kind: model.TicketKindTask, WorkDir: "/" + strings.Repeat("long/", 40) + end}
	facts := ticketHeader(ticket, testHomeDir, false)[0]
	require.True(t, strings.HasSuffix(facts, end), "%q", facts)
	shown := facts[strings.LastIndex(facts, columnGap)+len(columnGap):]
	require.Equal(t, maxHeaderDirectoryWidth, utf8.RuneCountInString(shown), "%q", shown)
	require.True(t, strings.HasPrefix(shown, ellipsis), "%q", shown)
}

func TestTicketHeaderCleansAndMarksAMissingDirectory(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Kind: model.TicketKindTask, WorkDir: "/a\nb\x1b[31mred"}
	clean := ticketHeader(ticket, testHomeDir, false)[0]
	require.Contains(t, clean, cleanLine(ticket.WorkDir))
	require.NotContains(t, clean, "\n")
	require.NotContains(t, clean, missingMark)
	missing := withoutColors(ticketHeader(ticket, testHomeDir, true)[0])
	require.True(t, strings.HasSuffix(missing, cleanLine(ticket.WorkDir)+markGap+missingMark), "%q", missing)
}

func TestRowsShowTheModelAfterARefresh(t *testing.T) {
	t.Parallel()
	working := session("working", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{working})
	f.refresher.change = func() {
		require.NoError(t, f.store.Update(context.Background(), func(m *model.Model) error {
			return m.StartSession("added", "/work/added", model.NoTicket, "i-added", testNow)
		}))
	}

	rows := printRows(t, f.list, model.NoTicket)

	require.Equal(t, 1, f.refresher.calls)
	require.Contains(t, rowIDs(rows), sessionRowID("added"))
}

func TestRowsAfterAFailedRefreshShowTheStoredModelAndReturnTheError(t *testing.T) {
	t.Parallel()
	working := session("working", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{working})
	f.refresher.err = errFake
	var output bytes.Buffer

	err := f.list.Rows(context.Background(), &output, model.NoTicket, testWidth, testNow)

	require.ErrorIs(t, err, errFake)
	require.Contains(t, rowIDs(parseRows(t, output.String())), sessionRowID("working"))
}
