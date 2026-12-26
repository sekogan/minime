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

// ticketCommandName is the name of the command of NewTicketCommand. No other
// command can have it, because NewSessionCommands refuses it.
const ticketCommandName = ""

var (
	errBadSessionCommand     = errors.New("bad session command")
	errRepeatedCommandName   = errors.New("repeated name of a session command")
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

// SessionCommand is a named first message of a new session. Each one adds
// a command row to the lists of its place. In the sessions view a command
// with "{ticket}" in its prompt asks for the ticket first.
type SessionCommand struct {
	name   string
	prompt string
	place  commandPlace
}

// SessionCommandEntry holds the values of a session command before the
// check.
type SessionCommandEntry struct {
	Name   string
	Prompt string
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
// *BadSessionCommandError with its index. The names must differ. The only
// placeholder in a prompt is "{ticket}".
func NewSessionCommands(entries []SessionCommandEntry) ([]SessionCommand, error) {
	commands := make([]SessionCommand, 0, len(entries))
	indexByName := map[string]int{}
	for index, entry := range entries {
		command, err := newSessionCommand(entry)
		if err != nil {
			return nil, &BadSessionCommandError{Index: index, Err: err}
		}
		if other, ok := indexByName[entry.Name]; ok {
			return nil, &BadSessionCommandError{Index: index, Err: fmt.Errorf("%w %q: entry %d has it too", errRepeatedCommandName, entry.Name, other)}
		}
		indexByName[entry.Name] = index
		commands = append(commands, command)
	}
	return commands, nil
}

// NewTicketCommand returns the built-in command that starts a session for a
// ticket. Only the sessions view shows it. The prompt of the session is the
// skill with the ticket ID.
func NewTicketCommand(skill string) SessionCommand {
	return SessionCommand{name: ticketCommandName, prompt: skill + " " + ticketPlaceholder, place: sessionsPlace}
}

func newSessionCommand(entry SessionCommandEntry) (SessionCommand, error) {
	switch {
	case entry.Name == "":
		return SessionCommand{}, fmt.Errorf("%w: empty name", errBadSessionCommand)
	case entry.Prompt == "":
		return SessionCommand{}, fmt.Errorf("%w: empty prompt of %q", errBadSessionCommand, entry.Name)
	}
	for _, placeholder := range placeholderPattern.FindAllString(entry.Prompt, -1) {
		if placeholder != ticketPlaceholder {
			return SessionCommand{}, fmt.Errorf("%w: unknown placeholder %s in %q", errBadSessionCommand, placeholder, entry.Name)
		}
	}
	place := everyPlace
	if entry.ShowIn != nil {
		place = commandPlace(*entry.ShowIn)
		if place != sessionsPlace && place != ticketPlace {
			return SessionCommand{}, fmt.Errorf("%w: unknown show-in %q of %q, want %q or %q", errBadSessionCommand, place, entry.Name, ticketPlace, sessionsPlace)
		}
	}
	return SessionCommand{name: entry.Name, prompt: entry.Prompt, place: place}, nil
}

func (c SessionCommand) Name() string {
	return c.name
}

func (c SessionCommand) rowText() string {
	if c.name == ticketCommandName {
		return "create a new session for a ticket..."
	}
	return "create a new session: " + cleanLine(c.name) + "..."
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
	ticketID, name, err := parseSessionCommandValue(value)
	if err != nil {
		return model.NoTicket, SessionCommand{}, err
	}
	for _, command := range commands {
		if command.name == name {
			return ticketID, command, nil
		}
	}
	return model.NoTicket, SessionCommand{}, fmt.Errorf("%w %q", errUnknownSessionCommand, name)
}
