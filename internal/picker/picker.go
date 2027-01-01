// Package picker builds the rows and the previews of the picker. It acts
// on the row that the user chose or on the text that the user typed. It
// also shows the errors of the sessions in a list of their own. It runs no
// program and opens no file.
package picker

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// defaultPrompt ends the prompt of a list.
const defaultPrompt = "> "

const (
	ticketMenuPrompt = "ticket? > "
	directoryPrompt  = "directory? > "
)

// maxPromptTicketWidth is the most characters of a ticket ID in a prompt.
// Typed text can be longer, such as the address of a ticket.
const maxPromptTicketWidth = 40

// unknownTicketText is the header of the directory menu of a ticket that the
// store does not hold.
const unknownTicketText = "Unknown ticket."

// The hints tell what to type in a menu. The text of each command row starts
// with "^". The first "^" in the search line anchors the match to the start of
// the row.
const (
	filterHint         = "type to filter"
	commandsHint       = filterHint + ", ^^ for commands"
	typedTicketHint    = filterHint + " or enter a new ID"
	typedDirectoryHint = filterHint + " or enter a full path"
)

// noRowText is the header of a list after Enter on text that matches no row.
const noRowText = "No row matches."

// errorWidth is the width of an error above a list in characters. A chooser
// can cut a longer line. The picker does not know the width of the list. This
// width fits half of a terminal with 80 columns. The preview has the other half.
const errorWidth = 36

// homePrefix starts a typed path under the home directory.
const homePrefix = "~/"

var ErrNotDirectory = errors.New("not a directory")

var (
	errNoRow        = errors.New("no row matches")
	errBadChoice    = errors.New("bad choice from the menu")
	errMissingPart  = errors.New("missing part")
	errRelativeHome = errors.New("the home directory is not an absolute path")
	errBadDirectory = errors.New("the text is not an absolute path or a path under ~/")
	errBadMode      = errors.New("bad mode of the menu")
)

// Store keeps the sessions, the tickets and the instances. An unknown ID
// is an error that wraps model.ErrNotFound.
type Store interface {
	// Update runs change in one write transaction. If change returns an
	// error, nothing is written.
	Update(ctx context.Context, change func() error) error

	// SessionSummaries also returns the removed sessions.
	SessionSummaries(ctx context.Context) ([]model.SessionSummary, error)
	SessionByID(ctx context.Context, sessionID model.SessionID) (model.Session, error)
	// ForegroundSession also returns model.ErrNotFound for an instance
	// without a foreground session.
	ForegroundSession(ctx context.Context, instanceID model.InstanceID) (model.Session, error)
	Instances(ctx context.Context) ([]model.Instance, error)
	// TicketSummaries also returns the removed tickets.
	TicketSummaries(ctx context.Context) ([]model.TicketSummary, error)
	TicketByID(ctx context.Context, ticketID model.TicketID) (model.Ticket, error)
	// TicketWithSessions also returns the removed sessions.
	TicketWithSessions(ctx context.Context, ticketID model.TicketID) (model.Ticket, []model.Session, error)
	// WorkDirs returns one item for each pair of a directory and a
	// ticket. It leaves out the removed sessions.
	WorkDirs(ctx context.Context) ([]model.WorkDirUse, error)
	// Version returns a number that changes after each change of the model
	// by another process. It can also change without one.
	Version(ctx context.Context) (int64, error)
	// TranscriptTail returns the last messages of the transcript at the
	// last end of a turn, oldest first. It can be empty.
	TranscriptTail(ctx context.Context, sessionID model.SessionID) ([]model.TranscriptMessage, error)
	// StartBucket returns the token bucket of the automatic starts.
	StartBucket(ctx context.Context) (model.StartBucket, error)
	// StartFailures returns the failed starts in a row.
	StartFailures(ctx context.Context) (model.StartFailures, error)

	UpdateSession(ctx context.Context, session model.Session) error
	// UpdateTicket follows the rule of model.Ticket.Update for the data of the
	// tracker. It stores the ActivityAt, the ExpiredAt and the RemovedAt of the
	// ticket as they are. So the caller must change a ticket that it loaded in
	// the same Update.
	UpdateTicket(ctx context.Context, ticket model.Ticket) error
}

// Refresher brings the stored model up to date with the bridge logs and
// the windows of the instances.
type Refresher interface {
	Refresh(ctx context.Context, now time.Time) error
	// PendingInstances returns the instances with a bridge log that the
	// next Refresh has work for. It is cheap and changes nothing.
	PendingInstances(ctx context.Context) ([]model.InstanceID, error)
}

// Launcher starts and resumes instances.
type Launcher interface {
	// Start starts a new session in a new instance and returns the
	// instance. NoTicket starts a free session. A prompt that is not
	// empty is the first message of the session.
	Start(ctx context.Context, workDir string, ticketID model.TicketID, prompt string, now time.Time) (model.InstanceID, error)
	// Resume gives a stopped session a new instance and returns it. It restores
	// a removed session and its ticket. For a session that has an instance it
	// returns that instance.
	Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error)
	// StartPending starts a pending session in a new instance and returns
	// it. It restores a removed session and its ticket. No limit of live
	// sessions stops the start. For a session that has an instance it returns
	// that instance.
	StartPending(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error)
}

// Key is a key that closes a menu.
type Key int

const (
	KeyEnter Key = iota + 1
	KeyEsc
	KeyCtrlC
	KeyTab
	KeyCtrlX
	KeyAltEnter
	KeyAltP
	KeyAltN
	KeyAltT
)

// KeyHint is a key that closes a menu and the words that tell what it
// does. The menu shows the hints in their order. A key with empty words
// works but has no hint.
type KeyHint struct {
	Key   Key
	Words string
}

// action is what the user asks for when a menu closes.
type action int

const (
	// acceptAction acts on the chosen row. The ticket menu and the directory
	// menu take the typed text if no row matches it.
	acceptAction action = iota + 1
	// acceptTextAction acts on the typed text, also if a row matches it.
	acceptTextAction
	// backAction goes back to the menu before this one. That menu opens as
	// the user left it.
	backAction
	// quitAction closes the picker from any menu.
	quitAction
	// switchModeAction shows the same menu in the other mode. It keeps the
	// typed text. In the main list the cursor goes from a session to its ticket
	// and back.
	switchModeAction
	// removeAction removes the chosen session or ticket or restores a removed
	// one. Then it shows the same menu again.
	removeAction
	// parkAction parks the chosen session or ends its park. Then it shows the
	// same menu again.
	parkAction
	// createSessionAction does the same as acceptAction on the row "create a
	// new session..." of the menu, whatever the chosen row is.
	createSessionAction
	// createTicketSessionAction does the same as acceptAction on the row
	// "create a new session for a ticket...", whatever the chosen row is.
	createTicketSessionAction
)

// Mode selects the rows of the main list and of the directory menu. Each
// of them has two modes. The modes of the main list are its views.
type Mode string

const (
	// SessionsView shows the sessions and the commands that create a free
	// session.
	SessionsView Mode = "sessions"
	// TicketsView shows the tickets.
	TicketsView Mode = "tickets"
	// RecentDirectories are the work directories of the sessions.
	RecentDirectories Mode = "recent"
	// AllDirectories are the home directory and all directories under it.
	AllDirectories Mode = "all"
)

// otherModes holds the mode that Tab switches to from each mode.
var otherModes = map[Mode]Mode{
	SessionsView:      TicketsView,
	TicketsView:       SessionsView,
	RecentDirectories: AllDirectories,
	AllDirectories:    RecentDirectories,
}

// modeWords name each mode in the hint of Tab.
var modeWords = map[Mode]string{
	SessionsView:      "sessions",
	TicketsView:       "tickets",
	RecentDirectories: "recent directories",
	AllDirectories:    "all directories",
}

func isView(mode Mode) bool {
	return mode == SessionsView || mode == TicketsView
}

type binding struct {
	key    Key
	action action
	words  string
}

var (
	removeBinding              = binding{key: KeyCtrlX, action: removeAction, words: "remove"}
	parkBinding                = binding{key: KeyAltP, action: parkAction, words: "park"}
	acceptTextBinding          = binding{key: KeyAltEnter, action: acceptTextAction, words: "as typed"}
	createSessionBinding       = binding{key: KeyAltN, action: createSessionAction}
	createTicketSessionBinding = binding{key: KeyAltT, action: createTicketSessionAction}
)

// menuBindings returns the keys of the menu in the order of their hints.
func menuBindings(menu Menu) []binding {
	switch menu.Kind {
	case MainList:
		bindings := []binding{
			{key: KeyEnter, action: acceptAction, words: "choose"},
			{key: KeyTab, action: switchModeAction, words: modeWords[otherModes[menu.Mode]]},
		}
		if menu.Mode == SessionsView {
			bindings = append(bindings, parkBinding, removeBinding, createSessionBinding, createTicketSessionBinding)
		} else {
			bindings = append(bindings, removeBinding)
		}
		return append(bindings,
			binding{key: KeyEsc, action: quitAction, words: "close"},
			binding{key: KeyCtrlC, action: quitAction},
		)
	case TicketList:
		return []binding{
			{key: KeyEnter, action: acceptAction, words: "choose"},
			parkBinding,
			removeBinding,
			createSessionBinding,
			{key: KeyEsc, action: backAction, words: "back"},
			{key: KeyCtrlC, action: quitAction, words: "close"},
		}
	case TicketMenu:
		return []binding{
			{key: KeyEnter, action: acceptAction, words: "choose"},
			acceptTextBinding,
			{key: KeyEsc, action: backAction, words: "back"},
			{key: KeyCtrlC, action: quitAction, words: "close"},
		}
	case DirectoryMenu:
		return []binding{
			{key: KeyEnter, action: acceptAction, words: "start"},
			acceptTextBinding,
			{key: KeyTab, action: switchModeAction, words: modeWords[otherModes[menu.Mode]]},
			{key: KeyEsc, action: backAction, words: "back"},
			{key: KeyCtrlC, action: quitAction, words: "close"},
		}
	}
	return nil
}

func keyHints(bindings []binding) []KeyHint {
	hints := make([]KeyHint, 0, len(bindings))
	for _, b := range bindings {
		hints = append(hints, KeyHint{Key: b.key, Words: b.words})
	}
	return hints
}

func findAction(bindings []binding, key Key) (action, error) {
	for _, b := range bindings {
		if b.key == key {
			return b.action, nil
		}
	}
	return 0, fmt.Errorf("%w: key %d", errBadChoice, key)
}

// Choice is what the user chose in a menu.
type Choice struct {
	Key Key
	// Query is the typed text.
	Query string
	// Row is the row under the cursor. It is empty when no row matches the
	// typed text.
	Row RowID
	// Position is the position of the cursor in a list. Enter and Alt-Enter
	// set it. So do Ctrl-X, Alt-P, Alt-N and Alt-T. The first row has the
	// position 1. It is 0 in every other case and when no row matches the
	// typed text.
	Position int
}

// MenuKind is the kind of a menu.
type MenuKind int

const (
	// MainList shows the sessions or the tickets. Its mode is the view.
	MainList MenuKind = iota + 1
	// TicketList shows the sessions and the commands of one ticket.
	TicketList
	// TicketMenu asks for the ticket of a session command. It shows the tickets
	// that are not removed, in the order of the tickets view.
	TicketMenu
	// DirectoryMenu asks for the directory of a new session.
	DirectoryMenu
	// ErrorList shows the errors of the sessions. It has no typed text. Its rows
	// do not change while it is open.
	ErrorList
	// NoticeMenu shows only its header lines. It has no rows and no typed text.
	NoticeMenu
)

// ShownRemoved tells which removed objects the lists show. They show the other
// objects too.
type ShownRemoved struct {
	Sessions bool
	Tickets  bool
}

// Menu describes one menu.
type Menu struct {
	Kind MenuKind
	// TicketID names the ticket of a ticket list. In a directory menu it is the
	// ticket of the new session. It is NoTicket in the main list, in the
	// ticket menu and for a new free session.
	TicketID model.TicketID
	// UnknownTicketID is the ticket that the user typed for a new free
	// session. The store does not hold it. Only a directory menu has one.
	UnknownTicketID model.TicketID
	// Mode is the view of the main list or the mode of the directory menu. The
	// other menus have none.
	Mode Mode
	// Query is the typed text that the menu starts with.
	Query string
	// Position is the position of the cursor when a list opens. A position
	// after the last row means the last row. 0 means the first row.
	Position int
	// Row is the row that the cursor starts on in place of Position. The cursor
	// then follows that row. Position counts if Row is empty or if the list does
	// not show the row.
	Row RowID
	// SessionRow is the row of the session that the user left with Tab. Only the
	// tickets view can have one. It is empty if the session had no ticket.
	SessionRow RowID
	// FirstMessage is the first message of the new session in a directory
	// menu. It is empty for a session without one. In a ticket menu it still
	// holds the placeholder of the ticket.
	FirstMessage string
	// UnknownTicketOnly tells that a session for a stored ticket starts
	// without FirstMessage. Only a ticket menu can have it.
	UnknownTicketOnly bool
	// Dir is the absolute path of the directory of the new session. It is
	// empty if the user must choose the directory.
	Dir string
	// ShownRemoved has no effect on the list of a removed ticket. This list
	// always shows its removed sessions. A ticket menu ignores it too.
	ShownRemoved ShownRemoved
}

// OpenList is a list that the user sees now.
type OpenList interface {
	// SetRows shows the rows in place of the old ones. The text is the header
	// line and then one line for each row. A line is the row ID, the
	// FieldSeparator and the text that the user sees. The list cuts a long
	// text. The typed text stays. The preview shows again too.
	SetRows(ctx context.Context, rows string) error
	// SetHeader shows the lines in place of the header lines of Run. It must
	// come after the first SetRows. The list cuts a long line.
	SetHeader(ctx context.Context, lines []string) error
	// CurrentRow returns the row under the cursor. It is empty if no row
	// matches the typed text.
	CurrentRow(ctx context.Context) (RowID, error)
	// RefreshPreview shows the preview of the current row again. It then
	// starts at its first line.
	RefreshPreview(ctx context.Context) error
}

// Chooser shows one menu to the user.
type Chooser interface {
	// Run shows the menu and returns the choice of the user when a key
	// closes it. The prompt stands before the typed text. The hint stands in
	// place of the typed text while there is none. It can be empty. The header
	// lines stand above the column names. A key that Run cannot offer is an
	// error. The error list and a notice have no prompt and no hint.
	//
	// A list opens without rows. Run calls update in a goroutine of its own to
	// fill the list. The context of update ends when the menu closes. Run
	// returns after update returned. update is nil for a directory menu and for a
	// notice.
	Run(ctx context.Context, prompt, hint string, header []string, keys []KeyHint, menu Menu, update func(ctx context.Context, list OpenList)) (Choice, error)
}

// Picker opens the picker and acts on the choice of the user.
type Picker struct {
	homeDir               string
	store                 Store
	refresher             Refresher
	launcher              Launcher
	screen                Screen
	directories           Directories
	chooser               Chooser
	commands              []SessionCommand
	startRate             model.StartRate
	isBackgroundWatcherOn bool
	list                  *List
	// shownRemoved is the setting for all lists until the picker closes.
	shownRemoved ShownRemoved
}

// Parts are the parts that a picker works with.
type Parts struct {
	Store       Store
	Refresher   Refresher
	Launcher    Launcher
	Screen      Screen
	Directories Directories
	Chooser     Chooser
	// ProjectMasks are the masks of NewList. The list can be empty.
	ProjectMasks []ProjectMask
	// SessionCommands are the session commands of the sessions view and of
	// the ticket lists. The list can be empty.
	SessionCommands []SessionCommand
	// StartRate is the limit of the automatic starts. The sessions view tells
	// when it stops them.
	StartRate model.StartRate
	// IsBackgroundWatcherOn tells whether sessions start by themselves.
	IsBackgroundWatcherOn bool
}

// New returns a picker. homeDir must be absolute. All parts except the
// project masks and the session commands are required.
func New(homeDir string, parts Parts) (*Picker, error) {
	if homeDir == "" {
		return nil, fmt.Errorf("%w: home directory", model.ErrMissingInput)
	}
	if !filepath.IsAbs(homeDir) {
		return nil, fmt.Errorf("%w: %q", errRelativeHome, homeDir)
	}
	if parts.Store == nil || parts.Refresher == nil || parts.Launcher == nil ||
		parts.Screen == nil || parts.Directories == nil || parts.Chooser == nil {
		return nil, errMissingPart
	}
	err := parts.StartRate.Validate()
	if err != nil {
		return nil, err
	}
	return &Picker{
		homeDir:               homeDir,
		store:                 parts.Store,
		refresher:             parts.Refresher,
		launcher:              parts.Launcher,
		screen:                parts.Screen,
		directories:           parts.Directories,
		chooser:               parts.Chooser,
		commands:              parts.SessionCommands,
		startRate:             parts.StartRate,
		isBackgroundWatcherOn: parts.IsBackgroundWatcherOn,
		list:                  NewList(parts.Store, parts.Screen, parts.Directories, homeDir, parts.ProjectMasks, parts.SessionCommands),
	}, nil
}

// Open runs the picker until it shows a window or the user closes it. now
// returns the current time. Open calls it for each step. after returns a
// channel that gets a value after the duration, as time.After does.
//
// An open list follows the model and the preview of the current row. It also
// follows the ages and the pane titles. It gets new rows only after a change
// of their text. The sessions view shows the system status in its header. These
// lines come and go while the list is open. Open starts without the removed
// sessions and tickets in the lists.
//
// An error of a choice shows in the same menu, and the typed text stays. From
// the first call of the launcher or of Screen.Show on, Open returns every error.
// It also returns an error if the chooser fails or the context ends.
func (p *Picker) Open(ctx context.Context, now func() time.Time, after func(time.Duration) <-chan time.Time) error {
	err := p.refresher.Refresh(ctx, now())
	if err != nil {
		return err
	}
	currentID, err := p.screen.CurrentInstance(ctx)
	if err != nil {
		return err
	}
	if currentID != "" {
		err = p.store.Update(ctx, func() error {
			session, err := p.store.ForegroundSession(ctx, currentID)
			if errors.Is(err, model.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			session.MarkSeen(now())
			return p.store.UpdateSession(ctx, session)
		})
		if err != nil {
			return err
		}
	}
	p.shownRemoved = ShownRemoved{}
	menu := Menu{Kind: MainList, Mode: SessionsView}
	var previous menuStack
	var choiceErr error
	for {
		menu.ShownRemoved = p.shownRemoved
		prompt, header, err := p.menuTexts(ctx, menu)
		if err != nil {
			before, ok := previous.pop()
			if ctx.Err() != nil || !ok {
				return err
			}
			menu, choiceErr = before, err
			continue
		}
		bindings := menuBindings(menu)
		choice, err := p.choose(ctx, prompt, menuHint(menu), append(errorHeader(choiceErr), header...), keyHints(bindings), menu, now, after)
		if err != nil {
			return err
		}
		chosen, err := findAction(bindings, choice.Key)
		if err != nil {
			return err
		}
		if chosen == backAction {
			before, ok := previous.pop()
			if !ok {
				return nil
			}
			menu, choiceErr = before, nil
			continue
		}
		next, done, err := p.act(ctx, menu, chosen, choice, now())
		if done || err != nil && ctx.Err() != nil {
			return err
		}
		left := reopenedMenu(menu, choice)
		switch {
		case err != nil:
			next = left
		case isSameMenu(menu, next):
		case next.Kind == MainList:
			previous = nil
		default:
			previous = append(previous, left)
		}
		menu, choiceErr = next, err
	}
}

// isSameMenu reports whether both values stand for the same menu. The mode,
// the typed text and the position of the cursor can differ.
func isSameMenu(a, b Menu) bool {
	return a.Kind == b.Kind && a.TicketID == b.TicketID
}

// menuStack holds the menus before the current one. The last one is on top.
type menuStack []Menu

// pop returns false for an empty stack.
func (s *menuStack) pop() (Menu, bool) {
	if len(*s) == 0 {
		return Menu{}, false
	}
	last := len(*s) - 1
	menu := (*s)[last]
	*s = (*s)[:last]
	return menu, true
}

// act runs an action other than backAction in the menu. done reports whether
// the picker must end. It can be true after an error too.
func (p *Picker) act(ctx context.Context, menu Menu, chosen action, choice Choice, now time.Time) (next Menu, done bool, err error) {
	switch chosen {
	case acceptAction:
		return p.accept(ctx, menu, choice.Query, choice.Row, now)
	case acceptTextAction:
		return p.accept(ctx, menu, choice.Query, "", now)
	case switchModeAction:
		if menu.Kind == MainList {
			next, err = p.otherView(ctx, menu, choice)
			return next, false, err
		}
		return otherMode(menu, choice.Query), false, nil
	case removeAction:
		return reopenedMenu(menu, choice), false, p.toggleRemoval(ctx, choice.Row, now)
	case parkAction:
		return reopenedMenu(menu, choice), false, p.togglePark(ctx, choice.Row, now)
	case createSessionAction:
		return p.accept(ctx, menu, "", createSessionRowID(menu.TicketID), now)
	case createTicketSessionAction:
		return p.accept(ctx, menu, "", sessionCommandRowID(model.NoTicket, ticketCommandTitle), now)
	case quitAction:
		return Menu{}, true, nil
	}
	return Menu{}, true, fmt.Errorf("%w: action %d", errBadChoice, chosen)
}

// reopenedMenu returns the menu as the user left it.
func reopenedMenu(menu Menu, choice Choice) Menu {
	menu.Query, menu.Position, menu.Row = choice.Query, choice.Position, choice.Row
	return menu
}

func errorHeader(err error) []string {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errNoRow):
		return []string{noRowText}
	}
	text := err.Error()
	var liveSessionsErr *model.LiveSessionsError
	if errors.As(err, &liveSessionsErr) {
		text = liveSessionsText(liveSessionsErr)
	}
	var header []string
	for _, line := range wrap(cleanLine(text), errorWidth) {
		header = append(header, paint(errorColor, line))
	}
	return header
}

func liveSessionsText(err *model.LiveSessionsError) string {
	sessions := "sessions are"
	if err.Count == 1 {
		sessions = "sessions is"
	}
	return fmt.Sprintf("Cannot remove %s: %d of its %s live.", err.TicketID, err.Count, sessions)
}

// toggleRemoval removes the session or the ticket of the row. It restores a
// removed one. The stored object decides this, because the row can be old. It
// does nothing for a live session and for any other row. A ticket with a live
// session is a *model.LiveSessionsError.
func (p *Picker) toggleRemoval(ctx context.Context, row RowID, now time.Time) error {
	if row == "" {
		return nil
	}
	kind, value, err := parseRowID(row)
	if err != nil || kind != sessionRow && kind != ticketRow {
		return err
	}
	err = p.refresher.Refresh(ctx, now)
	if err != nil {
		return err
	}
	if kind == ticketRow {
		return p.toggleTicketRemoval(ctx, model.TicketID(value), now)
	}
	return p.changeSession(ctx, model.SessionID(value), func(session model.Session) error {
		return p.toggleSessionRemoval(ctx, session, now)
	})
}

// toggleSessionRemoval must run inside Update of the store.
func (p *Picker) toggleSessionRemoval(ctx context.Context, session model.Session, now time.Time) error {
	if session.IsLive() {
		return nil
	}
	if session.IsRemoved() {
		session.Restore()
	} else {
		err := session.Remove(now)
		if err != nil {
			return err
		}
	}
	err := p.store.UpdateSession(ctx, session)
	if err != nil || session.IsFree() {
		return err
	}
	ticket, err := p.store.TicketByID(ctx, session.TicketID)
	if err != nil {
		return err
	}
	if session.IsRemoved() {
		ticket.ReleaseSession(session)
	}
	ticket.RestoreFor(session)
	return p.store.UpdateTicket(ctx, ticket)
}

// toggleTicketRemoval does nothing if the ticket is gone.
func (p *Picker) toggleTicketRemoval(ctx context.Context, ticketID model.TicketID, now time.Time) error {
	return p.store.Update(ctx, func() error {
		ticket, sessions, err := p.store.TicketWithSessions(ctx, ticketID)
		if errors.Is(err, model.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var changed []model.Session
		if ticket.IsRemoved() {
			changed = ticket.Restore(sessions)
		} else {
			changed, err = ticket.Remove(sessions, now)
			if err != nil {
				return err
			}
		}
		for _, session := range changed {
			err = p.store.UpdateSession(ctx, session)
			if err != nil {
				return err
			}
		}
		return p.store.UpdateTicket(ctx, ticket)
	})
}

// togglePark does nothing for a removed session and for a row that is not a
// session.
func (p *Picker) togglePark(ctx context.Context, row RowID, now time.Time) error {
	sessionID, err := sessionIDFromRow(row)
	if err != nil || sessionID == "" {
		return err
	}
	return p.changeSession(ctx, sessionID, func(session model.Session) error {
		switch {
		case session.IsRemoved():
			return nil
		case session.IsParked():
			session.Unpark()
		default:
			session.Park(now)
		}
		return p.store.UpdateSession(ctx, session)
	})
}

// changeSession runs change with the stored session in one write transaction. It
// does nothing if the session is gone.
func (p *Picker) changeSession(ctx context.Context, sessionID model.SessionID, change func(model.Session) error) error {
	return p.store.Update(ctx, func() error {
		session, err := p.store.SessionByID(ctx, sessionID)
		if errors.Is(err, model.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return change(session)
	})
}

func otherMode(menu Menu, query string) Menu {
	menu.Mode = otherModes[menu.Mode]
	menu.Query, menu.Position, menu.Row = query, 0, ""
	return menu
}

// otherView returns the other view of the main list. The cursor starts on the
// ticket of the chosen session. On the way back it starts on that session if
// the user chose its ticket. In every other case it starts on the first row.
func (p *Picker) otherView(ctx context.Context, menu Menu, choice Choice) (Menu, error) {
	next := otherMode(menu, choice.Query)
	next.SessionRow = ""
	session := choice.Row
	if menu.Mode == TicketsView {
		session = menu.SessionRow
	}
	ticket, err := p.linkedTicketRow(ctx, session)
	switch {
	case err != nil || ticket == "":
	case menu.Mode == SessionsView:
		next.Row, next.SessionRow = ticket, session
	case choice.Row == ticket:
		next.Row = session
	}
	return next, err
}

// linkedTicketRow returns the row of the ticket of the session. It is empty for
// a session without a ticket, for a session that is gone and for a row that is
// not a session.
func (p *Picker) linkedTicketRow(ctx context.Context, row RowID) (RowID, error) {
	sessionID, err := sessionIDFromRow(row)
	if err != nil || sessionID == "" {
		return "", err
	}
	session, err := p.store.SessionByID(ctx, sessionID)
	if errors.Is(err, model.ErrNotFound) {
		return "", nil
	}
	if err != nil || session.IsFree() {
		return "", err
	}
	return ticketRowID(session.TicketID), nil
}

// menuHint tells what the user can type in the menu.
func menuHint(menu Menu) string {
	switch menu.Kind {
	case TicketMenu:
		return typedTicketHint
	case DirectoryMenu:
		return typedDirectoryHint
	}
	return commandsHint
}

func (p *Picker) menuTexts(ctx context.Context, menu Menu) (prompt string, header []string, err error) {
	switch menu.Kind {
	case MainList:
		if !isView(menu.Mode) {
			return "", nil, fmt.Errorf("%w %q", errBadMode, menu.Mode)
		}
		return viewPrompt(menu.Mode), nil, nil
	case TicketMenu:
		return ticketMenuPrompt, nil, nil
	case TicketList:
		ticket, err := p.store.TicketByID(ctx, menu.TicketID)
		if err != nil {
			return "", nil, err
		}
		return ticketPrompt(ticket.ID, defaultPrompt), ticketHeader(ticket), nil
	case DirectoryMenu:
		if menu.UnknownTicketID != model.NoTicket {
			return ticketPrompt(menu.UnknownTicketID, directoryPrompt), []string{unknownTicketText}, nil
		}
		if menu.TicketID == model.NoTicket {
			return directoryPrompt, nil, nil
		}
		ticket, err := p.store.TicketByID(ctx, menu.TicketID)
		if err != nil {
			return "", nil, err
		}
		return ticketPrompt(ticket.ID, directoryPrompt), nil, nil
	}
	return "", nil, fmt.Errorf("%w: menu %d", errBadChoice, menu.Kind)
}

// viewPrompt names the view. So the user cannot mistake one view for the
// other.
func viewPrompt(view Mode) string {
	return modeWords[view] + " " + defaultPrompt
}

func ticketPrompt(ticketID model.TicketID, prompt string) string {
	return truncate(cleanLine(string(ticketID)), maxPromptTicketWidth) + " " + prompt
}

// accept acts on the row that the user chose in the menu. Without a row it
// acts on the typed text. A main list and a ticket list need a row.
// next is the menu to open. It is empty if accept is done or fails. done
// reports whether accept called the launcher or Screen.Show.
func (p *Picker) accept(ctx context.Context, menu Menu, query string, row RowID, now time.Time) (next Menu, done bool, err error) {
	if row == "" && (menu.Kind == MainList || menu.Kind == TicketList) {
		return Menu{}, false, errNoRow
	}
	err = p.refresher.Refresh(ctx, now)
	if err != nil {
		return Menu{}, false, err
	}
	if menu.Kind == TicketMenu {
		next, err = p.acceptTicket(ctx, menu, query, row)
		if err != nil {
			return Menu{}, false, err
		}
		if menu.UnknownTicketOnly && next.TicketID != model.NoTicket {
			next.FirstMessage = ""
		}
		return p.createSession(ctx, next, now)
	}
	if row == "" {
		dir, err := p.typedDirectory(query)
		if err != nil {
			return Menu{}, false, err
		}
		return Menu{}, true, p.startSessionIn(ctx, dir, menu, now)
	}
	kind, value, err := parseRowID(row)
	if err != nil {
		return Menu{}, false, err
	}
	switch kind {
	case sessionRow:
		session, err := p.store.SessionByID(ctx, model.SessionID(value))
		if err != nil {
			return Menu{}, false, err
		}
		return Menu{}, true, p.showSession(ctx, session, now)
	case ticketRow:
		return Menu{Kind: TicketList, TicketID: model.TicketID(value)}, false, nil
	case startFreeSessionRow, startTicketSessionRow:
		return Menu{Kind: DirectoryMenu, TicketID: model.TicketID(value), Mode: RecentDirectories}, false, nil
	case sessionCommandRow:
		ticketID, command, err := findSessionCommand(p.commands, value)
		if err != nil {
			return Menu{}, false, err
		}
		if ticketID == model.NoTicket && command.needsTicket() {
			return Menu{
				Kind:              TicketMenu,
				FirstMessage:      command.prompt,
				UnknownTicketOnly: command.unknownTicketOnly,
				Dir:               command.dir,
			}, false, nil
		}
		next = Menu{Kind: DirectoryMenu, TicketID: ticketID, Mode: RecentDirectories, FirstMessage: command.promptFor(ticketID), Dir: command.dir}
		return p.createSession(ctx, next, now)
	case directoryRow:
		dir, err := p.directories.Resolve(value)
		if err != nil {
			return Menu{}, false, err
		}
		return Menu{}, true, p.startSessionIn(ctx, dir, menu, now)
	case showRemovedSessionsRow:
		p.shownRemoved.Sessions = !p.shownRemoved.Sessions
		return reopenedMenu(menu, Choice{Row: row}), false, nil
	case showRemovedTicketsRow:
		p.shownRemoved.Tickets = !p.shownRemoved.Tickets
		return reopenedMenu(menu, Choice{Row: row}), false, nil
	}
	return Menu{}, false, fmt.Errorf("%w %q", errBadRow, row)
}

// acceptTicket returns the directory menu for the ticket of the row. An
// empty row stands for the typed text. A typed ticket that the store does not
// hold gives a free session.
func (p *Picker) acceptTicket(ctx context.Context, menu Menu, query string, row RowID) (Menu, error) {
	next := Menu{Kind: DirectoryMenu, Mode: RecentDirectories, Dir: menu.Dir}
	if row != "" {
		kind, value, err := parseRowID(row)
		if err != nil {
			return Menu{}, err
		}
		if kind != ticketRow {
			return Menu{}, fmt.Errorf("%w %q: expected a ticket row", errBadRow, row)
		}
		next.TicketID = model.TicketID(value)
		next.FirstMessage = fillTicket(menu.FirstMessage, next.TicketID)
		return next, nil
	}
	ticketID, err := model.ParseTicketID(query)
	if err != nil {
		return Menu{}, err
	}
	next.FirstMessage = fillTicket(menu.FirstMessage, ticketID)
	_, err = p.store.TicketByID(ctx, ticketID)
	switch {
	case errors.Is(err, model.ErrNotFound):
		next.UnknownTicketID = ticketID
	case err != nil:
		return Menu{}, err
	default:
		next.TicketID = ticketID
	}
	return next, nil
}

// showSession shows the window of the session. It first starts the session if
// it is not live.
func (p *Picker) showSession(ctx context.Context, session model.Session, now time.Time) error {
	if !session.IsLive() {
		start := p.launcher.Resume
		if session.State == model.StatePending {
			start = p.launcher.StartPending
		}
		instanceID, err := start(ctx, session.ID, now)
		if err != nil {
			return err
		}
		return p.screen.Show(ctx, instanceID)
	}
	err := p.screen.Show(ctx, session.InstanceID)
	if err != nil {
		return err
	}
	return p.store.Update(ctx, func() error {
		session, err := p.store.SessionByID(ctx, session.ID)
		if err != nil {
			return err
		}
		session.MarkSeen(now)
		return p.store.UpdateSession(ctx, session)
	})
}

// createSession starts the session of the directory menu in its directory. A
// menu without one is returned, so it can ask for the directory. A missing
// ticket is an error before the start. The results are those of accept.
func (p *Picker) createSession(ctx context.Context, menu Menu, now time.Time) (next Menu, done bool, err error) {
	if menu.Dir == "" {
		return menu, false, nil
	}
	if menu.TicketID != model.NoTicket {
		_, err = p.store.TicketByID(ctx, menu.TicketID)
		if err != nil {
			return Menu{}, false, err
		}
	}
	dir, err := p.directories.Resolve(menu.Dir)
	if err != nil {
		return Menu{}, false, err
	}
	return Menu{}, true, p.startSessionIn(ctx, dir, menu, now)
}

// startSessionIn starts the session of the directory menu and shows its window.
// dir is a resolved directory.
func (p *Picker) startSessionIn(ctx context.Context, dir string, menu Menu, now time.Time) error {
	instanceID, err := p.launcher.Start(ctx, dir, menu.TicketID, menu.FirstMessage, now)
	if err != nil {
		return err
	}
	return p.screen.Show(ctx, instanceID)
}

// typedDirectory returns the resolved directory of the typed text.
func (p *Picker) typedDirectory(query string) (string, error) {
	relativeDir, ok := strings.CutPrefix(query, homePrefix)
	switch {
	case ok:
		return p.directories.Resolve(filepath.Join(p.homeDir, relativeDir))
	case filepath.IsAbs(query):
		return p.directories.Resolve(filepath.Clean(query))
	}
	return "", fmt.Errorf("%w: %q", errBadDirectory, query)
}
