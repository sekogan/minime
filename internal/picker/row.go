package picker

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/sekogan/minime/internal/model"
)

// RowID names one row: a session, a ticket, a directory, a command or an
// error. It holds only letters, digits and the characters "-_.~%+:". So it is
// safe as a field of a row and as an argument of a command line.
type RowID string

// rowKind is the kind of object or command that a row stands for.
type rowKind string

const (
	sessionRow            rowKind = "session"
	ticketRow             rowKind = "ticket"
	startFreeSessionRow   rowKind = "new-free"
	startTicketSessionRow rowKind = "new-session"
	sessionCommandRow     rowKind = "session-command"
	// showRemovedSessionsRow and showRemovedTicketsRow also stand for the
	// opposite command. So the cursor can stay on the row.
	showRemovedSessionsRow rowKind = "show-removed-sessions"
	showRemovedTicketsRow  rowKind = "show-removed-tickets"
	directoryRow           rowKind = "directory"
	errorRow               rowKind = "error"
	kindSeparator                  = ":"
	partSeparator                  = "/"
)

var errBadRow = errors.New("bad row ID")

func newRowID(kind rowKind, value string) RowID {
	return RowID(string(kind) + kindSeparator + url.QueryEscape(value))
}

func parseRowID(row RowID) (rowKind, string, error) {
	kind, escaped, found := strings.Cut(string(row), kindSeparator)
	if !found {
		return "", "", fmt.Errorf("%w %q", errBadRow, row)
	}
	value, err := url.QueryUnescape(escaped)
	if err != nil {
		return "", "", fmt.Errorf("%w %q: %w", errBadRow, row, err)
	}
	switch rowKind(kind) {
	case sessionRow, ticketRow, startTicketSessionRow, sessionCommandRow, directoryRow, errorRow:
		if value == "" {
			return "", "", fmt.Errorf("%w %q: no ID", errBadRow, row)
		}
	case startFreeSessionRow, showRemovedSessionsRow, showRemovedTicketsRow:
		if value != "" {
			return "", "", fmt.Errorf("%w %q: unexpected ID", errBadRow, row)
		}
	default:
		return "", "", fmt.Errorf("%w %q: unknown kind", errBadRow, row)
	}
	return rowKind(kind), value, nil
}

// sessionIDFromRow returns an empty ID for an empty row and for a row that is
// not a session.
func sessionIDFromRow(row RowID) (model.SessionID, error) {
	if row == "" {
		return "", nil
	}
	kind, value, err := parseRowID(row)
	if err != nil || kind != sessionRow {
		return "", err
	}
	return model.SessionID(value), nil
}

func sessionRowID(id model.SessionID) RowID {
	return newRowID(sessionRow, string(id))
}

func ticketRowID(id model.TicketID) RowID {
	return newRowID(ticketRow, string(id))
}

func startFreeSessionRowID() RowID {
	return newRowID(startFreeSessionRow, "")
}

func startTicketSessionRowID(ticketID model.TicketID) RowID {
	return newRowID(startTicketSessionRow, string(ticketID))
}

// createSessionRowID returns the ID of the row "create a new session..." in the
// list of the ticket. NoTicket stands for the sessions view.
func createSessionRowID(ticketID model.TicketID) RowID {
	if ticketID == model.NoTicket {
		return startFreeSessionRowID()
	}
	return startTicketSessionRowID(ticketID)
}

func showRemovedSessionsRowID() RowID {
	return newRowID(showRemovedSessionsRow, "")
}

func showRemovedTicketsRowID() RowID {
	return newRowID(showRemovedTicketsRow, "")
}

func directoryRowID(dir string) RowID {
	return newRowID(directoryRow, dir)
}

// errorRowID takes the clean text of the preview of the error. So the preview
// always fits the row, also after the error changed or went away in the store.
func errorRowID(preview string) RowID {
	return newRowID(errorRow, preview)
}

// sessionCommandRowID takes NoTicket for a free session. The ticket ID is
// escaped, so the first partSeparator in the value ends it.
func sessionCommandRowID(ticketID model.TicketID, title string) RowID {
	return newRowID(sessionCommandRow, url.QueryEscape(string(ticketID))+partSeparator+title)
}

// parseSessionCommandValue takes the value of a row of the kind
// sessionCommandRow. The ticket ID is NoTicket for a free session.
func parseSessionCommandValue(value string) (model.TicketID, string, error) {
	escaped, title, found := strings.Cut(value, partSeparator)
	if !found {
		return model.NoTicket, "", fmt.Errorf("%w %q: expected an optional ticket ID, %q and a command title", errBadRow, value, partSeparator)
	}
	ticket, err := url.QueryUnescape(escaped)
	if err != nil {
		return model.NoTicket, "", fmt.Errorf("%w %q: %w", errBadRow, value, err)
	}
	return model.TicketID(ticket), title, nil
}
