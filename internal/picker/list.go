package picker

import (
	"cmp"
	"context"
	"errors"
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
	minTicketWidth = 12
	minNameWidth   = 20
	ageWidth       = 4
	priorityWidth  = 1
	columnGap      = "  "
	markGap        = " "
	unreadMark     = "●"
	readMark       = " "
	noTicketMark   = "-"
	actionMark     = "+ "
	actionColor    = "\x1b[32m"
	askingColor    = "\x1b[30;43m"
	workingColor   = "\x1b[36m"
	waitingColor   = "\x1b[34m"
	readyColor     = "\x1b[32m"
	unreadColor    = "\x1b[33m"
	quietColor     = "\x1b[2m"
	blockerColor   = "\x1b[1;31m"
	criticalColor  = "\x1b[31m"
	promptColor    = "\x1b[1m"
	promptMark     = "> "
	colorReset     = "\x1b[0m"
	hoursPerDay    = 24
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
// The word stands in the word column. It is dim. The rest of the row is
// not quiet, because the tickets view holds only tickets.
func ticketStyle(ticket model.Ticket) (stateStyle, string) {
	glyph, ok := kindGlyphs[ticket.Kind]
	word := kindWords[ticket.Kind]
	if !ok {
		glyph = otherTicketGlyph
		word = strings.ToLower(cleanLine(string(ticket.Type)))
	}
	return stateStyle{glyph: glyph, color: quietColor}, word
}

// priorityStyle is the look of the priority cell of a row. The symbol
// fits priorityWidth cells. An empty symbol leaves the cell blank.
type priorityStyle struct {
	symbol string
	color  string
}

// priorityStyles holds the look of each priority.
// PriorityMajor is the default, so its cell is blank and only the
// unusual rows stand out. NoPriority is blank too. No symbol is yellow,
// because the unread mark before the cell is yellow.
var priorityStyles = map[model.Priority]priorityStyle{
	model.PriorityBlocker:  {symbol: "⇈", color: blockerColor},
	model.PriorityCritical: {symbol: "↑", color: criticalColor},
	model.PriorityMajor:    {},
	model.PriorityMinor:    {symbol: "↓", color: quietColor},
}

var stateStyles = map[model.SessionState]stateStyle{
	model.StateAsking:  {glyph: "🙋", color: askingColor},
	model.StateWorking: {glyph: "🤖", color: workingColor},
	model.StateWaiting: {glyph: "⏳", color: waitingColor},
	model.StateReady:   {glyph: "✅", color: readyColor},
	model.StateStopped: {glyph: "💤", color: quietColor, isQuiet: true},
}

// The sort groups of the rows, from the top of the list. Inside each
// group the newest row comes first. This keeps the user on the task that
// changed last.
const (
	// needsActionGroup holds the asking sessions and the unread sessions.
	// An asking session blocks its agent. A look at it does not clear
	// the block, so a read asking session stays here. An asking session
	// is not ranked above a ready one.
	needsActionGroup = iota
	// activeGroup holds the other live sessions. An unread session moves
	// here after the user looks at it, because unread is only a
	// notification.
	activeGroup
	// pastGroup holds the stopped sessions. It is a log of past activity.
	pastGroup
	actionGroup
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

// sessionsTable returns the table of the sessions view. Its lines fill
// the width in terminal cells. The projects are the project names of its
// sessions.
func sessionsTable(m *model.Model, projects map[model.SessionID]string, width int) table {
	ticket := ticketColumn(m)
	project := projectColumn(projects)
	return table{wordHeader: stateHeader, markHeader: unreadMark, columns: []column{ticket, project, lastColumn(nameHeader, width, ticket, project)}}
}

// ticketsTable returns the table of the tickets view. Its lines fill the
// width in terminal cells. The word column shows the kind of a ticket. A
// ticket is never unread. So the mark column has no name.
func ticketsTable(m *model.Model, width int) table {
	ticket := ticketColumn(m)
	sessions := column{name: sessionsHeader, width: utf8.RuneCountInString(sessionsHeader), text: func(cells rowCells) string { return cells.sessions }}
	return table{wordHeader: kindHeader, columns: []column{ticket, sessions, lastColumn(titleHeader, width, ticket, sessions)}}
}

// ticketListTable returns the table of the ticket list. Its lines fill
// the width in terminal cells.
func ticketListTable(projects map[model.SessionID]string, width int) table {
	project := projectColumn(projects)
	return table{wordHeader: stateHeader, markHeader: unreadMark, columns: []column{project, lastColumn(nameHeader, width, project)}}
}

// ticketColumn returns the column of the ticket IDs.
func ticketColumn(m *model.Model) column {
	return column{name: ticketIDHeader, width: ticketColumnWidth(m), text: func(cells rowCells) string { return cells.ticket }}
}

// lastColumn returns the last column of a table of the width. It has the
// name and shows the name cell of a row. The fixed columns come
// before it. The last column takes the cells that the rest of a line
// leaves. It is never narrower than minNameWidth.
func lastColumn(name string, width int, fixed ...column) column {
	texts := make([]string, 0, len(fixed)+1)
	for _, c := range fixed {
		texts = append(texts, fit(c.name, c.width))
	}
	used := utf8.RuneCountInString(tableLine{cells: append(texts, "")}.text())
	return column{name: name, width: max(width-used, minNameWidth), text: func(cells rowCells) string { return cells.name }}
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
// another color short. Only the word has the word color, not its
// padding. The age is right-aligned. The mark and the priority each
// have markGap on both sides. All other columns have columnGap between
// them.
func (l tableLine) text() string {
	word := truncate(l.word, stateWordWidth)
	ageText := truncate(l.age, ageWidth)
	return joinColumns(
		glyphCell(l.glyph)+" "+paint(l.wordColor, word)+padding(word, stateWordWidth)+
			markGap+paint(l.markColor, fit(l.mark, markWidth))+markGap+
			paint(l.priorityColor, fit(l.priority, priorityWidth))+markGap+
			paint(l.ageColor, padding(ageText, ageWidth)+ageText),
		paint(l.cellColor, joinColumns(l.cells...)),
	)
}

// header returns the header line of the table. It names the columns.
func (t table) header() string {
	names := make([]string, 0, len(t.columns))
	for _, c := range t.columns {
		names = append(names, fit(c.name, c.width))
	}
	return tableLine{word: t.wordHeader, mark: t.markHeader, priority: priorityHeader, age: ageHeader, cells: names}.text()
}

// glyphCell returns the glyph. An empty glyph becomes blank cells of the
// same width.
func glyphCell(glyph string) string {
	if glyph == "" {
		return strings.Repeat(" ", glyphWidth)
	}
	return glyph
}

// ticketColumnWidth returns the width of the ticket column. The column
// holds the longest ticket ID of the model in full. A cut ID would not
// match its own rows.
func ticketColumnWidth(m *model.Model) int {
	width := minTicketWidth
	for _, ticket := range m.Tickets() {
		width = max(width, utf8.RuneCountInString(cleanLine(string(ticket.ID))))
	}
	return width
}

// StoreReader reads the stored model.
type StoreReader interface {
	// Load returns the stored model. A change of it is never written.
	Load(ctx context.Context) (*model.Model, error)
	// TranscriptTail returns the last messages of the transcript at the
	// last end of a turn, oldest first. It can be empty. An unknown
	// session is an error that wraps model.ErrUnknownSession.
	TranscriptTail(ctx context.Context, id model.SessionID) ([]model.TranscriptMessage, error)
}

// Screen shows the windows of instances to the user.
type Screen interface {
	// Show shows the window of the instance to the user.
	Show(ctx context.Context, instanceID model.InstanceID) error
	// Capture returns the visible text of the window of a live instance.
	Capture(ctx context.Context, instanceID model.InstanceID) (string, error)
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
	store       StoreReader
	refresher   Refresher
	screen      Screen
	directories Directories
	homeDir     string
	masks       []ProjectMask
	prompts     []SessionPrompt
}

// NewList returns a list that reads the model from the store. The
// refresher brings the model up to date before the rows. The directory
// menu walks the home directory. The masks give the project names of the
// sessions. The first mask that matches wins. Each session prompt adds
// a row to a ticket list.
func NewList(store StoreReader, refresher Refresher, screen Screen, directories Directories, homeDir string, masks []ProjectMask, prompts []SessionPrompt) *List {
	return &List{store: store, refresher: refresher, screen: screen, directories: directories, homeDir: homeDir, masks: masks, prompts: prompts}
}

// row is one line of a list before it is sorted.
type row struct {
	id       RowID
	text     string
	group    int
	priority model.Priority
	activity time.Time
}

// WriteRows prints the main list in the view. SessionsView prints the
// sessions and the action that creates a free session. TicketsView
// prints the tickets. For a ticket other than NoTicket it prints the
// ticket list of that ticket in either view. A mode that is not a view
// is an error. Each line is the row ID, the field separator and the
// text. The first line is the header that names the columns. The order
// of the other lines is the order of the list. The header and the object rows fill the width in terminal
// cells.
//
// WriteRows first brings the model up to date. A failed refresh does not
// stop the rows. WriteRows then prints the rows of the stored model and returns
// the error of the refresh.
func (l *List) WriteRows(ctx context.Context, w io.Writer, view Mode, ticketID model.TicketID, width int, now time.Time) error {
	if !isView(view) {
		return fmt.Errorf("%w %q", errBadMode, view)
	}
	refreshErr := l.refresher.Refresh(ctx, now)
	return errors.Join(l.printRows(ctx, w, view, ticketID, width, now), refreshErr)
}

func (l *List) printRows(ctx context.Context, w io.Writer, view Mode, ticketID model.TicketID, width int, now time.Time) error {
	m, err := l.store.Load(ctx)
	if err != nil {
		return err
	}
	var shape table
	var rows []row
	switch {
	case ticketID != model.NoTicket:
		paneTitles, err := l.screen.PaneTitles(ctx)
		if err != nil {
			return err
		}
		names := sessionNames{paneTitles: foregroundTitles(m, paneTitles), projects: l.projectNames(m.SessionsByTicket(ticketID))}
		shape = ticketListTable(names.projects, width)
		rows, err = ticketRows(m, shape.columns, ticketID, l.prompts, names, now)
		if err != nil {
			return err
		}
	case view == SessionsView:
		paneTitles, err := l.screen.PaneTitles(ctx)
		if err != nil {
			return err
		}
		names := sessionNames{paneTitles: foregroundTitles(m, paneTitles), projects: l.projectNames(m.Sessions())}
		shape = sessionsTable(m, names.projects, width)
		rows = sessionsViewRows(m, shape.columns, names, now)
	case view == TicketsView:
		shape = ticketsTable(m, width)
		rows = ticketsViewRows(m, shape.columns, now)
	default:
		return fmt.Errorf("%w %q", errBadMode, view)
	}
	header := row{text: shape.header()}
	for _, r := range append([]row{header}, rows...) {
		err = writeRow(w, r)
		if err != nil {
			return err
		}
	}
	return nil
}

// writeRow writes the row as one line: the row ID, the field separator
// and the text.
func writeRow(w io.Writer, r row) error {
	_, err := io.WriteString(w, string(r.id)+FieldSeparator+r.text+"\n")
	return err
}

func sessionsViewRows(m *model.Model, columns []column, names sessionNames, now time.Time) []row {
	var rows []row
	for _, session := range m.Sessions() {
		rows = append(rows, sessionListRow(columns, session, m.EffectivePriority(session), names, now))
	}
	sortRows(rows)
	return append(rows, actionRow(startFreeSessionRowID(), "create a new free session..."))
}

// ticketsViewRows returns a row for each ticket. The ticket with the
// latest activity comes first. A row shows the number of the sessions of
// its ticket.
func ticketsViewRows(m *model.Model, columns []column, now time.Time) []row {
	var rows []row
	for _, ticket := range m.Tickets() {
		sessions := m.SessionsByTicket(ticket.ID)
		activity := ticketActivity(sessions)
		style, word := ticketStyle(ticket)
		rows = append(rows, row{
			id: ticketRowID(ticket.ID),
			text: rowText(columns, style, rowCells{
				word:     word,
				priority: ticket.Priority,
				ticket:   cleanLine(string(ticket.ID)),
				sessions: strconv.Itoa(len(sessions)),
				name:     cleanLine(ticket.Title),
				age:      age(activity, now),
			}),
			activity: activity,
		})
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		return b.activity.Compare(a.activity)
	})
	return rows
}

// ticketHeader returns the header lines of the ticket list of the
// ticket. The first line shows the glyph and the word of the ticket kind,
// then the priority. The priority has the color of its cell in a row. A
// ticket without a priority shows none. The second line is the title. An
// empty line ends the header.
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

// ticketRows returns the rows of the ticket list. The sessions come
// first. The action rows follow. A row for each session prompt comes
// right before the row that creates a plain session.
func ticketRows(m *model.Model, columns []column, ticketID model.TicketID, prompts []SessionPrompt, names sessionNames, now time.Time) ([]row, error) {
	if _, found := m.Ticket(ticketID); !found {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownTicket, ticketID)
	}
	rows := ticketSessionRows(m, columns, ticketID, names, now)
	for _, prompt := range prompts {
		rows = append(rows, actionRow(startPromptedSessionRowID(ticketID, prompt.name), "create a new session: "+cleanLine(prompt.name)+"..."))
	}
	rows = append(rows, actionRow(startTicketSessionRowID(ticketID), "create a new session..."))
	rows = append(rows, actionRow(updateTicketRowID(ticketID), "update from Jira"))
	if m.CanRemoveTicket(ticketID) {
		rows = append(rows, actionRow(forgetTicketRowID(ticketID), "forget this ticket"))
	}
	return rows, nil
}

func ticketSessionRows(m *model.Model, columns []column, ticketID model.TicketID, names sessionNames, now time.Time) []row {
	var rows []row
	for _, session := range m.SessionsByTicket(ticketID) {
		rows = append(rows, sessionListRow(columns, session, m.EffectivePriority(session), names, now))
	}
	sortRows(rows)
	return rows
}

// sessionNames are the names that the rows of sessions show and that
// do not come from the sessions alone. The pane titles name the
// foreground sessions. The projects map holds the project name of each
// session.
type sessionNames struct {
	paneTitles map[model.SessionID]string
	projects   map[model.SessionID]string
}

func sessionListRow(columns []column, session model.Session, priority model.Priority, names sessionNames, now time.Time) row {
	ticket := noTicketMark
	if !session.IsFree() {
		ticket = cleanLine(string(session.TicketID))
	}
	return row{
		id: sessionRowID(session.ID),
		text: rowText(columns, stateStyles[session.State], rowCells{
			word:     string(session.State),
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

// foregroundTitles returns the pane titles by the foreground session of
// each instance.
func foregroundTitles(m *model.Model, paneTitles map[model.InstanceID]string) map[model.SessionID]string {
	titles := make(map[model.SessionID]string, len(paneTitles))
	for instanceID, title := range paneTitles {
		session, found := m.ForegroundSession(instanceID)
		if found {
			titles[session.ID] = title
		}
	}
	return titles
}

// sessionDisplayName returns the pane title of a foreground session, as
// tmux shows it. The title can be empty. Any other session returns its
// own display name.
func sessionDisplayName(session model.Session, paneTitles map[model.SessionID]string) string {
	title, ok := paneTitles[session.ID]
	if ok {
		return title
	}
	return session.DisplayName()
}

func sessionGroup(session model.Session) int {
	switch {
	case session.State == model.StateAsking || session.IsUnread():
		return needsActionGroup
	case session.IsLive():
		return activeGroup
	default:
		return pastGroup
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

// sortRows orders the rows by their group. Inside the needs-action and
// the active group a higher priority comes first. Then the row with the
// latest activity comes first. Rows with equal keys keep their order.
func sortRows(rows []row) {
	slices.SortStableFunc(rows, func(a, b row) int {
		byPriority := 0
		if isSortedByPriority(a.group) {
			byPriority = model.ComparePriorities(b.priority, a.priority)
		}
		return cmp.Or(cmp.Compare(a.group, b.group), byPriority, b.activity.Compare(a.activity))
	})
}

// isSortedByPriority reports whether the group orders its rows by
// priority. The past group is a log of past activity. It has no
// priority key.
func isSortedByPriority(group int) bool {
	return group == needsActionGroup || group == activeGroup
}

func actionRow(id RowID, name string) row {
	return row{id: id, text: paint(actionColor, actionMark+name), group: actionGroup}
}

func joinColumns(fields ...string) string {
	return strings.Join(fields, columnGap)
}

// rowText returns the text of an object row in a table with the columns.
// The mark of an unread row has its own color. The priority symbol has
// its own color, also in a quiet row. The cells of the columns are dim in
// a quiet row. The age is always dim.
func rowText(columns []column, style stateStyle, cells rowCells) string {
	mark, markColor := readMark, ""
	if cells.isUnread {
		mark, markColor = unreadMark, unreadColor
	}
	priority := priorityStyles[cells.priority]
	cellColor := ""
	if style.isQuiet {
		cellColor = quietColor
	}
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
		ageColor:      quietColor,
		cells:         texts,
		cellColor:     cellColor,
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
