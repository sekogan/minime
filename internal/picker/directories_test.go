package picker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var errWrite = errors.New("write failed")

// printDirectories returns the header line and the rows that Directories
// prints. In the recent mode it checks that the last row is the action
// that shows all directories and leaves that row out.
func printDirectories(t *testing.T, f fixture, mode DirectoryMode, ticket model.TicketID) (printedRow, []printedRow) {
	t.Helper()
	var output bytes.Buffer
	require.NoError(t, f.list.Directories(context.Background(), &output, mode, ticket))
	rows := parseRows(t, output.String())
	if mode == RecentDirectories {
		require.GreaterOrEqual(t, len(rows), 2)
		last := rows[len(rows)-1]
		require.Equal(t, allDirectoriesRowID(), last.id)
		rows = rows[:len(rows)-1]
	}
	return rows[0], rows[1:]
}

// directoryPaths returns the path of each directory row. It fails on any
// other row.
func directoryPaths(t *testing.T, rows []printedRow) []string {
	t.Helper()
	paths := make([]string, 0, len(rows))
	for _, row := range rows {
		kind, path, err := parseRowID(row.id)
		require.NoError(t, err)
		require.Equal(t, directoryRow, kind, "%q", row.id)
		require.Empty(t, row.label, "%q", row.id)
		require.Equal(t, path, row.text, "%q", row.id)
		paths = append(paths, path)
	}
	return paths
}

// inDirectory returns the session with the work directory.
func inDirectory(s model.Session, directory string) model.Session {
	s.WorkDir = directory
	return s
}

func directoryOf(index int) string {
	return fmt.Sprintf("/work/%02d", index)
}

func TestRecentDirectoriesAreDistinctNewestFirstAndCapped(t *testing.T) {
	t.Parallel()
	var sessions []model.Session
	for i := range maxRecentDirectories + 10 {
		directory := directoryOf(i % (maxRecentDirectories + 5))
		sessions = append(sessions, inDirectory(session(fmt.Sprintf("s%02d", i), model.NoTicket, model.StateStopped, time.Duration(i+1)*time.Minute, false), directory))
	}
	f := newFixture(t, nil, sessions)

	header, rows := printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, recentDirectoriesHeader, header.text)
	require.Empty(t, header.id)
	var wanted []string
	for i := range maxRecentDirectories {
		wanted = append(wanted, directoryOf(i))
	}
	require.Equal(t, wanted, directoryPaths(t, rows))
}

func TestRecentDirectoriesTakeTheLatestActivityOfTheirSessions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		inDirectory(session("old", model.NoTicket, model.StateStopped, 3*time.Hour, false), "/a"),
		inDirectory(session("middle", model.NoTicket, model.StateStopped, 2*time.Hour, false), "/b"),
		inDirectory(session("new", model.NoTicket, model.StateIdle, time.Hour, false), "/a"),
	})

	_, rows := printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, []string{"/a", "/b"}, directoryPaths(t, rows))
}

func TestMissingRecentDirectoryIsHiddenAndLeavesItsPlaceToTheNext(t *testing.T) {
	t.Parallel()
	var sessions []model.Session
	for i := range maxRecentDirectories + 1 {
		sessions = append(sessions, inDirectory(session(fmt.Sprintf("s%02d", i), model.NoTicket, model.StateStopped, time.Duration(i+1)*time.Minute, false), directoryOf(i)))
	}
	f := newFixture(t, nil, sessions)
	f.directories.missing[directoryOf(3)] = true

	_, rows := printDirectories(t, f, RecentDirectories, model.NoTicket)
	paths := directoryPaths(t, rows)
	require.NotContains(t, paths, directoryOf(3))
	require.Len(t, paths, maxRecentDirectories)
	require.Equal(t, directoryOf(maxRecentDirectories), paths[len(paths)-1])
}

func TestRecentDirectoryWhoseCheckFailsIsHiddenAndTheOthersStay(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		inDirectory(session("new", model.NoTicket, model.StateIdle, time.Minute, false), "/new"),
		inDirectory(session("broken", model.NoTicket, model.StateStopped, time.Hour, false), "/broken"),
		inDirectory(session("old", model.NoTicket, model.StateStopped, 2*time.Hour, false), "/old"),
	})
	f.directories.failing["/broken"] = true

	_, rows := printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, []string{"/new", "/old"}, directoryPaths(t, rows))
}

func TestDirectoriesOfTheTicketComeFirst(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		inDirectory(session("free", model.NoTicket, model.StateIdle, time.Minute, false), "/free"),
		inDirectory(session("tied-old", ticket.ID, model.StateStopped, 3*time.Hour, false), "/tied-old"),
		inDirectory(session("tied-new", ticket.ID, model.StateStopped, 2*time.Hour, false), "/tied-new"),
		inDirectory(session("shared", model.NoTicket, model.StateIdle, 2*time.Minute, false), "/tied-old"),
	})

	_, rows := printDirectories(t, f, RecentDirectories, ticket.ID)
	require.Equal(t, []string{"/tied-old", "/tied-new", "/free"}, directoryPaths(t, rows))
	_, rows = printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, []string{"/free", "/tied-old", "/tied-new"}, directoryPaths(t, rows))
}

func TestRecentDirectoriesEndWithAGreenActionThatShowsAll(t *testing.T) {
	t.Parallel()
	for _, sessions := range [][]model.Session{nil, {session("a", model.NoTicket, model.StateIdle, time.Minute, false)}} {
		f := newFixture(t, nil, sessions)
		var output bytes.Buffer
		require.NoError(t, f.list.Directories(context.Background(), &output, RecentDirectories, model.NoTicket))
		lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
		require.Len(t, lines, len(sessions)+2)
		fields := strings.Split(lines[len(lines)-1], FieldSeparator)
		require.Len(t, fields, 3)
		require.Equal(t, allDirectoriesRowID(), RowID(fields[0]))
		require.Empty(t, fields[1])
		require.True(t, strings.HasPrefix(fields[2], actionColor), "%q", fields[2])
		require.Contains(t, fields[2], "all directories")
	}
}

func TestAllDirectoriesAreTheWalkOfTheHome(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{session("a", model.NoTicket, model.StateIdle, time.Minute, false)})
	f.directories.walked = []string{testHomeDir, testHomeDir + "/b", testHomeDir + "/a"}

	header, rows := printDirectories(t, f, AllDirectories, model.NoTicket)
	require.Equal(t, allDirectoriesHeader, header.text)
	require.Equal(t, f.directories.walked, directoryPaths(t, rows))
	require.Equal(t, []string{testHomeDir}, f.directories.roots)
}

type failingWriter struct {
	writes  int
	failure int
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes >= w.failure {
		return 0, errWrite
	}
	return len(p), nil
}

func TestWalkStopsWhenAWriteFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	f.directories.walked = []string{"/a", "/b", "/c", "/d"}

	err := f.list.Directories(context.Background(), &failingWriter{failure: 3}, AllDirectories, model.NoTicket)
	require.ErrorIs(t, err, errWrite)
	require.Equal(t, 2, f.directories.visits)
}

func TestDirectoriesRejectABadModeAndAWalkWithoutAHome(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	err := f.list.Directories(context.Background(), &bytes.Buffer{}, "some", model.NoTicket)
	require.ErrorIs(t, err, errBadMode)
	withoutHome := NewList(f.store, f.refresher, f.screen, f.directories, "")
	err = withoutHome.Directories(context.Background(), &bytes.Buffer{}, AllDirectories, model.NoTicket)
	require.ErrorIs(t, err, model.ErrMissingInput)
	require.Empty(t, f.directories.roots)
}

func TestDirectoryPathCannotBreakARow(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	strange := "/a\tb\nc/\x1b[31mred"
	f.directories.walked = []string{strange}

	_, rows := printDirectories(t, f, AllDirectories, model.NoTicket)
	require.Len(t, rows, 1)
	kind, path, err := parseRowID(rows[0].id)
	require.NoError(t, err)
	require.Equal(t, directoryRow, kind)
	require.Equal(t, strange, path)
	require.Equal(t, cleanLine(strange), rows[0].text)
}

func TestDirectoryOfTheTicketComesFirstThenThoseOfItsSessions(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task", WorkDir: "/stored"}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		inDirectory(session("free", model.NoTicket, model.StateIdle, time.Minute, false), "/free"),
		inDirectory(session("tied", ticket.ID, model.StateStopped, 2*time.Hour, false), "/tied"),
	})

	_, rows := printDirectories(t, f, RecentDirectories, ticket.ID)
	require.Equal(t, []string{"/stored", "/tied", "/free"}, directoryPaths(t, rows))
	_, rows = printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, []string{"/free", "/tied"}, directoryPaths(t, rows), "the free flow does not use the ticket directory")

	f.directories.missing["/stored"] = true
	_, rows = printDirectories(t, f, RecentDirectories, ticket.ID)
	require.Equal(t, []string{"/tied", "/free"}, directoryPaths(t, rows))
}
