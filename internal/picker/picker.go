// Package picker builds the rows and the previews of the picker. It acts
// on the row that the user chose or on the text that the user typed. It
// runs no program and opens no file.
package picker

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// defaultPrompt ends the prompt of a list. The prompt of a ticket list
// is the ticket and defaultPrompt.
const defaultPrompt = "> "

// directoryPrompt is the prompt of the directory menu.
const directoryPrompt = "directory? > "

// homePrefix starts a typed path under the home directory.
const homePrefix = "~/"

// ErrNotDirectory tells that a path does not name a directory.
var ErrNotDirectory = errors.New("not a directory")

var (
	errNoAction         = errors.New("no row matches and the text is not a ticket ID")
	errBadChoice        = errors.New("bad choice from the menu")
	errMissingPart      = errors.New("missing part of the picker")
	ticketIDPattern     = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[0-9]+$`)
	errUnexpectedTicket = errors.New("unexpected ticket from the lookup")
	errRelativeHome     = errors.New("the home directory is not an absolute path")
	errBadDirectory     = errors.New("no row matches and the text is not an absolute path or a path under ~/")
	errBadMode          = errors.New("bad mode of the menu")
)

// Store keeps the sessions, the tickets and the instances. An unknown ID
// is an error that wraps model.ErrNotFound.
type Store interface {
	// Update runs change in one write transaction. If change returns an
	// error, nothing is written.
	Update(ctx context.Context, change func() error) error

	SessionSummaries(ctx context.Context) ([]model.SessionSummary, error)
	SessionByID(ctx context.Context, sessionID model.SessionID) (model.Session, error)
	// ForegroundSession also returns model.ErrNotFound for an instance
	// without a foreground session.
	ForegroundSession(ctx context.Context, instanceID model.InstanceID) (model.Session, error)
	Instances(ctx context.Context) ([]model.Instance, error)
	TicketSummaries(ctx context.Context) ([]model.TicketSummary, error)
	TicketByID(ctx context.Context, ticketID model.TicketID) (model.Ticket, error)
	TicketWithSessions(ctx context.Context, ticketID model.TicketID) (model.Ticket, []model.Session, error)
	// WorkDirs returns one item for each pair of a directory and a
	// ticket.
	WorkDirs(ctx context.Context) ([]model.WorkDirUse, error)
	// TranscriptTail returns the last messages of the transcript at the
	// last end of a turn, oldest first. It can be empty.
	TranscriptTail(ctx context.Context, sessionID model.SessionID) ([]model.TranscriptMessage, error)

	UpdateSession(ctx context.Context, session model.Session) error
	RemoveSession(ctx context.Context, sessionID model.SessionID) error
	// AddTicket returns an error that wraps model.ErrAlreadyExists for a
	// stored ID.
	AddTicket(ctx context.Context, ticket model.Ticket) error
	UpdateTicket(ctx context.Context, ticket model.Ticket) error
	// RemoveTicket returns an error that wraps model.ErrInUse for a
	// ticket with a session.
	RemoveTicket(ctx context.Context, ticketID model.TicketID) error
}

// Refresher brings the stored model up to date with the bridge logs and
// the windows of the instances.
type Refresher interface {
	Refresh(ctx context.Context, now time.Time) error
}

// Launcher starts and resumes instances.
type Launcher interface {
	// Start starts a new session in a new instance and returns the
	// instance. NoTicket starts a free session. A prompt that is not
	// empty is the first message of the session.
	Start(ctx context.Context, workDir string, ticketID model.TicketID, prompt string, now time.Time) (model.InstanceID, error)
	// Resume gives a stopped session a new instance and returns it. For a
	// session that has an instance it returns that instance.
	Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error)
	// StartPending starts a pending session in a new instance and returns
	// it. No limit of live sessions stops the start. For a session that
	// has an instance it returns that instance.
	StartPending(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error)
}

// Tickets looks up tickets in Jira.
type Tickets interface {
	// Fetch returns the ticket. It returns an error that wraps
	// model.ErrNotFound for an ID that Jira does not show.
	Fetch(ctx context.Context, id model.TicketID) (model.Ticket, error)
}

// Key is a key that closes a menu.
type Key int

const (
	KeyEnter Key = iota + 1
	KeyEsc
	KeyCtrlC
	KeyTab
	KeyCtrlX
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
	// acceptAction acts on the chosen row or on the typed text.
	acceptAction action = iota + 1
	// backAction leaves a ticket list for the main list in the view of
	// the ticket list.
	backAction
	// quitAction closes the picker from any menu.
	quitAction
	// switchModeAction shows the same menu in the other mode. It keeps the
	// typed text.
	switchModeAction
	// forgetAction removes the chosen session from the model and shows the
	// same menu again.
	forgetAction
)

// Mode selects the rows of the main list and of the directory menu. The
// main list has two modes. They are its views. The directory menu has
// two other modes. Tab switches a menu between its two modes.
type Mode string

const (
	// SessionsView shows every session and the action that creates a free
	// session.
	SessionsView Mode = "sessions"
	// TicketsView shows every ticket.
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

// isView reports whether the mode is a view of the main list.
func isView(mode Mode) bool {
	return mode == SessionsView || mode == TicketsView
}

// binding is a key of a menu, its action and the words of its hint.
type binding struct {
	key    Key
	action action
	words  string
}

var forgetBinding = binding{key: KeyCtrlX, action: forgetAction, words: "forget"}

// menuBindings returns the keys of the menu in the order of their hints.
// A menu of an unknown kind has no keys.
func menuBindings(menu Menu) []binding {
	switch menu.Kind {
	case MainList:
		bindings := []binding{
			{key: KeyEnter, action: acceptAction, words: "choose"},
			{key: KeyTab, action: switchModeAction, words: modeWords[otherModes[menu.Mode]]},
		}
		if menu.Mode == SessionsView {
			bindings = append(bindings, forgetBinding)
		}
		return append(bindings,
			binding{key: KeyEsc, action: quitAction, words: "close"},
			binding{key: KeyCtrlC, action: quitAction},
		)
	case TicketList:
		return []binding{
			{key: KeyEnter, action: acceptAction, words: "choose"},
			forgetBinding,
			{key: KeyEsc, action: backAction, words: "back"},
			{key: KeyCtrlC, action: quitAction, words: "close"},
		}
	case DirectoryMenu:
		return []binding{
			{key: KeyEnter, action: acceptAction, words: "start"},
			{key: KeyTab, action: switchModeAction, words: modeWords[otherModes[menu.Mode]]},
			{key: KeyEsc, action: quitAction, words: "close"},
			{key: KeyCtrlC, action: quitAction},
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

// findAction returns the action of the key. A key that the menu does not
// have is an error.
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
	// Key is the key that closed the menu.
	Key Key
	// Query is the typed text.
	Query string
	// Row is the row under the cursor. It is empty when no row matches the
	// typed text.
	Row RowID
	// Position is the position of the cursor in the menu after Ctrl-X. The
	// first row has the position 1. It is 0 after every other key and when
	// no row matches the typed text.
	Position int
}

// MenuKind is the kind of a menu of the picker.
type MenuKind int

const (
	// MainList shows the sessions or the tickets. Its mode is the view.
	MainList MenuKind = iota + 1
	// TicketList shows the sessions and the actions of one ticket.
	TicketList
	// DirectoryMenu asks for the directory of a new session.
	DirectoryMenu
)

// Menu describes one menu of the picker.
type Menu struct {
	Kind MenuKind
	// TicketID names the ticket of a ticket list. In a directory menu it is the
	// ticket of the new session. It is NoTicket in the main list and for
	// a new free session.
	TicketID model.TicketID
	// Mode is the view of the main list or the mode of the directory menu.
	// In a ticket list it is the view that Esc goes back to.
	Mode Mode
	// Query is the typed text that the menu starts with.
	Query string
	// Position is the position of the cursor when a list opens. A position
	// after the last row means the last row. 0 means the first row.
	Position int
	// FirstMessage is the first message of the new session in a directory
	// menu. It is empty for a session without one.
	FirstMessage string
}

// newListMenu returns the ticket list of the ticket in the view. It returns
// the main list in the view for NoTicket.
func newListMenu(ticketID model.TicketID, view Mode) Menu {
	if ticketID == model.NoTicket {
		return Menu{Kind: MainList, Mode: view}
	}
	return Menu{Kind: TicketList, TicketID: ticketID, Mode: view}
}

// Chooser shows one menu to the user.
type Chooser interface {
	// Run shows the menu. The prompt stands before the typed text. The
	// header lines stand above the column names. An empty line shows as
	// a blank line. The keys close the menu. The menu shows their hints.
	// A key that Run cannot offer is an error. Run returns the choice of
	// the user when the menu closes.
	Run(ctx context.Context, prompt string, header []string, keys []KeyHint, menu Menu) (Choice, error)
}

// Picker opens the picker and acts on the choice of the user.
type Picker struct {
	homeDir     string
	store       Store
	refresher   Refresher
	launcher    Launcher
	tickets     Tickets
	screen      Screen
	directories Directories
	chooser     Chooser
	prompts     []SessionPrompt
}

// Parts are the parts that a picker works with.
type Parts struct {
	Store       Store
	Refresher   Refresher
	Launcher    Launcher
	Tickets     Tickets
	Screen      Screen
	Directories Directories
	Chooser     Chooser
	// SessionPrompts are the session prompts of the ticket lists. The
	// list can be empty.
	SessionPrompts []SessionPrompt
}

// New returns a picker. A typed path that starts with "~/" is under
// homeDir. An empty homeDir, a relative homeDir and a missing part are
// errors.
func New(homeDir string, parts Parts) (*Picker, error) {
	if homeDir == "" {
		return nil, fmt.Errorf("%w: home directory", model.ErrMissingInput)
	}
	if !filepath.IsAbs(homeDir) {
		return nil, fmt.Errorf("%w: %q", errRelativeHome, homeDir)
	}
	if parts.Store == nil || parts.Refresher == nil || parts.Launcher == nil ||
		parts.Tickets == nil || parts.Screen == nil || parts.Directories == nil || parts.Chooser == nil {
		return nil, errMissingPart
	}
	return &Picker{
		homeDir:     homeDir,
		store:       parts.Store,
		refresher:   parts.Refresher,
		launcher:    parts.Launcher,
		tickets:     parts.Tickets,
		screen:      parts.Screen,
		directories: parts.Directories,
		chooser:     parts.Chooser,
		prompts:     parts.SessionPrompts,
	}, nil
}

// Open brings the model up to date. It records that the user saw the
// foreground session of the current window. Then it shows the sessions
// view of the main list and acts on each choice of the user. Tab switches
// the main list between the sessions and the tickets view. A ticket opens
// its ticket list. Esc in a ticket list goes back to the view that opened
// it. An action row that creates a session opens the directory menu with
// the recent directories. Tab switches the menu between the recent and
// all directories. Tab keeps the typed text in both menus. Ctrl-X in the
// sessions view and in a ticket list forgets the chosen session. It shows
// the same menu again with the typed text and the cursor at the same
// position. Esc in the main list and in the directory menu closes the
// picker. Open returns when it showed a window, when the user closes the
// picker or after an error. now returns the current time. Open calls it
// for each step.
func (p *Picker) Open(ctx context.Context, now func() time.Time) error {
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
	menu := newListMenu(model.NoTicket, SessionsView)
	for {
		prompt, header, err := p.menuTexts(ctx, menu)
		if err != nil {
			return err
		}
		bindings := menuBindings(menu)
		choice, err := p.chooser.Run(ctx, prompt, header, keyHints(bindings), menu)
		if err != nil {
			return err
		}
		chosen, err := findAction(bindings, choice.Key)
		if err != nil {
			return err
		}
		switch chosen {
		case acceptAction:
			var done bool
			menu, done, err = p.accept(ctx, menu, choice.Query, choice.Row, now())
			if err != nil || done {
				return err
			}
		case backAction:
			menu = newListMenu(model.NoTicket, menu.Mode)
		case quitAction:
			return nil
		case switchModeAction:
			menu = otherMode(menu, choice.Query)
		case forgetAction:
			err = p.forgetSession(ctx, choice.Row, now())
			if err != nil {
				return err
			}
			menu.Query, menu.Position = choice.Query, choice.Position
		}
	}
}

// forgetSession removes the pending or stopped session of the row from
// the model. It changes nothing for a live session or a session that is
// already gone. It also changes nothing for any other row and for no row.
func (p *Picker) forgetSession(ctx context.Context, row RowID, now time.Time) error {
	if row == "" {
		return nil
	}
	kind, value, err := parseRowID(row)
	if err != nil || kind != sessionRow {
		return err
	}
	err = p.refresher.Refresh(ctx, now)
	if err != nil {
		return err
	}
	return p.store.Update(ctx, func() error {
		session, err := p.store.SessionByID(ctx, model.SessionID(value))
		if errors.Is(err, model.ErrNotFound) {
			return nil
		}
		if err != nil || session.IsLive() {
			return err
		}
		return p.store.RemoveSession(ctx, session.ID)
	})
}

// otherMode returns the same menu in the other mode with the typed text.
func otherMode(menu Menu, query string) Menu {
	menu.Mode = otherModes[menu.Mode]
	menu.Query, menu.Position = query, 0
	return menu
}

// menuTexts returns the prompt and the header of the menu. The prompt of
// the main list names its view. So the user cannot mistake one view for
// the other. The prompt of the directory menu asks
// for a directory. The prompt of a menu with a ticket names the ticket.
// The header of a ticket list shows the ticket. The other menus have no
// header. A main list of an unknown view is an error. So is a ticket
// that the model does not hold.
func (p *Picker) menuTexts(ctx context.Context, menu Menu) (prompt string, header []string, err error) {
	ticketID := menu.TicketID
	switch menu.Kind {
	case MainList:
		if !isView(menu.Mode) {
			return "", nil, fmt.Errorf("%w %q", errBadMode, menu.Mode)
		}
		return viewPrompt(menu.Mode), nil, nil
	case DirectoryMenu:
		prompt = directoryPrompt
	default:
		prompt = defaultPrompt
	}
	if ticketID == model.NoTicket {
		return prompt, nil, nil
	}
	ticket, err := p.store.TicketByID(ctx, ticketID)
	if err != nil {
		return "", nil, err
	}
	if menu.Kind == DirectoryMenu {
		return ticketPrompt(ticketID, prompt), nil, nil
	}
	return ticketPrompt(ticketID, prompt), ticketHeader(ticket), nil
}

// viewPrompt returns the prompt of the main list in the view. It names
// the view before defaultPrompt.
func viewPrompt(view Mode) string {
	return modeWords[view] + " " + defaultPrompt
}

// ticketPrompt returns the prompt of a menu of the ticket. It names the
// ticket before the prompt of the menu.
func ticketPrompt(ticketID model.TicketID, prompt string) string {
	return cleanLine(string(ticketID)) + " " + prompt
}

// accept acts on the row that the user chose in the menu. An empty row
// means that no row matched the typed text. Then accept acts on the text.
//
// A session with an instance is shown. A stopped session is resumed and
// shown. A pending session is started and shown. accept reports that it is
// done after it shows a window. A
// ticket row returns its ticket list. Typed text in the form of a ticket
// ID adds the ticket and returns its ticket list. A ticket list keeps
// the view of the menu. The forget row removes its ticket and returns
// the main list in that view. The update row fetches its ticket from
// Jira again, replaces the stored data and returns the ticket list. An
// action row that creates a session returns the directory menu with the
// recent directories for its ticket. A row with a session prompt puts
// the text of the prompt for the ticket into that menu. A directory row
// or a typed path in the directory menu starts a new session for the
// ticket of the menu in that directory and shows it. Unless accept is
// done, the caller then opens the returned menu. After an error or when
// accept is done, the returned menu is empty.
func (p *Picker) accept(ctx context.Context, menu Menu, query string, row RowID, now time.Time) (next Menu, done bool, err error) {
	err = p.refresher.Refresh(ctx, now)
	if err != nil {
		return Menu{}, false, err
	}
	if row == "" && menu.Kind == DirectoryMenu {
		dir, err := p.typedDirectory(query)
		if err != nil {
			return Menu{}, false, err
		}
		return Menu{}, true, p.startSessionIn(ctx, dir, menu, now)
	}
	if row == "" {
		ticketID, err := p.acceptText(ctx, query)
		if err != nil {
			return Menu{}, false, err
		}
		return newListMenu(ticketID, menu.Mode), false, nil
	}
	kind, value, err := parseRowID(row)
	if err != nil {
		return Menu{}, false, err
	}
	switch kind {
	case sessionRow:
		return Menu{}, true, p.showSession(ctx, model.SessionID(value), now)
	case ticketRow:
		return newListMenu(model.TicketID(value), menu.Mode), false, nil
	case startFreeSessionRow, startTicketSessionRow:
		return Menu{Kind: DirectoryMenu, TicketID: model.TicketID(value), Mode: RecentDirectories}, false, nil
	case startPromptedSessionRow:
		ticketID, prompt, err := findPrompt(p.prompts, value)
		if err != nil {
			return Menu{}, false, err
		}
		return Menu{Kind: DirectoryMenu, TicketID: ticketID, Mode: RecentDirectories, FirstMessage: prompt.textFor(ticketID)}, false, nil
	case directoryRow:
		return Menu{}, true, p.startSessionIn(ctx, value, menu, now)
	case forgetTicketRow:
		err = p.store.RemoveTicket(ctx, model.TicketID(value))
		if err != nil {
			return Menu{}, false, err
		}
		return newListMenu(model.NoTicket, menu.Mode), false, nil
	case updateTicketRow:
		id := model.TicketID(value)
		err = p.updateTicket(ctx, id)
		if err != nil {
			return Menu{}, false, err
		}
		return newListMenu(id, menu.Mode), false, nil
	}
	return Menu{}, false, fmt.Errorf("%w %q", errBadRow, row)
}

func (p *Picker) showSession(ctx context.Context, id model.SessionID, now time.Time) error {
	session, err := p.store.SessionByID(ctx, id)
	if err != nil {
		return err
	}
	if !session.IsLive() {
		start := p.launcher.Resume
		if session.State == model.StatePending {
			start = p.launcher.StartPending
		}
		instanceID, err := start(ctx, id, now)
		if err != nil {
			return err
		}
		return p.screen.Show(ctx, instanceID)
	}
	err = p.screen.Show(ctx, session.InstanceID)
	if err != nil {
		return err
	}
	return p.store.Update(ctx, func() error {
		session, err := p.store.SessionByID(ctx, id)
		if err != nil {
			return err
		}
		session.MarkSeen(now)
		return p.store.UpdateSession(ctx, session)
	})
}

// startSessionIn starts a new session for the ticket of the directory
// menu in the directory and shows it. The session works in the directory
// with every symbolic link resolved. A path that is not a directory now
// is an error. The session gets the first message of the menu.
func (p *Picker) startSessionIn(ctx context.Context, dir string, menu Menu, now time.Time) error {
	resolvedDir, err := p.directories.Resolve(dir)
	if err != nil {
		return err
	}
	instanceID, err := p.launcher.Start(ctx, resolvedDir, menu.TicketID, menu.FirstMessage, now)
	if err != nil {
		return err
	}
	return p.screen.Show(ctx, instanceID)
}

// typedDirectory returns the path that the user typed in the directory
// menu. The text is an absolute path or a path that starts with "~/".
// "~" stands for the home directory. Any other text is an error.
func (p *Picker) typedDirectory(query string) (string, error) {
	relativeDir, ok := strings.CutPrefix(query, homePrefix)
	switch {
	case ok:
		return filepath.Join(p.homeDir, relativeDir), nil
	case filepath.IsAbs(query):
		return filepath.Clean(query), nil
	}
	return "", fmt.Errorf("%w: %q", errBadDirectory, query)
}

// updateTicket fetches the ticket from Jira and replaces its stored
// data. A failed fetch and a response for another ticket change nothing.
func (p *Picker) updateTicket(ctx context.Context, id model.TicketID) error {
	ticket, err := p.tickets.Fetch(ctx, id)
	if err != nil {
		return fmt.Errorf("look up the ticket %s: %w", id, err)
	}
	if ticket.ID != id {
		return fmt.Errorf("%w: %q for %s", errUnexpectedTicket, ticket.ID, id)
	}
	return p.store.UpdateTicket(ctx, ticket)
}

// acceptText acts on typed text that matches no row. Text in the form
// of a ticket ID is looked up in the model first and in Jira second. It
// returns the ticket.
//
// TODO(design): what Enter does on typed text that is not a ticket ID. It is an error for now.
func (p *Picker) acceptText(ctx context.Context, query string) (model.TicketID, error) {
	id, ok := parseTicketID(query)
	if !ok {
		return model.NoTicket, fmt.Errorf("%w: %q", errNoAction, query)
	}
	ticket, err := p.store.TicketByID(ctx, id)
	if err == nil {
		return ticket.ID, nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		return model.NoTicket, err
	}
	ticket, err = p.tickets.Fetch(ctx, id)
	if err != nil {
		return model.NoTicket, fmt.Errorf("look up the ticket %s: %w", id, err)
	}
	if _, ok := parseTicketID(string(ticket.ID)); !ok {
		return model.NoTicket, fmt.Errorf("%w: %q for %s", errUnexpectedTicket, ticket.ID, id)
	}
	err = p.store.Update(ctx, func() error {
		err := p.store.AddTicket(ctx, ticket)
		if errors.Is(err, model.ErrAlreadyExists) {
			return p.store.UpdateTicket(ctx, ticket)
		}
		return err
	})
	if err != nil {
		return model.NoTicket, err
	}
	return ticket.ID, nil
}

// parseTicketID returns the ticket ID in the text. The text has the form
// of a Jira ticket ID, such as "PROJ-1234". Spaces around it and lower
// case letters are allowed.
func parseTicketID(text string) (model.TicketID, bool) {
	id := strings.ToUpper(strings.TrimSpace(text))
	if !ticketIDPattern.MatchString(id) {
		return model.NoTicket, false
	}
	return model.TicketID(id), true
}
