// Package picker builds the rows and the previews of the picker. It acts
// on the row that the user chose or on the text that the user typed. It
// runs no program and opens no file.
package picker

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// defaultPrompt is the prompt of the main list.
const defaultPrompt = "> "

var (
	errNoAction         = errors.New("no row matches and the text is not a ticket ID")
	errBadChoice        = errors.New("bad choice from the menu")
	errMissingPart      = errors.New("missing part of the picker")
	ticketIDPattern     = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[0-9]+$`)
	errUnexpectedTicket = errors.New("unexpected ticket from the lookup")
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

// Action is what the user asks for when a menu closes.
type Action int

const (
	// ActionAccept acts on the chosen row or on the typed text.
	ActionAccept Action = iota + 1
	// ActionBack leaves the menu. A ticket list goes back to the main
	// list. The main list closes the picker.
	ActionBack
	// ActionQuit closes the picker from any menu.
	ActionQuit
)

// Choice is what the user chose in a menu.
type Choice struct {
	Action Action
	// Query is the typed text of ActionAccept.
	Query string
	// Row is the chosen row of ActionAccept. It is empty when no row
	// matches the typed text.
	Row RowID
}

// MenuKind is the kind of a menu of the picker.
type MenuKind int

const (
	// MainList shows every session and every ticket.
	MainList MenuKind = iota + 1
	// TicketList shows the sessions and the actions of one ticket.
	TicketList
)

// Menu describes one menu of the picker.
type Menu struct {
	Kind MenuKind
	// Ticket is the ticket of a ticket list. It is NoTicket in the main
	// list.
	Ticket model.TicketID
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
	// a blank line. Run returns the choice of the user when the menu
	// closes.
	Run(ctx context.Context, prompt string, header []string, menu Menu) (Choice, error)
}

// Picker opens the picker and acts on the choice of the user.
type Picker struct {
	defaultDir string
	store      Store
	refresher  Refresher
	launcher   Launcher
	tickets    Tickets
	screen     Screen
	chooser    Chooser
}

// Parts are the parts that a picker works with.
type Parts struct {
	Store     Store
	Refresher Refresher
	Launcher  Launcher
	Tickets   Tickets
	Screen    Screen
	Chooser   Chooser
}

// New returns a picker. A new session starts in defaultDir. An empty
// directory or a missing part is an error.
func New(defaultDir string, parts Parts) (*Picker, error) {
	if defaultDir == "" {
		return nil, fmt.Errorf("%w: default directory", model.ErrMissingInput)
	}
	if parts.Store == nil || parts.Refresher == nil || parts.Launcher == nil ||
		parts.Tickets == nil || parts.Screen == nil || parts.Chooser == nil {
		return nil, errMissingPart
	}
	return &Picker{
		defaultDir: defaultDir,
		store:      parts.Store,
		refresher:  parts.Refresher,
		launcher:   parts.Launcher,
		tickets:    parts.Tickets,
		screen:     parts.Screen,
		chooser:    parts.Chooser,
	}, nil
}

// Open brings the model up to date. It records that the user saw the
// session of the current window. Then it shows the main list and acts on
// each choice of the user. A ticket opens its ticket list. Esc in a
// ticket list goes back to the main list. Open returns when it showed a
// window, when the user closes the picker or after an error. now returns
// the current time. Open calls it for each step.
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
		choice, err := p.chooser.Run(ctx, prompt, header, menu)
		if err != nil {
			return err
		}
		switch choice.Action {
		case ActionAccept:
			var isDone bool
			menu, isDone, err = p.accept(ctx, choice.Query, choice.Row, now())
			if err != nil || isDone {
				return err
			}
		case ActionBack:
			if menu.Kind == MainList {
				return nil
			}
			menu = Menu{Kind: MainList}
		case ActionQuit:
			return nil
		default:
			return fmt.Errorf("%w: action %d", errBadChoice, choice.Action)
		}
	}
}

// menuTexts returns the prompt and the header of the menu. The prompt of
// a ticket list names the ticket. Its header shows the ticket. The main
// list has no header. A ticket that the model does not hold is an error.
func (p *Picker) menuTexts(ctx context.Context, menu Menu) (prompt string, header []string, err error) {
	if menu.Kind == MainList {
		return defaultPrompt, nil, nil
	}
	ticket := menu.Ticket
	m, err := p.store.Load(ctx)
	if err != nil {
		return "", nil, err
	}
	found, exists := m.Ticket(ticket)
	if !exists {
		return "", nil, fmt.Errorf("%w %q", model.ErrUnknownTicket, ticket)
	}
	return ticketPrompt(ticket), ticketHeader(found), nil
}

// ticketPrompt returns the prompt of the ticket list of the ticket.
func ticketPrompt(ticket model.TicketID) string {
	return cleanLine(string(ticket)) + " " + defaultPrompt
}

// accept acts on the chosen row. An empty row means that no row matched
// the typed text. Then accept acts on the text.
//
// A session with an instance is shown. A stopped session is resumed and
// shown. An action row starts a new session and shows it. accept reports
// that it is done after it shows a window. A ticket row returns its
// ticket list. Typed text in the form of a ticket ID adds the ticket and
// returns its ticket list. The forget row removes its ticket and returns
// the main list. The update row fetches its ticket from Jira again,
// replaces the stored data and returns the ticket list. Unless accept is
// done, the caller then opens the returned menu.
func (p *Picker) accept(ctx context.Context, query string, row RowID, now time.Time) (next Menu, isDone bool, err error) {
	mainList := Menu{Kind: MainList}
	err = p.refresher.Refresh(ctx, now)
	if err != nil {
		return mainList, false, err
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
		return mainList, true, p.startSession(ctx, model.NoTicket, now)
	case newSessionRow:
		return mainList, true, p.startSession(ctx, model.TicketID(value), now)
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

func (p *Picker) startSession(ctx context.Context, ticket model.TicketID, now time.Time) error {
	instance, err := p.launcher.Start(ctx, p.defaultDir, ticket, now)
	if err != nil {
		return err
	}
	return p.screen.Show(ctx, instance)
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
