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

const promptNameSeparator = "="

var (
	errBadSessionPrompt     = errors.New("bad session prompt")
	errUnknownSessionPrompt = errors.New("unknown session prompt")
	placeholderPattern      = regexp.MustCompile(`\{[^{}]*\}`)
)

// SessionPrompt is a named first message of a new session of a ticket.
// Each one adds an action row to the ticket list.
type SessionPrompt struct {
	name string
	text string
}

// ParseSessionPrompt returns the session prompt in a value of the form
// "name=text". The name ends at the first "=". An empty name and an
// empty text are errors. The only placeholder in a text is "{ticket}".
// A text must not end in ";". The window of an instance takes no such
// argument.
func ParseSessionPrompt(value string) (SessionPrompt, error) {
	name, text, isCut := strings.Cut(value, promptNameSeparator)
	switch {
	case !isCut:
		return SessionPrompt{}, fmt.Errorf("%w: no %q between the name and the text", errBadSessionPrompt, promptNameSeparator)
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
func (p SessionPrompt) textFor(ticket model.TicketID) string {
	return strings.ReplaceAll(p.text, ticketPlaceholder, string(ticket))
}

// promptOfRow returns the ticket and the session prompt of the value of
// a row of the kind promptedRow. A name that no prompt has is an error.
func promptOfRow(prompts []SessionPrompt, value string) (model.TicketID, SessionPrompt, error) {
	ticket, name, err := parsePromptedValue(value)
	if err != nil {
		return model.NoTicket, SessionPrompt{}, err
	}
	for _, prompt := range prompts {
		if prompt.name == name {
			return ticket, prompt, nil
		}
	}
	return model.NoTicket, SessionPrompt{}, fmt.Errorf("%w %q", errUnknownSessionPrompt, name)
}
