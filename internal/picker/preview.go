package picker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

// WritePreview prints the preview of the row. The width is in terminal
// cells and the height is in lines. Only the preview of a live or a
// stopped session is cut to the height.
func (l *List) WritePreview(ctx context.Context, w io.Writer, row RowID, width, height int, now time.Time) error {
	kind, value, err := parseRowID(row)
	if err != nil {
		return err
	}
	var lines []string
	switch kind {
	case sessionRow:
		lines, err = l.sessionPreview(ctx, model.SessionID(value), width, height, now)
	case ticketRow:
		lines, err = l.ticketPreview(ctx, model.TicketID(value), width, now)
	case startFreeSessionRow:
		lines = []string{"Choose a directory. Then start a new session there."}
	case startTicketSessionRow:
		lines = []string{fmt.Sprintf("Choose a directory. Then start a new session for the ticket %s there.", cleanLine(value))}
	case sessionCommandRow:
		lines, err = l.sessionCommandPreview(value)
	case forgetTicketRow:
		lines = []string{
			fmt.Sprintf("Remove the ticket %s from mm. The tracker keeps it. A sync by an agent adds it again.", cleanLine(value)),
			"The Jira watcher can add it again too, with a new session.",
			"Keep the ticket to prevent this.",
		}
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}

func (l *List) sessionPreview(ctx context.Context, id model.SessionID, width, height int, now time.Time) ([]string, error) {
	session, err := l.store.SessionByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if session.State == model.StatePending {
		origin, err := l.originLines(ctx, session, width, now)
		if err != nil {
			return nil, err
		}
		return pendingSessionLines(session, origin, width), nil
	}
	if !session.IsLive() {
		origin, err := l.originLines(ctx, session, width, now)
		if err != nil {
			return nil, err
		}
		tail, err := l.store.TranscriptTail(ctx, id)
		if err != nil {
			return nil, err
		}
		return lastLines(stoppedSessionLines(session, origin, tail, width), height), nil
	}
	text, err := l.screen.Capture(ctx, session.InstanceID)
	if err != nil {
		return []string{"The window cannot be shown: " + cleanLine(err.Error())}, nil
	}
	return lastLines(strings.Split(cleanText(strings.TrimRight(text, "\n")), "\n"), height), nil
}

// originLines says which session added this one and when. It returns nothing
// for a session that no session added.
func (l *List) originLines(ctx context.Context, session model.Session, width int, now time.Time) ([]string, error) {
	if session.CreatorSessionID == "" {
		return nil, nil
	}
	creator, err := l.store.SessionByID(ctx, session.CreatorSessionID)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return nil, err
	}
	name := cleanLine(creator.DisplayName())
	if name == "" {
		name = cleanLine(string(session.CreatorSessionID))
	}
	var lines []string
	for _, part := range wrap(fmt.Sprintf("Added %s ago by the session \"%s\".", age(session.CreatedAt, now), name), max(width, 1)) {
		lines = append(lines, paint(quietColor, part))
	}
	return lines, nil
}

func pendingSessionLines(session model.Session, origin []string, width int) []string {
	lines := []string{paint(quietColor, "Enter starts this session.")}
	lines = append(lines, wrap("Directory: "+cleanLine(session.WorkDir), max(width, 1))...)
	lines = append(lines, origin...)
	if session.InitialPrompt == "" {
		return lines
	}
	lines = append(lines, "")
	return append(lines, messageLines(model.TranscriptMessage{Role: model.MessageRoleUser, Text: session.InitialPrompt}, width)...)
}

func stoppedSessionLines(session model.Session, origin []string, tail []model.TranscriptMessage, width int) []string {
	var lines []string
	for i, message := range tail {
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
	lines = append(lines, origin...)
	return append(lines, paint(quietColor, "Enter resumes this session."))
}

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

func lastLines(lines []string, height int) []string {
	return lines[max(len(lines)-height, 0):]
}

func (l *List) ticketPreview(ctx context.Context, id model.TicketID, width int, now time.Time) ([]string, error) {
	ticket, sessions, err := l.store.TicketWithSessions(ctx, id)
	if err != nil {
		return nil, err
	}
	names, err := l.sessionNames(ctx, sessions)
	if err != nil {
		return nil, err
	}
	shape := ticketListTable(names.projects, width)
	lines := []string{paint(quietColor, shape.header())}
	for _, session := range ticketSessionRows(shape.columns, ticket, sessions, names, now) {
		lines = append(lines, session.text)
	}
	return lines, nil
}

func (l *List) sessionCommandPreview(value string) ([]string, error) {
	ticketID, command, err := findSessionCommand(l.commands, value)
	if err != nil {
		return nil, err
	}
	message := strings.Split(cleanText(command.promptFor(ticketID)), "\n")
	if ticketID == model.NoTicket && command.needsTicket() {
		return append([]string{
			"Choose a ticket. Then choose a directory.",
			"A new session starts there with this first message:",
			"",
		}, message...), nil
	}
	target := "a new session"
	if ticketID != model.NoTicket {
		target += " for the ticket " + cleanLine(string(ticketID))
	}
	lines := []string{
		fmt.Sprintf("Choose a directory. Then start %s there with this first message:", target),
		"",
	}
	return append(lines, message...), nil
}
