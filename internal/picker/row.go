package picker

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/sekogan/minime/internal/model"
)

// RowID names one row: a session, a ticket, a directory or an action. It holds only
// letters, digits and the characters "-_.~%+:". So it is safe as a field
// of a row and as an argument of a command line.
type RowID string

// rowKind is the kind of object or action that a row stands for.
type rowKind string

const (
	sessionRow        rowKind = "session"
	ticketRow         rowKind = "ticket"
	newFreeRow        rowKind = "new-free"
	newSessionRow     rowKind = "new-session"
	newFreeInRow      rowKind = "new-free-in"
	newSessionInRow   rowKind = "new-session-in"
	forgetTicketRow   rowKind = "forget-ticket"
	updateTicketRow   rowKind = "update-ticket"
	directoryRow      rowKind = "directory"
	allDirectoriesRow rowKind = "all-directories"
	kindSeparator             = ":"
)

var errBadRow = errors.New("bad row ID")

func newRowID(kind rowKind, value string) RowID {
	return RowID(string(kind) + kindSeparator + url.QueryEscape(value))
}

func parseRowID(row RowID) (rowKind, string, error) {
	kind, escaped, isCut := strings.Cut(string(row), kindSeparator)
	if !isCut {
		return "", "", fmt.Errorf("%w %q", errBadRow, row)
	}
	value, err := url.QueryUnescape(escaped)
	if err != nil {
		return "", "", fmt.Errorf("%w %q: %w", errBadRow, row, err)
	}
	switch rowKind(kind) {
	case sessionRow, ticketRow, newSessionRow, newSessionInRow, forgetTicketRow, updateTicketRow, directoryRow:
		if value == "" {
			return "", "", fmt.Errorf("%w %q: no ID", errBadRow, row)
		}
	case newFreeRow, newFreeInRow, allDirectoriesRow:
		if value != "" {
			return "", "", fmt.Errorf("%w %q: unexpected ID", errBadRow, row)
		}
	default:
		return "", "", fmt.Errorf("%w %q: unknown kind", errBadRow, row)
	}
	return rowKind(kind), value, nil
}

func sessionRowID(id model.SessionID) RowID {
	return newRowID(sessionRow, string(id))
}

func ticketRowID(id model.TicketID) RowID {
	return newRowID(ticketRow, string(id))
}

func newFreeRowID() RowID {
	return newRowID(newFreeRow, "")
}

func newSessionRowID(ticket model.TicketID) RowID {
	return newRowID(newSessionRow, string(ticket))
}

func newFreeInRowID() RowID {
	return newRowID(newFreeInRow, "")
}

func newSessionInRowID(ticket model.TicketID) RowID {
	return newRowID(newSessionInRow, string(ticket))
}

func forgetTicketRowID(ticket model.TicketID) RowID {
	return newRowID(forgetTicketRow, string(ticket))
}

func updateTicketRowID(ticket model.TicketID) RowID {
	return newRowID(updateTicketRow, string(ticket))
}

func directoryRowID(path string) RowID {
	return newRowID(directoryRow, path)
}

func allDirectoriesRowID() RowID {
	return newRowID(allDirectoriesRow, "")
}
