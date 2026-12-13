package picker

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// Preview prints the details of the row. For a session with an instance
// it prints the visible text of its window. If the window cannot be read,
// for example because its command ended, it prints the details of the
// session and the reason.
func (l *List) Preview(ctx context.Context, w io.Writer, row RowID, now time.Time) error {
	kind, value, err := parseRowID(row)
	if err != nil {
		return err
	}
	var lines []string
	switch kind {
	case sessionRow:
		lines, err = l.sessionPreview(ctx, model.SessionID(value), now)
	case ticketRow:
		lines, err = l.ticketPreview(ctx, model.TicketID(value), now)
	case newFreeRow:
		lines = []string{"Start a new free session in the default directory."}
	case newSessionRow:
		lines = []string{fmt.Sprintf("Start a new session for the ticket %s in the default directory.", cleanLine(value))}
	case forgetTicketRow:
		lines = []string{fmt.Sprintf("Remove the ticket %s from mm. Jira keeps it. Type its ID to add it again.", cleanLine(value))}
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}

func (l *List) sessionPreview(ctx context.Context, id model.SessionID, now time.Time) ([]string, error) {
	m, err := l.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	session, exists := m.Session(id)
	if !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownSession, id)
	}
	var captureErr error
	if session.IsLive() {
		var text string
		text, captureErr = l.screen.Capture(ctx, session.InstanceID)
		if captureErr == nil {
			return []string{cleanText(strings.TrimRight(text, "\n"))}, nil
		}
	}
	ticket := noTicketMark
	if !session.IsFree() {
		ticket = cleanLine(string(session.TicketID))
	}
	lines := []string{
		"Name: " + cleanLine(session.DisplayName()),
		"State: " + string(session.State) + " for " + strings.TrimSpace(age(session.StateSince, now)),
		"Ticket: " + ticket,
		"Directory: " + cleanLine(session.WorkDir),
		"Session: " + cleanLine(string(session.ID)),
	}
	if captureErr != nil {
		lines = append(lines, "", "The window cannot be shown: "+cleanLine(captureErr.Error()))
	}
	return lines, nil
}

func (l *List) ticketPreview(ctx context.Context, id model.TicketID, now time.Time) ([]string, error) {
	m, err := l.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	ticket, exists := m.Ticket(id)
	if !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownTicket, id)
	}
	paneTitles, err := l.screen.PaneTitles(ctx)
	if err != nil {
		return nil, err
	}
	lines := []string{TicketHeader(ticket), ""}
	sessions := ticketSessionRows(m, id, paneTitles, now)
	if len(sessions) == 0 {
		return append(lines, "The ticket has no sessions."), nil
	}
	lines = append(lines, "Sessions:")
	for _, session := range sessions {
		lines = append(lines, session.text)
	}
	return lines, nil
}
