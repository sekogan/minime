package picker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var errWrite = errors.New("write failed")

// printDirectories returns the header line and the rows that Directories
// prints.
func printDirectories(t *testing.T, f fixture, mode Mode, ticketID model.TicketID) (printedRow, []printedRow) {
	t.Helper()
	var output bytes.Buffer
	require.NoError(t, f.list.WriteDirectories(context.Background(), &output, mode, ticketID))
	rows := parseRows(t, output.String())
	require.NotEmpty(t, rows)
	return rows[0], rows[1:]
}

// directoryPaths returns the path of each directory row. It fails on any
// other row.
func directoryPaths(t *testing.T, rows []printedRow) []string {
	t.Helper()
	dirs := make([]string, 0, len(rows))
	for _, row := range rows {
		kind, dir, err := parseRowID(row.id)
		require.NoError(t, err)
		require.Equal(t, directoryRow, kind, "%q", row.id)
		require.Equal(t, dir, row.text, "%q", row.id)
		dirs = append(dirs, dir)
	}
	return dirs
}

// inDirectory returns the session with the work directory.
func inDirectory(s model.Session, dir string) model.Session {
	s.WorkDir = dir
	return s
}

func directoryOf(index int) string {
	return fmt.Sprintf("/work/%02d", index)
}

func TestRecentDirectoriesAreDistinctNewestFirstAndCapped(t *testing.T) {
	t.Parallel()
	var sessions []model.Session
	for i := range maxRecentDirectories + 10 {
		dir := directoryOf(i % (maxRecentDirectories + 5))
		sessions = append(sessions, inDirectory(session(fmt.Sprintf("s%02d", i), model.NoTicket, model.StateStopped, time.Duration(i+1)*time.Minute, false), dir))
	}
	f := newFixture(t, nil, sessions)

	header, rows := printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, recentDirectoriesHeader, header.text)
	require.Empty(t, header.id)
	var wantedDirs []string
	for i := range maxRecentDirectories {
		wantedDirs = append(wantedDirs, directoryOf(i))
	}
	require.Equal(t, wantedDirs, directoryPaths(t, rows))
}

func TestRecentDirectoriesTakeTheLatestActivityOfTheirSessions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		inDirectory(session("old", model.NoTicket, model.StateStopped, 3*time.Hour, false), "/a"),
		inDirectory(session("middle", model.NoTicket, model.StateStopped, 2*time.Hour, false), "/b"),
		inDirectory(session("new", model.NoTicket, model.StateReady, time.Hour, false), "/a"),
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
	dirs := directoryPaths(t, rows)
	require.NotContains(t, dirs, directoryOf(3))
	require.Len(t, dirs, maxRecentDirectories)
	require.Equal(t, directoryOf(maxRecentDirectories), dirs[len(dirs)-1])
}

func TestRecentDirectoryWhoseCheckFailsIsHiddenAndTheOthersStay(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{
		inDirectory(session("new", model.NoTicket, model.StateReady, time.Minute, false), "/new"),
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
		inDirectory(session("free", model.NoTicket, model.StateReady, time.Minute, false), "/free"),
		inDirectory(session("tied-old", ticket.ID, model.StateStopped, 3*time.Hour, false), "/tied-old"),
		inDirectory(session("tied-new", ticket.ID, model.StateStopped, 2*time.Hour, false), "/tied-new"),
		inDirectory(session("shared", model.NoTicket, model.StateReady, 2*time.Minute, false), "/tied-old"),
	})

	_, rows := printDirectories(t, f, RecentDirectories, ticket.ID)
	require.Equal(t, []string{"/tied-old", "/tied-new", "/free"}, directoryPaths(t, rows))
	_, rows = printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, []string{"/free", "/tied-old", "/tied-new"}, directoryPaths(t, rows))
}

func TestRecentDirectoriesWithoutSessionsHoldOnlyTheHeader(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)

	header, rows := printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, recentDirectoriesHeader, header.text)
	require.Empty(t, rows)
}

func TestAllDirectoriesAreTheWalkOfTheHome(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, []model.Session{session("a", model.NoTicket, model.StateReady, time.Minute, false)})
	f.directories.walkedDirs = []string{testHomeDir, testHomeDir + "/b", testHomeDir + "/a"}

	header, rows := printDirectories(t, f, AllDirectories, model.NoTicket)
	require.Equal(t, allDirectoriesHeader, header.text)
	require.Equal(t, f.directories.walkedDirs, directoryPaths(t, rows))
	require.Equal(t, []string{testHomeDir}, f.directories.rootDirs)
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
	f.directories.walkedDirs = []string{"/a", "/b", "/c", "/d"}

	err := f.list.WriteDirectories(context.Background(), &failingWriter{failure: 3}, AllDirectories, model.NoTicket)
	require.ErrorIs(t, err, errWrite)
	require.Equal(t, 2, f.directories.visits)
}

func TestDirectoriesRejectABadModeAndAWalkWithoutAHome(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	err := f.list.WriteDirectories(context.Background(), &bytes.Buffer{}, "some", model.NoTicket)
	require.ErrorIs(t, err, errBadMode)
	withoutHome := NewList(f.store, f.refresher, f.screen, f.directories, "", nil, nil)
	err = withoutHome.WriteDirectories(context.Background(), &bytes.Buffer{}, AllDirectories, model.NoTicket)
	require.ErrorIs(t, err, model.ErrMissingInput)
	require.Empty(t, f.directories.rootDirs)
}

func TestDirectoryPathCannotBreakARow(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	strangeDir := "/a\tb\nc/\x1b[31mred"
	f.directories.walkedDirs = []string{strangeDir}

	_, rows := printDirectories(t, f, AllDirectories, model.NoTicket)
	require.Len(t, rows, 1)
	kind, dir, err := parseRowID(rows[0].id)
	require.NoError(t, err)
	require.Equal(t, directoryRow, kind)
	require.Equal(t, strangeDir, dir)
	require.Equal(t, cleanLine(strangeDir), rows[0].text)
}

func TestDirectoriesOfTheTicketSessionsComeFirst(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{
		inDirectory(session("free", model.NoTicket, model.StateReady, time.Minute, false), "/free"),
		inDirectory(session("tied", ticket.ID, model.StateStopped, 2*time.Hour, false), "/tied"),
	})

	_, rows := printDirectories(t, f, RecentDirectories, ticket.ID)
	require.Equal(t, []string{"/tied", "/free"}, directoryPaths(t, rows))
	_, rows = printDirectories(t, f, RecentDirectories, model.NoTicket)
	require.Equal(t, []string{"/free", "/tied"}, directoryPaths(t, rows), "the free flow puts the latest activity first")
}
