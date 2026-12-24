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
)

// lockedTmuxTimeout is the deadline of a refresh and of a start or a
// resume of an instance. Each holds the store lock while it calls tmux.
// A tmux server that does not answer then cannot block the changes of the
// other "mm" commands for longer. A healthy tmux answers in milliseconds.
const lockedTmuxTimeout = 10 * time.Second

const pluginDirName = "plugin"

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

// pickerSettings are the settings of the picker, of the start of an
// instance and of the watchers. The plugin directory of the launch config
// is empty. pluginVersionsDir holds one plugin directory per version.
type pickerSettings struct {
	dataDir           string
	homeDir           string
	pluginVersionsDir string
	launch            launch.Config
	prompts           []picker.SessionPrompt
	// watchers is nil if the config file has no section "watchers".
	watchers *watcherSettings
}

// readPickerSettings reads the settings. The config file must exist and
// be valid. The rows command needs its project masks and session
// prompts, but fzf hides the error text of that command. So a bad value
// stops the picker before its first menu. The data directory must be
// known. HOME must be absolute. programPath is the path of the running
// "mm".
func readPickerSettings(lookupEnv func(string) (string, bool), programPath string) (pickerSettings, error) {
	dataDir, err := readDataDir(lookupEnv)
	if err != nil {
		return pickerSettings{}, err
	}
	homeDir, err := readHomeDir(lookupEnv)
	if err != nil {
		return pickerSettings{}, err
	}
	settings, err := readConfig(lookupEnv)
	if err != nil {
		return pickerSettings{}, err
	}
	return pickerSettings{
		dataDir:           dataDir,
		homeDir:           homeDir,
		pluginVersionsDir: filepath.Join(dataDir, pluginDirName),
		launch: launch.Config{
			InstanceCommand: []string{instanceProgram, instanceArgument},
			BinaryPath:      programPath,
			JiraTokenPath:   settings.jira.TokenPath,
			JiraURL:         settings.jira.URL,
			JiraUser:        settings.jira.User,
		},
		prompts:  settings.sessionPrompts,
		watchers: settings.watchers,
	}, nil
}

func runPickerOpen(ctx context.Context, args []string) (err error) {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	programPath, settings, err := programAndSettings()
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
		err = server.Setup(ctx, programPath)
		if err != nil {
			return err
		}
	}
	modelStore, err := store.Open(ctx, settings.dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	p, err := newPicker(modelStore, settings, programPath, server)
	if err != nil {
		return err
	}
	return p.Open(ctx, time.Now)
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
	ticketID := model.NoTicket
	if len(args) == 3 {
		ticketID = model.TicketID(args[2])
	}
	return withList(ctx, func(list *picker.List) error {
		return list.WriteRows(ctx, os.Stdout, picker.Mode(args[1]), ticketID, width, time.Now())
	})
}

func runPickerDirectories(ctx context.Context, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("%w: want a mode and at most one ticket ID, got %q", errWrongArgumentCount, args)
	}
	ticketID := model.NoTicket
	if len(args) == 2 {
		ticketID = model.TicketID(args[1])
	}
	return withList(ctx, func(list *picker.List) error {
		return list.WriteDirectories(ctx, os.Stdout, picker.Mode(args[0]), ticketID)
	})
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
	return withList(ctx, func(list *picker.List) error {
		return list.WritePreview(ctx, os.Stdout, picker.RowID(args[2]), width, height, time.Now())
	})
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
	programPath, err := os.Executable()
	if err != nil {
		return "", pickerSettings{}, fmt.Errorf("path of %q: %w", programName, err)
	}
	settings, err := readPickerSettings(os.LookupEnv, programPath)
	return programPath, settings, err
}

// withList calls write with a list on the store of the user. It closes
// the store at the end.
func withList(ctx context.Context, write func(*picker.List) error) (err error) {
	dataDir, err := readDataDir(os.LookupEnv)
	if err != nil {
		return err
	}
	homeDir, err := readHomeDir(os.LookupEnv)
	if err != nil {
		return err
	}
	settings, err := readConfig(os.LookupEnv)
	if err != nil {
		return err
	}
	modelStore, err := store.Open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	server := tmux.New()
	refresher := deadlineRefresher{tracker: newTracker(modelStore, dataDir, server)}
	return write(picker.NewList(modelStore, refresher, server, fileDirectories{}, homeDir, settings.projectMasks, settings.sessionPrompts))
}

// fileDirectories looks at the directories of the file system.
type fileDirectories struct{}

func (fileDirectories) IsDir(path string) (bool, error) {
	return dirs.IsDir(path)
}

func (fileDirectories) Resolve(path string) (string, error) {
	resolvedDir, err := dirs.Resolve(path)
	if errors.Is(err, dirs.ErrNotDirectory) {
		return "", fmt.Errorf("%w: %q", picker.ErrNotDirectory, path)
	}
	return resolvedDir, err
}

func (fileDirectories) Walk(ctx context.Context, rootDir string, visit func(dir string) error) error {
	return dirs.Walk(ctx, rootDir, visit)
}

func newPicker(modelStore *store.Store, settings pickerSettings, programPath string, server *tmux.Server) (*picker.Picker, error) {
	launcher, err := newLauncher(modelStore, settings, server)
	if err != nil {
		return nil, err
	}
	runner, err := fzf.New(fzf.Config{
		Commands: fzf.Commands{
			Rows:        []string{programPath, "picker", "rows"},
			Preview:     []string{programPath, "picker", "preview"},
			Directories: []string{programPath, "picker", "directories"},
			Check:       []string{programPath, "bridge", "check"},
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
	return picker.New(settings.homeDir, picker.Parts{
		Store:          modelStore,
		Refresher:      deadlineRefresher{tracker: newTracker(modelStore, settings.dataDir, server)},
		Launcher:       deadlineLauncher{launcher: launcher, maxLive: launch.NoLimit},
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
	choice, err := c.runner.Run(ctx, prompt, header, fzfKeys, fzf.Menu{Kind: kind, TicketID: menu.TicketID, Mode: fzf.Mode(menu.Mode), Query: menu.Query, Position: menu.Position})
	if err != nil {
		return picker.Choice{}, err
	}
	key, err := pickerKey(choice.Key)
	if err != nil {
		return picker.Choice{}, err
	}
	return picker.Choice{Key: key, Query: choice.Query, Row: picker.RowID(choice.RowID), Position: choice.Position}, nil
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
	{picker: picker.KeyCtrlX, fzf: fzf.CtrlX},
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
	// maxLive limits only the starts of pending sessions.
	maxLive int
}

func (l deadlineLauncher) Start(ctx context.Context, workDir string, ticketID model.TicketID, prompt string, now time.Time) (model.InstanceID, error) {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return l.launcher.Start(ctx, workDir, ticketID, prompt, now)
}

func (l deadlineLauncher) Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return l.launcher.Resume(ctx, sessionID, now)
}

func (l deadlineLauncher) StartPending(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return l.launcher.StartPending(ctx, sessionID, l.maxLive, now)
}
