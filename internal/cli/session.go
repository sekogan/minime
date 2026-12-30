package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/model"
)

// sessionIDVariable is set by Claude Code for every command that a
// session runs. It holds the ID of that session.
const sessionIDVariable = "CLAUDE_CODE_SESSION_ID"

func readSessionID(lookupEnv func(string) (string, bool)) (model.SessionID, error) {
	id, err := requiredVariable(lookupEnv, sessionIDVariable)
	if err != nil {
		return "", fmt.Errorf("%w. Run this command inside a Claude Code session", err)
	}
	return model.SessionID(id), nil
}

// readSession returns the session that runs this "mm" and the bridge directory
// of its instance.
func readSession(lookupEnv func(string) (string, bool)) (model.SessionID, string, error) {
	sessionID, err := readSessionID(lookupEnv)
	if err != nil {
		return "", "", err
	}
	bridgeDir, err := readBridgeDir(lookupEnv)
	return sessionID, bridgeDir, err
}

func runSessionLinkTicket(_ context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: expected one ticket ID, got %q", errWrongArgumentCount, args)
	}
	sessionID, bridgeDir, err := readSession(os.LookupEnv)
	if err != nil {
		return err
	}
	return linkTicket(os.Stdout, sessionID, bridgeDir, args[0], time.Now())
}

func linkTicket(stdout io.Writer, sessionID model.SessionID, bridgeDir, typedID string, now time.Time) error {
	ticketID, err := model.ParseTicketID(typedID)
	if err != nil {
		return err
	}
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err = reporter.LinkTicket(sessionID, ticketID, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Requested a link to ticket %q.\n", ticketID)
	return err
}

func runSessionGoTo(_ context.Context, args []string) error {
	sessionID, bridgeDir, err := readSession(os.LookupEnv)
	if err != nil {
		return err
	}
	return goToSession(os.Stdout, sessionID, bridgeDir, args, time.Now())
}

// goToSession takes the arguments of "mm session goto".
func goToSession(stdout io.Writer, sessionID model.SessionID, bridgeDir string, args []string, now time.Time) error {
	ticketID, err := parseTargetTicket(args)
	if err != nil {
		return err
	}
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err = reporter.GoToSession(sessionID, ticketID, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Requested to go to the most recently used session of ticket %q.\n", ticketID)
	return err
}

func parseTargetTicket(args []string) (model.TicketID, error) {
	flags := flag.NewFlagSet("", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	typedID := flags.String(ticketFlag, "", "")
	err := flags.Parse(args)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errBadFlag, err)
	}
	if flags.NArg() > 0 {
		return "", fmt.Errorf("%w %q", errUnexpectedArguments, flags.Args())
	}
	if isBlank(*typedID) {
		return "", fmt.Errorf("%w: --%s", model.ErrMissingInput, ticketFlag)
	}
	ticketID, err := model.ParseTicketID(*typedID)
	if err != nil {
		return "", fmt.Errorf("--%s: %w", ticketFlag, err)
	}
	return ticketID, nil
}

func runSessionUnlinkTicket(_ context.Context, args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("%w: expected no arguments, got %q", errWrongArgumentCount, args)
	}
	sessionID, bridgeDir, err := readSession(os.LookupEnv)
	if err != nil {
		return err
	}
	return unlinkTicket(os.Stdout, sessionID, bridgeDir, time.Now())
}

func unlinkTicket(stdout io.Writer, sessionID model.SessionID, bridgeDir string, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err := reporter.UnlinkTicket(sessionID, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "Requested to unlink this session from its ticket.")
	return err
}

func runSessionPriority(_ context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: expected one priority, got %q", errWrongArgumentCount, args)
	}
	sessionID, bridgeDir, err := readSession(os.LookupEnv)
	if err != nil {
		return err
	}
	return setSessionPriority(os.Stdout, sessionID, bridgeDir, args[0], time.Now())
}

// setSessionPriority accepts the typed priority in any case.
func setSessionPriority(stdout io.Writer, sessionID model.SessionID, bridgeDir, typed string, now time.Time) error {
	priority := model.Priority(strings.ToLower(strings.TrimSpace(typed)))
	if priority == model.NoPriority {
		return fmt.Errorf("%w: priority", model.ErrMissingInput)
	}
	if err := priority.Validate(); err != nil {
		return fmt.Errorf("%w: expected one of %q", err, model.Priorities)
	}
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err := reporter.SetPriority(sessionID, priority, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Requested the priority %s for this session.\n", priority)
	return err
}
