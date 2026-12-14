package picker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// DirectoryMode selects the rows of the directory menu.
type DirectoryMode string

const (
	// RecentDirectories are the work directories of the sessions.
	RecentDirectories DirectoryMode = "recent"
	// AllDirectories are the home directory and all directories under it.
	AllDirectories DirectoryMode = "all"
)

// maxRecentDirectories is the most rows of the recent directories. The
// user picks a recent directory at a glance. A longer list would push the
// useful rows off the screen. The user finds any other directory among
// all directories.
const maxRecentDirectories = 30

const (
	recentDirectoriesHeader = "RECENT"
	allDirectoriesHeader    = "ALL UNDER ~"
)

var errBadMode = errors.New("bad mode of the directory menu")

// Directories looks at the directories of the user.
type Directories interface {
	// IsDirectory reports whether the path names a directory. A path that
	// does not exist is not a directory.
	IsDirectory(path string) (bool, error)
	// Walk calls visit for the root and for every directory under it. It
	// stops with the error of visit or of the context.
	Walk(ctx context.Context, root string, visit func(path string) error) error
}

// Directories prints the rows of the directory menu in the form of Rows.
// The first line is the header. It names the mode. Each other line is the
// row of one directory. It has no preview label. Its text is the path.
//
// RecentDirectories prints the distinct work directories of the sessions.
// It prints at most maxRecentDirectories of them. A directory that no
// longer exists is left out. So is a path whose check fails. The latest activity of a session in a
// directory comes first. For a ticket other than NoTicket the work
// directory of the ticket comes first. The directories of its sessions
// come next, before the others. The last row is the action that
// shows all directories.
//
// AllDirectories prints the home directory and every directory under it
// in the order of the walk. Each row is written as soon as the walk finds
// it. The walk stops when a write fails. The ticket is not used. An empty
// home directory is an error.
func (l *List) Directories(ctx context.Context, w io.Writer, mode DirectoryMode, ticket model.TicketID) error {
	switch mode {
	case RecentDirectories:
		return l.recentDirectories(ctx, w, ticket)
	case AllDirectories:
		if l.home == "" {
			return fmt.Errorf("%w: home directory", model.ErrMissingInput)
		}
		err := writeRow(w, row{text: allDirectoriesHeader})
		if err != nil {
			return err
		}
		return l.directories.Walk(ctx, l.home, func(path string) error {
			return writeRow(w, directoryListRow(path))
		})
	}
	return fmt.Errorf("%w %q", errBadMode, mode)
}

func (l *List) recentDirectories(ctx context.Context, w io.Writer, ticket model.TicketID) error {
	m, err := l.store.Load(ctx)
	if err != nil {
		return err
	}
	err = writeRow(w, row{text: recentDirectoriesHeader})
	if err != nil {
		return err
	}
	written := 0
	for _, path := range recentDirectories(m, ticket) {
		if written == maxRecentDirectories {
			break
		}
		isDirectory, err := l.directories.IsDirectory(path)
		if err != nil || !isDirectory {
			continue
		}
		err = writeRow(w, directoryListRow(path))
		if err != nil {
			return err
		}
		written++
	}
	return writeRow(w, actionRow(allDirectoriesRowID(), "show all directories under ~"))
}

// workDirectory is the work directory of a ticket or of one or more
// sessions.
type workDirectory struct {
	path string
	// isOfTicket tells that it is the work directory of the wanted ticket.
	isOfTicket bool
	// isOfTicketSession tells that a session of the wanted ticket works in
	// it.
	isOfTicketSession bool
	// activity is the latest activity of a session in it.
	activity time.Time
}

// recentDirectories returns the distinct work directories of the
// sessions in the order of the recent directories.
func recentDirectories(m *model.Model, ticket model.TicketID) []string {
	byPath := map[string]*workDirectory{}
	var found []*workDirectory
	directoryOf := func(path string) *workDirectory {
		directory, exists := byPath[path]
		if !exists {
			directory = &workDirectory{path: path}
			byPath[path] = directory
			found = append(found, directory)
		}
		return directory
	}
	if stored, exists := m.Ticket(ticket); exists && stored.WorkDir != "" {
		directoryOf(stored.WorkDir).isOfTicket = true
	}
	for _, session := range m.Sessions() {
		directory := directoryOf(session.WorkDir)
		if ticket != model.NoTicket && session.TicketID == ticket {
			directory.isOfTicketSession = true
		}
		if session.StateSince.After(directory.activity) {
			directory.activity = session.StateSince
		}
	}
	slices.SortFunc(found, func(a, b *workDirectory) int {
		return cmp.Or(compareTrueFirst(a.isOfTicket, b.isOfTicket), compareTrueFirst(a.isOfTicketSession, b.isOfTicketSession),
			b.activity.Compare(a.activity), cmp.Compare(a.path, b.path))
	})
	paths := make([]string, 0, len(found))
	for _, directory := range found {
		paths = append(paths, directory.path)
	}
	return paths
}

func compareTrueFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	default:
		return 1
	}
}

func directoryListRow(path string) row {
	return row{id: directoryRowID(path), text: cleanLine(path)}
}
