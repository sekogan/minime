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
	stateWidth         = 8
	minimumTicketWidth = 12
	nameWidth          = 40
	typeWidth          = 8
	ageWidth           = 4
	columnGap          = "  "
	unreadMark         = "●"
	readMark           = " "
	noTicketMark       = "-"
	actionMark         = "+ "
	ticketState        = "ticket"
	actionColor        = "\x1b[32m"
	colorReset         = "\x1b[0m"
	hoursPerDay        = 24
)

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
	return columns(
		fit("STATE", stateWidth),
		fit("TICKET", ticketColumnWidth(m)),
		fit("NAME", nameWidth),
		fit("", typeWidth),
		fmt.Sprintf("%*s", ageWidth, "AGE"),
	)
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
			text: columns(
				fit(string(session.State), stateWidth),
				fit(ticketColumn, ticketWidth),
				fit(cleanLine(sessionDisplayName(session, paneTitles)), nameWidth),
				fit("", typeWidth),
				age(session.StateSince, now),
				mark(session.IsUnread()),
			),
			group:    sessionGroup(session),
			activity: session.StateSince,
		})
	}
	for _, ticket := range m.Tickets() {
		activity := ticketActivity(m.SessionsOfTicket(ticket.ID))
		rows = append(rows, row{
			id: ticketRowID(ticket.ID),
			text: columns(
				fit(ticketState, stateWidth),
				fit(cleanLine(string(ticket.ID)), ticketWidth),
				fit(cleanLine(ticket.Title), nameWidth),
				fit(cleanLine(string(ticket.Type)), typeWidth),
				age(activity, now),
				readMark,
			),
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
			id: sessionRowID(session.ID),
			text: columns(
				fit(string(session.State), stateWidth),
				fit(cleanLine(sessionDisplayName(session, paneTitles)), nameWidth),
				age(session.StateSince, now),
				mark(session.IsUnread()),
			),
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
	return row{id: id, text: actionColor + actionMark + name + colorReset, group: actionGroup}
}

func columns(fields ...string) string {
	return strings.Join(fields, columnGap)
}

func mark(isUnread bool) string {
	if isUnread {
		return unreadMark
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
