// Package fzf shows the menus of the picker in fzf. It runs the "fzf"
// program.
//
// fzf reads its rows from a command. Each row is a hidden row ID, the
// field separator, a hidden preview label, the field separator and the
// text that the user sees. fzf shows the label of the focused row at
// the left end of the top border of the preview. A label that is not
// empty gets one space on each side. The first row is the header. fzf shows it above
// the other rows and never offers it as a choice. fzf runs no command
// on Enter or Esc. It prints the choice of the user and ends. So the
// caller acts on the choice in its own terminal.
package fzf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/sekogan/minime/internal/model"
)

const (
	fzfProgram = "fzf"
	shell      = "sh -c"
	// noMatchStatus is the exit status of fzf after a key that closes it
	// while no row matches the typed text.
	noMatchStatus = 1
	rowIDField    = "{1}"
	// labelField is the preview label of the row. fzf puts it in single
	// quotes for the shell.
	labelField = "{2}"
	// labelPosition is the column of the preview label on the top border.
	// The first column holds the corner of the border.
	labelPosition = "2"
	// visibleFields are the fields of the row that the user sees.
	visibleFields = "3.."
	// listWidthArgument is the shell expression for the width of the row
	// text in cells. fzf knows it on "load" and "resize" but not on
	// "start". The row text does not get the 5 cells left of the preview
	// text. They are the two cells of the pointer, one gap, the border of
	// the preview and its padding.
	listWidthArgument = `"$((FZF_PREVIEW_LEFT - 5))"`
	// escKey is the name of the Esc key in the options and the output of
	// fzf.
	escKey = "esc"
	// ctrlCKey is the name of the Ctrl-C key in the options and the output
	// of fzf.
	ctrlCKey = "ctrl-c"
)

var (
	// previewWidthArgument is the shell expression for the width of the
	// preview text in cells.
	previewWidthArgument = `"$FZF_PREVIEW_COLUMNS"`
	errBadCommand        = errors.New("bad command for fzf")
	errBadSeparator      = errors.New("bad field separator")
	errBadHeadLines      = errors.New("bad number of preview head lines")
	errBadOutput         = errors.New("unexpected output of fzf")
)

// Commands are the command lines that fzf runs. Each is a program and
// its first arguments. The adapter appends a width in terminal cells as
// the next argument. It is a decimal number.
type Commands struct {
	// Rows prints the header line and then the rows. The adapter appends
	// the width of the row text. Then it appends the ticket ID if the menu
	// is the ticket list of a ticket.
	Rows []string
	// Preview prints the preview of a row. The adapter appends the width
	// of the preview text and then the row ID.
	Preview []string
}

// Config describes the menus.
type Config struct {
	Commands Commands
	// FieldSeparator ends the row ID and the preview label at the start
	// of each row. Neither holds it.
	FieldSeparator string
	// PreviewHeadLines is the number of lines at the top of a preview
	// that stay in place. The rest of the preview scrolls and starts at
	// its bottom.
	PreviewHeadLines int
}

// Key is the key that closed a menu.
type Key int

const (
	// Enter accepts the typed text and the chosen row.
	Enter Key = iota + 1
	// Esc leaves the menu.
	Esc
	// Interrupt ends the menu without a choice. Ctrl-C sends it.
	Interrupt
)

// Choice is the way the user closed a menu.
type Choice struct {
	Key Key
	// Query is the typed text.
	Query string
	// RowID is the ID of the chosen row. It is empty when no row matches
	// the typed text.
	RowID string
}

// Runner shows menus in fzf.
type Runner struct {
	config Config
}

// New returns a runner. It rejects a missing command, an empty separator,
// a negative number of preview head lines and an argument that holds a
// brace. fzf would read a brace as the start of a field of the row.
func New(config Config) (*Runner, error) {
	if config.FieldSeparator == "" {
		return nil, fmt.Errorf("%w: empty", errBadSeparator)
	}
	if config.PreviewHeadLines < 0 {
		return nil, fmt.Errorf("%w: %d", errBadHeadLines, config.PreviewHeadLines)
	}
	for name, command := range map[string][]string{
		"rows":    config.Commands.Rows,
		"preview": config.Commands.Preview,
	} {
		if len(command) == 0 || command[0] == "" {
			return nil, fmt.Errorf("%w: %s command", model.ErrMissingInput, name)
		}
		err := checkArguments(command)
		if err != nil {
			return nil, err
		}
	}
	return &Runner{config: config}, nil
}

// Run shows the main list for NoTicket and the ticket list of any other
// ticket. The prompt stands before the typed text. fzf shows it as it
// is. Run returns the choice of the user when fzf ends. fzf that fails
// is an error.
func (r *Runner) Run(ctx context.Context, prompt string, ticket model.TicketID) (Choice, error) {
	args, err := r.arguments(prompt, ticket)
	if err != nil {
		return Choice{}, err
	}
	command := exec.CommandContext(ctx, fzfProgram, args...)
	command.Stdin = strings.NewReader("")
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = os.Stderr
	err = command.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == noMatchStatus {
		err = nil
	}
	if err != nil {
		return Choice{}, fmt.Errorf("fzf: %w", err)
	}
	return r.parseOutput(output.String())
}

func (r *Runner) arguments(prompt string, ticket model.TicketID) ([]string, error) {
	commands := r.config.Commands
	rows := shellLine(commands.Rows) + " " + listWidthArgument
	if ticket != model.NoTicket {
		ticketArgument := []string{string(ticket)}
		err := checkArguments(ticketArgument)
		if err != nil {
			return nil, err
		}
		rows += " " + shellLine(ticketArgument)
	}
	return []string{
		"--ansi",
		"--layout=reverse",
		"--no-sort",
		"--exact",
		"--with-shell=" + shell,
		"--delimiter=" + regexp.QuoteMeta(r.config.FieldSeparator),
		"--with-nth=" + visibleFields,
		"--header-lines=1",
		"--prompt=" + prompt,
		"--bind=load:unbind(load)+reload:" + rows,
		"--bind=resize:reload:" + rows,
		"--bind=focus:transform-preview-label:[ -z " + labelField + " ] || printf ' %s ' " + labelField,
		"--preview-label-pos=" + labelPosition,
		"--preview=" + shellLine(commands.Preview) + " " + previewWidthArgument + " " + rowIDField,
		"--preview-window=follow,~" + strconv.Itoa(r.config.PreviewHeadLines),
		"--print-query",
		"--expect=" + escKey + "," + ctrlCKey,
	}, nil
}

// parseOutput reads the output of fzf with "--print-query" and
// "--expect". The first line is the typed text. The second line is the
// expected key that closed fzf, or empty for Enter. The third line is the
// chosen row. It is missing when no row matches.
func (r *Runner) parseOutput(output string) (Choice, error) {
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	if len(lines) < 2 || len(lines) > 3 {
		return Choice{}, fmt.Errorf("%w: %q", errBadOutput, output)
	}
	choice := Choice{Query: lines[0]}
	switch lines[1] {
	case "":
		choice.Key = Enter
	case escKey:
		choice.Key = Esc
	case ctrlCKey:
		choice.Key = Interrupt
	default:
		return Choice{}, fmt.Errorf("%w: key %q", errBadOutput, lines[1])
	}
	if len(lines) == 3 {
		choice.RowID, _, _ = strings.Cut(lines[2], r.config.FieldSeparator)
	}
	return choice, nil
}

func checkArguments(command []string) error {
	for _, argument := range command {
		if strings.ContainsAny(argument, "{}") {
			return fmt.Errorf("%w: the argument %q holds a brace", errBadCommand, argument)
		}
	}
	return nil
}

// shellLine returns the command as one line for "sh". Each argument is
// in single quotes.
func shellLine(command []string) string {
	quoted := make([]string, 0, len(command))
	for _, argument := range command {
		quoted = append(quoted, "'"+strings.ReplaceAll(argument, "'", `'\''`)+"'")
	}
	return strings.Join(quoted, " ")
}
