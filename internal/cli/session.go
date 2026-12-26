package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/launch"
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

func runSessionLinkTicket(_ context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: want one ticket ID, got %q", errWrongArgumentCount, args)
	}
	sessionID, err := readSessionID(os.LookupEnv)
	if err != nil {
		return err
	}
	return linkTicket(os.Stdout, sessionID, launch.ContainerBridgeDir, args[0], time.Now())
}

// linkTicket keeps the ID as it is typed. It cannot know whether minime
// holds the ticket.
func linkTicket(stdout io.Writer, sessionID model.SessionID, bridgeDir, typedID string, now time.Time) error {
	if isBlank(typedID) {
		return fmt.Errorf("%w: ticket ID", model.ErrMissingInput)
	}
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err := reporter.LinkTicket(sessionID, model.TicketID(typedID), now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "The link to ticket %q is recorded. minime applies it at its next refresh, if it holds the ticket.\n", typedID)
	return err
}

func runSessionUnlinkTicket(_ context.Context, args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("%w: want no arguments, got %q", errWrongArgumentCount, args)
	}
	sessionID, err := readSessionID(os.LookupEnv)
	if err != nil {
		return err
	}
	return unlinkTicket(os.Stdout, sessionID, launch.ContainerBridgeDir, time.Now())
}

func unlinkTicket(stdout io.Writer, sessionID model.SessionID, bridgeDir string, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err := reporter.UnlinkTicket(sessionID, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "The session is free now.")
	return err
}

func runSessionPriority(_ context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: want one priority, got %q", errWrongArgumentCount, args)
	}
	sessionID, err := readSessionID(os.LookupEnv)
	if err != nil {
		return err
	}
	return setSessionPriority(os.Stdout, sessionID, launch.ContainerBridgeDir, args[0], time.Now())
}

// setSessionPriority accepts the typed priority in any case.
func setSessionPriority(stdout io.Writer, sessionID model.SessionID, bridgeDir, typed string, now time.Time) error {
	priority := model.Priority(strings.ToLower(strings.TrimSpace(typed)))
	if priority == model.NoPriority {
		return fmt.Errorf("%w: priority", model.ErrMissingInput)
	}
	if err := priority.Validate(); err != nil {
		return fmt.Errorf("%w: want one of %q", err, model.Priorities)
	}
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err := reporter.SetPriority(sessionID, priority, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "The session has the priority %s now.\n", priority)
	return err
}
