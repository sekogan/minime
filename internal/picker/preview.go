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

// WritePreview prints the preview of the row. It shows only what Enter
// opens. For a live session it is the last lines of the visible text of
// its window. They fill at most the height. For a stopped session it is
// its transcript tail, a note if it stopped during a turn and one
// sentence that says what Enter does. Long lines of the tail wrap at the
// width. The last lines fill at most the height. For a pending session it
// is what Enter does, the directory and the initial prompt. For a ticket
// it is the table of its sessions with the column names. The table fills
// the width in terminal cells. For a row with a session prompt it is one
// sentence and the text of the prompt. For any other row it says what
// Enter does.
func (l *List) WritePreview(ctx context.Context, w io.Writer, row RowID, width, height int, now time.Time) error {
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
	case startFreeSessionRow:
		lines = []string{"Choose a directory. Then start a new free session there."}
	case startTicketSessionRow:
		lines = []string{fmt.Sprintf("Choose a directory. Then start a new session for the ticket %s there.", cleanLine(value))}
	case startPromptedSessionRow:
		lines, err = l.promptedPreview(value)
	case forgetTicketRow:
		lines = []string{
			fmt.Sprintf("Remove the ticket %s from mm. Jira keeps it. Type its ID to add it again.", cleanLine(value)),
			"The Jira watcher can add it again too, with a new session.",
			"Keep the ticket to prevent this.",
		}
	case updateTicketRow:
		lines = []string{fmt.Sprintf("Fetch the ticket %s from Jira again. Replace its title, type and priority in mm.", cleanLine(value))}
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}

func (l *List) sessionPreview(ctx context.Context, id model.SessionID, width, height int) ([]string, error) {
	session, err := l.store.SessionByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if session.State == model.StatePending {
		return pendingSessionLines(session, width), nil
	}
	if !session.IsLive() {
		tail, err := l.store.TranscriptTail(ctx, id)
		if err != nil {
			return nil, err
		}
		return lastLines(stoppedSessionLines(session, tail, width), height), nil
	}
	text, err := l.screen.Capture(ctx, session.InstanceID)
	if err != nil {
		return []string{"The window cannot be shown: " + cleanLine(err.Error())}, nil
	}
	return lastLines(strings.Split(cleanText(strings.TrimRight(text, "\n")), "\n"), height), nil
}

func pendingSessionLines(session model.Session, width int) []string {
	lines := []string{paint(quietColor, "Enter starts this session.")}
	lines = append(lines, wrap("Directory: "+cleanLine(session.WorkDir), max(width, 1))...)
	if session.InitialPrompt == "" {
		return lines
	}
	lines = append(lines, "")
	return append(lines, messageLines(model.TranscriptMessage{Role: model.MessageRoleUser, Text: session.InitialPrompt}, width)...)
}

func stoppedSessionLines(session model.Session, tail []model.TranscriptMessage, width int) []string {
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

func (l *List) promptedPreview(value string) ([]string, error) {
	ticketID, prompt, err := findPrompt(l.prompts, value)
	if err != nil {
		return nil, err
	}
	lines := []string{
		fmt.Sprintf("Choose a directory. Then start a new session for the ticket %s there with this first message:", cleanLine(string(ticketID))),
		"",
	}
	return append(lines, strings.Split(cleanText(prompt.textFor(ticketID)), "\n")...), nil
}
