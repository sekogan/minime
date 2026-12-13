package picker

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	noneValue      = "none"
	nameLabel      = "Name"
	ticketLabel    = "Ticket"
	directoryLabel = "Directory"
	titleLabel     = "Title"
	typeLabel      = "Type"
)

// labelWidth is the width of the longest label. The values of every
// preview start in one column.
var labelWidth = slices.Max([]int{
	len(nameLabel), len(ticketLabel), len(directoryLabel), len(titleLabel), len(typeLabel),
})

// PreviewHeadLines is the number of lines at the top of the preview of a
// session or a ticket. They hold the fields, the blank line and the
// column names of the content. They stay in place while the content
// scrolls.
const PreviewHeadLines = 4

// field is one labeled line of a preview.
type field struct {
	label string
	value string
}

// Preview prints the preview of the row.
//
// The preview of a session or a ticket has one layout: the fields, a
// blank line and the content. The fields hold what the row hides or
// cuts. The content is a look at what Enter opens. For a session with an
// instance it is the visible text of its window. For a ticket it is the
// ticket list. Its table fills the width in terminal cells. A stopped
// session has no content.
func (l *List) Preview(ctx context.Context, w io.Writer, row RowID, width int, now time.Time) error {
	kind, value, err := parseRowID(row)
	if err != nil {
		return err
	}
	var lines []string
	switch kind {
	case sessionRow:
		lines, err = l.sessionPreview(ctx, model.SessionID(value))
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

func (l *List) sessionPreview(ctx context.Context, id model.SessionID) ([]string, error) {
	m, err := l.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	session, exists := m.Session(id)
	if !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownSession, id)
	}
	var paneTitles map[model.InstanceID]string
	if session.IsLive() {
		paneTitles, err = l.screen.PaneTitles(ctx)
		if err != nil {
			return nil, err
		}
	}
	ticket := noneValue
	if !session.IsFree() {
		ticket = cleanLine(string(session.TicketID))
		if found, isKnown := m.Ticket(session.TicketID); isKnown {
			ticket = columns(ticket, cleanLine(found.Title))
		}
	}
	fields := []field{
		{label: nameLabel, value: cleanLine(sessionDisplayName(session, paneTitles))},
		{label: ticketLabel, value: ticket},
		{label: directoryLabel, value: cleanLine(session.WorkDir)},
	}
	var content []string
	if session.IsLive() {
		text, captureErr := l.screen.Capture(ctx, session.InstanceID)
		if captureErr != nil {
			text = "The window cannot be shown: " + cleanLine(captureErr.Error())
		}
		content = strings.Split(cleanText(strings.TrimRight(text, "\n")), "\n")
	}
	return previewLines(fields, content), nil
}

func (l *List) ticketPreview(ctx context.Context, id model.TicketID, width int, now time.Time) ([]string, error) {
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
	middle := ticketListColumns(width)
	content := []string{paint(quietColor, headerText(middle))}
	for _, session := range ticketSessionRows(m, middle, id, paneTitles, now) {
		content = append(content, session.text)
	}
	fields := []field{
		{label: titleLabel, value: cleanLine(ticket.Title)},
		{label: typeLabel, value: cleanLine(string(ticket.Type))},
	}
	return previewLines(fields, content), nil
}

// previewLines returns the fields, a blank line and the content. Each
// label is dim. Without content there is no blank line.
func previewLines(fields []field, content []string) []string {
	var lines []string
	for _, f := range fields {
		lines = append(lines, columns(paint(quietColor, fit(f.label, labelWidth)), f.value))
	}
	if len(content) == 0 {
		return lines
	}
	return append(append(lines, ""), content...)
}
