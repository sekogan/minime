package picker

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/sekogan/minime/internal/model"
)

// ticketPlaceholder stands for the ticket ID in the prompt of a session
// command.
const ticketPlaceholder = "{ticket}"

// ticketCommandTitle is the title of the command of NewTicketCommand. No other
// command can have it, because NewSessionCommands refuses it.
const ticketCommandTitle = ""

var (
	errBadSessionCommand     = errors.New("bad session command")
	errRepeatedCommandTitle  = errors.New("repeated title of a session command")
	errUnknownSessionCommand = errors.New("unknown session command")
	placeholderPattern       = regexp.MustCompile(`\{[^{}]*\}`)
)

// commandPlace tells which lists show a session command.
type commandPlace string

const (
	// everyPlace is the sessions view and every ticket list.
	everyPlace commandPlace = ""
	// sessionsPlace is the sessions view.
	sessionsPlace commandPlace = "sessions"
	// ticketPlace is every ticket list.
	ticketPlace commandPlace = "ticket"
)

// SessionCommand is a first message of a new session with a title. Each one
// adds a command row to the lists of its place. In the sessions view a command
// with "{ticket}" in its prompt asks for the ticket first. A command without a
// directory then asks for the directory.
type SessionCommand struct {
	title  string
	prompt string
	// dir is empty for a command that asks for the directory.
	dir   string
	place commandPlace
	// unknownTicketOnly is true for a prompt that only a session for an
	// unknown ticket gets.
	unknownTicketOnly bool
}

// SessionCommandEntry holds the values of a session command before the
// check.
type SessionCommandEntry struct {
	// Title is the text of the command row.
	Title  string
	Prompt string
	// Dir is the absolute path of the directory of the new session. It is
	// empty for a command that asks for the directory. The directory does not
	// have to exist.
	Dir string
	// ShowIn is "sessions" for the sessions view or "ticket" for the ticket
	// lists. It is nil for both.
	ShowIn *string
}

// BadSessionCommandError tells which entry of a list of session commands
// is bad and why.
type BadSessionCommandError struct {
	Index int
	Err   error
}

func (e *BadSessionCommandError) Error() string {
	return fmt.Sprintf("entry %d: %v", e.Index, e.Err)
}

func (e *BadSessionCommandError) Unwrap() error {
	return e.Err
}

// NewSessionCommands checks the entries. A bad entry is a
// *BadSessionCommandError with its index. The titles must differ. The only
// placeholder in a prompt is "{ticket}".
func NewSessionCommands(entries []SessionCommandEntry) ([]SessionCommand, error) {
	commands := make([]SessionCommand, 0, len(entries))
	indexByTitle := map[string]int{}
	for index, entry := range entries {
		command, err := newSessionCommand(entry)
		if err != nil {
			return nil, &BadSessionCommandError{Index: index, Err: err}
		}
		if other, ok := indexByTitle[entry.Title]; ok {
			return nil, &BadSessionCommandError{Index: index, Err: fmt.Errorf("%w %q: entry %d has it too", errRepeatedCommandTitle, entry.Title, other)}
		}
		indexByTitle[entry.Title] = index
		commands = append(commands, command)
	}
	return commands, nil
}

// NewTicketCommand returns the built-in command that starts a session for a
// ticket. Only the sessions view shows it. The session of a stored ticket gets
// no prompt. For an unknown ticket the prompt is the skill with the ticket ID.
func NewTicketCommand(skill string) SessionCommand {
	return SessionCommand{
		title:             ticketCommandTitle,
		prompt:            skill + " " + ticketPlaceholder,
		place:             sessionsPlace,
		unknownTicketOnly: true,
	}
}

func newSessionCommand(entry SessionCommandEntry) (SessionCommand, error) {
	switch {
	case cleanLine(entry.Title) == "":
		return SessionCommand{}, fmt.Errorf("%w: empty title", errBadSessionCommand)
	case entry.Prompt == "":
		return SessionCommand{}, fmt.Errorf("%w: empty prompt of %q", errBadSessionCommand, entry.Title)
	}
	for _, placeholder := range placeholderPattern.FindAllString(entry.Prompt, -1) {
		if placeholder != ticketPlaceholder {
			return SessionCommand{}, fmt.Errorf("%w: unknown placeholder %s in %q", errBadSessionCommand, placeholder, entry.Title)
		}
	}
	place := everyPlace
	if entry.ShowIn != nil {
		place = commandPlace(*entry.ShowIn)
		if place != sessionsPlace && place != ticketPlace {
			return SessionCommand{}, fmt.Errorf("%w: unknown show-in %q of %q, expected %q or %q", errBadSessionCommand, place, entry.Title, ticketPlace, sessionsPlace)
		}
	}
	return SessionCommand{title: entry.Title, prompt: entry.Prompt, dir: entry.Dir, place: place}, nil
}

func (c SessionCommand) Title() string {
	return c.title
}

func (c SessionCommand) rowText() string {
	if c.title == ticketCommandTitle {
		return "create a new session for a ticket..."
	}
	return cleanLine(c.title)
}

// isShownFor reports whether the ticket list of the ticket shows the
// command. NoTicket stands for the sessions view.
func (c SessionCommand) isShownFor(ticketID model.TicketID) bool {
	switch c.place {
	case sessionsPlace:
		return ticketID == model.NoTicket
	case ticketPlace:
		return ticketID != model.NoTicket
	default:
		return true
	}
}

func (c SessionCommand) needsTicket() bool {
	return strings.Contains(c.prompt, ticketPlaceholder)
}

// promptFor keeps the placeholder for NoTicket.
func (c SessionCommand) promptFor(ticketID model.TicketID) string {
	if ticketID == model.NoTicket {
		return c.prompt
	}
	return fillTicket(c.prompt, ticketID)
}

func fillTicket(prompt string, ticketID model.TicketID) string {
	return strings.ReplaceAll(prompt, ticketPlaceholder, string(ticketID))
}

// findSessionCommand takes the value of a row of the kind sessionCommandRow.
// The ticket ID is NoTicket for a free session.
func findSessionCommand(commands []SessionCommand, value string) (model.TicketID, SessionCommand, error) {
	ticketID, title, err := parseSessionCommandValue(value)
	if err != nil {
		return model.NoTicket, SessionCommand{}, err
	}
	for _, command := range commands {
		if command.title == title {
			return ticketID, command, nil
		}
	}
	return model.NoTicket, SessionCommand{}, fmt.Errorf("%w %q", errUnknownSessionCommand, title)
}
