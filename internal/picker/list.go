package picker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

// FieldSeparator ends each of the two hidden fields at the start of a
// row. The first field is the row ID. The second is the preview label.
// The rest of the row is the text that the user sees. No field holds
// the separator.
const FieldSeparator = "\t"

const (
	glyphWidth         = 2
	stateWordWidth     = 8
	minimumTicketWidth = 12
	minimumNameWidth   = 20
	ageWidth           = 4
	priorityWidth      = 1
	columnGap          = "  "
	markGap            = " "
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
	blockerColor       = "\x1b[1;31m"
	criticalColor      = "\x1b[31m"
	promptColor        = "\x1b[1m"
	promptMark         = "> "
	colorReset         = "\x1b[0m"
	hoursPerDay        = 24
	missingMark        = "(missing)"
	// maxHeaderDirectoryWidth is the most characters of the directory in
	// the ticket header. The header does not know the width of the
	// terminal. A terminal is rarely narrower than 80 cells. The kind,
	// the priority and the missing mark take about 35 of them.
	maxHeaderDirectoryWidth = 40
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
	return stateStyle{glyph: glyph, color: quietColor, isQuiet: true}, word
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
	model.StateIdle:    {glyph: "✅", color: idleColor},
	model.StateStopped: {glyph: "💤", color: quietColor, isQuiet: true},
}

// The sort groups of the rows, from the top of the list. Inside each
// group the newest row comes first. This keeps the user on the task that
// changed last.
const (
	// needsActionGroup holds the asking sessions and the unread sessions.
	// An asking session blocks its agent. A look at it does not clear
	// the block, so a read asking session stays here. An asking session
	// is not ranked above an idle one.
	needsActionGroup = iota
	// activeGroup holds the other live sessions. An unread session moves
	// here after the user looks at it, because unread is only a
	// notification.
	activeGroup
	// pastGroup holds the tickets and the stopped sessions. It is a log
	// of past activity.
	pastGroup
	actionGroup
)

// rowCells are the texts of one object row. A table shows those that
// its middle columns pick.
type rowCells struct {
	state    string
	isUnread bool
	priority model.Priority
	ticket   string
	name     string
	age      string
}

// column is one middle column of a table. The header shows the name. A
// row shows the text that the column picks from the cells of the row.
// Both are fit to the width.
type column struct {
	name  string
	width int
	text  func(rowCells) string
}

const (
	stateHeader    = "STATE"
	priorityHeader = "P"
	nameHeader     = "NAME"
	ageHeader      = "AGE"
)

var markWidth = utf8.RuneCountInString(unreadMark)

// mainColumns returns the middle columns of the main list. Its lines
// fill the width in terminal cells.
func mainColumns(m *model.Model, width int) []column {
	ticketColumn := column{name: "TICKET", width: ticketColumnWidth(m), text: func(cells rowCells) string { return cells.ticket }}
	return []column{ticketColumn, nameColumn(width, ticketColumn)}
}

// ticketListColumns returns the middle columns of the ticket list. Its
// lines fill the width in terminal cells.
func ticketListColumns(width int) []column {
	return []column{nameColumn(width)}
}

// nameColumn returns the name column of a table of the width. It is the
// last column. The fixed middle columns come before it. The name column
// takes the cells that the rest of a line leaves. It is never narrower
// than minimumNameWidth.
func nameColumn(width int, fixed ...column) column {
	texts := make([]string, 0, len(fixed)+1)
	for _, c := range fixed {
		texts = append(texts, fit(c.name, c.width))
	}
	used := utf8.RuneCountInString(tableLine{middle: append(texts, "")}.text())
	return column{name: nameHeader, width: max(width-used, minimumNameWidth), text: func(cells rowCells) string { return cells.name }}
}

// tableLine is one line of a table: the header or an object row. Every
// line has the same frame before the middle columns. The glyph, the
// state, the mark, the priority and the age come first. The middle
// columns come last.
type tableLine struct {
	glyph         string
	state         string
	stateColor    string
	mark          string
	markColor     string
	priority      string
	priorityColor string
	age           string
	ageColor      string
	middle        []string
	middleColor   string
}

// text returns the line. Each part has its own color, so no reset cuts
// another color short. Only the state word has the state color, not its
// padding. The age is right-aligned. The mark and the priority each
// have markGap on both sides. All other columns have columnGap between
// them.
func (l tableLine) text() string {
	word := cut(l.state, stateWordWidth)
	ageText := cut(l.age, ageWidth)
	return columns(
		glyphCell(l.glyph)+" "+paint(l.stateColor, word)+padding(word, stateWordWidth)+
			markGap+paint(l.markColor, fit(l.mark, markWidth))+markGap+
			paint(l.priorityColor, fit(l.priority, priorityWidth))+markGap+
			paint(l.ageColor, padding(ageText, ageWidth)+ageText),
		paint(l.middleColor, columns(l.middle...)),
	)
}

// headerText returns the header of a table with the middle columns. It
// names the columns. The mark column shows the unread mark.
func headerText(middle []column) string {
	names := make([]string, 0, len(middle))
	for _, c := range middle {
		names = append(names, fit(c.name, c.width))
	}
	return tableLine{state: stateHeader, mark: unreadMark, priority: priorityHeader, age: ageHeader, middle: names}.text()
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
	store       Store
	refresher   Refresher
	screen      Screen
	directories Directories
	home        string
}

// NewList returns a list that reads the model from the store. The
// refresher brings the model up to date before the rows. A preview shows
// "~" for the home directory. The directory menu walks it.
func NewList(store Store, refresher Refresher, screen Screen, directories Directories, home string) *List {
	return &List{store: store, refresher: refresher, screen: screen, directories: directories, home: home}
}

// row is one line of a list before it is sorted. The label names what
// the preview shows. It can be empty.
type row struct {
	id       RowID
	label    string
	text     string
	group    int
	priority model.Priority
	activity time.Time
}

// Rows prints the main list. For a ticket other than NoTicket it prints
// the ticket list of that ticket. Each line is the row ID, the field
// separator, the preview label, the field separator and the text. The
// first line is the header that names the
// columns. The order of the other lines is the order of the list. The
// header and the object rows fill the width in terminal cells.
//
// Rows first brings the model up to date. A failed refresh does not stop
// the rows. Rows then prints the rows of the stored model and returns
// the error of the refresh.
func (l *List) Rows(ctx context.Context, w io.Writer, ticket model.TicketID, width int, now time.Time) error {
	refreshErr := l.refresher.Refresh(ctx, now)
	return errors.Join(l.printRows(ctx, w, ticket, width, now), refreshErr)
}

func (l *List) printRows(ctx context.Context, w io.Writer, ticket model.TicketID, width int, now time.Time) error {
	m, err := l.store.Load(ctx)
	if err != nil {
		return err
	}
	paneTitles, err := l.screen.PaneTitles(ctx)
	if err != nil {
		return err
	}
	var middle []column
	var rows []row
	if ticket == model.NoTicket {
		middle = mainColumns(m, width)
		rows = mainRows(m, middle, paneTitles, now)
	} else {
		middle = ticketListColumns(width)
		rows, err = ticketRows(m, middle, ticket, paneTitles, now)
		if err != nil {
			return err
		}
	}
	header := row{text: headerText(middle)}
	for _, r := range append([]row{header}, rows...) {
		err = writeRow(w, r)
		if err != nil {
			return err
		}
	}
	return nil
}

// writeRow writes the row as one line: the row ID, the field separator,
// the preview label, the field separator and the text.
func writeRow(w io.Writer, r row) error {
	_, err := io.WriteString(w, string(r.id)+FieldSeparator+r.label+FieldSeparator+r.text+"\n")
	return err
}

func mainRows(m *model.Model, middle []column, paneTitles map[model.InstanceID]string, now time.Time) []row {
	var rows []row
	for _, session := range m.Sessions() {
		rows = append(rows, sessionListRow(middle, session, m.EffectivePriority(session), paneTitles, now))
	}
	for _, ticket := range m.Tickets() {
		activity := ticketActivity(m.SessionsOfTicket(ticket.ID))
		style, word := ticketStyle(ticket)
		rows = append(rows, row{
			id: ticketRowID(ticket.ID),
			text: rowText(middle, style, rowCells{
				state:    word,
				priority: ticket.Priority,
				ticket:   cleanLine(string(ticket.ID)),
				name:     cleanLine(ticket.Title),
				age:      age(activity, now),
			}),
			group:    pastGroup,
			activity: activity,
		})
	}
	sortRows(rows)
	return append(rows,
		actionRow(newFreeRowID(), "create a new free session"),
		actionRow(newFreeInRowID(), "create a new free session in..."))
}

// ticketHeader returns the header lines of the ticket list of the
// ticket. The first line shows the glyph and the word of the ticket kind,
// then the priority, then the work directory. The priority has the color
// of its cell in a row. A ticket without a priority shows none. The
// directory shows "~" for home. A long directory is cut at its start, so
// its end stays visible. isDirectoryMissing marks the directory as
// missing. A ticket without a directory shows none. The second line is
// the title. An empty line ends the header.
func ticketHeader(ticket model.Ticket, home string, isDirectoryMissing bool) []string {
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
	if ticket.WorkDir != "" {
		facts += columnGap + cutStart(cleanLine(underHome(ticket.WorkDir, home)), maxHeaderDirectoryWidth)
		if isDirectoryMissing {
			facts += markGap + paint(criticalColor, missingMark)
		}
	}
	return []string{facts, cleanLine(ticket.Title), ""}
}

// underHome returns the path with "~" in place of the home directory.
// A path outside home stays as it is.
func underHome(path, home string) string {
	if path == home {
		return "~"
	}
	rest, isUnderHome := strings.CutPrefix(path, strings.TrimSuffix(home, "/")+"/")
	if !isUnderHome {
		return path
	}
	return homePrefix + rest
}

func ticketRows(m *model.Model, middle []column, ticket model.TicketID, paneTitles map[model.InstanceID]string, now time.Time) ([]row, error) {
	if _, exists := m.Ticket(ticket); !exists {
		return nil, fmt.Errorf("%w %q", model.ErrUnknownTicket, ticket)
	}
	sessions := ticketSessionRows(m, middle, ticket, paneTitles, now)
	rows := append(sessions,
		actionRow(newSessionRowID(ticket), "create a new session"),
		actionRow(newSessionInRowID(ticket), "create a new session in..."),
		actionRow(updateTicketRowID(ticket), "update from Jira"))
	if m.CanRemoveTicket(ticket) {
		rows = append(rows, actionRow(forgetTicketRowID(ticket), "forget this ticket"))
	}
	return rows, nil
}

func ticketSessionRows(m *model.Model, middle []column, ticket model.TicketID, paneTitles map[model.InstanceID]string, now time.Time) []row {
	var rows []row
	for _, session := range m.SessionsOfTicket(ticket) {
		rows = append(rows, sessionListRow(middle, session, m.EffectivePriority(session), paneTitles, now))
	}
	sortRows(rows)
	return rows
}

func sessionListRow(middle []column, session model.Session, priority model.Priority, paneTitles map[model.InstanceID]string, now time.Time) row {
	ticket := noTicketMark
	if !session.IsFree() {
		ticket = cleanLine(string(session.TicketID))
	}
	return row{
		id:    sessionRowID(session.ID),
		label: sessionLabel(session),
		text: rowText(middle, stateStyles[session.State], rowCells{
			state:    string(session.State),
			isUnread: session.IsUnread(),
			priority: priority,
			ticket:   ticket,
			name:     cleanLine(sessionDisplayName(session, paneTitles)),
			age:      age(session.StateSince, now),
		}),
		group:    sessionGroup(session),
		priority: priority,
		activity: session.StateSince,
	}
}

// sessionLabel returns the preview label of a session. It names the
// last element of its work directory with a slash at the end.
func sessionLabel(session model.Session) string {
	return "directory: " + cleanLine(strings.TrimSuffix(filepath.Base(session.WorkDir), "/")) + "/"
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

func columns(fields ...string) string {
	return strings.Join(fields, columnGap)
}

// rowText returns the text of an object row in a table with the middle
// columns. The mark of an unread row has its own color. The priority
// symbol has its own color, also in a quiet row. The middle columns are
// dim in a quiet row. The age is always dim.
func rowText(middle []column, style stateStyle, cells rowCells) string {
	mark, markColor := readMark, ""
	if cells.isUnread {
		mark, markColor = unreadMark, unreadColor
	}
	priority := priorityStyles[cells.priority]
	middleColor := ""
	if style.isQuiet {
		middleColor = quietColor
	}
	texts := make([]string, 0, len(middle))
	for _, c := range middle {
		texts = append(texts, fit(c.text(cells), c.width))
	}
	return tableLine{
		glyph:         style.glyph,
		state:         cells.state,
		stateColor:    style.color,
		mark:          mark,
		markColor:     markColor,
		priority:      priority.symbol,
		priorityColor: priority.color,
		age:           cells.age,
		ageColor:      quietColor,
		middle:        texts,
		middleColor:   middleColor,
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
