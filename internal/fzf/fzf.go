// Package fzf shows menus in fzf. It runs the "fzf" program.
//
// Each row is a hidden row ID, the field separator and the text that the
// user sees. The first row names the columns. fzf never offers it as a
// choice.
//
// The caller gives a list its rows while the list is open. After new rows
// the typed text stays. The cursor stays at its place until the user moves
// it. From then on it stays on the row with the same row ID. Typed text that
// hides this row ends that. The directory menu loads its rows itself and has
// no preview.
//
// Enter and Alt-Enter in a list wait until fzf has searched all rows for the
// typed text. So do Ctrl-X, Alt-P, Alt-N and Alt-T. A paste right before the
// key counts too.
// Before the first rows they wait for these rows. Esc and Ctrl-C end the wait.
// The directory menu does not wait, because its rows can take long to load.
//
// An alert menu shows rows to read. It has no search line, and no key acts on a
// row. So its keys do not wait either.
//
// Run does not act on a choice. It returns the choice after fzf has ended. So
// the terminal is free again.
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
	"sync"
	"syscall"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	fzfProgram = "fzf"
	shell      = "sh -c"
	// noMatchStatus is the exit status of fzf after a key that closes it
	// while no row matches the typed text.
	noMatchStatus = 1
	// cancelWaitDelay is the time that fzf gets to restore the terminal.
	cancelWaitDelay = time.Second
	// rowIDIndex is the index of the row ID among the fields of a row.
	rowIDIndex = "1"
	rowIDField = "{" + rowIDIndex + "}"
	// visibleFields are the fields of the row that the user sees.
	visibleFields = "2.."
	// ellipsis ends a row that fzf cuts to the width of the list.
	ellipsis = "…"
	// hintSeparator stands between two hints of the footer.
	hintSeparator = "   "
	// keyNameStyle makes the name of a key in the footer bold.
	keyNameStyle = "\x1b[1m"
	styleReset   = "\x1b[0m"
	// alertColor is the color of the frame of an alert menu and of its bar.
	alertColor = "160"
	// alertBarStyle is bold white text on alertColor.
	alertBarStyle = "\x1b[1;38;5;231;48;5;" + alertColor + "m"
	// alertBarMargin is the number of cells inside the frame that the bar of an
	// alert menu leaves free.
	alertBarMargin = 8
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
	errBadSeparator       = errors.New("bad field separator")
	errBadOutput          = errors.New("unexpected output of fzf")
	errBadMenu            = errors.New("unknown kind of menu")
	errUnknownKey         = errors.New("key that fzf cannot offer")
	errLongSocketPath     = errors.New("the path of the socket is too long. Set TMPDIR to a shorter directory")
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

// noInputArguments are the arguments of a menu without a search line. They turn
// off the keys and the mouse events that end or suspend fzf by themselves.
var noInputArguments = []string{
	"--no-input",
	"--bind=double-click:ignore,ctrl-d:ignore,ctrl-g:ignore,ctrl-q:ignore,ctrl-z:ignore",
}

// waitingKeys are the keys that act on a row of a list or that report the
// position of the cursor.
var waitingKeys = []Key{Enter, AltEnter, CtrlX, AltP, AltN, AltT}

// shellEscaper escapes text for a place between single quotes. fzf replaces a
// placeholder such as "{q}" also inside quotes. An empty pair of quotes
// after each opening brace prevents this. The shell drops the pair.
var shellEscaper = strings.NewReplacer("'", `'\''`, "{", "{''")

// keyNames are the names of the keys. option is the name in the options
// and the output of fzf. shown is the name that the footer shows.
var keyNames = map[Key]struct{ option, shown string }{
	Enter:     {option: "enter", shown: "Enter"},
	AltEnter:  {option: "alt-enter", shown: "Alt-Enter"},
	Esc:       {option: "esc", shown: "Esc"},
	Interrupt: {option: "ctrl-c", shown: "Ctrl-C"},
	Tab:       {option: "tab", shown: "Tab"},
	CtrlX:     {option: "ctrl-x", shown: "Ctrl-X"},
	AltP:      {option: "alt-p", shown: "Alt-P"},
	AltN:      {option: "alt-n", shown: "Alt-N"},
	AltT:      {option: "alt-t", shown: "Alt-T"},
}

// Commands are the command lines that fzf runs. Each is a program and
// its first arguments.
type Commands struct {
	// Preview prints the preview of a row. The adapter appends the
	// PreviewArguments of the menu. Then it appends the width of the preview
	// text in cells, the height of the preview in lines and the row ID. Both
	// sizes are decimal numbers. The height is positive. fzf shows the preview
	// from its first line.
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
	// FieldSeparator ends the row ID at the start of each row. The row
	// ID never holds it.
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
	// Tab ends the menu with the typed text.
	Tab
	// CtrlX ends the menu with the typed text and the chosen row.
	CtrlX
	// AltEnter ends the menu with the typed text and the chosen row.
	AltEnter
	// AltP ends the menu with the typed text and the chosen row.
	AltP
	// AltN ends the menu with the typed text and the chosen row.
	AltN
	// AltT ends the menu with the typed text and the chosen row.
	AltT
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
	// The first one has the position 1. Enter and AltEnter in a list set
	// it. So do CtrlX, AltP, AltN and AltT. No other key does. It is 0 when no row
	// matches the typed text.
	Position int
}

// MenuKind is the kind of a menu.
type MenuKind int

const (
	// ListMenu shows the rows that the caller gives it and their previews.
	ListMenu MenuKind = iota + 1
	// DirectoryMenu asks for the directory of a new session. It has no
	// preview. It shows the directories of its mode. The best match of the
	// typed text comes first.
	DirectoryMenu
	// AlertMenu shows the rows that the caller gives it and their previews below
	// them. It has a red frame. Each header line is a red bar, a little narrower
	// than the frame. There is no search line, so typed text does nothing.
	AlertMenu
	// NoticeMenu shows only its header lines. It has no rows, no preview and no
	// search line, so typed text does nothing.
	NoticeMenu
)

// Mode selects the rows of a directory menu. It is the mode argument of the
// directories command. The adapter passes it on as it is.
type Mode string

// Menu describes the menu that fzf shows.
type Menu struct {
	Kind MenuKind
	// TicketID names the ticket of a directory menu. It can be empty. The other
	// menus ignore it.
	TicketID model.TicketID
	// Mode is the mode of a directory menu, which needs one. The other menus
	// ignore it.
	Mode Mode
	// Query is the typed text that the menu starts with. It must be empty for an
	// alert menu and for a notice.
	Query string
	// Position is the position of the cursor among the matching rows when a
	// list opens. A position after the last row means the last row. 0 means
	// the first row. After a start on a later row the cursor follows that
	// row. Text that the user types before the rows are there cancels the
	// position. The other menus ignore the position.
	Position int
	// RowID names the row that the cursor starts on in place of Position. The
	// cursor then follows that row. Position counts if RowID is empty or if the
	// row does not match. The other menus ignore it.
	RowID string
	// PreviewArguments are more arguments of the preview command. The list can
	// be empty. A directory menu and a notice ignore them.
	PreviewArguments []string
}

// Runner shows menus in fzf.
type Runner struct {
	config Config
}

// New returns a runner. Every value of the config is required.
func New(config Config) (*Runner, error) {
	if config.FieldSeparator == "" {
		return nil, fmt.Errorf("%w: empty", errBadSeparator)
	}
	for name, command := range map[string][]string{
		"preview":     config.Commands.Preview,
		"directories": config.Commands.Directories,
	} {
		if len(command) == 0 || command[0] == "" {
			return nil, fmt.Errorf("%w: %s command", model.ErrMissingInput, name)
		}
	}
	return &Runner{config: config}, nil
}

// Run shows the menu and returns the choice of the user when fzf ends. The
// prompt and the header lines show as they are. An empty last header line
// shows as a blank line. The hint shows only while the search line is empty.
// The keys close the menu. Any other key that closes fzf makes Run fail. A key
// that fzf cannot offer is an error.
//
// A list and an alert menu open without rows. Run calls update in a goroutine of
// its own to fill them. The context of update ends when the menu closes. Run
// returns after update returned. A directory menu and a notice ignore update.
func (r *Runner) Run(ctx context.Context, prompt, hint string, header []string, keys []KeyHint, menu Menu, update func(ctx context.Context, list *List)) (Choice, error) {
	args, names, err := r.arguments(prompt, hint, header, keys, menu)
	if err != nil {
		return Choice{}, err
	}
	command := exec.CommandContext(ctx, fzfProgram, args...)
	if menu.Kind == ListMenu || menu.Kind == AlertMenu {
		list, err := newList(r.config.FieldSeparator)
		if err != nil {
			return Choice{}, fmt.Errorf("directory for the updates of the list: %w", err)
		}
		defer func() { _ = list.close() }()
		command.Args = append(command.Args, "--listen="+list.socketPath())
		list.firstRows, err = command.StdinPipe()
		if err != nil {
			return Choice{}, err
		}
		var updates sync.WaitGroup
		defer updates.Wait()
		updateCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		updates.Go(func() { update(updateCtx, list) })
	} else {
		command.Stdin = strings.NewReader("")
	}
	command.Env = append(os.Environ(), noAPIKey)
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	command.WaitDelay = cancelWaitDelay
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

func (r *Runner) arguments(prompt, hint string, header []string, keys []KeyHint, menu Menu) (args, names []string, err error) {
	names, footer, err := keyArguments(keys)
	if err != nil {
		return nil, nil, err
	}
	var menuArgs []string
	switch menu.Kind {
	case ListMenu:
		menuArgs = r.listArguments(menu)
	case DirectoryMenu:
		menuArgs, err = r.directoryArguments(menu)
		if err != nil {
			return nil, nil, err
		}
	case AlertMenu:
		menuArgs = r.alertArguments(menu, header)
		header = nil
	case NoticeMenu:
		menuArgs = noInputArguments
	default:
		return nil, nil, fmt.Errorf("%w: %d", errBadMenu, menu.Kind)
	}
	var expectedNames []string
	for i, hint := range keys {
		if menu.Kind == ListMenu && slices.Contains(waitingKeys, hint.Key) {
			menuArgs = append(menuArgs, waitingAcceptBind(names[i]))
			continue
		}
		expectedNames = append(expectedNames, names[i])
	}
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
		"--ghost=" + hint,
		"--print-query",
		"--expect=" + strings.Join(expectedNames, ","),
		"--footer=" + footer,
		"--footer-border=none",
	}
	args = append(args, menuArgs...)
	if len(header) > 0 {
		args = append(args, "--header="+headerText(header))
	}
	return args, names, nil
}

func headerText(lines []string) string {
	return strings.Join(lines, "\n") + headerEnd
}

func (r *Runner) listArguments(menu Menu) []string {
	args := append(r.rowArguments(menu), "--id-nth="+rowIDIndex, "--bind=resize:refresh-preview")
	if menu.Position > 1 || menu.RowID != "" {
		args = append(args, startPositionBind(menu.Position, menu.RowID, menu.Query))
	}
	return append(args, cursorMoveBinds...)
}

// rowArguments are the arguments of each menu that gets its rows from the caller.
func (r *Runner) rowArguments(menu Menu) []string {
	previewCommand := slices.Concat(r.config.Commands.Preview, menu.PreviewArguments)
	return []string{
		"--no-sort",
		"--no-hscroll",
		"--ellipsis=" + ellipsis,
		"--preview=" + shellLine(previewCommand) + " " + previewWidthArgument + " " + previewHeightArgument + " " + rowIDField,
	}
}

func (r *Runner) alertArguments(menu Menu, header []string) []string {
	args := append(slices.Concat(r.rowArguments(menu), noInputArguments),
		"--header-lines-border=none",
		"--border=rounded",
		"--preview-window=down,40%,border-top,wrap-word,noinfo",
		"--color=border:"+alertColor+",preview-border:"+alertColor+",scrollbar:"+alertColor+",preview-scrollbar:"+alertColor+",pointer:"+alertColor,
	)
	if len(header) == 0 {
		return append(args, "--bind=resize:refresh-preview")
	}
	showBar := "transform-header:" + alertBarCommand(header)
	return append(args, "--bind=start:"+showBar, "--bind=resize:refresh-preview+"+showBar)
}

// alertBarCommand returns a shell command that prints each line as a bar. Only a
// shell that fzf starts can run it.
func alertBarCommand(lines []string) string {
	padded := make([]string, 0, len(lines))
	for _, line := range lines {
		padded = append(padded, " "+line)
	}
	return fmt.Sprintf(`printf '%s%%-'"$((FZF_COLUMNS - %d))"'s%s\n' %s`, alertBarStyle, alertBarMargin, styleReset, shellLine(padded))
}

// startPositionBind moves the cursor to the row once, after fzf has loaded
// the first rows. If the row does not match, the cursor goes to the position.
// Both belong to the query. After typed text the cursor stays on the first row.
func startPositionBind(position int, rowID, query string) string {
	// fzf replaces "{*f1}" by the path of a file with the row IDs of all
	// matching rows.
	return fmt.Sprintf(`--bind=result-final:unbind(result-final)+transform:if [ "$FZF_QUERY" = %s ]; then found=$(grep -nxFe %s "{*f%s}" | cut -d: -f1); echo "pos(${found:-%d})+track-current"; fi`,
		shellLine([]string{query}), shellLine([]string{rowID}), rowIDIndex, position)
}

// waitingAcceptBind makes the key end fzf like an expected key after the
// search. It also prints the position of the cursor. "--expect" can do
// neither. An expected key ignores its bind.
//
// After a wait fzf runs these actions before those of "result-final". So the
// bind triggers them itself.
//
// An earlier search can end the first wait. So the bind searches once more.
func waitingAcceptBind(name string) string {
	return fmt.Sprintf(`--bind=%s:wait+enable-search+wait+trigger(result-final)+transform:echo "print(%s)+print($FZF_POS)+accept"`, name, name)
}

func (r *Runner) directoryArguments(menu Menu) ([]string, error) {
	if menu.Mode == "" {
		return nil, fmt.Errorf("%w: mode of the menu", model.ErrMissingInput)
	}
	rows := append(slices.Clone(r.config.Commands.Directories), string(menu.Mode))
	if menu.TicketID != model.NoTicket {
		rows = append(rows, string(menu.TicketID))
	}
	return []string{"--bind=start:reload:" + shellLine(rows)}, nil
}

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

// parseOutput reads the output of fzf with "--print-query" and "--expect".
// The first line is the typed text. The second line is the expected key
// that closed fzf. The third line is the chosen row. It is missing when no
// row matches. After a key with a bind the second line is empty. The name of
// the key and the position of the cursor then stand before the chosen row.
// names are the fzf names of the keys in the same order.
func (r *Runner) parseOutput(output string, keys []KeyHint, names []string) (Choice, error) {
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	if len(lines) < 2 {
		return Choice{}, fmt.Errorf("%w: %q", errBadOutput, output)
	}
	query, name, rest := lines[0], lines[1], lines[2:]
	position := 0
	if name == "" && len(rest) > 1 {
		var err error
		position, err = strconv.Atoi(rest[1])
		if err != nil {
			return Choice{}, fmt.Errorf("%w: position: %w", errBadOutput, err)
		}
		name, rest = rest[0], rest[2:]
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

// shellLine returns the command as one line for "sh". fzf finds no
// placeholder in it.
func shellLine(command []string) string {
	quoted := make([]string, 0, len(command))
	for _, argument := range command {
		quoted = append(quoted, "'"+shellEscaper.Replace(argument)+"'")
	}
	return strings.Join(quoted, " ")
}
