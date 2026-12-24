// Package fzf shows the menus of the picker in fzf. It runs the "fzf"
// program.
//
// fzf reads its rows from a command. Each row is a hidden row ID, the
// field separator and the text that the user sees. The directory menu
// has no preview.
// fzf runs the check command of a list each check interval. It runs the
// rows command again when the check reports a change and each full
// reload interval. The typed text stays. The cursor stays at its
// place until the user moves it. From then on it stays on the row with
// the same row ID. Typed text that hides this row ends that. The
// directory menu does not refresh. The first row names the columns. fzf
// shows it above the other rows and never offers it as a choice. The
// prompt line also shows the count of the matching rows. No line
// separates the prompt from the rows. A footer line at the bottom shows
// the hints of the keys. fzf runs no command on Enter or Esc. It prints
// the choice of the user and ends. So the caller acts on the choice in
// its own terminal.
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
	"strconv"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	fzfProgram = "fzf"
	shell      = "sh -c"
	// noMatchStatus is the exit status of fzf after a key that closes it
	// while no row matches the typed text.
	noMatchStatus = 1
	// rowIDIndex is the index of the row ID among the fields of a row.
	rowIDIndex = "1"
	rowIDField = "{" + rowIDIndex + "}"
	// visibleFields are the fields of the row that the user sees.
	visibleFields = "2.."
	// listWidthArgument is the shell expression for the width of the row
	// text in cells. fzf knows it on "load" and "resize" but not on
	// "start". The row text does not get the 5 cells left of the preview
	// text. They are the two cells of the pointer, one gap, the border of
	// the preview and its padding.
	listWidthArgument = `"$((FZF_PREVIEW_LEFT - 5))"`
	// hintSeparator stands between two hints of the footer.
	hintSeparator = "   "
	// keyNameStyle makes the name of a key in the footer bold.
	keyNameStyle = "\x1b[1m"
	styleReset   = "\x1b[0m"
	// headerEnd ends the header text. fzf drops one newline at the end of
	// the header. So an empty last line needs one more.
	headerEnd = "\n"
	// reportPositionBind makes Ctrl-X end fzf like an expected key. It also
	// prints the position of the cursor. "--expect" cannot print it.
	reportPositionBind = `--bind=ctrl-x:transform:echo "print($FZF_POS)+accept"`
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
	errUnknownKey         = errors.New("key that fzf cannot offer")
)

// cursorMoveBinds bind the keys and mouse events that move the cursor of
// a list. Each makes the cursor follow its row. fzf moves the cursor on a
// click by itself.
var cursorMoveBinds = []string{
	"--bind=up,ctrl-k,scroll-up:up+track-current",
	"--bind=down,ctrl-j,scroll-down:down+track-current",
	"--bind=ctrl-p,alt-up:up-match+track-current",
	"--bind=ctrl-n,alt-down:down-match+track-current",
	"--bind=page-up:page-up+track-current",
	"--bind=page-down:page-down+track-current",
	"--bind=left-click:track-current",
}

// keyNames are the names of the keys. option is the name in the options
// and the output of fzf. shown is the name that the footer shows.
var keyNames = map[Key]struct{ option, shown string }{
	Enter:     {option: "enter", shown: "Enter"},
	Esc:       {option: "esc", shown: "Esc"},
	Interrupt: {option: "ctrl-c", shown: "Ctrl-C"},
	Tab:       {option: "tab", shown: "Tab"},
	CtrlX:     {option: "ctrl-x", shown: "Ctrl-X"},
}

// Commands are the command lines that fzf runs. Each is a program and
// its first arguments. A width that the adapter appends is in terminal
// cells. It is a decimal number.
type Commands struct {
	// Rows prints the header line and then the rows. The adapter appends
	// the width of the row text and the mode of the menu. Then it appends
	// the ticket ID if the menu is the ticket list of a ticket.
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
	// Check tells whether the rows of a list are out of date. It prints
	// nothing and ends well when they are up to date. Any output or a
	// failure makes fzf run the rows command again.
	Check []string
}

// Config describes the menus.
type Config struct {
	Commands Commands
	// FieldSeparator ends the row ID at the start of each row. The row
	// ID never holds it.
	FieldSeparator string
	// CheckInterval is the time between two runs of the check command of
	// a list.
	CheckInterval time.Duration
	// FullReloadInterval is the time between two runs of the rows command
	// of a list without a check. It shows what changes without a line in
	// a bridge log, such as the age of a row and the title of a pane.
	FullReloadInterval time.Duration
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
	// Tab ends the menu with the typed text.
	Tab
	// CtrlX ends the menu with the typed text and the chosen row.
	CtrlX
)

// KeyHint is a key that closes a menu and the words that tell what it
// does. The footer shows the hints in their order. A key with empty
// words works but has no hint.
type KeyHint struct {
	Key   Key
	Words string
}

// Choice is the way the user closed a menu.
type Choice struct {
	Key Key
	// Query is the typed text.
	Query string
	// RowID is the ID of the chosen row. It is empty when no row matches
	// the typed text.
	RowID string
	// Position is the position of the chosen row among the matching rows.
	// The first one has the position 1. Only CtrlX sets it. It is 0 when no
	// row matches the typed text.
	Position int
}

// MenuKind is the kind of a menu.
type MenuKind int

const (
	// MainList is the list of all sessions or of all tickets. Its mode
	// selects which.
	MainList MenuKind = iota + 1
	// TicketList is the list of one ticket.
	TicketList
	// DirectoryMenu asks for the directory of a new session. It has no
	// preview. It shows the directories of its mode. The best match of the
	// typed text comes first.
	DirectoryMenu
)

// Mode selects the rows of a menu. It is the mode argument of the rows
// command or of the directories command. The adapter passes it on as it
// is.
type Mode string

// Menu describes the menu that fzf shows.
type Menu struct {
	Kind MenuKind
	// TicketID names the ticket of a ticket list. A directory menu may have a
	// ticket too.
	TicketID model.TicketID
	// Mode is the mode of the menu. Every menu needs one.
	Mode Mode
	// Query is the typed text that the menu starts with.
	Query string
	// Position is the position of the cursor among the matching rows when a
	// list opens. A position after the last row means the last row. 0 means
	// the first row. After a start on a later row the cursor follows that
	// row. A directory menu ignores the position.
	Position int
}

// Runner shows menus in fzf.
type Runner struct {
	config Config
}

// New returns a runner. It rejects a missing command, a missing interval,
// an empty separator and an argument that holds a brace. fzf would read a
// brace as the start of a field of the row.
func New(config Config) (*Runner, error) {
	if config.FieldSeparator == "" {
		return nil, fmt.Errorf("%w: empty", errBadSeparator)
	}
	for name, interval := range map[string]time.Duration{
		"check":       config.CheckInterval,
		"full reload": config.FullReloadInterval,
	} {
		if interval <= 0 {
			return nil, fmt.Errorf("%w: %s interval", model.ErrMissingInput, name)
		}
	}
	for name, command := range map[string][]string{
		"rows":        config.Commands.Rows,
		"preview":     config.Commands.Preview,
		"directories": config.Commands.Directories,
		"check":       config.Commands.Check,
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
// header lines show nothing. The keys close the menu. Other keys that
// close fzf make it fail. The footer shows the name of each key in bold
// and then its words. Run returns the choice of the user when fzf ends. fzf that fails
// is an error. So is a menu without a mode, a ticket list without a
// ticket and a menu of an unknown kind. A key that fzf cannot
// offer is an error.
func (r *Runner) Run(ctx context.Context, prompt string, header []string, keys []KeyHint, menu Menu) (Choice, error) {
	args, names, err := r.arguments(prompt, header, keys, menu)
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
	return r.parseOutput(output.String(), keys, names)
}

func (r *Runner) arguments(prompt string, header []string, keys []KeyHint, menu Menu) (args, names []string, err error) {
	names, footer, err := keyArguments(keys)
	if err != nil {
		return nil, nil, err
	}
	ticketArgument, err := ticketArguments(menu.TicketID)
	if err != nil {
		return nil, nil, err
	}
	if menu.Mode == "" {
		return nil, nil, fmt.Errorf("%w: mode of the menu", model.ErrMissingInput)
	}
	menuArguments := append([]string{string(menu.Mode)}, ticketArgument...)
	err = checkArguments(menuArguments)
	if err != nil {
		return nil, nil, err
	}
	var menuArgs []string
	switch menu.Kind {
	case MainList:
		menuArgs = r.listArguments(menuArguments, menu.Position)
	case TicketList:
		if len(ticketArgument) == 0 {
			return nil, nil, fmt.Errorf("%w: ticket of the ticket list", model.ErrMissingInput)
		}
		menuArgs = r.listArguments(menuArguments, menu.Position)
	case DirectoryMenu:
		menuArgs = r.directoryArguments(menuArguments)
	default:
		return nil, nil, fmt.Errorf("%w: %d", errBadMenu, menu.Kind)
	}
	expectedNames := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == keyNames[CtrlX].option })
	args = []string{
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
		"--query=" + menu.Query,
		"--print-query",
		"--expect=" + strings.Join(expectedNames, ","),
		"--footer=" + footer,
		"--footer-border=none",
	}
	if slices.Contains(names, keyNames[CtrlX].option) {
		args = append(args, reportPositionBind)
	}
	args = append(args, menuArgs...)
	if len(header) > 0 {
		args = append(args, "--header="+strings.Join(header, "\n")+headerEnd)
	}
	return args, names, nil
}

// listArguments returns the arguments of the main list and of a ticket
// list. The rows command gets the width and then the menu arguments. The
// rows keep their order. They follow the width of the terminal
// and refresh when the check reports a change and each full reload
// interval. Each row has a preview. A move of the cursor makes the cursor
// follow its row. A position above 1 moves the cursor there after the first
// rows are shown.
func (r *Runner) listArguments(menuArguments []string, position int) []string {
	commands := r.config.Commands
	rows := shellLine(commands.Rows) + " " + listWidthArgument + " " + shellLine(menuArguments)
	reload := "reload-sync:" + rows
	check := "out=$(" + shellLine(commands.Check) + `) && [ -z "$out" ] || printf %s ` + shellLine([]string{reload})
	args := []string{
		"--no-sort",
		"--id-nth=" + rowIDIndex,
		"--bind=load:unbind(load)+reload:" + rows,
		"--bind=resize:reload:" + rows,
		"--bind=every(" + seconds(r.config.CheckInterval) + "):bg-transform:" + check,
		"--bind=every(" + seconds(r.config.FullReloadInterval) + "):" + reload,
		"--preview=" + shellLine(commands.Preview) + " " + previewWidthArgument + " " + previewHeightArgument + " " + rowIDField,
	}
	if position > 1 {
		args = append(args, startPositionBind(position))
	}
	return append(args, cursorMoveBinds...)
}

// startPositionBind moves the cursor to the position once. fzf starts with
// an empty list, so the bind waits for the first rows.
func startPositionBind(position int) string {
	return fmt.Sprintf(`--bind=result-final:transform:[ "$FZF_TOTAL_COUNT" -eq 0 ] || echo "unbind(result-final)+pos(%d)+track-current"`, position)
}

// seconds returns the duration in seconds as fzf reads it.
func seconds(duration time.Duration) string {
	return strconv.FormatFloat(duration.Seconds(), 'f', -1, 64)
}

// directoryArguments returns the arguments of the directory menu. On
// start it runs the directories command with the menu arguments.
func (r *Runner) directoryArguments(menuArguments []string) []string {
	rows := append(slices.Clone(r.config.Commands.Directories), menuArguments...)
	return []string{"--bind=start:reload:" + shellLine(rows)}
}

// keyArguments returns the fzf names of the keys in their order and the
// footer for the keys.
func keyArguments(keys []KeyHint) (names []string, footer string, err error) {
	names = make([]string, 0, len(keys))
	var hints []string
	for _, hint := range keys {
		name, ok := keyNames[hint.Key]
		if !ok {
			return nil, "", fmt.Errorf("%w: %d", errUnknownKey, hint.Key)
		}
		names = append(names, name.option)
		if hint.Words != "" {
			hints = append(hints, keyNameStyle+name.shown+styleReset+" "+hint.Words)
		}
	}
	return names, strings.Join(hints, hintSeparator), nil
}

// parseOutput reads the output of fzf with "--print-query" and
// "--expect". The first line is the typed text. The second line is the
// expected key that closed fzf. The third line is the chosen row. It is
// missing when no row matches. After Ctrl-X the second line is empty and
// the position of the cursor stands before the chosen row. names are the
// fzf names of the keys in the same order. A key that is not one of the
// keys is an error.
func (r *Runner) parseOutput(output string, keys []KeyHint, names []string) (Choice, error) {
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	if len(lines) < 2 {
		return Choice{}, fmt.Errorf("%w: %q", errBadOutput, output)
	}
	query, name, rest := lines[0], lines[1], lines[2:]
	position := 0
	if name == "" && len(rest) > 0 {
		var err error
		position, err = strconv.Atoi(rest[0])
		if err != nil {
			return Choice{}, fmt.Errorf("%w: position: %w", errBadOutput, err)
		}
		name, rest = keyNames[CtrlX].option, rest[1:]
	}
	if len(rest) > 1 {
		return Choice{}, fmt.Errorf("%w: %q", errBadOutput, output)
	}
	index := slices.Index(names, name)
	if index < 0 {
		return Choice{}, fmt.Errorf("%w: key %q", errBadOutput, name)
	}
	choice := Choice{Query: query, Key: keys[index].Key, Position: position}
	if len(rest) == 1 {
		choice.RowID, _, _ = strings.Cut(rest[0], r.config.FieldSeparator)
	}
	return choice, nil
}

// ticketArguments returns the ticket as the last argument of a command.
// NoTicket gives no argument.
func ticketArguments(ticketID model.TicketID) ([]string, error) {
	if ticketID == model.NoTicket {
		return nil, nil
	}
	argument := []string{string(ticketID)}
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
