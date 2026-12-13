package picker

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

// FieldSeparator ends the hidden row ID at the start of each row. The
// rest of the row is the text that the user sees.
const FieldSeparator = "\t"

const (
	glyphWidth         = 2
	stateWidth         = glyphWidth + 1 + 8
	minimumTicketWidth = 12
	nameWidth          = 40
	typeWordWidth      = stateWidth - glyphWidth - 1
	ageWidth           = 4
	columnGap          = "  "
	unreadMark         = "●"
	readMark           = " "
	noTicketMark       = "-"
	actionMark         = "+ "
	actionColor        = "\x1b[32m"
	askingColor        = "\x1b[30;43m"
	workingColor       = "\x1b[36m"
	waitingColor       = "\x1b[34m"
	idleColor          = "\x1b[32m"
	unreadColor        = "\x1b[33m"
	quietColor         = "\x1b[2m"
	colorReset         = "\x1b[0m"
	hoursPerDay        = 24
)

// stateStyle is the look of the state of a row. The glyph is one
// character that a terminal shows glyphWidth cells wide. A quiet row
// needs nothing from the user, so all its text is dim.
type stateStyle struct {
	glyph   string
	color   string
	isQuiet bool
}

// kindGlyphs holds the glyph of every kind except model.TicketKindOther.
// A ticket of another kind shows otherTicketGlyph and its issue type.
var kindGlyphs = map[model.TicketKind]string{
	model.TicketKindBug:     "🐞",
	model.TicketKindTask:    "📋",
	model.TicketKindStory:   "📖",
	model.TicketKindEpic:    "⚡",
	model.TicketKindSubtask: "🧩",
}

// kindWords holds the word of every kind in kindGlyphs. A ticket row
// shows it in place of a state word.
var kindWords = map[model.TicketKind]string{
	model.TicketKindBug:     "bug",
	model.TicketKindTask:    "task",
	model.TicketKindStory:   "story",
	model.TicketKindEpic:    "epic",
	model.TicketKindSubtask: "subtask",
}

const otherTicketGlyph = "🎫"

// ticketStyle returns the look of a ticket row and the word of its kind.
// The word takes the place of a state word.
func ticketStyle(ticket model.Ticket) (stateStyle, string) {
	glyph, hasGlyph := kindGlyphs[ticket.Kind]
	word := kindWords[ticket.Kind]
	if !hasGlyph {
		glyph = otherTicketGlyph
		word = strings.ToLower(cleanLine(string(ticket.Type)))
	}
	return stateStyle{glyph: glyph, color: quietColor, isQuiet: true}, fit(word, typeWordWidth)
}

var stateStyles = map[model.SessionState]stateStyle{
	model.StateAsking:  {glyph: "🙋", color: askingColor},
	model.StateWorking: {glyph: "🤖", color: workingColor},
	model.StateWaiting: {glyph: "⏳", color: waitingColor},
	model.StateIdle:    {glyph: "✅", color: idleColor},
	model.StateStopped: {glyph: "💤", color: quietColor, isQuiet: true},
}

// The sort groups of the rows, from the top of the list.
const (
	askingGroup = iota
	unreadGroup
	readIdleGroup
	otherGroup
	actionGroup
)

// mainHeader returns the header of the main list. It names the columns.
func mainHeader(m *model.Model) string {
	return columnNames(fit("TICKET", ticketColumnWidth(m)), fit("NAME", nameWidth))
}

// ticketListHeader names the columns of the ticket list.
func ticketListHeader() string {
	return columnNames(fit("NAME", nameWidth))
}

// columnNames names the state, the unread mark, the middle columns and
// the age.
func columnNames(middle ...string) string {
	return columns(stateColumn(stateStyle{}, "STATE"), readMark, columns(middle...), fmt.Sprintf("%*s", ageWidth, "AGE"))
}

// ticketColumnWidth returns the width of the ticket column. The column
// holds the longest ticket ID of the model in full. A cut ID would not
// match its own rows.
func ticketColumnWidth(m *model.Model) int {
	width := minimumTicketWidth
	for _, ticket := range m.Tickets() {
		width = max(width, utf8.RuneCountInString(cleanLine(string(ticket.ID))))
	}
	return width
}

// Store keeps the model.
type Store interface {
	// Load returns the stored model for reading. A change of it is never
	// written.
	Load(ctx context.Context) (*model.Model, error)
	// Update loads the model under the lock, runs change and writes the
	// changes. If change returns an error, nothing is written.
	Update(ctx context.Context, change func(*model.Model) error) error
}

// Screen shows the windows of instances to the user.
type Screen interface {
	// Show shows the window of the instance to the user.
	Show(ctx context.Context, instance model.InstanceID) error
	// Capture returns the visible text of the window of a live instance.
	Capture(ctx context.Context, instance model.InstanceID) (string, error)
	// CurrentInstance returns the instance whose window the user sees
	// now. It is empty if the user sees no window of an instance.
	CurrentInstance(ctx context.Context) (model.InstanceID, error)
	// PaneTitles returns the pane title of each instance that has a
	// live pane. A title can be empty. An instance without a live pane
	// has no entry.
	PaneTitles(ctx context.Context) (map[model.InstanceID]string, error)
}

// List prints the rows and the previews of the picker.
type List struct {
	store  Store
	screen Screen
}

// NewList returns a list that reads the model from the store.
func NewList(store Store, screen Screen) *List {
	return &List{store: store, screen: screen}
}

// row is one line of a list before it is sorted.
type row struct {
	id       RowID
	text     string
	group    int
	activity time.Time
}

// Rows prints the main list. For a ticket other than NoTicket it prints
// the ticket list of that ticket. Each row is one line: the row ID, the
// field separator and the text. The order of the lines is the order of
// the list.
func (l *List) Rows(ctx context.Context, w io.Writer, ticket model.TicketID, now time.Time) error {
	m, err := l.store.Load(ctx)
	if err != nil {
		return err
	}
	paneTitles, err := l.screen.PaneTitles(ctx)
	if err != nil {
		return err
	}
	var rows []row
	if ticket == model.NoTicket {
		rows = mainRows(m, paneTitles, now)
	} else {
		rows, err = ticketRows(m, ticket, paneTitles, now)
		if err != nil {
			return err
		}
	}
	for _, r := range rows {
		_, err = io.WriteString(w, string(r.id)+FieldSeparator+r.text+"\n")
		if err != nil {
			return err
		}
	}
	return nil
}

func mainRows(m *model.Model, paneTitles map[model.InstanceID]string, now time.Time) []row {
	ticketWidth := ticketColumnWidth(m)
	var rows []row
	for _, session := range m.Sessions() {
		ticketColumn := noTicketMark
		if !session.IsFree() {
			ticketColumn = cleanLine(string(session.TicketID))
		}
		rows = append(rows, row{
			id: sessionRowID(session.ID),
			text: sessionRowText(session, now, columns(
				fit(ticketColumn, ticketWidth),
				fit(cleanLine(sessionDisplayName(session, paneTitles)), nameWidth),
			)),
			group:    sessionGroup(session),
			activity: session.StateSince,
		})
	}
	for _, ticket := range m.Tickets() {
		activity := ticketActivity(m.SessionsOfTicket(ticket.ID))
		style, word := ticketStyle(ticket)
		rows = append(rows, row{
			id: ticketRowID(ticket.ID),
			text: rowText(style, word, false, columns(
				fit(cleanLine(string(ticket.ID)), ticketWidth),
				fit(cleanLine(ticket.Title), nameWidth),
			), age(activity, now)),
			group:    otherGroup,
			activity: activity,
		})
	}
	sortRows(rows)
	return append(rows, actionRow(newFreeRowID(), "create a new free session"))
}

func ticketRows(m *model.Model, ticket model.TicketID, paneTitles map[model.InstanceID]string, now time.Time) ([]row, error) {
	if _, exists := m.Ticket(ticket); !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownTicket, ticket)
	}
	sessions := ticketSessionRows(m, ticket, paneTitles, now)
	rows := append(sessions, actionRow(newSessionRowID(ticket), "create a new session"))
	if m.CanRemoveTicket(ticket) {
		rows = append(rows, actionRow(forgetTicketRowID(ticket), "forget this ticket"))
	}
	return rows, nil
}

func ticketSessionRows(m *model.Model, ticket model.TicketID, paneTitles map[model.InstanceID]string, now time.Time) []row {
	var rows []row
	for _, session := range m.SessionsOfTicket(ticket) {
		rows = append(rows, row{
			id:       sessionRowID(session.ID),
			text:     sessionRowText(session, now, fit(cleanLine(sessionDisplayName(session, paneTitles)), nameWidth)),
			group:    sessionGroup(session),
			activity: session.StateSince,
		})
	}
	sortRows(rows)
	return rows
}

// sessionDisplayName returns the pane title of a live session, as tmux
// shows it. The title can be empty. A session without a live pane
// returns its own display name.
func sessionDisplayName(session model.Session, paneTitles map[model.InstanceID]string) string {
	title, hasPane := paneTitles[session.InstanceID]
	if hasPane {
		return title
	}
	return session.DisplayName()
}

// TicketHeader is the header of the ticket list. It names the ticket.
func TicketHeader(ticket model.Ticket) string {
	return cleanLine(string(ticket.ID)) + columnGap + cleanLine(ticket.Title) + columnGap + "(" + cleanLine(string(ticket.Type)) + ")"
}

func sessionGroup(session model.Session) int {
	switch {
	case session.State == model.StateAsking:
		return askingGroup
	case session.IsUnread():
		return unreadGroup
	case session.State == model.StateIdle:
		return readIdleGroup
	default:
		return otherGroup
	}
}

// ticketActivity returns the last activity of a ticket. A ticket is never
// unread.
//
// TODO(design): the model keeps no activity time of a ticket itself. The last activity is that of its sessions.
func ticketActivity(sessions []model.Session) time.Time {
	var last time.Time
	for _, session := range sessions {
		if session.StateSince.After(last) {
			last = session.StateSince
		}
	}
	return last
}

// sortRows orders the rows by their group. Inside a group the row with
// the latest activity comes first. Rows with equal activity keep their
// order.
func sortRows(rows []row) {
	slices.SortStableFunc(rows, func(a, b row) int {
		return cmp.Or(cmp.Compare(a.group, b.group), b.activity.Compare(a.activity))
	})
}

func actionRow(id RowID, name string) row {
	return row{id: id, text: paint(actionColor, actionMark+name), group: actionGroup}
}

func columns(fields ...string) string {
	return strings.Join(fields, columnGap)
}

func sessionRowText(session model.Session, now time.Time, middle string) string {
	return rowText(stateStyles[session.State], string(session.State), session.IsUnread(), middle, age(session.StateSince, now))
}

// rowText returns the text of an object row: the state, the unread mark,
// the middle columns and the age. Each part has its own color, so no
// reset cuts another color short. The age is always dim.
func rowText(style stateStyle, word string, isUnread bool, middle, ageColumn string) string {
	middleColor := ""
	if style.isQuiet {
		middleColor = quietColor
	}
	return columns(stateColumn(style, word), mark(isUnread), paint(middleColor, middle), paint(quietColor, ageColumn))
}

// stateColumn returns the glyph and the word of a state. Only the word
// has the color of the style. A style without a glyph leaves its cells
// blank.
func stateColumn(style stateStyle, word string) string {
	glyph := style.glyph
	if glyph == "" {
		glyph = strings.Repeat(" ", glyphWidth)
	}
	padding := max(stateWidth-glyphWidth-1-utf8.RuneCountInString(word), 0)
	return glyph + " " + paint(style.color, word) + strings.Repeat(" ", padding)
}

func paint(color, text string) string {
	if color == "" {
		return text
	}
	return color + text + colorReset
}

func mark(isUnread bool) string {
	if isUnread {
		return paint(unreadColor, unreadMark)
	}
	return readMark
}

// age returns the time since the activity in its largest whole unit.
func age(activity, now time.Time) string {
	if activity.IsZero() {
		return fmt.Sprintf("%*s", ageWidth, noTicketMark)
	}
	elapsed := max(now.Sub(activity), 0)
	var text string
	switch {
	case elapsed < time.Minute:
		text = strconv.Itoa(int(elapsed/time.Second)) + "s"
	case elapsed < time.Hour:
		text = strconv.Itoa(int(elapsed/time.Minute)) + "m"
	case elapsed < hoursPerDay*time.Hour:
		text = strconv.Itoa(int(elapsed/time.Hour)) + "h"
	default:
		text = strconv.Itoa(int(elapsed/(hoursPerDay*time.Hour))) + "d"
	}
	return fmt.Sprintf("%*s", ageWidth, text)
}
