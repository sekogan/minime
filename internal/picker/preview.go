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

// Preview prints the preview of the row. It shows only what Enter opens.
// For a live session it is the last lines of the visible text of its
// window. They fill at most the height. For a stopped session it is its
// transcript tail, a note if it stopped during a turn and one sentence
// that says what Enter does. Long lines of the tail wrap at the width.
// The last lines fill at most the height. For a ticket it is the table of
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
		lines, err = l.sessionPreview(ctx, model.SessionID(value), width, height)
	case ticketRow:
		lines, err = l.ticketPreview(ctx, model.TicketID(value), width, now)
	case newFreeRow:
		lines = []string{"Start a new free session in the default directory."}
	case newSessionRow:
		lines, err = l.newSessionPreview(ctx, model.TicketID(value))
	case newFreeInRow:
		lines = []string{"Choose a directory. Then start a new free session there."}
	case newSessionInRow:
		lines = []string{fmt.Sprintf("Choose a directory. Then start a new session for the ticket %s there. The directory becomes the directory of the ticket.", cleanLine(value))}
	case forgetTicketRow:
		lines = []string{fmt.Sprintf("Remove the ticket %s from mm. Jira keeps it. Type its ID to add it again.", cleanLine(value))}
	case updateTicketRow:
		lines = []string{fmt.Sprintf("Fetch the ticket %s from Jira again. Replace its title, type and priority in mm.", cleanLine(value))}
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}

// newSessionPreview names the directory where a new session of the
// ticket starts. It is the work directory of the ticket or else the
// default directory.
func (l *List) newSessionPreview(ctx context.Context, id model.TicketID) ([]string, error) {
	m, err := l.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	ticket, exists := m.Ticket(id)
	if !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownTicket, id)
	}
	directory := "the default directory"
	if ticket.WorkDir != "" {
		directory = "its directory " + cleanLine(underHome(ticket.WorkDir, l.home))
	}
	return []string{fmt.Sprintf("Start a new session for the ticket %s in %s.", cleanLine(string(id)), directory)}, nil
}

func (l *List) sessionPreview(ctx context.Context, id model.SessionID, width, height int) ([]string, error) {
	m, err := l.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	session, exists := m.Session(id)
	if !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownSession, id)
	}
	if !session.IsLive() {
		return lastLines(stoppedSessionLines(session, width), height), nil
	}
	text, err := l.screen.Capture(ctx, session.InstanceID)
	if err != nil {
		return []string{"The window cannot be shown: " + cleanLine(err.Error())}, nil
	}
	return lastLines(strings.Split(cleanText(strings.TrimRight(text, "\n")), "\n"), height), nil
}

func stoppedSessionLines(session model.Session, width int) []string {
	var lines []string
	for i, message := range session.TranscriptTail {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, messageLines(message, width)...)
	}
	if len(lines) == 0 {
		lines = append(lines, paint(quietColor, "No transcript tail is recorded."))
	} else {
		lines = append(lines, "")
	}
	if session.HasStoppedDuringTurn {
		lines = append(lines, paint(quietColor, "The session ended during a turn. The tail may miss its end."))
	}
	return append(lines, paint(quietColor, "Enter resumes this session."))
}

// messageLines returns the clean lines of the message wrapped at the
// width. A prompt of the user has promptMark before each line.
func messageLines(message model.TranscriptMessage, width int) []string {
	mark, color := "", ""
	if message.Role == model.MessageRoleUser {
		mark, color = promptMark, promptColor
	}
	var lines []string
	for _, line := range strings.Split(cleanText(strings.TrimSpace(message.Text)), "\n") {
		for _, part := range wrap(line, max(width-utf8.RuneCountInString(mark), 1)) {
			lines = append(lines, paint(color, mark+part))
		}
	}
	return lines
}

// wrap returns the line in parts of at most width characters.
func wrap(line string, width int) []string {
	runes := []rune(line)
	parts := []string{string(runes[:min(width, len(runes))])}
	for start := width; start < len(runes); start += width {
		parts = append(parts, string(runes[start:min(start+width, len(runes))]))
	}
	return parts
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
