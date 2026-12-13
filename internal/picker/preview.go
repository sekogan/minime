package picker

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// Preview prints the preview of the row. It shows only what Enter opens.
// For a live session it is the last lines of the visible text of its
// window. They fill at most the height. For a ticket it is the table of
// its sessions with the column names. The table fills the width in
// terminal cells. For any other row one sentence says what Enter does.
func (l *List) Preview(ctx context.Context, w io.Writer, row RowID, width, height int, now time.Time) error {
	kind, value, err := parseRowID(row)
	if err != nil {
		return err
	}
	var lines []string
	switch kind {
	case sessionRow:
		lines, err = l.sessionPreview(ctx, model.SessionID(value), height)
	case ticketRow:
		lines, err = l.ticketPreview(ctx, model.TicketID(value), width, now)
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

func (l *List) sessionPreview(ctx context.Context, id model.SessionID, height int) ([]string, error) {
	m, err := l.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	session, exists := m.Session(id)
	if !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownSession, id)
	}
	if !session.IsLive() {
		return []string{"Enter resumes this session."}, nil
	}
	text, err := l.screen.Capture(ctx, session.InstanceID)
	if err != nil {
		return []string{"The window cannot be shown: " + cleanLine(err.Error())}, nil
	}
	return lastLines(strings.Split(cleanText(strings.TrimRight(text, "\n")), "\n"), height), nil
}

// lastLines returns at most the last height lines.
func lastLines(lines []string, height int) []string {
	return lines[max(len(lines)-height, 0):]
}

func (l *List) ticketPreview(ctx context.Context, id model.TicketID, width int, now time.Time) ([]string, error) {
	m, err := l.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	if _, exists := m.Ticket(id); !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownTicket, id)
	}
	paneTitles, err := l.screen.PaneTitles(ctx)
	if err != nil {
		return nil, err
	}
	middle := ticketListColumns(width)
	lines := []string{paint(quietColor, headerText(middle))}
	for _, session := range ticketSessionRows(m, middle, id, paneTitles, now) {
		lines = append(lines, session.text)
	}
	return lines, nil
}
