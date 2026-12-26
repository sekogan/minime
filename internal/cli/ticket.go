package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
)

const (
	titleFlag    = "title"
	typeFlag     = "type"
	kindFlag     = "kind"
	createdFlag  = "created"
	updatedFlag  = "updated"
	priorityFlag = "priority"
)

// maxClockSkew is how far a time of the tracker may lie in the future. A
// later time would block every real update of the ticket.
const maxClockSkew = 5 * time.Minute

var (
	requiredTicketFlags = []string{titleFlag, typeFlag, kindFlag, createdFlag, updatedFlag}

	errBadFlag    = errors.New("bad flag")
	errBadTime    = errors.New("bad time")
	errFutureTime = errors.New("the time is in the future")
)

// newTicketFlags returns the flags of "mm ticket sync". They print nothing.
func newTicketFlags() *flag.FlagSet {
	flags := flag.NewFlagSet("", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for _, name := range append(slices.Clone(requiredTicketFlags), priorityFlag) {
		flags.String(name, "", "")
	}
	return flags
}

func runTicketSync(_ context.Context, args []string) error {
	now := time.Now()
	ticket, err := parseTicket(args, now)
	if err != nil {
		return err
	}
	sessionID, err := readSessionID(os.LookupEnv)
	if err != nil {
		return err
	}
	return syncTicket(os.Stdout, sessionID, launch.ContainerBridgeDir, ticket, now)
}

func syncTicket(stdout io.Writer, sessionID model.SessionID, bridgeDir string, ticket model.Ticket, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err := reporter.SyncTicket(sessionID, ticket, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "The data of ticket %q is recorded. minime applies it at its next refresh, unless it already has newer data.\n", ticket.ID)
	return err
}

// parseTicket returns the ticket that the arguments of "mm ticket sync"
// describe. It keeps the ID and the texts as they are typed.
func parseTicket(args []string, now time.Time) (model.Ticket, error) {
	if len(args) == 0 {
		return model.Ticket{}, fmt.Errorf("%w: want a ticket ID and its flags", errWrongArgumentCount)
	}
	id := args[0]
	flags := newTicketFlags()
	if isBlank(id) || isKnownFlag(flags, id) {
		return model.Ticket{}, fmt.Errorf("%w: ticket ID. It is the first argument", model.ErrMissingInput)
	}
	err := flags.Parse(args[1:])
	if err != nil {
		return model.Ticket{}, fmt.Errorf("%w: %w", errBadFlag, err)
	}
	if flags.NArg() > 0 {
		return model.Ticket{}, fmt.Errorf("%w %q", errUnexpectedArguments, flags.Args())
	}
	return ticketFromFlags(model.TicketID(id), flags, now)
}

// isKnownFlag reports whether the argument is one of the flags, with or
// without a value.
func isKnownFlag(flags *flag.FlagSet, argument string) bool {
	name, _, _ := strings.Cut(strings.TrimLeft(argument, "-"), "=")
	return strings.HasPrefix(argument, "-") && flags.Lookup(name) != nil
}

func ticketFromFlags(id model.TicketID, flags *flag.FlagSet, now time.Time) (model.Ticket, error) {
	values := map[string]string{}
	flags.Visit(func(given *flag.Flag) { values[given.Name] = given.Value.String() })
	var missing []string
	for _, name := range requiredTicketFlags {
		if isBlank(values[name]) {
			missing = append(missing, "--"+name)
		}
	}
	if len(missing) > 0 {
		return model.Ticket{}, fmt.Errorf("%w: %s", model.ErrMissingInput, strings.Join(missing, ", "))
	}
	if priority, ok := values[priorityFlag]; ok && isBlank(priority) {
		return model.Ticket{}, fmt.Errorf("%w: --%s is empty. Leave it out if the ticket has no priority", model.ErrMissingInput, priorityFlag)
	}
	ticket := model.Ticket{
		ID:       id,
		Title:    values[titleFlag],
		Type:     model.TicketType(values[typeFlag]),
		Kind:     model.TicketKind(values[kindFlag]),
		Priority: model.Priority(values[priorityFlag]),
	}
	if _, err := model.NormalizeTicketKind(ticket.Kind); err != nil {
		return model.Ticket{}, fmt.Errorf("--%s: %w: want one of %q", kindFlag, err, model.TicketKinds)
	}
	if err := ticket.Priority.Validate(); err != nil {
		return model.Ticket{}, fmt.Errorf("--%s: %w: want one of %q", priorityFlag, err, model.Priorities)
	}
	var err error
	ticket.CreatedAt, err = parseTrackerTime(values[createdFlag], now)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("--%s: %w", createdFlag, err)
	}
	ticket.UpdatedAt, err = parseTrackerTime(values[updatedFlag], now)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("--%s: %w", updatedFlag, err)
	}
	return ticket, nil
}

// parseTrackerTime reads an RFC 3339 time. A time too far after now is an
// error.
func parseTrackerTime(text string, now time.Time) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w %q: want RFC 3339, such as 2026-01-31T09:18:00.250+01:00", errBadTime, text)
	}
	if parsed.After(now.Add(maxClockSkew)) {
		return time.Time{}, fmt.Errorf("%w: %q", errFutureTime, text)
	}
	return parsed, nil
}

func isBlank(text string) bool {
	return strings.TrimSpace(text) == ""
}
