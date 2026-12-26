package cli

import (
	"context"
	"crypto/rand"
	"flag"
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

const (
	keyFlag        = "key"
	directoryFlag  = "directory"
	promptFlag     = "prompt"
	promptFileFlag = "prompt-file"
	ticketFlag     = "ticket"

	// stdinPath as the value of promptFileFlag means the standard input.
	stdinPath = "-"
	// maxPromptFileBytes leaves room for the trailing newlines of a file.
	maxPromptFileBytes = 2 * model.MaxInitialPromptBytes
)

// promptInput is the value of one promptFlag or one promptFileFlag. The other
// field is empty.
type promptInput struct {
	text, path string
}

// newSessionFlags returns the flags of "mm session add". They print nothing.
// Each promptFlag and each promptFileFlag adds one item to prompts.
func newSessionFlags(prompts *[]promptInput) *flag.FlagSet {
	flags := flag.NewFlagSet("", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for _, name := range []string{keyFlag, directoryFlag, ticketFlag} {
		flags.String(name, "", "")
	}
	flags.Func(promptFlag, "", func(text string) error {
		*prompts = append(*prompts, promptInput{text: text})
		return nil
	})
	flags.Func(promptFileFlag, "", func(path string) error {
		if isBlank(path) {
			return fmt.Errorf("%w: path", model.ErrMissingInput)
		}
		*prompts = append(*prompts, promptInput{path: path})
		return nil
	})
	return flags
}

// sessionAddition holds the arguments of "mm session add". Its request has a
// random key if the caller gave none.
type sessionAddition struct {
	request    model.SessionRequest
	isKeyGiven bool
}

func runSessionAdd(_ context.Context, args []string) error {
	addition, err := parseSessionAddition(args, os.Stdin)
	if err != nil {
		return err
	}
	sessionID, err := readSessionID(os.LookupEnv)
	if err != nil {
		return err
	}
	return addSession(os.Stdout, sessionID, launch.ContainerBridgeDir, addition, time.Now())
}

func addSession(stdout io.Writer, creatorID model.SessionID, bridgeDir string, addition sessionAddition, now time.Time) error {
	reporter := bridge.NewReporter(filepath.Join(bridgeDir, bridge.LogFileName))
	err := reporter.AddSession(creatorID, addition.request, now)
	if err != nil {
		return err
	}
	if !addition.isKeyGiven {
		_, err = fmt.Fprintln(stdout, "Requested a pending session.")
		return err
	}
	_, err = fmt.Fprintf(stdout, "Requested a pending session with the key %q.\n", addition.request.Key)
	return err
}

// parseSessionAddition returns a valid request. It reads stdin only if the
// arguments ask for it.
func parseSessionAddition(args []string, stdin io.Reader) (sessionAddition, error) {
	var prompts []promptInput
	flags := newSessionFlags(&prompts)
	err := flags.Parse(args)
	if err != nil {
		return sessionAddition{}, fmt.Errorf("%w: %w", errBadFlag, err)
	}
	if flags.NArg() > 0 {
		return sessionAddition{}, fmt.Errorf("%w %q", errUnexpectedArguments, flags.Args())
	}
	values := map[string]string{}
	flags.Visit(func(given *flag.Flag) { values[given.Name] = given.Value.String() })
	var missing []string
	if isBlank(values[directoryFlag]) {
		missing = append(missing, "--"+directoryFlag)
	}
	if len(prompts) == 0 {
		missing = append(missing, fmt.Sprintf("--%s or --%s", promptFlag, promptFileFlag))
	}
	if len(missing) > 0 {
		return sessionAddition{}, fmt.Errorf("%w: %s", model.ErrMissingInput, strings.Join(missing, ", "))
	}
	if len(prompts) > 1 {
		return sessionAddition{}, fmt.Errorf("%w: want only one of --%s and --%s, and only once", errBadFlag, promptFlag, promptFileFlag)
	}
	key, isKeyGiven := values[keyFlag]
	switch {
	case !isKeyGiven:
		key = rand.Text()
	case isBlank(key):
		return sessionAddition{}, fmt.Errorf("%w: --%s is empty. Leave it out for a one-time request", model.ErrMissingInput, keyFlag)
	}
	request := model.SessionRequest{Key: key, WorkDir: values[directoryFlag]}
	if typedID, ok := values[ticketFlag]; ok {
		request.TicketID, err = model.ParseTicketID(typedID)
		if err != nil {
			return sessionAddition{}, fmt.Errorf("--%s: %w. Leave it out for a session without a ticket", ticketFlag, err)
		}
	}
	request.InitialPrompt, err = readPrompt(prompts[0], stdin)
	if err != nil {
		return sessionAddition{}, err
	}
	return sessionAddition{request: request, isKeyGiven: isKeyGiven}, request.Validate()
}

func readPrompt(input promptInput, stdin io.Reader) (string, error) {
	switch input.path {
	case "":
		return input.text, nil
	case stdinPath:
		return readPromptFile(stdin)
	}
	file, err := os.Open(input.path)
	if err != nil {
		return "", fmt.Errorf("--%s: %w", promptFileFlag, err)
	}
	defer func() { _ = file.Close() }()
	return readPromptFile(file)
}

// readPromptFile drops the trailing newlines. It stops after
// maxPromptFileBytes and one more byte. It then keeps the newlines, because
// more text can follow them. Such a prompt is too long for a request.
func readPromptFile(file io.Reader) (string, error) {
	content, err := io.ReadAll(io.LimitReader(file, maxPromptFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("--%s: %w", promptFileFlag, err)
	}
	if len(content) > maxPromptFileBytes {
		return string(content), nil
	}
	return strings.TrimRight(string(content), "\n"), nil
}
