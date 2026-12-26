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

var (
	errBadSessionCommand     = errors.New("bad session command")
	errRepeatedCommandName   = errors.New("repeated name of a session command")
	errUnknownSessionCommand = errors.New("unknown session command")
	placeholderPattern       = regexp.MustCompile(`\{[^{}]*\}`)
)

// SessionCommand is a named first message of a new session. Each one adds
// an action row to the sessions view and to every ticket list. A command
// with "{ticket}" in its prompt cannot start a free session.
type SessionCommand struct {
	name   string
	prompt string
}

// SessionCommandEntry is the name and the prompt of a session command
// before the check.
type SessionCommandEntry struct {
	Name   string
	Prompt string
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
		command, err := newSessionCommand(entry.Name, entry.Prompt)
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

func newSessionCommand(name, prompt string) (SessionCommand, error) {
	switch {
	case name == "":
		return SessionCommand{}, fmt.Errorf("%w: empty name", errBadSessionCommand)
	case prompt == "":
		return SessionCommand{}, fmt.Errorf("%w: empty prompt of %q", errBadSessionCommand, name)
	}
	for _, placeholder := range placeholderPattern.FindAllString(prompt, -1) {
		if placeholder != ticketPlaceholder {
			return SessionCommand{}, fmt.Errorf("%w: unknown placeholder %s in %q", errBadSessionCommand, placeholder, name)
		}
	}
	return SessionCommand{name: name, prompt: prompt}, nil
}

func (c SessionCommand) Name() string {
	return c.name
}

// validateFor returns an error if the prompt needs a ticket and ticketID is
// NoTicket.
func (c SessionCommand) validateFor(ticketID model.TicketID) error {
	if ticketID == model.NoTicket && strings.Contains(c.prompt, ticketPlaceholder) {
		return fmt.Errorf("%w: %s in %q, but a free session has no ticket", errBadSessionCommand, ticketPlaceholder, c.name)
	}
	return nil
}

// promptFor keeps the placeholder for NoTicket.
func (c SessionCommand) promptFor(ticketID model.TicketID) string {
	if ticketID == model.NoTicket {
		return c.prompt
	}
	return strings.ReplaceAll(c.prompt, ticketPlaceholder, string(ticketID))
}

// findCommand takes the value of a row of the kind startPromptedSessionRow.
// The ticket ID is NoTicket for a free session.
func findCommand(commands []SessionCommand, value string) (model.TicketID, SessionCommand, error) {
	ticketID, name, err := parsePromptedValue(value)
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
