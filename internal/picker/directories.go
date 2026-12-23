package picker

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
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

// Directories looks at the directories of the user.
type Directories interface {
	// IsDirectory reports whether the path names a directory. A path that
	// does not exist is not a directory.
	IsDirectory(path string) (bool, error)
	// Resolve returns the path of a directory with every symbolic link in
	// it replaced by its target. A path that is not a directory is an
	// error that wraps ErrNotDirectory. A path that does not exist is not
	// a directory.
	Resolve(path string) (string, error)
	// Walk calls visit for the root and for every directory under it. It
	// stops with the error of visit or of the context.
	Walk(ctx context.Context, root string, visit func(path string) error) error
}

// WriteDirectories prints the rows of the directory menu in the form of
// WriteRows. The first line is the header. It names the mode. Each other
// line is the row of one directory. Its text is the path.
//
// RecentDirectories prints the distinct work directories of the sessions.
// It prints at most maxRecentDirectories of them. A directory that no
// longer exists is left out. So is a path whose check fails. The latest
// activity of a session in a directory comes first. For a ticket other
// than NoTicket the directories of its sessions come before the others.
//
// AllDirectories prints the home directory and every directory under it
// in the order of the walk. Each row is written as soon as the walk finds
// it. The walk stops when a write fails. The ticket is not used. An empty
// home directory is an error. So is any other mode.
func (l *List) WriteDirectories(ctx context.Context, w io.Writer, mode Mode, ticketID model.TicketID) error {
	switch mode {
	case RecentDirectories:
		return l.writeRecentDirectories(ctx, w, ticketID)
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

func (l *List) writeRecentDirectories(ctx context.Context, w io.Writer, ticketID model.TicketID) error {
	m, err := l.store.Load(ctx)
	if err != nil {
		return err
	}
	err = writeRow(w, row{text: recentDirectoriesHeader})
	if err != nil {
		return err
	}
	written := 0
	for _, path := range recentDirectories(m, ticketID) {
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
	return nil
}

// workDirectory is the work directory of one or more sessions.
type workDirectory struct {
	path string
	// isOfTicketSession tells that a session of the wanted ticket works in
	// it.
	isOfTicketSession bool
	// activity is the latest activity of a session in it.
	activity time.Time
}

// recentDirectories returns the distinct work directories of the
// sessions in the order of the recent directories.
func recentDirectories(m *model.Model, ticketID model.TicketID) []string {
	byPath := map[string]*workDirectory{}
	var found []*workDirectory
	for _, session := range m.Sessions() {
		directory, ok := byPath[session.WorkDir]
		if !ok {
			directory = &workDirectory{path: session.WorkDir}
			byPath[session.WorkDir] = directory
			found = append(found, directory)
		}
		if ticketID != model.NoTicket && session.TicketID == ticketID {
			directory.isOfTicketSession = true
		}
		if session.StateSince.After(directory.activity) {
			directory.activity = session.StateSince
		}
	}
	slices.SortFunc(found, func(a, b *workDirectory) int {
		return cmp.Or(compareTrueFirst(a.isOfTicketSession, b.isOfTicketSession), b.activity.Compare(a.activity), cmp.Compare(a.path, b.path))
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
