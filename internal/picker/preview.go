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
// stopped session is cut to the height. The preview of a ticket shows the same
// sessions as its list. areRemovedSessionsShown has the meaning of
// ShownRemoved.Sessions.
func (l *List) WritePreview(ctx context.Context, w io.Writer, row RowID, width, height int, areRemovedSessionsShown bool, now time.Time) error {
	kind, value, err := parseRowID(row)
	if err != nil {
		return err
	}
	var lines []string
	switch kind {
	case sessionRow:
		lines, err = l.sessionPreview(ctx, model.SessionID(value), width, height, now)
	case ticketRow:
		lines, err = l.ticketPreview(ctx, model.TicketID(value), width, areRemovedSessionsShown, now)
	case startFreeSessionRow:
		lines = []string{"Choose a directory. Then start a new session there."}
	case startTicketSessionRow:
		lines = []string{fmt.Sprintf("Choose a directory. Then start a new session for the ticket %s there.", cleanLine(value))}
	case sessionCommandRow:
		lines, err = l.sessionCommandPreview(value)
	case errorRow:
		lines = []string{value}
	case showRemovedSessionsRow:
		lines = removedPreview("sessions")
	case showRemovedTicketsRow:
		lines = removedPreview("tickets")
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}

func removedPreview(objects string) []string {
	return []string{
		fmt.Sprintf("Turn the removed %s in the lists on or off.", objects),
		"This lasts until the picker closes.",
		"Ctrl-X removes or restores the chosen row.",
	}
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
		return pendingSessionLines(session, origin, width, now), nil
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
	name, err := l.creatorName(ctx, session.CreatorSessionID)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, part := range wrap(fmt.Sprintf("Added %s ago by the session \"%s\".", age(session.CreatedAt, now), name), max(width, 1)) {
		lines = append(lines, paint(quietColor, part))
	}
	return lines, nil
}

// creatorName returns the clean name of the session. If the name is empty or the
// session is gone, creatorName returns the session ID.
func (l *List) creatorName(ctx context.Context, creatorID model.SessionID) (string, error) {
	creator, err := l.store.SessionByID(ctx, creatorID)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return "", err
	}
	return cleanNameOrID(creator.DisplayName(), creatorID), nil
}

func pendingSessionLines(session model.Session, origin []string, width int, now time.Time) []string {
	lines := []string{enterHint(session, "starts")}
	lines = append(lines, wrap("Directory: "+cleanLine(session.WorkDir), max(width, 1))...)
	if !session.StartFailedAt.IsZero() {
		lines = append(lines, wrap(fmt.Sprintf("The last start failed %s ago.", age(session.StartFailedAt, now)), max(width, 1))...)
	}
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
	return append(lines, enterHint(session, "resumes"))
}

func enterHint(session model.Session, verb string) string {
	if session.IsRemoved() {
		verb = "restores and " + verb
	}
	return paint(quietColor, "Enter "+verb+" this session.")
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

func (l *List) ticketPreview(ctx context.Context, id model.TicketID, width int, areRemovedShown bool, now time.Time) ([]string, error) {
	ticket, sessions, err := l.store.TicketWithSessions(ctx, id)
	if err != nil {
		return nil, err
	}
	sessions = shownSessions(ticket, sessions, areRemovedShown)
	names, err := l.sessionNames(ctx, sessions)
	if err != nil {
		return nil, err
	}
	shape := ticketListTable(names.projects).withWidth(width)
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
	target := "a new session"
	if ticketID != model.NoTicket {
		target += " for the ticket " + cleanLine(string(ticketID))
	}
	dir := cleanLine(command.dir)
	var lines []string
	switch asksForTicket := ticketID == model.NoTicket && command.needsTicket(); {
	case command.unknownTicketOnly:
		lines = []string{
			"Choose a ticket. Then choose a directory.",
			"A new session starts there.",
			"For an unknown ticket it gets this first message:",
		}
	case asksForTicket && dir == "":
		lines = []string{
			"Choose a ticket. Then choose a directory.",
			"A new session starts there with this first message:",
		}
	case asksForTicket:
		lines = []string{
			"Choose a ticket.",
			fmt.Sprintf("A new session starts in %s with this first message:", dir),
		}
	case dir == "":
		lines = []string{fmt.Sprintf("Choose a directory. Then start %s there with this first message:", target)}
	default:
		lines = []string{fmt.Sprintf("Start %s in %s with this first message:", target, dir)}
	}
	message := strings.Split(cleanText(command.promptFor(ticketID)), "\n")
	return append(append(lines, ""), message...), nil
}
