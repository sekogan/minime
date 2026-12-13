package picker

import (
	"bytes"
	"context"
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

func printRows(t *testing.T, list *List, ticket model.TicketID) []printedRow {
	t.Helper()
	var output bytes.Buffer
	require.NoError(t, list.Rows(context.Background(), &output, ticket, testNow))
	require.True(t, strings.HasSuffix(output.String(), "\n"))
	var rows []printedRow
	for _, line := range strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n") {
		require.Equal(t, 1, strings.Count(line, FieldSeparator), "%q", line)
		id, text, _ := strings.Cut(line, FieldSeparator)
		rows = append(rows, printedRow{id: RowID(id), text: text})
	}
	return rows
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

// orderFixture holds one object of each sort group.
func orderFixture(t *testing.T) fixture {
	t.Helper()
	tickets := []model.Ticket{
		{ID: unreadTicket, Title: "Notes of the restart", Type: "Task"},
		{ID: stoppedTicket, Title: "Add export to CSV", Type: "Task"},
		{ID: emptyTicket, Title: "Login timeout on retry", Type: "Bug"},
	}
	sessions := []model.Session{
		session("asking-old", model.NoTicket, model.StateAsking, time.Hour, true),
		session("asking-read", unreadTicket, model.StateAsking, 30*time.Minute, false),
		session("asking-new", model.NoTicket, model.StateAsking, time.Minute, true),
		session("unread-idle", model.NoTicket, model.StateIdle, 2*time.Minute, true),
		session("tied-unread", unreadTicket, model.StateIdle, 3*time.Minute, true),
		session("read-idle", model.NoTicket, model.StateIdle, 5*time.Minute, false),
		session("working", model.NoTicket, model.StateWorking, 30*time.Second, false),
		session("waiting", model.NoTicket, model.StateWaiting, 10*time.Minute, false),
		session("stopped-old", model.NoTicket, model.StateStopped, 72*time.Hour, false),
		session("tied-stopped", stoppedTicket, model.StateStopped, 2*time.Hour, false),
	}
	return newFixture(t, tickets, sessions)
}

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

func TestMainListHoldsEverySessionEveryTicketAndOneAction(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, model.NoTicket)

	require.Len(t, rows, len(f.store.model.Sessions())+len(f.store.model.Tickets())+1)
	for _, s := range f.store.model.Sessions() {
		findRow(t, rows, sessionRowID(s.ID))
	}
	for _, ticket := range f.store.model.Tickets() {
		findRow(t, rows, ticketRowID(ticket.ID))
	}
	findRow(t, rows, newFreeRowID())
}

func TestAskingSessionsComeFirstLatestFirst(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	require.Equal(t, []RowID{sessionRowID("asking-new"), sessionRowID("asking-read"), sessionRowID("asking-old")}, rowIDs(rows)[:3])
}

func TestUnreadObjectsFollowTheAskingSessions(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	require.Equal(t, []RowID{sessionRowID("unread-idle"), sessionRowID("tied-unread")}, rowIDs(rows)[3:5])
}

func TestTicketIsNeverUnreadAndSortsByTheActivityOfItsSessions(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	requireOrder(t, rows, sessionRowID("read-idle"), sessionRowID("working"), ticketRowID(unreadTicket), sessionRowID("waiting"))
	for _, row := range rows {
		if kind, _, err := parseRowID(row.id); err == nil && kind == ticketRow {
			require.NotContains(t, row.text, unreadMark, "%q", row.text)
		}
	}
}

func TestReadIdleSessionsFollowTheUnreadObjects(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	require.Equal(t, sessionRowID("read-idle"), rows[5].id)
}

func TestOtherObjectsSortByLastActivity(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	requireOrder(t, rows,
		sessionRowID("read-idle"),
		sessionRowID("working"),
		sessionRowID("waiting"),
		ticketRowID(stoppedTicket),
		sessionRowID("stopped-old"),
		ticketRowID(emptyTicket),
	)
	require.Equal(t, indexOf(t, rows, sessionRowID("tied-stopped"))+1, indexOf(t, rows, ticketRowID(stoppedTicket)),
		"a ticket has the last activity of its sessions")
}

func TestActionRowIsLast(t *testing.T) {
	t.Parallel()
	rows := printRows(t, orderFixture(t).list, model.NoTicket)
	require.Equal(t, newFreeRowID(), rows[len(rows)-1].id)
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

func TestTicketRowShowsTheWordTicketItsIDTitleAndType(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, model.NoTicket)
	for _, ticket := range f.store.model.Tickets() {
		text := findRow(t, rows, ticketRowID(ticket.ID)).text
		require.True(t, strings.HasPrefix(text, ticketState), "%q", text)
		for _, part := range []string{string(ticket.ID), ticket.Title, string(ticket.Type)} {
			require.Contains(t, text, part)
		}
	}
}

func TestActionRowStartsWithAPlusAndHasItsOwnColor(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	for _, ticket := range []model.TicketID{model.NoTicket, stoppedTicket} {
		rows := printRows(t, f.list, ticket)
		action := rows[len(rows)-1]
		require.True(t, strings.HasPrefix(action.text, actionColor+"+ "), "%q", action.text)
		require.True(t, strings.HasSuffix(action.text, colorReset), "%q", action.text)
		for _, object := range rows[:len(rows)-1] {
			require.NotContains(t, object.text, "\x1b", "%q", object.text)
		}
	}
}

func TestObjectRowsOfAListHaveOneWidth(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	for _, ticket := range []model.TicketID{model.NoTicket, unreadTicket} {
		rows := printRows(t, f.list, ticket)
		width := utf8.RuneCountInString(rows[0].text)
		for _, row := range rows[:len(rows)-1] {
			require.Equal(t, width, utf8.RuneCountInString(row.text), "%q", row.text)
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
	header := mainHeader(f.store.model)
	nameColumn := utf8.RuneCountInString(header[:strings.Index(header, "NAME")])
	for _, id := range []RowID{sessionRowID("tied"), ticketRowID(long.ID)} {
		require.Contains(t, findRow(t, rows, id).text, string(long.ID))
	}
	for _, row := range rows[:len(rows)-1] {
		runes := []rune(row.text)
		require.Equal(t, ' ', runes[nameColumn-1], "%q", row.text)
		require.NotEqual(t, ' ', runes[nameColumn], "%q", row.text)
	}
}

func TestTicketListHoldsTheSessionsOfTheTicketAndItsActions(t *testing.T) {
	t.Parallel()
	f := orderFixture(t)
	rows := printRows(t, f.list, unreadTicket)
	require.Equal(t, []RowID{sessionRowID("asking-read"), sessionRowID("tied-unread"), newSessionRowID(unreadTicket)}, rowIDs(rows))
	require.Contains(t, rows[0].text, "prompt of asking-read")
	require.NotContains(t, rows[0].text, string(unreadTicket))

	rows = printRows(t, f.list, emptyTicket)
	require.Equal(t, []RowID{newSessionRowID(emptyTicket), forgetTicketRowID(emptyTicket)}, rowIDs(rows),
		"only a ticket without sessions can be forgotten")

	rows = printRows(t, f.list, stoppedTicket)
	require.NotContains(t, rowIDs(rows), forgetTicketRowID(stoppedTicket), "a stopped session still holds its ticket")

	err := f.list.Rows(context.Background(), &bytes.Buffer{}, "PROJ-9999", testNow)
	require.ErrorIs(t, err, model.ErrUnknownTicket)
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
		for _, row := range rows[:len(rows)-1] {
			for _, r := range row.text {
				require.Falsef(t, r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == '‮' || r == ' ', "%q keeps %U", row.text, r)
			}
		}
		_, value, err := parseRowID(rows[0].id)
		require.NoError(t, err)
		require.Contains(t, []string{string(named.ID), string(prompted.ID)}, value)
	}
	header := TicketHeader(ticket)
	require.NotContains(t, header, "\n")
	require.NotContains(t, header, "\x1b")
	require.NotContains(t, header, FieldSeparator)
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
		require.Len(t, age(testNow.Add(-elapsed), testNow), ageWidth)
	}
	require.Equal(t, noTicketMark, strings.TrimSpace(age(time.Time{}, testNow)))
}
