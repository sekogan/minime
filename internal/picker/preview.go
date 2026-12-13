package picker

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

const noneValue = "none"

// field is one labeled part of a preview. Each value is one line. The
// values of a wide field take the full width under their label.
type field struct {
	label  string
	values []string
	isWide bool
}

// Preview prints the details of the row. For a session with an instance
// it prints the visible text of its window. If the window cannot be read,
// for example because its command ended, it prints the details of the
// session and the reason.
//
// The preview of a session or a ticket has one layout: the row of the
// object, a blank line and the labeled fields.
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
	ticket := noneValue
	if !session.IsFree() {
		ticket = cleanLine(string(session.TicketID))
		if found, isKnown := m.Ticket(session.TicketID); isKnown {
			ticket = TicketHeader(found)
		}
	}
	name := cleanLine(session.DisplayName())
	fields := []field{
		{label: "Name", values: []string{name}},
		{label: "Ticket", values: []string{ticket}},
		{label: "Directory", values: []string{cleanLine(session.WorkDir)}},
		{label: "Session", values: []string{cleanLine(string(session.ID))}},
	}
	if captureErr != nil {
		fields = append(fields, field{label: "Window", values: []string{"cannot be shown: " + cleanLine(captureErr.Error())}})
	}
	return previewLines(sessionRowLine(session, name, now), fields), nil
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
	var sessions []string
	for _, session := range ticketSessionRows(m, id, paneTitles, now) {
		sessions = append(sessions, session.text)
	}
	if len(sessions) == 0 {
		sessions = []string{noneValue}
	}
	return previewLines(TicketHeader(ticket), []field{{label: "Sessions", values: sessions, isWide: true}}), nil
}

// previewLines returns the layout of an object preview: the header, a
// blank line and the fields.
func previewLines(header string, fields []field) []string {
	return append([]string{header, ""}, fieldLines(fields)...)
}

// fieldLines returns the fields with their values. Each label is dim.
// The values of narrow fields start in one column, after the label of
// the field. The values of a wide field start on the line after its
// label.
func fieldLines(fields []field) []string {
	labelWidth := 0
	for _, f := range fields {
		if !f.isWide {
			labelWidth = max(labelWidth, utf8.RuneCountInString(f.label))
		}
	}
	var lines []string
	for _, f := range fields {
		if f.isWide {
			lines = append(append(lines, paint(quietColor, f.label)), f.values...)
			continue
		}
		label := paint(quietColor, fit(f.label, labelWidth))
		for _, value := range f.values {
			lines = append(lines, columns(label, value))
			label = strings.Repeat(" ", labelWidth)
		}
	}
	return lines
}
