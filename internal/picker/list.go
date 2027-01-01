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

// FieldSeparator ends the hidden row ID at the start of a row. The rest
// of the row is the text that the user sees. The row ID never holds the
// separator.
const FieldSeparator = "\t"

const (
	glyphWidth     = 2
	stateWordWidth = 8
	ticketWidth    = 12
	minNameWidth   = 20
	ageWidth       = 4
	priorityWidth  = 1
	columnGap      = "  "
	markGap        = " "
	unreadMark     = "●"
	readMark       = " "
	noTicketMark   = "-"
	commandMark    = "^ "
	commandColor   = "\x1b[32m"
	askingColor    = "\x1b[38;5;16;48;5;220m"
	readyColor     = "\x1b[38;5;34m"
	busyColor      = "\x1b[38;5;135m"
	parkedColor    = "\x1b[38;5;33m"
	pendingColor   = "\x1b[38;5;172m"
	unreadColor    = "\x1b[33m"
	removedColor   = "\x1b[38;5;167m"
	quietColor     = "\x1b[2m"
	crossedOut     = "\x1b[2;9m"
	blockerColor   = "\x1b[1;31m"
	criticalColor  = "\x1b[31m"
	promptColor    = "\x1b[1m"
	errorColor     = "\x1b[31m"
	promptMark     = "> "
	colorReset     = "\x1b[0m"
	parkedWord     = "parked"
	removedWord    = "removed"

	createSessionKey       = "(Alt-N)"
	createTicketSessionKey = "(Alt-T)"
	hoursPerDay            = 24
)

// stateStyle is the look of the state of a row. The glyph is one
// character that a terminal shows glyphWidth cells wide. color belongs to the
// word of the state. textColor belongs to the cells of the row. It is empty
// for a row that can need the user.
type stateStyle struct {
	glyph     string
	color     string
	textColor string
}

func removedStyle(glyph string) stateStyle {
	return stateStyle{glyph: glyph, color: removedColor, textColor: crossedOut}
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

// ticketStyle returns the look of a ticket row and the word of its kind. The
// word of a removed ticket is removedWord.
func ticketStyle(ticket model.Ticket) (stateStyle, string) {
	glyph, ok := kindGlyphs[ticket.Kind]
	word := kindWords[ticket.Kind]
	if !ok {
		glyph = otherTicketGlyph
		word = strings.ToLower(cleanLine(string(ticket.Type)))
	}
	if ticket.IsRemoved() {
		return removedStyle(glyph), removedWord
	}
	return stateStyle{glyph: glyph, color: quietColor}, word
}

// priorityStyle is the look of the priority cell of a row. The symbol
// fits priorityWidth cells. An empty symbol leaves the cell blank.
type priorityStyle struct {
	symbol string
	color  string
}

// priorityStyles holds the look of each priority. PriorityMajor is the
// default, so its cell is blank and only the unusual rows stand out. No
// symbol is yellow, because the unread mark before the cell is yellow.
var priorityStyles = map[model.Priority]priorityStyle{
	model.PriorityBlocker:  {symbol: "⇈", color: blockerColor},
	model.PriorityCritical: {symbol: "↑", color: criticalColor},
	model.PriorityMajor:    {},
	model.PriorityMinor:    {symbol: "↓", color: quietColor},
}

var stateStyles = map[model.SessionState]stateStyle{
	model.StateAsking:  {glyph: "🙋", color: askingColor},
	model.StateWorking: {glyph: "🤖", color: busyColor},
	model.StateWaiting: {glyph: "⏳", color: busyColor},
	model.StateReady:   {glyph: "✅", color: readyColor},
	model.StatePending: {glyph: "📥", color: pendingColor},
	model.StateStopped: {glyph: "💤", color: quietColor, textColor: quietColor},
}

// The sort groups of the rows, from the top of the list. The sessions of
// needsActionGroup and readyGroup wait for the user. The oldest row comes
// first there, so no session waits forever behind newer ones. In busyGroup,
// parkedGroup and pastGroup the newest row comes first.
const (
	// needsActionGroup holds the asking sessions and the unread sessions.
	// An asking session blocks its agent. A look at it does not clear
	// the block, so a read asking session stays here. An asking session
	// is not ranked above a ready one.
	needsActionGroup = iota
	// readyGroup holds the ready sessions that the user has seen. An
	// unread ready session moves here after the user looks at it, because
	// unread is only a notification.
	readyGroup
	// busyGroup holds the other live sessions. They are working or waiting.
	busyGroup
	// parkedGroup holds the parked sessions in any state. No other group
	// holds one.
	parkedGroup
	// pendingGroup holds the pending sessions in the order of their start.
	pendingGroup
	// pastGroup holds the stopped sessions. It is a log of past activity.
	pastGroup
	commandGroup
)

// rowCells are the texts of one object row. A table shows those that
// its columns pick.
type rowCells struct {
	word     string
	isUnread bool
	priority model.Priority
	ticket   string
	project  string
	sessions string
	name     string
	age      string
}

// column is one column of a table after the frame. The header shows the
// name. A row shows the text that the column picks from the cells of the
// row. Both are fit to the width.
type column struct {
	name  string
	width int
	text  func(rowCells) string
}

const (
	stateHeader    = "STATE"
	kindHeader     = "KIND"
	priorityHeader = "P"
	ticketIDHeader = "TICKET"
	projectHeader  = "PROJECT"
	sessionsHeader = "SESSIONS"
	nameHeader     = "NAME"
	titleHeader    = "TITLE"
	ageHeader      = "AGE"
)

var markWidth = utf8.RuneCountInString(unreadMark)

// table is the shape of one table. wordHeader names the word column
// after the glyph. markHeader names the mark column. Both belong to the
// frame, which every table has. columns are the columns after the frame.
type table struct {
	wordHeader string
	markHeader string
	columns    []column
}

func sessionsTable(projects map[model.SessionID]string) table {
	return table{wordHeader: stateHeader, markHeader: unreadMark, columns: []column{ticketColumn(), projectColumn(projects), nameColumn(nameHeader)}}
}

// ticketsTable returns the table of the tickets view. A ticket is never
// unread. So the mark column has no name.
func ticketsTable() table {
	sessions := column{name: sessionsHeader, width: utf8.RuneCountInString(sessionsHeader), text: func(cells rowCells) string { return cells.sessions }}
	return table{wordHeader: kindHeader, columns: []column{ticketColumn(), sessions, nameColumn(titleHeader)}}
}

func ticketListTable(projects map[model.SessionID]string) table {
	return table{wordHeader: stateHeader, markHeader: unreadMark, columns: []column{projectColumn(projects), nameColumn(nameHeader)}}
}

func ticketColumn() column {
	return column{name: ticketIDHeader, width: ticketWidth, text: func(cells rowCells) string { return cells.ticket }}
}

// nameColumn returns the last column of a table.
func nameColumn(name string) column {
	return column{name: name, width: wholeText, text: func(cells rowCells) string { return cells.name }}
}

// withWidth returns the table with lines of the width in terminal cells.
// The last column takes the cells that the other columns leave. It is never
// narrower than minNameWidth.
func (t table) withWidth(width int) table {
	t.columns = slices.Clone(t.columns)
	last := &t.columns[len(t.columns)-1]
	used := utf8.RuneCountInString(t.header()) - utf8.RuneCountInString(last.name)
	last.width = max(width-used, minNameWidth)
	return t
}

// tableLine is one line of a table: the header or an object row. Every
// line starts with the same frame. The frame is the glyph, the word, the
// mark, the priority and the age. The cells of the columns come after it.
type tableLine struct {
	glyph         string
	word          string
	wordColor     string
	mark          string
	markColor     string
	priority      string
	priorityColor string
	age           string
	ageColor      string
	cells         []string
	cellColor     string
}

// text returns the line. Each part has its own color, so no reset cuts
// another color short.
func (l tableLine) text() string {
	word := truncate(l.word, stateWordWidth)
	ageText := truncate(l.age, ageWidth)
	return joinColumns(
		glyphCell(l.glyph)+" "+paint(l.wordColor, word)+padding(word, stateWordWidth)+
			markGap+paint(l.markColor, fit(l.mark, markWidth))+markGap+
			paint(l.priorityColor, fit(l.priority, priorityWidth))+markGap+
			paint(l.ageColor, alignRight(ageText, ageWidth)),
		paint(l.cellColor, joinColumns(l.cells...)),
	)
}

func (t table) header() string {
	names := make([]string, 0, len(t.columns))
	for _, c := range t.columns {
		names = append(names, fit(c.name, c.width))
	}
	return tableLine{word: t.wordHeader, mark: t.markHeader, priority: priorityHeader, age: ageHeader, cells: names}.text()
}

func glyphCell(glyph string) string {
	if glyph == "" {
		return strings.Repeat(" ", glyphWidth)
	}
	return glyph
}

// PaneTitleReader reads the pane titles of the instances.
type PaneTitleReader interface {
	// PaneTitles returns the pane title of each instance that has a
	// live pane. A title can be empty. An instance without a live pane
	// has no entry.
	PaneTitles(ctx context.Context) (map[model.InstanceID]string, error)
}

type instanceReader interface {
	Instances(ctx context.Context) ([]model.Instance, error)
}

// Screen shows the windows of instances to the user.
type Screen interface {
	PaneTitleReader
	// Show shows the window of the instance to the user.
	Show(ctx context.Context, instanceID model.InstanceID) error
	// Capture returns the visible text of the window of a live instance.
	Capture(ctx context.Context, instanceID model.InstanceID) (string, error)
	// CurrentInstance returns the instance whose window the user sees
	// now. It is empty if the user sees no window of an instance.
	CurrentInstance(ctx context.Context) (model.InstanceID, error)
}

// List prints the rows and the previews of the picker.
type List struct {
	store       Store
	screen      Screen
	directories Directories
	homeDir     string
	masks       []ProjectMask
	commands    []SessionCommand
}

// NewList returns a list. The first mask that matches a work directory
// gives the project name. Each session command adds a row to the sessions
// view, to every ticket list or to both.
func NewList(store Store, screen Screen, directories Directories, homeDir string, masks []ProjectMask, commands []SessionCommand) *List {
	return &List{store: store, screen: screen, directories: directories, homeDir: homeDir, masks: masks, commands: commands}
}

// row is one line of a list before it is sorted.
type row struct {
	id       RowID
	text     string
	group    int
	priority model.Priority
	activity time.Time
}

// menuRows returns the main list in the view of the menu or its ticket list.
// The rows show the stored model and their ages at now. The format is the one
// of OpenList.
//
// In the tickets view a long ticket ID is cut in its column. Such a row ends
// with the whole ID. So a search of the row finds each part of the ID.
func (l *List) menuRows(ctx context.Context, menu Menu, now time.Time) (string, error) {
	var shape table
	var rows []row
	var err error
	switch {
	case menu.TicketID != model.NoTicket:
		shape, rows, err = l.ticketRows(ctx, menu.TicketID, menu.ShownRemoved.Sessions, now)
	case menu.Kind == TicketMenu:
		shape, rows, err = l.ticketsViewRows(ctx, false, now)
	case menu.Mode == SessionsView:
		shape, rows, err = l.sessionsViewRows(ctx, menu.ShownRemoved.Sessions, now)
	case menu.Mode == TicketsView:
		shape, rows, err = l.ticketsViewRows(ctx, menu.ShownRemoved.Tickets, now)
		rows = append(rows, showRemovedCommandRow(showRemovedTicketsRowID(), "tickets", menu.ShownRemoved.Tickets))
	default:
		err = fmt.Errorf("%w %q", errBadMode, menu.Mode)
	}
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for _, r := range append([]row{{text: shape.header()}}, rows...) {
		err = writeRow(&text, r)
		if err != nil {
			return "", err
		}
	}
	return text.String(), nil
}

func writeRow(w io.Writer, r row) error {
	_, err := io.WriteString(w, string(r.id)+FieldSeparator+r.text+"\n")
	return err
}

func (l *List) sessionsViewRows(ctx context.Context, areRemovedShown bool, now time.Time) (table, []row, error) {
	summaries, err := l.store.SessionSummaries(ctx)
	if err != nil {
		return table{}, nil, err
	}
	if !areRemovedShown {
		summaries = slices.DeleteFunc(summaries, func(summary model.SessionSummary) bool { return summary.Session.IsRemoved() })
	}
	sessions := make([]model.Session, 0, len(summaries))
	for _, summary := range summaries {
		sessions = append(sessions, summary.Session)
	}
	names, err := l.sessionNames(ctx, sessions)
	if err != nil {
		return table{}, nil, err
	}
	shape := sessionsTable(names.projects)
	rows := sessionRows(shape.columns, summaries, names, now)
	rows = append(rows, createCommandRows(l.commands, model.NoTicket)...)
	return shape, append(rows, showRemovedCommandRow(showRemovedSessionsRowID(), "sessions", areRemovedShown)), nil
}

func (l *List) ticketsViewRows(ctx context.Context, areRemovedShown bool, now time.Time) (table, []row, error) {
	summaries, err := l.store.TicketSummaries(ctx)
	if err != nil {
		return table{}, nil, err
	}
	shape := ticketsTable()
	var rows []row
	for _, summary := range summaries {
		ticket := summary.Ticket
		if ticket.IsRemoved() && !areRemovedShown {
			continue
		}
		style, word := ticketStyle(ticket)
		shownID := cleanLine(string(ticket.ID))
		text := rowText(shape.columns, style, rowCells{
			word:     word,
			priority: ticket.Priority,
			ticket:   shownID,
			sessions: strconv.Itoa(summary.SessionCount),
			name:     cleanLine(ticket.Title),
			age:      age(summary.ActivityAt(), now),
		})
		if utf8.RuneCountInString(shownID) > ticketWidth {
			text = joinColumns(text, shownID)
		}
		rows = append(rows, row{id: ticketRowID(ticket.ID), text: text, activity: summary.ActivityAt()})
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		return b.activity.Compare(a.activity)
	})
	return shape, rows, nil
}

func ticketHeader(ticket model.Ticket) []string {
	style, word := ticketStyle(ticket)
	facts := style.glyph + " " + word
	if ticket.Priority != model.NoPriority {
		priority := priorityStyles[ticket.Priority]
		text := string(ticket.Priority)
		if priority.symbol != "" {
			text = priority.symbol + " " + text
		}
		facts += columnGap + paint(priority.color, text)
	}
	return []string{facts, cleanLine(ticket.Title), ""}
}

// ticketRows leaves out the command for the removed sessions if the ticket is
// removed. Such a list always shows them.
func (l *List) ticketRows(ctx context.Context, ticketID model.TicketID, areRemovedShown bool, now time.Time) (table, []row, error) {
	ticket, sessions, err := l.store.TicketWithSessions(ctx, ticketID)
	if err != nil {
		return table{}, nil, err
	}
	sessions = shownSessions(ticket, sessions, areRemovedShown)
	names, err := l.sessionNames(ctx, sessions)
	if err != nil {
		return table{}, nil, err
	}
	shape := ticketListTable(names.projects)
	rows := ticketSessionRows(shape.columns, ticket, sessions, names, now)
	rows = append(rows, createCommandRows(l.commands, ticketID)...)
	if !ticket.IsRemoved() {
		rows = append(rows, showRemovedCommandRow(showRemovedSessionsRowID(), "sessions", areRemovedShown))
	}
	return shape, rows, nil
}

func shownSessions(ticket model.Ticket, sessions []model.Session, areRemovedShown bool) []model.Session {
	if areRemovedShown || ticket.IsRemoved() {
		return sessions
	}
	return slices.DeleteFunc(sessions, model.Session.IsRemoved)
}

// showRemovedCommandRow returns the command that turns the removed objects on or
// off. objects names their kind.
func showRemovedCommandRow(id RowID, objects string, areShown bool) row {
	verb := "show"
	if areShown {
		verb = "hide"
	}
	return commandRow(id, verb+" removed "+objects)
}

// createCommandRows returns the rows that create a session of the ticket. For
// NoTicket they create a free session. It leaves out the commands that the
// list does not show. The built-in commands stand after the configured ones.
func createCommandRows(commands []SessionCommand, ticketID model.TicketID) []row {
	rows := make([]row, 0, len(commands)+1)
	var ticketCommandRows []row
	for _, command := range commands {
		if !command.isShownFor(ticketID) {
			continue
		}
		id := sessionCommandRowID(ticketID, command.title)
		if command.title == ticketCommandTitle {
			ticketCommandRows = append(ticketCommandRows, commandRowWithKey(id, command.rowText(), createTicketSessionKey))
			continue
		}
		rows = append(rows, commandRow(id, command.rowText()))
	}
	rows = append(rows, commandRowWithKey(createSessionRowID(ticketID), "create a new session...", createSessionKey))
	return append(rows, ticketCommandRows...)
}

func ticketSessionRows(columns []column, ticket model.Ticket, sessions []model.Session, names sessionNames, now time.Time) []row {
	summaries := make([]model.SessionSummary, 0, len(sessions))
	for _, session := range sessions {
		summaries = append(summaries, model.SessionSummary{Session: session, TicketPriority: ticket.Priority, TicketCreatedAt: ticket.CreatedAt})
	}
	return sessionRows(columns, summaries, names, now)
}

func sessionRows(columns []column, summaries []model.SessionSummary, names sessionNames, now time.Time) []row {
	var ordered, others []model.SessionSummary
	for _, summary := range summaries {
		if summary.Session.State == model.StatePending {
			ordered = append(ordered, summary)
		} else {
			others = append(others, summary)
		}
	}
	slices.SortStableFunc(ordered, model.ComparePendingSessions)
	ordered = append(ordered, others...)
	rows := make([]row, 0, len(ordered))
	for _, summary := range ordered {
		rows = append(rows, sessionListRow(columns, summary, names, now))
	}
	sortRows(rows)
	return rows
}

// sessionNames are the names that the rows of sessions show and that do
// not come from the sessions alone. Only foreground sessions have a pane
// title.
type sessionNames struct {
	paneTitles map[model.SessionID]string
	projects   map[model.SessionID]string
}

func (l *List) sessionNames(ctx context.Context, sessions []model.Session) (sessionNames, error) {
	titles, err := foregroundTitles(ctx, l.screen, l.store)
	if err != nil {
		return sessionNames{}, err
	}
	return sessionNames{paneTitles: titles, projects: l.projectNames(sessions)}, nil
}

func sessionListRow(columns []column, summary model.SessionSummary, names sessionNames, now time.Time) row {
	session := summary.Session
	priority := summary.EffectivePriority()
	ticket := noTicketMark
	if !session.IsFree() {
		ticket = cleanLine(string(session.TicketID))
	}
	style, word := stateStyles[session.State], string(session.State)
	if session.IsParked() {
		style, word = stateStyle{glyph: style.glyph, color: parkedColor}, parkedWord
	}
	if session.IsRemoved() {
		style, word = removedStyle(style.glyph), removedWord
	}
	return row{
		id: sessionRowID(session.ID),
		text: rowText(columns, style, rowCells{
			word:     word,
			isUnread: session.IsUnread(),
			priority: priority,
			ticket:   ticket,
			project:  names.projects[session.ID],
			name:     cleanLine(sessionDisplayName(session, names.paneTitles)),
			age:      age(session.StateSince, now),
		}),
		group:    sessionGroup(session),
		priority: priority,
		activity: session.StateSince,
	}
}

func foregroundTitles(ctx context.Context, panes PaneTitleReader, store instanceReader) (map[model.SessionID]string, error) {
	paneTitles, err := panes.PaneTitles(ctx)
	if err != nil {
		return nil, err
	}
	instances, err := store.Instances(ctx)
	if err != nil {
		return nil, err
	}
	titles := make(map[model.SessionID]string, len(paneTitles))
	for _, instance := range instances {
		title, ok := paneTitles[instance.ID]
		if ok && instance.ForegroundSessionID != "" {
			titles[instance.ForegroundSessionID] = title
		}
	}
	return titles, nil
}

// sessionDisplayName prefers the pane title of a foreground session, even
// an empty one.
func sessionDisplayName(session model.Session, paneTitles map[model.SessionID]string) string {
	title, ok := paneTitles[session.ID]
	if ok {
		return title
	}
	return session.DisplayName()
}

func cleanNameOrID(name string, sessionID model.SessionID) string {
	return cmp.Or(cleanLine(name), cleanLine(string(sessionID)))
}

func sessionGroup(session model.Session) int {
	switch {
	case session.IsParked():
		return parkedGroup
	case session.State == model.StateAsking || session.IsUnread():
		return needsActionGroup
	case session.IsLive() && session.State == model.StateReady:
		return readyGroup
	case session.IsLive():
		return busyGroup
	case session.State == model.StatePending:
		return pendingGroup
	default:
		return pastGroup
	}
}

// sortRows keeps the order of the rows of the pending group. They must
// come in the order of their start.
func sortRows(rows []row) {
	slices.SortStableFunc(rows, func(a, b row) int {
		if a.group == pendingGroup && b.group == pendingGroup {
			return 0
		}
		byPriority := 0
		if isSortedByPriority(a.group) {
			byPriority = model.ComparePriorities(b.priority, a.priority)
		}
		byActivity := b.activity.Compare(a.activity)
		if isOldestFirst(a.group) {
			byActivity = a.activity.Compare(b.activity)
		}
		return cmp.Or(cmp.Compare(a.group, b.group), byPriority, byActivity)
	})
}

func isOldestFirst(group int) bool {
	return group == needsActionGroup || group == readyGroup
}

// isSortedByPriority returns false for the past group, because it is a log
// of past activity. In the parked group a change of a session matters more than
// its priority.
func isSortedByPriority(group int) bool {
	return group == needsActionGroup || group == readyGroup || group == busyGroup
}

func commandRow(id RowID, name string) row {
	return row{id: id, text: paint(commandColor, commandMark+name), group: commandGroup}
}

func commandRowWithKey(id RowID, name, key string) row {
	row := commandRow(id, name)
	row.text += " " + paint(quietColor, key)
	return row
}

func joinColumns(fields ...string) string {
	return strings.Join(fields, columnGap)
}

func rowText(columns []column, style stateStyle, cells rowCells) string {
	mark, markColor := readMark, ""
	if cells.isUnread {
		mark, markColor = unreadMark, unreadColor
	}
	priority := priorityStyles[cells.priority]
	texts := make([]string, 0, len(columns))
	for _, c := range columns {
		texts = append(texts, fit(c.text(cells), c.width))
	}
	return tableLine{
		glyph:         style.glyph,
		word:          cells.word,
		wordColor:     style.color,
		mark:          mark,
		markColor:     markColor,
		priority:      priority.symbol,
		priorityColor: priority.color,
		age:           cells.age,
		ageColor:      cmp.Or(style.textColor, quietColor),
		cells:         texts,
		cellColor:     style.textColor,
	}.text()
}

func paint(color, text string) string {
	if color == "" {
		return text
	}
	return color + text + colorReset
}

// age returns the time since the activity in its largest whole unit.
func age(activity, now time.Time) string {
	if activity.IsZero() {
		return noTicketMark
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
	return text
}
