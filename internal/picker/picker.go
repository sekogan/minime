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

// defaultPrompt is the prompt of the main list.
const defaultPrompt = "> "

// directoryPrompt is the prompt of the directory menu.
const directoryPrompt = "directory? > "

// homePrefix starts a typed path under the home directory.
const homePrefix = "~/"

var (
	errNoAction         = errors.New("no row matches and the text is not a ticket ID")
	errBadChoice        = errors.New("bad choice from the menu")
	errMissingPart      = errors.New("missing part of the picker")
	ticketIDPattern     = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[0-9]+$`)
	errUnexpectedTicket = errors.New("unexpected ticket from the lookup")
	errRelativeHome     = errors.New("the home directory is not an absolute path")
	errBadDirectory     = errors.New("no row matches and the text is not an absolute path or a path under ~/")
	errNotDirectory     = errors.New("not a directory")
)

// Refresher brings the stored model up to date with the bridge logs and
// the windows of the instances.
type Refresher interface {
	Refresh(ctx context.Context, now time.Time) error
}

// Launcher starts and resumes instances.
type Launcher interface {
	// Start starts a new session in a new instance and returns the
	// instance. NoTicket starts a free session.
	Start(ctx context.Context, workDir string, ticket model.TicketID, now time.Time) (model.InstanceID, error)
	// Resume gives a stopped session a new instance and returns it. For a
	// session that has an instance it returns that instance.
	Resume(ctx context.Context, session model.SessionID, now time.Time) (model.InstanceID, error)
}

// Tickets looks up tickets in Jira.
type Tickets interface {
	// Fetch returns the ticket. It returns an error that wraps
	// model.ErrUnknownTicket for an ID that Jira does not show.
	Fetch(ctx context.Context, id model.TicketID) (model.Ticket, error)
}

// Key is a key that closes a menu.
type Key int

const (
	KeyEnter Key = iota + 1
	KeyEsc
	KeyCtrlC
	KeyTab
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
	// backAction leaves the menu. A ticket list goes back to the main
	// list.
	backAction
	// quitAction closes the picker from any menu.
	quitAction
	// switchModeAction opens the directory menu in the other mode. It
	// keeps the typed text.
	switchModeAction
)

// directoryModeWords name each mode of the directory menu in the hint
// of Tab.
var directoryModeWords = map[DirectoryMode]string{
	RecentDirectories: "recent directories",
	AllDirectories:    "all directories",
}

// binding is a key of a menu, its action and the words of its hint.
type binding struct {
	key    Key
	action action
	words  string
}

// menuBindings returns the keys of the menu in the order of their hints.
// A menu of an unknown kind has no keys.
func menuBindings(menu Menu) []binding {
	switch menu.Kind {
	case MainList:
		return []binding{
			{key: KeyEnter, action: acceptAction, words: "choose"},
			{key: KeyEsc, action: quitAction, words: "close"},
			{key: KeyCtrlC, action: quitAction},
		}
	case TicketList:
		return []binding{
			{key: KeyEnter, action: acceptAction, words: "choose"},
			{key: KeyEsc, action: backAction, words: "back"},
			{key: KeyCtrlC, action: quitAction, words: "close"},
		}
	case DirectoryMenu:
		return []binding{
			{key: KeyEnter, action: acceptAction, words: "start"},
			{key: KeyTab, action: switchModeAction, words: directoryModeWords[otherMode(menu.Directories)]},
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

// actionOf returns the action of the key. A key that the menu does not
// have is an error.
func actionOf(bindings []binding, key Key) (action, error) {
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
	// Row is the chosen row of Enter. It is empty when no row matches the
	// typed text.
	Row RowID
}

// MenuKind is the kind of a menu of the picker.
type MenuKind int

const (
	// MainList shows every session and every ticket.
	MainList MenuKind = iota + 1
	// TicketList shows the sessions and the actions of one ticket.
	TicketList
	// DirectoryMenu asks for the directory of a new session.
	DirectoryMenu
)

// Menu describes one menu of the picker.
type Menu struct {
	Kind MenuKind
	// Ticket is the ticket of a ticket list. In a directory menu it is the
	// ticket of the new session. It is NoTicket in the main list and for
	// a new free session.
	Ticket model.TicketID
	// Directories is the mode of a directory menu. Other menus do not use
	// it.
	Directories DirectoryMode
	// Query is the typed text that the menu starts with.
	Query string
}

// listOf returns the ticket list of the ticket. It returns the main list
// for NoTicket.
func listOf(ticket model.TicketID) Menu {
	if ticket == model.NoTicket {
		return Menu{Kind: MainList}
	}
	return Menu{Kind: TicketList, Ticket: ticket}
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
	defaultDir  string
	home        string
	store       Store
	refresher   Refresher
	launcher    Launcher
	tickets     Tickets
	screen      Screen
	directories Directories
	chooser     Chooser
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
}

// New returns a picker. A new session starts in defaultDir unless the
// user chooses another directory. A typed path that starts with "~/" is
// under home. An empty directory, a relative home and a missing part are
// errors.
func New(defaultDir, home string, parts Parts) (*Picker, error) {
	if defaultDir == "" {
		return nil, fmt.Errorf("%w: default directory", model.ErrMissingInput)
	}
	if home == "" {
		return nil, fmt.Errorf("%w: home directory", model.ErrMissingInput)
	}
	if !filepath.IsAbs(home) {
		return nil, fmt.Errorf("%w: %q", errRelativeHome, home)
	}
	if parts.Store == nil || parts.Refresher == nil || parts.Launcher == nil ||
		parts.Tickets == nil || parts.Screen == nil || parts.Directories == nil || parts.Chooser == nil {
		return nil, errMissingPart
	}
	return &Picker{
		defaultDir:  defaultDir,
		home:        home,
		store:       parts.Store,
		refresher:   parts.Refresher,
		launcher:    parts.Launcher,
		tickets:     parts.Tickets,
		screen:      parts.Screen,
		directories: parts.Directories,
		chooser:     parts.Chooser,
	}, nil
}

// Open brings the model up to date. It records that the user saw the
// session of the current window. Then it shows the main list and acts on
// each choice of the user. A ticket opens its ticket list. Esc in a
// ticket list goes back to the main list. An action row that ends with
// "in..." opens the directory menu with the recent directories. Its action
// row opens the menu with all directories. Tab switches the menu between
// the recent and all directories and keeps the typed text. Esc in all
// directories goes back to the recent directories. Esc in the recent directories goes back to the list
// that opened the menu. Open returns when it showed a window, when the
// user closes the picker or after an error. now returns the current time.
// Open calls it for each step.
func (p *Picker) Open(ctx context.Context, now func() time.Time) error {
	err := p.refresher.Refresh(ctx, now())
	if err != nil {
		return err
	}
	current, err := p.screen.CurrentInstance(ctx)
	if err != nil {
		return err
	}
	if current != "" {
		err = p.store.Update(ctx, func(m *model.Model) error {
			session, isHeld := m.SessionOfInstance(current)
			if !isHeld {
				return nil
			}
			return m.MarkSeen(session.ID, now())
		})
		if err != nil {
			return err
		}
	}
	menu := Menu{Kind: MainList}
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
		chosen, err := actionOf(bindings, choice.Key)
		if err != nil {
			return err
		}
		switch chosen {
		case acceptAction:
			var isDone bool
			menu, isDone, err = p.accept(ctx, menu, choice.Query, choice.Row, now())
			if err != nil || isDone {
				return err
			}
		case backAction:
			switch menu.Kind {
			case DirectoryMenu:
				menu = directoryMenuBack(menu)
			default:
				menu = Menu{Kind: MainList}
			}
		case quitAction:
			return nil
		case switchModeAction:
			menu = otherDirectoryMode(menu, choice.Query)
		}
	}
}

// directoryMenuBack returns the menu that Esc in the directory menu goes
// back to.
func directoryMenuBack(menu Menu) Menu {
	if menu.Directories == AllDirectories {
		return Menu{Kind: DirectoryMenu, Ticket: menu.Ticket, Directories: RecentDirectories}
	}
	return listOf(menu.Ticket)
}

// otherDirectoryMode returns the directory menu in the other mode with
// the typed text.
func otherDirectoryMode(menu Menu, query string) Menu {
	return Menu{Kind: DirectoryMenu, Ticket: menu.Ticket, Directories: otherMode(menu.Directories), Query: query}
}

// otherMode returns the mode that Tab switches the directory menu to.
func otherMode(mode DirectoryMode) DirectoryMode {
	if mode == AllDirectories {
		return RecentDirectories
	}
	return AllDirectories
}

// menuTexts returns the prompt and the header of the menu. The prompt of
// the directory menu asks for a directory. The prompt of a menu with a
// ticket names the ticket. The header of a ticket list shows the ticket.
// The directory menu and a menu without a ticket have no header. A
// ticket that the model does not hold is an error. The header marks a
// work directory that is not a directory now. A failed check leaves the
// mark out.
func (p *Picker) menuTexts(ctx context.Context, menu Menu) (prompt string, header []string, err error) {
	ticket := menu.Ticket
	prompt = defaultPrompt
	if menu.Kind == DirectoryMenu {
		prompt = directoryPrompt
	}
	if ticket == model.NoTicket {
		return prompt, nil, nil
	}
	m, err := p.store.Load(ctx)
	if err != nil {
		return "", nil, err
	}
	found, exists := m.Ticket(ticket)
	if !exists {
		return "", nil, fmt.Errorf("%w %q", model.ErrUnknownTicket, ticket)
	}
	if menu.Kind == DirectoryMenu {
		return ticketPrompt(ticket, prompt), nil, nil
	}
	isDirectoryMissing := false
	if found.WorkDir != "" {
		isDirectory, err := p.directories.IsDirectory(found.WorkDir)
		isDirectoryMissing = err == nil && !isDirectory
	}
	return ticketPrompt(ticket, prompt), ticketHeader(found, p.home, isDirectoryMissing), nil
}

// ticketPrompt returns the prompt of a menu of the ticket. It names the
// ticket before the prompt of the menu.
func ticketPrompt(ticket model.TicketID, prompt string) string {
	return cleanLine(string(ticket)) + " " + prompt
}

// accept acts on the row that the user chose in the menu. An empty row
// means that no row matched the typed text. Then accept acts on the text.
//
// A session with an instance is shown. A stopped session is resumed and
// shown. An action row starts a new session and shows it. A new session
// of a ticket starts in the work directory of the ticket. accept reports
// that it is done after it shows a window. A ticket row returns its
// ticket list. Typed text in the form of a ticket ID adds the ticket and
// returns its ticket list. The forget row removes its ticket and returns
// the main list. The update row fetches its ticket from Jira again,
// replaces the stored data and returns the ticket list. An action row
// that ends with "in..." returns the directory menu with the recent
// directories for its ticket. The action row of that menu returns the
// menu with all directories. A directory row or a typed path in the
// directory menu starts a new session for the ticket of the menu in that
// directory. That directory becomes the work directory of the ticket.
// Unless accept is done, the caller then opens the returned menu.
func (p *Picker) accept(ctx context.Context, menu Menu, query string, row RowID, now time.Time) (next Menu, isDone bool, err error) {
	mainList := Menu{Kind: MainList}
	err = p.refresher.Refresh(ctx, now)
	if err != nil {
		return mainList, false, err
	}
	if row == "" && menu.Kind == DirectoryMenu {
		directory, err := p.typedDirectory(query)
		if err != nil {
			return mainList, false, err
		}
		return mainList, true, p.startSessionIn(ctx, directory, menu.Ticket, now)
	}
	if row == "" {
		ticket, err := p.acceptText(ctx, query)
		return listOf(ticket), false, err
	}
	kind, value, err := parseRowID(row)
	if err != nil {
		return mainList, false, err
	}
	switch kind {
	case sessionRow:
		return mainList, true, p.showSession(ctx, model.SessionID(value), now)
	case ticketRow:
		return listOf(model.TicketID(value)), false, nil
	case newFreeRow:
		return mainList, true, p.startSession(ctx, p.defaultDir, model.NoTicket, now)
	case newSessionRow:
		return mainList, true, p.startTicketSession(ctx, model.TicketID(value), now)
	case newFreeInRow:
		return Menu{Kind: DirectoryMenu, Directories: RecentDirectories}, false, nil
	case newSessionInRow:
		return Menu{Kind: DirectoryMenu, Ticket: model.TicketID(value), Directories: RecentDirectories}, false, nil
	case allDirectoriesRow:
		if menu.Kind != DirectoryMenu {
			return mainList, false, fmt.Errorf("%w %q outside the directory menu", errBadRow, row)
		}
		return Menu{Kind: DirectoryMenu, Ticket: menu.Ticket, Directories: AllDirectories}, false, nil
	case directoryRow:
		return mainList, true, p.startSessionIn(ctx, value, menu.Ticket, now)
	case forgetTicketRow:
		return mainList, false, p.store.Update(ctx, func(m *model.Model) error {
			return m.RemoveTicket(model.TicketID(value))
		})
	case updateTicketRow:
		id := model.TicketID(value)
		return listOf(id), false, p.updateTicket(ctx, id)
	}
	return mainList, false, fmt.Errorf("%w %q", errBadRow, row)
}

func (p *Picker) showSession(ctx context.Context, id model.SessionID, now time.Time) error {
	m, err := p.store.Load(ctx)
	if err != nil {
		return err
	}
	session, exists := m.Session(id)
	if !exists {
		return fmt.Errorf("%w %q", model.ErrUnknownSession, id)
	}
	if !session.IsLive() {
		instance, err := p.launcher.Resume(ctx, id, now)
		if err != nil {
			return err
		}
		return p.screen.Show(ctx, instance)
	}
	err = p.screen.Show(ctx, session.InstanceID)
	if err != nil {
		return err
	}
	return p.store.Update(ctx, func(m *model.Model) error {
		return m.MarkSeen(id, now)
	})
}

func (p *Picker) startSession(ctx context.Context, workDir string, ticket model.TicketID, now time.Time) error {
	instance, err := p.launcher.Start(ctx, workDir, ticket, now)
	if err != nil {
		return err
	}
	return p.screen.Show(ctx, instance)
}

// startTicketSession starts a new session of the ticket and shows it. The
// session starts in the work directory of the ticket. A ticket without
// one starts in the default directory. A work directory that is not a
// directory now is an error.
func (p *Picker) startTicketSession(ctx context.Context, id model.TicketID, now time.Time) error {
	m, err := p.store.Load(ctx)
	if err != nil {
		return err
	}
	ticket, exists := m.Ticket(id)
	if !exists {
		return fmt.Errorf("%w %q", model.ErrUnknownTicket, id)
	}
	if ticket.WorkDir == "" {
		return p.startSession(ctx, p.defaultDir, id, now)
	}
	err = p.checkDirectory(ticket.WorkDir)
	if err != nil {
		return fmt.Errorf("the work directory of %s: %w", id, err)
	}
	return p.startSession(ctx, ticket.WorkDir, id, now)
}

// startSessionIn starts a new session in the directory and shows it. A
// path that is not a directory now is an error. After the show the
// directory becomes the work directory of the ticket. So a failure to
// store it leaves the window shown. startSessionIn still returns that
// failure.
func (p *Picker) startSessionIn(ctx context.Context, directory string, ticket model.TicketID, now time.Time) error {
	err := p.checkDirectory(directory)
	if err != nil {
		return err
	}
	instance, err := p.launcher.Start(ctx, directory, ticket, now)
	if err != nil {
		return err
	}
	showErr := p.screen.Show(ctx, instance)
	if ticket == model.NoTicket {
		return showErr
	}
	storeErr := p.store.Update(ctx, func(m *model.Model) error {
		return m.SetTicketWorkDir(ticket, directory)
	})
	if storeErr != nil {
		storeErr = fmt.Errorf("store the work directory of %s: %w", ticket, storeErr)
	}
	return errors.Join(showErr, storeErr)
}

// checkDirectory returns an error if the path is not a directory now.
func (p *Picker) checkDirectory(path string) error {
	isDirectory, err := p.directories.IsDirectory(path)
	if err != nil {
		return err
	}
	if !isDirectory {
		return fmt.Errorf("%w: %q", errNotDirectory, path)
	}
	return nil
}

// typedDirectory returns the path that the user typed in the directory
// menu. The text is an absolute path or a path that starts with "~/".
// "~" stands for the home directory. Any other text is an error.
func (p *Picker) typedDirectory(query string) (string, error) {
	underHome, isUnderHome := strings.CutPrefix(query, homePrefix)
	switch {
	case isUnderHome:
		return filepath.Join(p.home, underHome), nil
	case filepath.IsAbs(query):
		return filepath.Clean(query), nil
	}
	return "", fmt.Errorf("%w: %q", errBadDirectory, query)
}

// updateTicket fetches the ticket from Jira and replaces its stored
// data. A failed fetch and an answer for another ticket change nothing.
func (p *Picker) updateTicket(ctx context.Context, id model.TicketID) error {
	ticket, err := p.tickets.Fetch(ctx, id)
	if err != nil {
		return fmt.Errorf("look up the ticket %s: %w", id, err)
	}
	if ticket.ID != id {
		return fmt.Errorf("%w: %q for %s", errUnexpectedTicket, ticket.ID, id)
	}
	return p.store.Update(ctx, func(m *model.Model) error {
		return m.UpdateTicket(ticket)
	})
}

// acceptText acts on typed text that matches no row. Text in the form
// of a ticket ID is looked up in the model first and in Jira second. It
// returns the ticket.
//
// TODO(design): what Enter does on typed text that is not a ticket ID. It is an error for now.
func (p *Picker) acceptText(ctx context.Context, query string) (model.TicketID, error) {
	id, isTicketID := parseTicketID(query)
	if !isTicketID {
		return model.NoTicket, fmt.Errorf("%w: %q", errNoAction, query)
	}
	m, err := p.store.Load(ctx)
	if err != nil {
		return model.NoTicket, err
	}
	ticket, exists := m.Ticket(id)
	if exists {
		return ticket.ID, nil
	}
	ticket, err = p.tickets.Fetch(ctx, id)
	if err != nil {
		return model.NoTicket, fmt.Errorf("look up the ticket %s: %w", id, err)
	}
	if _, isValid := parseTicketID(string(ticket.ID)); !isValid {
		return model.NoTicket, fmt.Errorf("%w: %q for %s", errUnexpectedTicket, ticket.ID, id)
	}
	err = p.store.Update(ctx, func(m *model.Model) error {
		return m.AddTicket(ticket)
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
