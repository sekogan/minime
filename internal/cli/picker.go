package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/sekogan/minime/internal/dirs"
	"github.com/sekogan/minime/internal/fzf"
	"github.com/sekogan/minime/internal/jira"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/picker"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/track"
	"github.com/sekogan/minime/plugin"
)

// lockedTmuxTimeout is the deadline of a refresh and of a start or a
// resume of an instance. Each holds the store lock while it calls tmux.
// A tmux server that does not answer then cannot block the other "mm"
// commands for longer. A healthy tmux answers in milliseconds.
const lockedTmuxTimeout = 10 * time.Second

const pluginDirectory = "plugin"

// The intervals of the refresh of an open list. A check is cheap. A full
// reload brings the age of a row and the title of a pane up to date.
const (
	listCheckInterval      = time.Second
	listFullReloadInterval = 10 * time.Second
)

// The command that starts the container of an instance with Claude Code
// in it. The search path of the tmux server finds the program.
const (
	instanceProgram  = "curb"
	instanceArgument = "claude"
)

var (
	errNoTmuxServer = errors.New("the tmux server of this terminal does not answer")
	errUnknownKey   = errors.New("unknown key")
	errUnknownMenu  = errors.New("unknown kind of menu")
	errBadWidth     = errors.New("bad width")
	errBadHeight    = errors.New("bad height")
)

// pickerSettings are the settings of the picker and of the start of an
// instance. The plugin directory of the launch config is empty. The
// plugin root holds one plugin directory per version.
type pickerSettings struct {
	dataDirectory string
	homeDirectory string
	pluginRoot    string
	launch        launch.Config
	prompts       []picker.SessionPrompt
}

// readPickerSettings reads the settings. The "MINIME_JIRA_*" variables
// are required. The project masks and the session prompts must be valid.
// The rows command needs them, but fzf hides the error text of that
// command. So a bad value stops the picker before its first menu. The
// data directory must be known. HOME must be absolute. The program is
// the path of the running "mm".
func readPickerSettings(lookup func(string) (string, bool), environ func() []string, program string) (pickerSettings, error) {
	data, err := readDataDirectory(lookup)
	if err != nil {
		return pickerSettings{}, err
	}
	home, err := readHomeDirectory(lookup)
	if err != nil {
		return pickerSettings{}, err
	}
	_, err = readProjectMasks(lookup)
	if err != nil {
		return pickerSettings{}, err
	}
	prompts, err := readSessionPrompts(environ)
	if err != nil {
		return pickerSettings{}, err
	}
	values := map[string]string{}
	for _, name := range []string{
		jiraURLVariable,
		jiraUserVariable,
		jiraTokenPathVariable,
	} {
		value, err := requiredVariable(lookup, name)
		if err != nil {
			return pickerSettings{}, err
		}
		values[name] = value
	}
	return pickerSettings{
		dataDirectory: data,
		homeDirectory: home,
		pluginRoot:    filepath.Join(data, pluginDirectory),
		launch: launch.Config{
			InstanceCommand: []string{instanceProgram, instanceArgument},
			BinaryPath:      program,
			JiraTokenPath:   values[jiraTokenPathVariable],
			JiraURL:         values[jiraURLVariable],
			JiraUser:        values[jiraUserVariable],
		},
		prompts: prompts,
	}, nil
}

func runPickerOpen(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	program, settings, err := programAndSettings()
	if err != nil {
		return err
	}
	server := tmux.New()
	isRunning, err := server.IsRunning(ctx)
	if err != nil {
		return err
	}
	shouldSetup, err := shouldSetupTmux(server.IsInsideTmux(), isRunning)
	if err != nil {
		return err
	}
	if shouldSetup {
		err = server.Setup(ctx, program)
		if err != nil {
			return err
		}
	}
	menu, err := newPicker(settings, program, server)
	if err != nil {
		return err
	}
	return menu.Open(ctx, time.Now)
}

// shouldSetupTmux decides whether the picker sets up tmux before it
// opens. Inside tmux the server of the terminal must answer. Outside
// tmux the default server may be missing. Then no instance lives, and
// the first start of an instance creates the server.
func shouldSetupTmux(isInsideTmux, isRunning bool) (bool, error) {
	if isInsideTmux && !isRunning {
		return false, errNoTmuxServer
	}
	return isRunning, nil
}

func runPickerRows(ctx context.Context, args []string) error {
	if len(args) < 2 || len(args) > 3 {
		return fmt.Errorf("%w: want a width, a mode and at most one ticket ID, got %q", errWrongArgumentCount, args)
	}
	width, err := parseWidth(args[0])
	if err != nil {
		return err
	}
	ticket := model.NoTicket
	if len(args) == 3 {
		ticket = model.TicketID(args[2])
	}
	list, err := newList()
	if err != nil {
		return err
	}
	return list.Rows(ctx, os.Stdout, picker.Mode(args[1]), ticket, width, time.Now())
}

func runPickerDirectories(ctx context.Context, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("%w: want a mode and at most one ticket ID, got %q", errWrongArgumentCount, args)
	}
	ticket := model.NoTicket
	if len(args) == 2 {
		ticket = model.TicketID(args[1])
	}
	list, err := newList()
	if err != nil {
		return err
	}
	return list.Directories(ctx, os.Stdout, picker.Mode(args[0]), ticket)
}

func runPickerPreview(ctx context.Context, args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("%w: want a width, a height and one row ID, got %q", errWrongArgumentCount, args)
	}
	width, err := parseWidth(args[0])
	if err != nil {
		return err
	}
	height, err := parseHeight(args[1])
	if err != nil {
		return err
	}
	list, err := newList()
	if err != nil {
		return err
	}
	return list.Preview(ctx, os.Stdout, picker.RowID(args[2]), width, height, time.Now())
}

// parseHeight reads a height in lines. It must be a positive decimal
// number.
func parseHeight(text string) (int, error) {
	height, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("%w %q: %w", errBadHeight, text, err)
	}
	if height < 1 {
		return 0, fmt.Errorf("%w %q: not positive", errBadHeight, text)
	}
	return height, nil
}

// parseWidth reads a width in terminal cells. It must be a decimal
// number.
func parseWidth(text string) (int, error) {
	width, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("%w %q: %w", errBadWidth, text, err)
	}
	return width, nil
}

func programAndSettings() (string, pickerSettings, error) {
	program, err := os.Executable()
	if err != nil {
		return "", pickerSettings{}, fmt.Errorf("path of %q: %w", programName, err)
	}
	settings, err := readPickerSettings(os.LookupEnv, os.Environ, program)
	return program, settings, err
}

func newList() (*picker.List, error) {
	dataDirectory, err := readDataDirectory(os.LookupEnv)
	if err != nil {
		return nil, err
	}
	modelStore, err := store.New(dataDirectory)
	if err != nil {
		return nil, err
	}
	home, err := readHomeDirectory(os.LookupEnv)
	if err != nil {
		return nil, err
	}
	masks, err := readProjectMasks(os.LookupEnv)
	if err != nil {
		return nil, err
	}
	prompts, err := readSessionPrompts(os.Environ)
	if err != nil {
		return nil, err
	}
	server := tmux.New()
	tracker, err := newTracker(dataDirectory, server)
	if err != nil {
		return nil, err
	}
	return picker.NewList(modelStore, deadlineRefresher{tracker: tracker}, server, fileDirectories{}, home, masks, prompts), nil
}

// fileDirectories looks at the directories of the file system.
type fileDirectories struct{}

func (fileDirectories) IsDirectory(path string) (bool, error) {
	return dirs.IsDirectory(path)
}

func (fileDirectories) Resolve(path string) (string, error) {
	resolved, err := dirs.Resolve(path)
	if errors.Is(err, dirs.ErrNotDirectory) {
		return "", fmt.Errorf("%w: %q", picker.ErrNotDirectory, path)
	}
	return resolved, err
}

func (fileDirectories) Walk(ctx context.Context, root string, visit func(path string) error) error {
	return dirs.Walk(ctx, root, visit)
}

func newPicker(settings pickerSettings, program string, server *tmux.Server) (*picker.Picker, error) {
	modelStore, err := store.New(settings.dataDirectory)
	if err != nil {
		return nil, err
	}
	launchConfig := settings.launch
	launchConfig.PluginDir, err = plugin.Install(settings.pluginRoot)
	if err != nil {
		return nil, err
	}
	launcher, err := newLauncher(settings.dataDirectory, launchConfig, server)
	if err != nil {
		return nil, err
	}
	tracker, err := newTracker(settings.dataDirectory, server)
	if err != nil {
		return nil, err
	}
	runner, err := fzf.New(fzf.Config{
		Commands: fzf.Commands{
			Rows:        []string{program, "picker", "rows"},
			Preview:     []string{program, "picker", "preview"},
			Directories: []string{program, "picker", "directories"},
			Check:       []string{program, "bridge", "check"},
		},
		FieldSeparator:     picker.FieldSeparator,
		CheckInterval:      listCheckInterval,
		FullReloadInterval: listFullReloadInterval,
	})
	if err != nil {
		return nil, err
	}
	tickets, err := jira.New(jira.Config{
		URL:       settings.launch.JiraURL,
		User:      settings.launch.JiraUser,
		TokenPath: settings.launch.JiraTokenPath,
	})
	if err != nil {
		return nil, err
	}
	return picker.New(settings.homeDirectory, picker.Parts{
		Store:          modelStore,
		Refresher:      deadlineRefresher{tracker: tracker},
		Launcher:       deadlineLauncher{launcher: launcher},
		Tickets:        tickets,
		Screen:         server,
		Directories:    fileDirectories{},
		Chooser:        fzfChooser{runner: runner},
		SessionPrompts: settings.prompts,
	})
}

// fzfChooser shows the menus of the picker in fzf.
type fzfChooser struct {
	runner *fzf.Runner
}

func (c fzfChooser) Run(ctx context.Context, prompt string, header []string, keys []picker.KeyHint, menu picker.Menu) (picker.Choice, error) {
	kind, err := fzfMenuKind(menu.Kind)
	if err != nil {
		return picker.Choice{}, err
	}
	fzfKeys := make([]fzf.KeyHint, 0, len(keys))
	for _, hint := range keys {
		key, err := fzfKey(hint.Key)
		if err != nil {
			return picker.Choice{}, err
		}
		fzfKeys = append(fzfKeys, fzf.KeyHint{Key: key, Words: hint.Words})
	}
	choice, err := c.runner.Run(ctx, prompt, header, fzfKeys, fzf.Menu{Kind: kind, Ticket: menu.Ticket, Mode: fzf.Mode(menu.Mode), Query: menu.Query})
	if err != nil {
		return picker.Choice{}, err
	}
	key, err := pickerKey(choice.Key)
	if err != nil {
		return picker.Choice{}, err
	}
	return picker.Choice{Key: key, Query: choice.Query, Row: picker.RowID(choice.RowID)}, nil
}

// keyPairs pairs each key of the picker with its key of fzf.
var keyPairs = []struct {
	picker picker.Key
	fzf    fzf.Key
}{
	{picker: picker.KeyEnter, fzf: fzf.Enter},
	{picker: picker.KeyEsc, fzf: fzf.Esc},
	{picker: picker.KeyCtrlC, fzf: fzf.Interrupt},
	{picker: picker.KeyTab, fzf: fzf.Tab},
}

func fzfKey(key picker.Key) (fzf.Key, error) {
	for _, pair := range keyPairs {
		if pair.picker == key {
			return pair.fzf, nil
		}
	}
	return 0, fmt.Errorf("%w %d of the picker", errUnknownKey, key)
}

func pickerKey(key fzf.Key) (picker.Key, error) {
	for _, pair := range keyPairs {
		if pair.fzf == key {
			return pair.picker, nil
		}
	}
	return 0, fmt.Errorf("%w %d from fzf", errUnknownKey, key)
}

func fzfMenuKind(kind picker.MenuKind) (fzf.MenuKind, error) {
	switch kind {
	case picker.MainList:
		return fzf.MainList, nil
	case picker.TicketList:
		return fzf.TicketList, nil
	case picker.DirectoryMenu:
		return fzf.DirectoryMenu, nil
	}
	return 0, fmt.Errorf("%w %d", errUnknownMenu, kind)
}

// deadlineRefresher gives each refresh the deadline lockedTmuxTimeout.
type deadlineRefresher struct {
	tracker *track.Tracker
}

func (r deadlineRefresher) Refresh(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return r.tracker.Refresh(ctx, now)
}

// deadlineLauncher gives each start and resume the deadline
// lockedTmuxTimeout.
type deadlineLauncher struct {
	launcher *launch.Launcher
}

func (l deadlineLauncher) Start(ctx context.Context, workDir string, ticket model.TicketID, prompt string, now time.Time) (model.InstanceID, error) {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return l.launcher.Start(ctx, workDir, ticket, prompt, now)
}

func (l deadlineLauncher) Resume(ctx context.Context, session model.SessionID, now time.Time) (model.InstanceID, error) {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return l.launcher.Resume(ctx, session, now)
}
