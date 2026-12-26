package picker

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/sekogan/minime/internal/model"
)

// RowID names one row: a session, a ticket, a directory or an action. It
// holds only letters, digits and the characters "-_.~%+:". So it is safe
// as a field of a row and as an argument of a command line.
type RowID string

// rowKind is the kind of object or action that a row stands for.
type rowKind string

const (
	sessionRow              rowKind = "session"
	ticketRow               rowKind = "ticket"
	startFreeSessionRow     rowKind = "new-free"
	startTicketSessionRow   rowKind = "new-session"
	startPromptedSessionRow rowKind = "new-prompted"
	forgetTicketRow         rowKind = "forget-ticket"
	updateTicketRow         rowKind = "update-ticket"
	directoryRow            rowKind = "directory"
	kindSeparator                   = ":"
	partSeparator                   = "/"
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
	case sessionRow, ticketRow, startTicketSessionRow, startPromptedSessionRow, forgetTicketRow, updateTicketRow, directoryRow:
		if value == "" {
			return "", "", fmt.Errorf("%w %q: no ID", errBadRow, row)
		}
	case startFreeSessionRow:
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

func startFreeSessionRowID() RowID {
	return newRowID(startFreeSessionRow, "")
}

func startTicketSessionRowID(ticketID model.TicketID) RowID {
	return newRowID(startTicketSessionRow, string(ticketID))
}

func forgetTicketRowID(ticketID model.TicketID) RowID {
	return newRowID(forgetTicketRow, string(ticketID))
}

func updateTicketRowID(ticketID model.TicketID) RowID {
	return newRowID(updateTicketRow, string(ticketID))
}

func directoryRowID(dir string) RowID {
	return newRowID(directoryRow, dir)
}

// startPromptedSessionRowID takes NoTicket for a free session. A ticket ID
// never holds partSeparator. So the first one in the value ends the ticket
// ID.
func startPromptedSessionRowID(ticketID model.TicketID, name string) RowID {
	return newRowID(startPromptedSessionRow, string(ticketID)+partSeparator+name)
}

// parsePromptedValue takes the value of a row of the kind
// startPromptedSessionRow. The ticket ID is NoTicket for a free session.
func parsePromptedValue(value string) (model.TicketID, string, error) {
	ticket, name, found := strings.Cut(value, partSeparator)
	isTicketValid := ticket == string(model.NoTicket) || ticketIDPattern.MatchString(ticket)
	if !found || !isTicketValid || name == "" {
		return model.NoTicket, "", fmt.Errorf("%w %q: want a ticket ID or nothing, %q and a command name", errBadRow, value, partSeparator)
	}
	return model.TicketID(ticket), name, nil
}
