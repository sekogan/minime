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
	id   RowID
	text string
}

const testWidth = 120

const testHeight = 40

// printTable returns the header line and the rows that WriteRows prints.
func printTable(t *testing.T, list *List, shown Menu, width int) (printedRow, []printedRow) {
	t.Helper()
	var output bytes.Buffer
	require.NoError(t, list.WriteRows(context.Background(), &output, shown.Mode, shown.TicketID, width, testNow))
	require.True(t, strings.HasSuffix(output.String(), "\n"))
	rows := parseRows(t, output.String())
	return rows[0], rows[1:]
}

func parseRows(t *testing.T, output string) []printedRow {
	t.Helper()
	var rows []printedRow
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
		fields := strings.Split(line, FieldSeparator)
		require.Len(t, fields, 2, "%q", line)
		rows = append(rows, printedRow{id: RowID(fields[0]), text: fields[1]})
	}
	require.NotEmpty(t, rows)
	return rows
}

// tableLines returns the header and the object rows that WriteRows prints for
// the width. It leaves out the command rows, the colors and the whole ticket ID
// at the end of a row.
func tableLines(t *testing.T, list *List, shown Menu, width int) []string {
	t.Helper()
	header, rows := printTable(t, list, shown, width)
	lines := []string{header.text}
	for _, row := range rows {
		text := withoutColors(row.text)
		kind, value, err := parseRowID(row.id)
		require.NoError(t, err)
		if kind == ticketRow && utf8.RuneCountInString(value) > ticketWidth {
			require.True(t, strings.HasSuffix(text, columnGap+value), "%q", text)
			text = strings.TrimSuffix(text, columnGap+value)
		}
		if !strings.HasPrefix(text, commandMark) {
			lines = append(lines, text)
		}
	}
	return lines
}

func sessionsTableOf(f fixture) table {
	return sessionsTable(f.list.projectNames(f.store.allSessions()), testWidth)
}

func ticketListTableOf(f fixture, ticketID model.TicketID) table {
	return ticketListTable(f.list.projectNames(f.store.linkedSessions(ticketID)), testWidth)
}

// printRows returns the rows that WriteRows prints after the header line.
func printRows(t *testing.T, list *List, shown Menu) []printedRow {
	t.Helper()
	_, rows := printTable(t, list, shown, testWidth)
	return rows
}

var ownColors = strings.NewReplacer(
	commandColor, "", askingColor, "", workingColor, "", waitingColor, "", pendingColor, "",
	readyColor, "", unreadColor, "", quietColor, "", promptColor, "", blockerColor, "",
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
	if string(r) == otherTicketGlyph || slices.Contains(slices.Collect(maps.Values(kindGlyphs)), string(r)) {
		return true
	}
	for _, style := range stateStyles {
		if string(r) == style.glyph {
			return true
		}
	}
	return false
}

// ticketListOf returns the ticket list of the ticket. The view of a
// ticket list does not change its rows.
func ticketListOf(ticketID model.TicketID) Menu {
	return ticketList(ticketID, SessionsView)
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
// overlaps that of another group.
func orderFixture(t *testing.T) fixture {
	t.Helper()
	tickets := []model.Ticket{
		{ID: unreadTicket, Title: "Notes of the restart", Type: "Technical task", Kind: model.TicketKindTask},
		{ID: stoppedTicket, Title: "Add export to CSV", Type: "Task", Kind: model.TicketKindTask},
		{ID: emptyTicket, Title: "Login timeout on retry", Type: "Bug", Kind: model.TicketKindBug},
	}
	sessions := []model.Session{
		session("asking-new", model.NoTicket, model.StateAsking, time.Minute, true),
		session("unread-ready", model.NoTicket, model.StateReady, 2*time.Minute, true),
		session("linked-unread", unreadTicket, model.StateReady, 3*time.Minute, true),
		session("asking-read", unreadTicket, model.StateAsking, 30*time.Minute, false),
		session("asking-old", model.NoTicket, model.StateAsking, time.Hour, true),
		session("read-ready", model.NoTicket, model.StateReady, 5*time.Minute, false),
		session("read-ready-old", model.NoTicket, model.StateReady, 20*time.Minute, false),
		session("working", model.NoTicket, model.StateWorking, 30*time.Second, false),
		session("waiting", model.NoTicket, model.StateWaiting, 10*time.Minute, false),
		session("linked-stopped", stoppedTicket, model.StateStopped, 7*time.Minute, false),
		session("stopped-old", model.NoTicket, model.StateStopped, 72*time.Hour, false),
	}
	return newFixture(t, tickets, sessions)
}

// The rows of orderFixture in each group, in the order of the list.
var (
	needsActionRows = []RowID{
		sessionRowID("asking-old"),
		sessionRowID("asking-read"),
		sessionRowID("linked-unread"),
		sessionRowID("unread-ready"),
		sessionRowID("asking-new"),
	}
	readyRows = []RowID{
		sessionRowID("read-ready-old"),
		sessionRowID("read-ready"),
	}
	busyRows = []RowID{
		sessionRowID("working"),
		sessionRowID("waiting"),
	}
	pastRows = []RowID{
		sessionRowID("linked-stopped"),
		sessionRowID("stopped-old"),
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

func requireAllBefore(t *testing.T, rows []printedRow, earlier, later []RowID) {
	t.Helper()
	for _, first := range earlier {
		for _, second := range later {
			requireOrder(t, rows, first, second)
		}
	}
}

func TestSessionsViewHoldsEverySessionAndOneCommand(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, sessionsMenu)

	require.Len(t, rows, len(f.store.allSessions())+1)
	for _, s := range f.store.allSessions() {
		findRow(t, rows, sessionRowID(s.ID))
	}
	findRow(t, rows, startFreeSessionRowID())
}

func TestTicketsViewHoldsOnlyEveryTicket(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, ticketsMenu)

	require.Len(t, rows, len(f.store.allTickets()))
	for _, ticket := range f.store.allTickets() {
		findRow(t, rows, ticketRowID(ticket.ID))
	}
}

func TestRowsRejectAModeThatIsNotAView(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	for _, mode := range []Mode{"", RecentDirectories, AllDirectories, "other"} {
		for _, ticketID := range []model.TicketID{model.NoTicket, unreadTicket} {
			err := f.list.WriteRows(context.Background(), &bytes.Buffer{}, mode, ticketID, testWidth, testNow)
			require.ErrorIs(t, err, errBadMode, "%q", mode)
		}
	}
}

func TestAskingSessionNeedsActionWhetherReadOrNot(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, sessionsMenu)
	requireAllBefore(t, rows, []RowID{sessionRowID("asking-read"), sessionRowID("asking-old")}, slices.Concat(readyRows, busyRows))
}

func TestUnreadReadySessionNeedsAction(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, sessionsMenu)
	requireAllBefore(t, rows, []RowID{sessionRowID("unread-ready"), sessionRowID("linked-unread")}, slices.Concat(readyRows, busyRows))
}

func TestAskingIsNotRankedAboveReadyInsideNeedsAction(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("unread-ready"), sessionRowID("asking-new"))
}

func TestReadReadySessionsStandBetweenNeedsActionAndBusyOnes(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, sessionsMenu)
	requireAllBefore(t, rows, needsActionRows, readyRows)
	requireAllBefore(t, rows, readyRows, busyRows)
}

func TestWorkingAndWaitingSessionsShareOneGroup(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		session("waiting-old", model.NoTicket, model.StateWaiting, 4*time.Minute, false),
		session("working-old", model.NoTicket, model.StateWorking, 3*time.Minute, false),
		session("waiting-new", model.NoTicket, model.StateWaiting, 2*time.Minute, false),
		session("working-new", model.NoTicket, model.StateWorking, time.Minute, false),
	})
	rows := printRows(t, f.list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("working-new"), sessionRowID("waiting-new"), sessionRowID("working-old"), sessionRowID("waiting-old"))
}

func TestStoppedSessionsArePast(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, sessionsMenu)
	requireAllBefore(t, rows, slices.Concat(readyRows, busyRows), pastRows)
}

func TestGroupsThatWaitForTheUserPutTheOldestFirstAndOthersTheLatest(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, sessionsMenu)
	for _, group := range [][]RowID{needsActionRows, readyRows, busyRows, pastRows} {
		requireOrder(t, rows, group...)
	}
}

func TestTicketIsNeverUnreadAndSortsByTheActivityOfItsSessions(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, ticketsMenu)
	require.Equal(t, []RowID{ticketRowID(unreadTicket), ticketRowID(stoppedTicket), ticketRowID(emptyTicket)}, rowIDs(rows),
		"a ticket has the last activity of its sessions")
	for _, row := range rows {
		require.NotContains(t, row.text, unreadMark, "%q", row.text)
	}
}

func TestPriorityDoesNotOrderTheTicketsView(t *testing.T) {
	t.Parallel()
	f := newFixture(t, []model.Ticket{
		{ID: "PROJ-1", Title: "Old blocker", Type: "Bug", Priority: model.PriorityBlocker},
		{ID: "PROJ-2", Title: "New minor", Type: "Bug", Priority: model.PriorityMinor},
	}, []model.Session{
		session("old", "PROJ-1", model.StateWorking, time.Hour, false),
		session("new", "PROJ-2", model.StateStopped, time.Minute, false),
	})
	rows := printRows(t, f.list, ticketsMenu)
	require.Equal(t, []RowID{ticketRowID("PROJ-2"), ticketRowID("PROJ-1")}, rowIDs(rows))
}

func TestTicketRowShowsTheNumberOfItsSessions(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, ticketsMenu)
	shape := ticketsTable(testWidth)
	for ticketID, count := range map[model.TicketID]string{unreadTicket: "2", stoppedTicket: "1", emptyTicket: "0"} {
		cell := namedCell(shape, sessionsHeader, findRow(t, rows, ticketRowID(ticketID)).text)
		require.Equal(t, count, strings.TrimSpace(cell), "%q", ticketID)
	}
}

func TestCreateCommandIsLast(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, sessionsMenu)
	require.Equal(t, startFreeSessionRowID(), rows[len(rows)-1].id)
}

func TestGroupWinsOverTheOrderOfIDsAndOverActivity(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		session("z-asking", model.NoTicket, model.StateAsking, time.Hour, false),
		session("a-working", model.NoTicket, model.StateWorking, time.Second, false),
	})
	rows := printRows(t, f.list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("z-asking"), sessionRowID("a-working"))
}

func TestTicketListUsesTheSameGroups(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		session("stopped", ticket.ID, model.StateStopped, 10*time.Second, false),
		session("working", ticket.ID, model.StateWorking, 20*time.Second, false),
		session("read-ready", ticket.ID, model.StateReady, time.Minute, false),
		session("unread-ready", ticket.ID, model.StateReady, 2*time.Minute, true),
		session("asking-read", ticket.ID, model.StateAsking, time.Hour, false),
	})
	rows := printRows(t, f.list, ticketListOf(ticket.ID))
	requireOrder(t, rows,
		sessionRowID("asking-read"),
		sessionRowID("unread-ready"),
		sessionRowID("read-ready"),
		sessionRowID("working"),
		sessionRowID("stopped"),
		startTicketSessionRowID(ticket.ID),
	)
}

func withPriority(s model.Session, priority model.Priority) model.Session {
	s.Priority = priority
	return s
}

func TestHigherPriorityComesFirstInsideNeedsAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("new-blocker", model.NoTicket, model.StateAsking, time.Minute, true), model.PriorityBlocker),
		withPriority(session("old-major", model.NoTicket, model.StateReady, time.Hour, true), model.PriorityMajor),
	})
	rows := printRows(t, f.list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("new-blocker"), sessionRowID("old-major"))
}

func TestHigherPriorityComesFirstAmongReadySessions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("new-blocker", model.NoTicket, model.StateReady, time.Minute, false), model.PriorityBlocker),
		withPriority(session("old-major", model.NoTicket, model.StateReady, time.Hour, false), model.PriorityMajor),
	})
	rows := printRows(t, f.list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("new-blocker"), sessionRowID("old-major"))
}

func TestHigherPriorityComesFirstAmongBusySessions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("old-blocker", model.NoTicket, model.StateWaiting, time.Hour, false), model.PriorityBlocker),
		withPriority(session("new-major", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityMajor),
	})
	rows := printRows(t, f.list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("old-blocker"), sessionRowID("new-major"))
}

func TestActivityBreaksATieOfPriority(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("old-asking", model.NoTicket, model.StateAsking, time.Hour, true), model.PriorityCritical),
		withPriority(session("new-asking", model.NoTicket, model.StateAsking, time.Minute, true), model.PriorityCritical),
		withPriority(session("old-ready", model.NoTicket, model.StateReady, time.Hour, false), model.PriorityCritical),
		withPriority(session("new-ready", model.NoTicket, model.StateReady, time.Minute, false), model.PriorityCritical),
		withPriority(session("old-working", model.NoTicket, model.StateWorking, time.Hour, false), model.PriorityCritical),
		withPriority(session("new-working", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityCritical),
	})
	rows := printRows(t, f.list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("old-asking"), sessionRowID("new-asking"))
	requireOrder(t, rows, sessionRowID("old-ready"), sessionRowID("new-ready"))
	requireOrder(t, rows, sessionRowID("new-working"), sessionRowID("old-working"))
}

func TestGroupWinsOverPriority(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("working-blocker", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityBlocker),
		withPriority(session("asking-minor", model.NoTicket, model.StateAsking, time.Hour, false), model.PriorityMinor),
	})
	rows := printRows(t, f.list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("asking-minor"), sessionRowID("working-blocker"))
}

func TestReadReadySessionStandsAboveABusyOneWithAHigherPriorityAndLaterActivity(t *testing.T) {
	t.Parallel()
	for _, busy := range []model.SessionState{model.StateWorking, model.StateWaiting} {
		f := newFixture(t, nil, []model.Session{
			withPriority(session("busy-blocker", model.NoTicket, busy, time.Minute, false), model.PriorityBlocker),
			withPriority(session("ready-minor", model.NoTicket, model.StateReady, time.Hour, false), model.PriorityMinor),
		})
		rows := printRows(t, f.list, sessionsMenu)
		requireOrder(t, rows, sessionRowID("ready-minor"), sessionRowID("busy-blocker"))
	}
}

func TestPriorityDoesNotOrderThePastGroup(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		withPriority(session("old-blocker", model.NoTicket, model.StateStopped, time.Hour, false), model.PriorityBlocker),
		withPriority(session("new-minor", model.NoTicket, model.StateStopped, time.Minute, false), model.PriorityMinor),
	})
	rows := printRows(t, f.list, sessionsMenu)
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
	rows := printRows(t, f.list, ticketListOf(ticket.ID))
	requireOrder(t, rows, sessionRowID("old-blocker"), sessionRowID("new-default"), sessionRowID("new-minor"))
}

func TestLinkedSessionSortsByTheTicketPriority(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Priority: model.PriorityBlocker}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		withPriority(session("old-linked-minor", ticket.ID, model.StateWorking, time.Hour, false), model.PriorityMinor),
		withPriority(session("new-free-critical", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityCritical),
	})
	rows := printRows(t, f.list, sessionsMenu)
	requireOrder(t, rows, sessionRowID("old-linked-minor"), sessionRowID("new-free-critical"))
}

func TestSessionRowShowsStateTicketNameAgeAndMark(t *testing.T) {
	t.Parallel()
	named := session("named", unreadTicket, model.StateReady, 2*time.Minute, true)
	named.Name = "app-restart-notes"
	free := session("free", model.NoTicket, model.StateWorking, 3*time.Hour, false)
	f := newFixture(t, []model.Ticket{{ID: unreadTicket, Title: "T", Type: "Task"}}, []model.Session{named, free})
	rows := printRows(t, f.list, sessionsMenu)

	namedText := findRow(t, rows, sessionRowID(named.ID)).text
	for _, part := range []string{"ready", string(unreadTicket), named.Name, "2m", unreadMark} {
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
	model.StateAsking, model.StateWorking, model.StateWaiting, model.StateReady, model.StatePending, model.StateStopped,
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
		style, ok := stateStyles[state]
		require.True(t, ok, "%q", state)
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
	for _, list := range []Menu{sessionsMenu, ticketListOf(unreadTicket)} {
		rows := printRows(t, f.list, list)
		for _, state := range allStates {
			text := withoutColors(findRow(t, rows, sessionRowID(model.SessionID(state))).text)
			require.True(t, strings.HasPrefix(text, stateStyles[state].glyph+" "+string(state)), "%q", text)
		}
	}
}

func TestUnreadMarkStandsInItsOwnColorBetweenTheStateAndTheAge(t *testing.T) {
	t.Parallel()
	unread := session("unread", unreadTicket, model.StateReady, time.Minute, true)
	f := newFixture(t, []model.Ticket{{ID: unreadTicket, Title: "T", Type: "Task"}}, []model.Session{unread})
	rows := printRows(t, f.list, sessionsMenu)
	text := findRow(t, rows, sessionRowID(unread.ID)).text
	require.Contains(t, text, unreadColor+unreadMark+colorReset)
	plain := withoutColors(text)
	require.Less(t, strings.Index(plain, string(model.StateReady)), strings.Index(plain, unreadMark), "%q", plain)
	require.Less(t, strings.Index(plain, unreadMark), strings.Index(plain, age(unread.StateSince, testNow)), "%q", plain)
	header := sessionsTableOf(f).header()
	headerColumn := len(cells(header[:strings.Index(header, "TICKET")]))
	rowColumn := len(cells(plain[:strings.Index(plain, string(unreadTicket))]))
	require.Equal(t, headerColumn, rowColumn, "%q", plain)
}

func TestRowsThatNeedNothingAreQuietAndLiveRowsAreNot(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, sessionsMenu)
	for _, id := range []RowID{sessionRowID("stopped-old"), sessionRowID("linked-stopped")} {
		text := findRow(t, rows, id).text
		outside := strings.TrimSpace(textOutside(text, quietColor))
		require.Equal(t, stateStyles[model.StateStopped].glyph, outside, "%q", text)
	}
	ticketRows := printRows(t, f.list, ticketsMenu)
	for _, ticket := range f.store.allTickets() {
		text := findRow(t, ticketRows, ticketRowID(ticket.ID)).text
		_, word := ticketStyle(ticket)
		require.Contains(t, text, quietColor+word+colorReset, "%q: the kind is quiet", text)
		require.Contains(t, textOutside(text, quietColor), ticket.Title, "%q: the title is not quiet", text)
	}
	for _, id := range []model.SessionID{"asking-new", "working", "read-ready"} {
		text := findRow(t, rows, sessionRowID(id)).text
		require.NotEmpty(t, strings.TrimSpace(withoutColors(textOutside(text, quietColor))), "%q", text)
		live := f.store.sessions[id]
		quietPart, _, found := strings.Cut(text[strings.Index(text, quietColor):], colorReset)
		require.True(t, found, "%q: the age is quiet", text)
		require.Equal(t, age(live.StateSince, testNow), strings.TrimSpace(withoutColors(quietPart)), "%q: the age is quiet", text)
	}
}

// textOutside returns the text without the parts painted in the color.
func textOutside(text, color string) string {
	var outside strings.Builder
	for {
		before, painted, found := strings.Cut(text, color)
		outside.WriteString(before)
		if !found {
			return outside.String()
		}
		_, text, _ = strings.Cut(painted, colorReset)
	}
}

func TestLiveSessionRowShowsThePaneTitleAsItIs(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task"}
	titled := session("titled", ticket.ID, model.StateReady, time.Minute, false)
	titled.Name = "name-of-titled"
	untitled := session("untitled", ticket.ID, model.StateReady, time.Minute, false)
	untitled.Name = "name-of-untitled"
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{titled, untitled})
	f.screen.titles[titled.InstanceID] = "✳ pane title"
	f.screen.titles[untitled.InstanceID] = ""

	for _, list := range []Menu{sessionsMenu, ticketListOf(ticket.ID)} {
		rows := printRows(t, f.list, list)
		titledText := findRow(t, rows, sessionRowID(titled.ID)).text
		require.Contains(t, titledText, "✳ pane title")
		require.NotContains(t, titledText, titled.Name)
		untitledText := findRow(t, rows, sessionRowID(untitled.ID)).text
		require.NotContains(t, untitledText, untitled.Name, "an empty pane title stays empty")
		require.NotContains(t, untitledText, untitled.PromptHead)
	}
}

func TestBackgroundSessionDoesNotShowThePaneTitle(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task"}
	foreground := session("foreground", ticket.ID, model.StateReady, time.Minute, false)
	background := session("background", ticket.ID, model.StateReady, time.Minute, false)
	background.Name = "name-of-background"
	background.InstanceID = foreground.InstanceID
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{foreground, background})
	f.screen.titles[foreground.InstanceID] = "pane title"

	for _, list := range []Menu{sessionsMenu, ticketListOf(ticket.ID)} {
		rows := printRows(t, f.list, list)
		require.Contains(t, findRow(t, rows, sessionRowID(foreground.ID)).text, "pane title")
		backgroundText := findRow(t, rows, sessionRowID(background.ID)).text
		require.Contains(t, backgroundText, background.Name)
		require.NotContains(t, backgroundText, "pane title")
	}
}

func TestSessionRowWithoutALivePaneShowsTheDisplayName(t *testing.T) {
	t.Parallel()
	paneless := session("paneless", model.NoTicket, model.StateReady, time.Minute, false)
	paneless.Name = "name-of-paneless"
	stopped := session("stopped", model.NoTicket, model.StateStopped, time.Minute, false)
	stopped.Name = "name-of-stopped"
	f := newFixture(t, nil, []model.Session{paneless, stopped})

	rows := printRows(t, f.list, sessionsMenu)
	require.Contains(t, findRow(t, rows, sessionRowID(paneless.ID)).text, paneless.Name)
	require.Contains(t, findRow(t, rows, sessionRowID(stopped.ID)).text, stopped.Name)
}

func TestTicketRowStartsWithTheGlyphAndTheWordOfItsKindThenShowsItsIDAndTitle(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, ticketsMenu)
	for _, ticket := range f.store.allTickets() {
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
	f := newFixture(t, []model.Ticket{ticket}, nil)
	header, rows := printTable(t, f.list, ticketsMenu, testWidth)
	text := withoutColors(findRow(t, rows, ticketRowID(ticket.ID)).text)
	require.True(t, strings.HasPrefix(text, otherTicketGlyph+" improv"), "%q", text)
	require.Contains(t, text, ellipsis)
	require.Len(t, cells(text), len(cells(header.text)), "%q", text)
}

func TestTicketWithoutAKindLooksLikeOneOfTheOtherKind(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Incident"}
	style, word := ticketStyle(ticket)
	ticket.Kind = model.TicketKindOther
	otherStyle, otherWord := ticketStyle(ticket)
	require.Equal(t, otherStyle, style)
	require.Equal(t, otherWord, word)
}

func TestCommandRowStartsWithAPlusAndHasItsOwnColor(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	for _, list := range []Menu{sessionsMenu, ticketsMenu, ticketListOf(stoppedTicket)} {
		for _, row := range printRows(t, f.list, list) {
			kind, _, err := parseRowID(row.id)
			require.NoError(t, err)
			if kind == sessionRow || kind == ticketRow {
				require.NotContains(t, withoutColors(row.text), commandMark, "%q", row.text)
				continue
			}
			require.True(t, strings.HasPrefix(row.text, commandColor+"+ "), "%q", row.text)
			require.True(t, strings.HasSuffix(row.text, colorReset), "%q", row.text)
		}
	}
}

func TestLongTicketIDIsCutAndTheColumnsStayAligned(t *testing.T) {
	t.Parallel()
	long := model.Ticket{ID: "VERYLONGPROJECT-1234567", Title: "Long key", Type: "Task"}
	f := newFixture(t, []model.Ticket{long}, []model.Session{
		session("linked", long.ID, model.StateReady, time.Minute, false),
		session("free", model.NoTicket, model.StateWorking, time.Minute, false),
	})
	require.Contains(t, findRow(t, printRows(t, f.list, sessionsMenu), sessionRowID("linked")).text, truncate(string(long.ID), ticketWidth))
	require.Contains(t, findRow(t, printRows(t, f.list, ticketsMenu), ticketRowID(long.ID)).text, truncate(string(long.ID), ticketWidth))
	for list, lastHeader := range map[Menu]string{sessionsMenu: nameHeader, ticketsMenu: titleHeader} {
		lines := tableLines(t, f.list, list, testWidth)
		nameStart := utf8.RuneCountInString(lines[0][:strings.Index(lines[0], lastHeader)])
		for _, line := range lines[1:] {
			runes := cells(line)
			require.Equal(t, ' ', runes[nameStart-1], "%q", line)
			require.NotEqual(t, ' ', runes[nameStart], "%q", line)
		}
	}
}

func TestStatusColumnsComeFirstAndTheNameComesLast(t *testing.T) {
	t.Parallel()
	unread := session("unread", unreadTicket, model.StateReady, time.Minute, true)
	unread.Name = "app-restart-notes"
	f := newFixture(t, []model.Ticket{{ID: unreadTicket, Title: "T", Type: "Task"}}, []model.Session{unread})
	for list, shape := range map[Menu]table{
		sessionsMenu:               sessionsTableOf(f),
		ticketListOf(unreadTicket): ticketListTableOf(f, unreadTicket),
	} {
		columns := shape.columns
		require.Equal(t, nameHeader, columns[len(columns)-1].name, "%v", list)
		header, rows := printTable(t, f.list, list, testWidth)
		names := []string{stateHeader, unreadMark, priorityHeader, ageHeader}
		for _, c := range columns {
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
	sessionNames := []string{stateHeader, unreadMark, priorityHeader, ageHeader, projectHeader, nameHeader}
	for list, names := range map[Menu][]string{
		sessionsMenu:               append([]string{ticketIDHeader}, sessionNames...),
		ticketListOf(unreadTicket): sessionNames,
		ticketListOf(emptyTicket):  sessionNames,
		ticketsMenu:                {kindHeader, priorityHeader, ageHeader, ticketIDHeader, sessionsHeader, titleHeader},
	} {
		header, _ := printTable(t, f.list, list, testWidth)
		for _, name := range names {
			require.Contains(t, header.text, name, "%v", list)
		}
	}
	header, _ := printTable(t, f.list, ticketsMenu, testWidth)
	for _, name := range []string{stateHeader, unreadMark, nameHeader} {
		require.NotContains(t, header.text, name, "the tickets view has no state, no unread mark and no session name")
	}
}

func TestTicketListHoldsTheSessionsOfTheTicketAndItsCommands(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, ticketListOf(unreadTicket))
	require.Equal(t, []RowID{
		sessionRowID("asking-read"), sessionRowID("linked-unread"),
		startTicketSessionRowID(unreadTicket), updateTicketRowID(unreadTicket),
	}, rowIDs(rows))
	askingText := findRow(t, rows, sessionRowID("asking-read")).text
	require.Contains(t, askingText, "prompt of asking-read")
	require.NotContains(t, askingText, string(unreadTicket))

	rows = printRows(t, f.list, ticketListOf(emptyTicket))
	require.Equal(t, []RowID{startTicketSessionRowID(emptyTicket), updateTicketRowID(emptyTicket), forgetTicketRowID(emptyTicket)}, rowIDs(rows),
		"only a ticket without sessions can be forgotten")

	rows = printRows(t, f.list, ticketListOf(stoppedTicket))
	require.Contains(t, rowIDs(rows), updateTicketRowID(stoppedTicket))
	require.NotContains(t, rowIDs(rows), forgetTicketRowID(stoppedTicket), "a stopped session still holds its ticket")

	err := f.list.WriteRows(context.Background(), &bytes.Buffer{}, SessionsView, "PROJ-9999", testWidth, testNow)
	require.ErrorIs(t, err, model.ErrNotFound)
}

func TestProjectColumnStandsBeforeTheNameInTheSessionTables(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	linked := session("linked", ticket.ID, model.StateReady, time.Minute, false)
	linked.WorkDir = "/home/user/src/api/"
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{linked})
	for list, shape := range map[Menu]table{
		sessionsMenu:            sessionsTableOf(f),
		ticketListOf(ticket.ID): ticketListTableOf(f, ticket.ID),
	} {
		columns := shape.columns
		require.GreaterOrEqual(t, len(columns), 2, "%v", list)
		require.Equal(t, projectHeader, columns[len(columns)-2].name, "%v", list)
		header, rows := printTable(t, f.list, list, testWidth)
		require.Less(t, strings.Index(header.text, projectHeader), strings.Index(header.text, nameHeader), "%q", header.text)
		text := withoutColors(findRow(t, rows, sessionRowID(linked.ID)).text)
		require.Less(t, strings.Index(text, "api"), strings.Index(text, linked.PromptHead), "%q", text)
	}
	header, _ := printTable(t, f.list, ticketsMenu, testWidth)
	require.NotContains(t, header.text, projectHeader, "the tickets view has no project")
}

func TestProjectColumnFitsTheLongestNameUpToItsMaximum(t *testing.T) {
	t.Parallel()
	for _, want := range []struct {
		names []string
		width int
	}{
		{names: nil, width: utf8.RuneCountInString(projectHeader)},
		{names: []string{"a", "bc"}, width: utf8.RuneCountInString(projectHeader)},
		{names: []string{"a", "abcdefgh"}, width: 8},
		{names: []string{"a", "abcdefghijklmnopqrstuvwxyz"}, width: maxProjectWidth},
	} {
		names := map[model.SessionID]string{}
		for _, name := range want.names {
			names[model.SessionID(name)] = name
		}
		require.Equal(t, want.width, projectColumn(names).width, "%q", want.names)
	}
	long := session("long", model.NoTicket, model.StateReady, time.Minute, false)
	long.WorkDir = "/home/user/abcdefghijklmnopqrstuvwxyz"
	f := newFixture(t, nil, []model.Session{long})
	text := withoutColors(findRow(t, printRows(t, f.list, sessionsMenu), sessionRowID(long.ID)).text)
	require.Contains(t, text, truncate("abcdefghijklmnopqrstuvwxyz", maxProjectWidth)+columnGap, "%q", text)
	require.NotContains(t, text, "abcdefghijklmnopqrstuvwxyz"[:maxProjectWidth], "%q", text)
}

func TestTicketListCountsOnlyTheProjectsOfItsTicket(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	linked := session("linked", ticket.ID, model.StateReady, time.Minute, false)
	linked.WorkDir = "/home/user/api"
	free := session("free", model.NoTicket, model.StateReady, time.Minute, false)
	free.WorkDir = "/home/user/abcdefghijklmnopqrstuvwxyz"
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{linked, free})
	require.Equal(t, maxProjectWidth, sessionsTableOf(f).columns[1].width)
	require.Equal(t, utf8.RuneCountInString(projectHeader), ticketListTableOf(f, ticket.ID).columns[0].width)
	header, _ := printTable(t, f.list, ticketListOf(ticket.ID), testWidth)
	require.Equal(t, ticketListTableOf(f, ticket.ID).header(), header.text)
	require.Equal(t, ticketListTableOf(f, ticket.ID).header(), previewOfHeight(t, f, ticketRowID(ticket.ID), testWidth, testHeight)[0])
}

func TestTextFromOutsideCannotBreakARow(t *testing.T) {
	t.Parallel()
	const hostile = "a\tb\nc\r\x1b[31md\x1b]0;e\x07\x00f\xe2\x80\xaeg h\x9bi"
	ticket := model.Ticket{ID: "PROJ-1\t2", Title: hostile, Type: model.TicketType(hostile)}
	named := session("named\tid\n", ticket.ID, model.StateReady, time.Minute, true)
	named.Name = hostile
	prompted := session("prompted", model.NoTicket, model.StateAsking, time.Minute, false)
	prompted.PromptHead = hostile
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{named, prompted})

	for _, list := range []Menu{sessionsMenu, ticketsMenu, ticketListOf(ticket.ID)} {
		rows := printRows(t, f.list, list)
		texts := ticketHeader(ticket)
		for _, row := range rows {
			texts = append(texts, row.text)
		}
		for _, text := range texts {
			for _, r := range withoutColors(text) {
				require.Falsef(t, r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == rightToLeftOverride || r == lineSeparator, "%q keeps %U", text, r)
			}
		}
		_, value, err := parseRowID(rows[0].id)
		require.NoError(t, err)
		require.Contains(t, []string{string(named.ID), string(prompted.ID), string(ticket.ID)}, value)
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
	base := orderFixture(t).store
	return newFixture(t, append(base.allTickets(), long), append(base.allSessions(), named)), long.ID
}

func TestHeaderAndObjectRowsFillTheWidthAboveTheMinimum(t *testing.T) {
	t.Parallel()
	f, long := tableFixture(t)
	for _, list := range []Menu{sessionsMenu, ticketsMenu, ticketListOf(long), ticketListOf(unreadTicket)} {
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
	named := f.store.sessions["named"]
	for _, list := range []Menu{sessionsMenu, ticketListOf(long)} {
		_, narrow := printTable(t, f.list, list, 0)
		text := withoutColors(findRow(t, narrow, sessionRowID(named.ID)).text)
		require.True(t, strings.HasSuffix(text, columnGap+truncate(named.Name, minNameWidth)), "%q", text)
		require.NotContains(t, text, truncate(named.Name, minNameWidth+1), "%q", text)
	}
	ticket := f.store.tickets[long]
	_, narrow := printTable(t, f.list, ticketsMenu, 0)
	text := withoutColors(findRow(t, narrow, ticketRowID(long)).text)
	require.True(t, strings.HasSuffix(text, columnGap+truncate(ticket.Title, minNameWidth)+columnGap+string(long)), "%q", text)
}

func TestTicketRowHoldsTheWholeTicketID(t *testing.T) {
	t.Parallel()
	fitting, long := model.TicketID("PROJECT-1234"), model.TicketID("group/project#1234")
	require.Len(t, fitting, ticketWidth)
	f := newFixture(t, []model.Ticket{{ID: fitting, Title: "T"}, {ID: long, Title: "T"}}, nil)
	for _, width := range []int{0, testWidth} {
		_, rows := printTable(t, f.list, ticketsMenu, width)
		for _, id := range []model.TicketID{fitting, long} {
			text := withoutColors(findRow(t, rows, ticketRowID(id)).text)
			require.Equal(t, 1, strings.Count(text, string(id)), "%q", text)
		}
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
// the columns after it are all frameColumns. The gap comes before the
// column. The first column has no gap.
type frameColumn struct {
	name           string
	width          int
	gap            string
	isRightAligned bool
}

func tableColumns(shape table) []frameColumn {
	all := []frameColumn{
		{name: shape.wordHeader, width: stateWordWidth},
		{name: shape.markHeader, width: markWidth, gap: markGap},
		{name: priorityHeader, width: priorityWidth, gap: markGap},
		{name: ageHeader, width: ageWidth, gap: markGap, isRightAligned: true},
	}
	for _, c := range shape.columns {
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

func TestHeaderAndObjectRowsOfEveryTableShareTheColumnBoundaries(t *testing.T) {
	t.Parallel()
	long := model.Ticket{ID: "VERYLONGPROJECT-1234567", Title: "Long key", Type: "Improvement of everything"}
	base := orderFixture(t).store
	f := newFixture(t, append(base.allTickets(), long), append(append(base.allSessions(),
		session("long-unread", long.ID, model.StateWaiting, time.Minute, true),
		session("long-stopped", long.ID, model.StateStopped, time.Hour, false),
	), sessionsOfEveryPriority(long.ID)...))
	for list, shape := range map[Menu]table{
		sessionsMenu:               sessionsTableOf(f),
		ticketsMenu:                ticketsTable(testWidth),
		ticketListOf(long.ID):      ticketListTableOf(f, long.ID),
		ticketListOf(unreadTicket): ticketListTableOf(f, unreadTicket),
	} {
		lines := tableLines(t, f.list, list, testWidth)
		all := tableColumns(shape)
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
// priority. Each is linked to the ticket.
func sessionsOfEveryPriority(ticketID model.TicketID) []model.Session {
	var sessions []model.Session
	for _, priority := range allPriorities {
		name := "priority-" + string(priority)
		sessions = append(sessions,
			withPriority(session(name+"-live", ticketID, model.StateWorking, time.Minute, true), priority),
			withPriority(session(name+"-stopped", ticketID, model.StateStopped, time.Hour, false), priority),
		)
	}
	return sessions
}

func priorityCellText(priority model.Priority) string {
	style := priorityStyles[priority]
	return paint(style.color, fit(style.symbol, priorityWidth))
}

// namedCell returns the cell of the named column in a row of the table.
// The cell has no color.
func namedCell(shape table, name, text string) string {
	all := tableColumns(shape)
	index := slices.IndexFunc(all, func(c frameColumn) bool { return c.name == name })
	start := columnStarts(all)[index]
	return string(cells(withoutColors(text))[start : start+all[index].width])
}

func TestEveryPriorityHasItsOwnCellText(t *testing.T) {
	t.Parallel()
	texts := map[string]model.Priority{}
	for _, priority := range allPriorities {
		text := priorityCellText(priority)
		if other, ok := texts[text]; ok {
			require.ElementsMatch(t, []model.Priority{model.NoPriority, model.PriorityMajor}, []model.Priority{other, priority})
			require.Empty(t, strings.TrimSpace(text))
			continue
		}
		texts[text] = priority
	}
	for _, priority := range model.Priorities {
		_, ok := priorityStyles[priority]
		require.True(t, ok, "%q", priority)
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
	blocker := withPriority(session("blocker", model.NoTicket, model.StateReady, time.Minute, true), model.PriorityBlocker)
	f := newFixture(t, nil, []model.Session{blocker})
	plain := withoutColors(findRow(t, printRows(t, f.list, sessionsMenu), sessionRowID(blocker.ID)).text)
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
	for _, list := range []Menu{sessionsMenu, ticketsMenu, ticketListOf(tickets[0].ID)} {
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

func TestLinkedSessionShowsTheTicketPriority(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Priority: model.PriorityCritical}
	linked := withPriority(session("linked", ticket.ID, model.StateWorking, time.Minute, false), model.PriorityMinor)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{linked})
	for _, list := range []Menu{sessionsMenu, ticketListOf(ticket.ID)} {
		text := findRow(t, printRows(t, f.list, list), sessionRowID(linked.ID)).text
		require.Equal(t, priorityStyles[model.PriorityCritical].symbol, namedCell(table{}, priorityHeader, text), "%q", text)
	}
}

func TestFreeSessionShowsItsOwnPriority(t *testing.T) {
	t.Parallel()
	free := withPriority(session("free", model.NoTicket, model.StateWorking, time.Minute, false), model.PriorityBlocker)
	f := newFixture(t, nil, []model.Session{free})
	text := findRow(t, printRows(t, f.list, sessionsMenu), sessionRowID(free.ID)).text
	require.Equal(t, priorityStyles[model.PriorityBlocker].symbol, namedCell(table{}, priorityHeader, text), "%q", text)
}

func TestTicketRowShowsTheTicketPriority(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Priority: model.PriorityCritical}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	text := findRow(t, printRows(t, f.list, ticketsMenu), ticketRowID(ticket.ID)).text
	require.Equal(t, priorityStyles[model.PriorityCritical].symbol, namedCell(table{}, priorityHeader, text), "%q", text)
}

func TestTicketWithoutPriorityShowsABlankCell(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	text := findRow(t, printRows(t, f.list, ticketsMenu), ticketRowID(ticket.ID)).text
	require.Equal(t, " ", namedCell(table{}, priorityHeader, text), "%q", text)
}

func TestQuietRowKeepsTheColorOfItsSymbol(t *testing.T) {
	t.Parallel()
	stopped := withPriority(session("stopped", model.NoTicket, model.StateStopped, time.Minute, false), model.PriorityBlocker)
	stopped.Name = "name-of-stopped"
	f := newFixture(t, nil, []model.Session{stopped})
	text := findRow(t, printRows(t, f.list, sessionsMenu), sessionRowID(stopped.ID)).text
	require.Contains(t, text, priorityCellText(model.PriorityBlocker), "%q", text)
	require.Contains(t, text, stopped.Name, "%q", text)
	require.NotContains(t, textOutside(text, quietColor), stopped.Name, "%q: the name stays dim", text)
}

func TestTicketHeaderShowsTheKindThePriorityAndTheTitleThenABlankLine(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "Checkout drops a promo code", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityCritical}
	header := ticketHeader(ticket)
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
		require.Contains(t, ticketHeader(ticket)[0], paint(style.color, text), "%q", priority)
	}
}

func TestTicketHeaderWithoutPriorityShowsOnlyTheKind(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Task", Kind: model.TicketKindTask}
	style, word := ticketStyle(ticket)
	require.Equal(t, style.glyph+" "+word, ticketHeader(ticket)[0])
}

func TestTicketHeaderOfTheOtherKindShowsItsType(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: unreadTicket, Title: "T", Type: "Incident", Kind: model.TicketKindOther}
	facts := ticketHeader(ticket)[0]
	require.True(t, strings.HasPrefix(facts, otherTicketGlyph+" incident"), "%q", facts)
}

func TestRowsShowTheModelAfterARefresh(t *testing.T) {
	t.Parallel()
	working := session("working", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{working})
	f.refresher.change = func() {
		session, instance, err := model.NewSession("added", "/work/added", model.NoTicket, "", "i-added", testNow)
		require.NoError(t, err)
		f.store.save(session, instance)
	}

	rows := printRows(t, f.list, sessionsMenu)

	require.Equal(t, 1, f.refresher.calls)
	require.Contains(t, rowIDs(rows), sessionRowID("added"))
}

func TestRowsAfterAFailedRefreshShowTheStoredModelAndReturnTheError(t *testing.T) {
	t.Parallel()
	working := session("working", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{working})
	f.refresher.err = errFake
	var output bytes.Buffer

	err := f.list.WriteRows(context.Background(), &output, SessionsView, model.NoTicket, testWidth, testNow)

	require.ErrorIs(t, err, errFake)
	require.Contains(t, rowIDs(parseRows(t, output.String())), sessionRowID("working"))
}
