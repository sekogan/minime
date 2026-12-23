package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/jira"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
)

// sessionIDVariable is set by Claude Code for every command that a
// session runs. It holds the ID of that session.
const sessionIDVariable = "CLAUDE_CODE_SESSION_ID"

var errNoBridgeSettings = errors.New("the bridge directory has no settings file")

// readSessionID returns the ID of the session that runs this command.
func readSessionID(lookupEnv func(string) (string, bool)) (model.SessionID, error) {
	id, err := requiredVariable(lookupEnv, sessionIDVariable)
	if err != nil {
		return "", fmt.Errorf("%w. Run this command inside a Claude Code session", err)
	}
	return model.SessionID(id), nil
}

func runSessionTie(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: want one ticket ID, got %q", errWrongArgumentCount, args)
	}
	sessionID, err := readSessionID(os.LookupEnv)
	if err != nil {
		return err
	}
	return tieSession(ctx, os.Stdout, sessionID, launch.ContainerBridgeDir, launch.ContainerJiraTokenPath, http.DefaultTransport, args[0], time.Now())
}

// tieSession checks the ticket in Jira and appends the "ticket" line of
// the session to the log of the bridge directory. Jira gets the address
// and the account email from the settings of the bridge directory and the
// token from the file at tokenPath. The transport sends the requests to
// Jira. A failed check appends nothing.
func tieSession(ctx context.Context, stdout io.Writer, sessionID model.SessionID, bridgeDir, tokenPath string, transport http.RoundTripper, typedID string, now time.Time) error {
	id := model.TicketID(strings.ToUpper(strings.TrimSpace(typedID)))
	if id == model.NoTicket {
		return fmt.Errorf("%w: ticket ID", model.ErrMissingInput)
	}
	settings, err := bridge.ReadSettings(bridgeDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w %s", errNoBridgeSettings, filepath.Join(bridgeDir, bridge.SettingsFileName))
	}
	if err != nil {
		return err
	}
	client, err := jira.New(jira.Config{
		URL:       settings.JiraURL,
		User:      settings.JiraUser,
		TokenPath: tokenPath,
		Transport: transport,
	})
	if err != nil {
		return err
	}
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	ticket, err := client.Fetch(ctx, id)
	if err != nil {
		return err
	}
	err = reporter.Tie(sessionID, ticket, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "The session is tied to %s now. Its title is %q.\n", ticket.ID, ticket.Title)
	return err
}

func runSessionUntie(_ context.Context, args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("%w: want no arguments, got %q", errWrongArgumentCount, args)
	}
	sessionID, err := readSessionID(os.LookupEnv)
	if err != nil {
		return err
	}
	return untieSession(os.Stdout, sessionID, launch.ContainerBridgeDir, time.Now())
}

// untieSession appends the "untie" line of the session to the log of
// the bridge directory.
func untieSession(stdout io.Writer, sessionID model.SessionID, bridgeDir string, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err := reporter.Untie(sessionID, now)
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

// setSessionPriority appends the "priority" line of the session to the
// log of the bridge directory. The typed priority is one of
// model.Priorities in any case.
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
