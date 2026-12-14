// Package fzf shows the menus of the picker in fzf. It runs the "fzf"
// program.
//
// fzf reads its rows from a command. Each row is a hidden row ID, the
// field separator, a hidden preview label, the field separator and the
// text that the user sees. fzf shows the label of the focused row at
// the left end of the top border of the preview. A label that is not
// empty gets one space on each side. The directory menu has no preview.
// The first row names the columns. fzf
// shows it above the other rows and never offers it as a choice. The
// prompt line also shows the count of the matching rows. No line
// separates the prompt from the rows. fzf runs no command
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
	"slices"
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
	// headerEnd ends the header text. fzf drops one newline at the end of
	// the header. So an empty last line needs one more.
	headerEnd = "\n"
)

var (
	// previewWidthArgument is the shell expression for the width of the
	// preview text in cells.
	previewWidthArgument = `"$FZF_PREVIEW_COLUMNS"`
	// previewHeightArgument is the shell expression for the height of the
	// preview in lines.
	previewHeightArgument = `"$FZF_PREVIEW_LINES"`
	errBadCommand         = errors.New("bad command for fzf")
	errBadSeparator       = errors.New("bad field separator")
	errBadOutput          = errors.New("unexpected output of fzf")
	errBadMenu            = errors.New("unknown kind of menu")
)

// Commands are the command lines that fzf runs. Each is a program and
// its first arguments. A width that the adapter appends is in terminal
// cells. It is a decimal number.
type Commands struct {
	// Rows prints the header line and then the rows. The adapter appends
	// the width of the row text. Then it appends the ticket ID if the menu
	// is the ticket list of a ticket.
	Rows []string
	// Preview prints the preview of a row. The adapter appends the width
	// of the preview text, the height of the preview in lines and then
	// the row ID. The height is a positive decimal number. fzf shows the
	// preview from its first line.
	Preview []string
	// Directories prints the header line and then the rows of the
	// directory menu. The adapter appends the mode of the menu. Then it
	// appends the ticket ID if the menu has a ticket. fzf shows each row
	// as soon as the command prints it.
	Directories []string
}

// Config describes the menus.
type Config struct {
	Commands Commands
	// FieldSeparator ends the row ID and the preview label at the start
	// of each row. Neither holds it.
	FieldSeparator string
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

// MenuKind is the kind of a menu.
type MenuKind int

const (
	// MainList is the list of all sessions and tickets.
	MainList MenuKind = iota + 1
	// TicketList is the list of one ticket.
	TicketList
	// DirectoryMenu asks for the directory of a new session. It has no
	// preview. It shows the directories of its mode. The best match of the
	// typed text comes first.
	DirectoryMenu
)

// DirectoryMode selects the rows of a directory menu. It is the mode
// argument of the directories command. The adapter passes it on as it is.
type DirectoryMode string

// Menu describes the menu that fzf shows.
type Menu struct {
	Kind MenuKind
	// Ticket is the ticket of a ticket list. A directory menu may have a
	// ticket too.
	Ticket model.TicketID
	// Directories is the mode of a directory menu. Other menus do not use
	// it.
	Directories DirectoryMode
}

// Runner shows menus in fzf.
type Runner struct {
	config Config
}

// New returns a runner. It rejects a missing command, an empty separator
// and an argument that holds a brace. fzf would read a brace as the start of a field of the row.
func New(config Config) (*Runner, error) {
	if config.FieldSeparator == "" {
		return nil, fmt.Errorf("%w: empty", errBadSeparator)
	}
	for name, command := range map[string][]string{
		"rows":        config.Commands.Rows,
		"preview":     config.Commands.Preview,
		"directories": config.Commands.Directories,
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

// Run shows the menu. The prompt stands before the typed text. fzf shows it as it
// is. The header lines stand between the prompt and the first row. fzf
// shows them as they are. An empty last line shows as a blank line. No
// header lines show nothing. Run returns the choice of the user when fzf ends. fzf that fails
// is an error. So is a ticket list without a ticket, a directory menu
// without a mode and a menu of an unknown kind.
func (r *Runner) Run(ctx context.Context, prompt string, header []string, menu Menu) (Choice, error) {
	args, err := r.arguments(prompt, header, menu)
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

func (r *Runner) arguments(prompt string, header []string, menu Menu) ([]string, error) {
	ticketArgument, err := ticketArguments(menu.Ticket)
	if err != nil {
		return nil, err
	}
	var menuArgs []string
	switch menu.Kind {
	case MainList:
		menuArgs = r.listArguments(nil)
	case TicketList:
		if len(ticketArgument) == 0 {
			return nil, fmt.Errorf("%w: ticket of the ticket list", model.ErrMissingInput)
		}
		menuArgs = r.listArguments(ticketArgument)
	case DirectoryMenu:
		if menu.Directories == "" {
			return nil, fmt.Errorf("%w: mode of the directory menu", model.ErrMissingInput)
		}
		err = checkArguments([]string{string(menu.Directories)})
		if err != nil {
			return nil, err
		}
		menuArgs = r.directoryArguments(menu.Directories, ticketArgument)
	default:
		return nil, fmt.Errorf("%w: %d", errBadMenu, menu.Kind)
	}
	args := []string{
		"--ansi",
		"--layout=reverse",
		"--exact",
		"--with-shell=" + shell,
		"--delimiter=" + regexp.QuoteMeta(r.config.FieldSeparator),
		"--with-nth=" + visibleFields,
		"--header-lines=1",
		"--info=inline-right",
		"--no-separator",
		"--prompt=" + prompt,
		"--print-query",
		"--expect=" + escKey + "," + ctrlCKey,
	}
	args = append(args, menuArgs...)
	if len(header) > 0 {
		args = append(args, "--header="+strings.Join(header, "\n")+headerEnd)
	}
	return args, nil
}

// listArguments returns the arguments of the main list and of a ticket
// list. The rows keep their order. They follow the width of the terminal.
// Each row has a preview.
func (r *Runner) listArguments(ticketArgument []string) []string {
	commands := r.config.Commands
	rows := shellLine(commands.Rows) + " " + listWidthArgument
	if len(ticketArgument) > 0 {
		rows += " " + shellLine(ticketArgument)
	}
	return []string{
		"--no-sort",
		"--bind=load:unbind(load)+reload:" + rows,
		"--bind=resize:reload:" + rows,
		"--bind=focus:transform-preview-label:[ -z " + labelField + " ] || printf ' %s ' " + labelField,
		"--preview-label-pos=" + labelPosition,
		"--preview=" + shellLine(commands.Preview) + " " + previewWidthArgument + " " + previewHeightArgument + " " + rowIDField,
	}
}

// directoryArguments returns the arguments of the directory menu. It
// loads the directories of the mode on start.
func (r *Runner) directoryArguments(mode DirectoryMode, ticketArgument []string) []string {
	rows := append(append(slices.Clone(r.config.Commands.Directories), string(mode)), ticketArgument...)
	return []string{"--bind=start:reload:" + shellLine(rows)}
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

// ticketArguments returns the ticket as the last argument of a command.
// NoTicket gives no argument.
func ticketArguments(ticket model.TicketID) ([]string, error) {
	if ticket == model.NoTicket {
		return nil, nil
	}
	argument := []string{string(ticket)}
	return argument, checkArguments(argument)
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
