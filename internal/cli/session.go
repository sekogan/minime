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

var errNoBridgeSettings = errors.New("the bridge directory has no settings file")

func runSessionTie(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: want one ticket ID, got %q", errWrongArgumentCount, args)
	}
	return tieSession(ctx, os.Stdout, launch.ContainerBridgeDirectory, launch.ContainerJiraTokenPath, http.DefaultTransport, args[0], time.Now())
}

// tieSession checks the ticket in Jira and appends the "ticket" line for
// the current session of the bridge directory. Jira gets the address and
// the account email from the settings of the bridge directory and the
// token from the file at tokenPath. The transport sends the requests to
// Jira. A failed check appends nothing.
func tieSession(ctx context.Context, stdout io.Writer, bridgeDirectory, tokenPath string, transport http.RoundTripper, typedID string, now time.Time) error {
	id := model.TicketID(strings.ToUpper(strings.TrimSpace(typedID)))
	if id == model.NoTicket {
		return fmt.Errorf("%w: ticket ID", model.ErrMissingInput)
	}
	settings, err := bridge.ReadSettings(bridgeDirectory)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w %s", errNoBridgeSettings, filepath.Join(bridgeDirectory, bridge.SettingsFileName))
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
	reporter := bridge.NewReporter(filepath.Join(bridgeDirectory, bridge.LogFileName))
	sessionID, err := reporter.CurrentSession()
	if err != nil {
		return err
	}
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
	return untieSession(os.Stdout, launch.ContainerBridgeDirectory, time.Now())
}

// untieSession appends the "untie" line for the current session of the
// bridge directory.
func untieSession(stdout io.Writer, bridgeDirectory string, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDirectory, bridge.LogFileName))
	sessionID, err := reporter.CurrentSession()
	if err != nil {
		return err
	}
	err = reporter.Untie(sessionID, now)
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
	return setSessionPriority(os.Stdout, launch.ContainerBridgeDirectory, args[0], time.Now())
}

// setSessionPriority appends the "priority" line for the current session
// of the bridge directory. The typed priority is one of model.Priorities
// in any case.
func setSessionPriority(stdout io.Writer, bridgeDirectory, typed string, now time.Time) error {
	priority := model.Priority(strings.ToLower(strings.TrimSpace(typed)))
	if priority == model.NoPriority {
		return fmt.Errorf("%w: priority", model.ErrMissingInput)
	}
	if _, err := model.RecordedPriority(priority); err != nil {
		return fmt.Errorf("%w: want one of %q", err, model.Priorities)
	}
	reporter := bridge.NewReporter(filepath.Join(bridgeDirectory, bridge.LogFileName))
	sessionID, err := reporter.CurrentSession()
	if err != nil {
		return err
	}
	err = reporter.SetPriority(sessionID, priority, now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "The session has the priority %s now.\n", priority)
	return err
}
