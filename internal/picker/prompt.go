package picker

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/sekogan/minime/internal/model"
)

// ticketPlaceholder stands for the ticket ID in the text of a session
// prompt.
const ticketPlaceholder = "{ticket}"

var (
	errBadSessionPrompt     = errors.New("bad session prompt")
	errRepeatedPromptName   = errors.New("repeated name of a session prompt")
	errUnknownSessionPrompt = errors.New("unknown session prompt")
	placeholderPattern      = regexp.MustCompile(`\{[^{}]*\}`)
)

// SessionPrompt is a named first message of a new session of a ticket.
// Each one adds an action row to the ticket list.
type SessionPrompt struct {
	name string
	text string
}

// SessionPromptEntry is the name and the text of a session prompt
// before the check.
type SessionPromptEntry struct {
	Name string
	Text string
}

// BadSessionPromptError tells which entry of a list of session prompts
// is bad and why.
type BadSessionPromptError struct {
	Index int
	Err   error
}

// Error returns the index and the reason.
func (e *BadSessionPromptError) Error() string {
	return fmt.Sprintf("entry %d: %v", e.Index, e.Err)
}

// Unwrap returns the reason.
func (e *BadSessionPromptError) Unwrap() error {
	return e.Err
}

// NewSessionPrompts returns the session prompts of the entries in their
// order. A bad entry is a *BadSessionPromptError with its index. An
// empty name and an empty text are bad. The only placeholder in a text
// is "{ticket}". A text must not end in ";". The window of an instance
// takes no such argument. A name that an earlier entry has is bad too.
func NewSessionPrompts(entries []SessionPromptEntry) ([]SessionPrompt, error) {
	prompts := make([]SessionPrompt, 0, len(entries))
	indexOfName := map[string]int{}
	for index, entry := range entries {
		prompt, err := newSessionPrompt(entry.Name, entry.Text)
		if err != nil {
			return nil, &BadSessionPromptError{Index: index, Err: err}
		}
		if other, ok := indexOfName[entry.Name]; ok {
			return nil, &BadSessionPromptError{Index: index, Err: fmt.Errorf("%w %q: entry %d has it too", errRepeatedPromptName, entry.Name, other)}
		}
		indexOfName[entry.Name] = index
		prompts = append(prompts, prompt)
	}
	return prompts, nil
}

func newSessionPrompt(name, text string) (SessionPrompt, error) {
	switch {
	case name == "":
		return SessionPrompt{}, fmt.Errorf("%w: empty name", errBadSessionPrompt)
	case text == "":
		return SessionPrompt{}, fmt.Errorf("%w: empty text of %q", errBadSessionPrompt, name)
	case strings.HasSuffix(text, ";"):
		return SessionPrompt{}, fmt.Errorf("%w: the text of %q ends in %q", errBadSessionPrompt, name, ";")
	}
	for _, placeholder := range placeholderPattern.FindAllString(text, -1) {
		if placeholder != ticketPlaceholder {
			return SessionPrompt{}, fmt.Errorf("%w: unknown placeholder %s in %q", errBadSessionPrompt, placeholder, name)
		}
	}
	return SessionPrompt{name: name, text: text}, nil
}

// Name returns the name of the prompt.
func (p SessionPrompt) Name() string {
	return p.name
}

// textFor returns the text of the prompt with the ticket ID in place of
// each placeholder.
func (p SessionPrompt) textFor(ticketID model.TicketID) string {
	return strings.ReplaceAll(p.text, ticketPlaceholder, string(ticketID))
}

// promptOfRow returns the ticket and the session prompt of the value of
// a row of the kind startPromptedSessionRow. A name that no prompt has is an
// error.
func promptOfRow(prompts []SessionPrompt, value string) (model.TicketID, SessionPrompt, error) {
	ticketID, name, err := parsePromptedValue(value)
	if err != nil {
		return model.NoTicket, SessionPrompt{}, err
	}
	for _, prompt := range prompts {
		if prompt.name == name {
			return ticketID, prompt, nil
		}
	}
	return model.NoTicket, SessionPrompt{}, fmt.Errorf("%w %q", errUnknownSessionPrompt, name)
}
