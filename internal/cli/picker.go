package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/sekogan/minime/internal/dirs"
	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/fzf"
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
// The setup of a new tmux server has the same deadline, but it holds no
// lock.
const lockedTmuxTimeout = 10 * time.Second

const pluginDirName = "plugin"

// showRemovedSessionsFlag is the first argument of "mm picker preview" if the
// lists of the picker show the removed sessions.
const showRemovedSessionsFlag = "--show-removed-sessions"

var (
	errUnknownKey  = errors.New("unknown key")
	errUnknownMenu = errors.New("unknown kind of menu")
	errBadWidth    = errors.New("bad width")
	errBadHeight   = errors.New("bad height")
)

// pickerSettings are the settings of the picker, of the start of an
// instance and of the background watcher. The plugin directory of the launch
// config is empty. pluginVersionsDir holds one plugin directory per version.
type pickerSettings struct {
	dataDir               string
	homeDir               string
	pluginVersionsDir     string
	launch                launch.Config
	tmuxServer            tmux.ServerName
	isBackgroundWatcherOn bool
	configModTime         time.Time
	projectMasks          []picker.ProjectMask
	sessionCommands       []picker.SessionCommand
	allowedDirs           []string
	startLimits           model.StartLimits
	maxPending            int
	retention             model.RetentionPeriods
}

// readPickerSettings also checks the project masks and the session
// commands. The preview command needs them, but fzf hides the error text of
// that command. So a bad value stops the picker before its first menu.
// programPath is the path of the running "mm".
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
		dataDir:               dataDir,
		homeDir:               homeDir,
		pluginVersionsDir:     pluginVersionsDir(dataDir),
		launch:                newLaunchConfig(programPath, homeDir, settings.startCommand),
		tmuxServer:            settings.tmuxServer,
		isBackgroundWatcherOn: settings.isBackgroundWatcherOn,
		configModTime:         settings.modTime,
		projectMasks:          settings.projectMasks,
		sessionCommands:       settings.sessionCommands,
		allowedDirs:           settings.allowedDirs,
		startLimits:           settings.startLimits,
		maxPending:            settings.maxPending,
		retention:             settings.retention,
	}, nil
}

func pluginVersionsDir(dataDir string) string {
	return filepath.Join(dataDir, pluginDirName)
}

// newLaunchConfig returns a config without a plugin directory. programPath is
// the path of the running "mm".
func newLaunchConfig(programPath, homeDir string, startCommand launch.StartCommand) launch.Config {
	return launch.Config{
		StartCommand: startCommand,
		BinaryPath:   programPath,
		HomeDir:      homeDir,
	}
}

func runPickerOpen(ctx context.Context, args []string) (err error) {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM)
	defer cancel()
	programPath, settings, err := programAndSettings()
	if err != nil {
		return err
	}
	server := tmux.New(settings.tmuxServer)
	err = server.CheckTerminal(ctx)
	if err != nil {
		return err
	}
	setup, err := newSetupConfig(programPath, settings.isBackgroundWatcherOn, settings.configModTime)
	if err != nil {
		return err
	}
	err = server.SetupUnlessDone(ctx, setup)
	if err != nil {
		return err
	}
	modelStore, err := store.Open(ctx, settings.dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, modelStore.Close()) }()
	p, err := newPicker(modelStore, settings, setup, server)
	if err != nil {
		return err
	}
	return p.Open(ctx, time.Now, time.After)
}

func runPickerDirectories(ctx context.Context, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("%w: expected a mode and at most one ticket ID, got %q", errWrongArgumentCount, args)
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
	areRemovedSessionsShown := len(args) > 0 && args[0] == showRemovedSessionsFlag
	if areRemovedSessionsShown {
		args = args[1:]
	}
	if len(args) != 3 {
		return fmt.Errorf("%w: expected a width, a height and one row ID, got %q", errWrongArgumentCount, args)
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
		return list.WritePreview(ctx, os.Stdout, picker.RowID(args[2]), width, height, areRemovedSessionsShown, time.Now())
	})
}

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
	return write(picker.NewList(modelStore, tmux.New(settings.tmuxServer), fileDirectories{}, homeDir, settings.projectMasks, settings.sessionCommands))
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

func newPicker(modelStore *store.Store, settings pickerSettings, setup tmux.SetupConfig, server *tmux.Server) (*picker.Picker, error) {
	launcher, err := newLauncher(modelStore, settings, server)
	if err != nil {
		return nil, err
	}
	chooser, err := newFzfChooser(setup.ProgramPath)
	if err != nil {
		return nil, err
	}
	return picker.New(settings.homeDir, picker.Parts{
		Store:     modelStore,
		Refresher: newRefresher(modelStore, settings, server, refusingNavigator{err: track.ErrPickerOpen}, errorlog.New(modelStore, statusLine{server: server})),
		Launcher: setupLauncher{
			deadlineLauncher: deadlineLauncher{launcher: launcher},
			server:           server,
			setup:            setup,
			logPath:          filepath.Join(settings.dataDir, loopLogFileName),
			timeout:          lockedTmuxTimeout,
		},
		Screen:                server,
		Directories:           fileDirectories{},
		Chooser:               chooser,
		ProjectMasks:          settings.projectMasks,
		SessionCommands:       settings.sessionCommands,
		StartRate:             settings.startLimits.Rate,
		IsBackgroundWatcherOn: settings.isBackgroundWatcherOn,
	})
}

// fzfChooser shows the menus of the package picker in fzf.
type fzfChooser struct {
	runner *fzf.Runner
}

// newFzfChooser takes the path of the running "mm".
func newFzfChooser(programPath string) (fzfChooser, error) {
	runner, err := fzf.New(fzf.Config{
		Commands: fzf.Commands{
			Preview:     []string{programPath, "picker", "preview"},
			Directories: []string{programPath, "picker", "directories"},
		},
		FieldSeparator: picker.FieldSeparator,
	})
	return fzfChooser{runner: runner}, err
}

func (c fzfChooser) Run(ctx context.Context, prompt, hint string, header []string, keys []picker.KeyHint, menu picker.Menu, update func(context.Context, picker.OpenList)) (picker.Choice, error) {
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
	fzfMenu := fzf.Menu{Kind: kind, TicketID: menu.TicketID, Mode: fzf.Mode(menu.Mode), Query: menu.Query, Position: menu.Position, RowID: string(menu.Row)}
	if menu.ShownRemoved.Sessions {
		fzfMenu.PreviewArguments = []string{showRemovedSessionsFlag}
	}
	choice, err := c.runner.Run(ctx, prompt, hint, header, fzfKeys, fzfMenu, func(ctx context.Context, list *fzf.List) {
		update(ctx, openList{List: list})
	})
	if err != nil {
		return picker.Choice{}, err
	}
	key, err := pickerKey(choice.Key)
	if err != nil {
		return picker.Choice{}, err
	}
	return picker.Choice{Key: key, Query: choice.Query, Row: picker.RowID(choice.RowID), Position: choice.Position}, nil
}

type openList struct {
	*fzf.List
}

func (l openList) CurrentRow(ctx context.Context) (picker.RowID, error) {
	rowID, err := l.List.CurrentRow(ctx)
	return picker.RowID(rowID), err
}

// keyPairs pairs each key of the picker with its key of fzf.
var keyPairs = []struct {
	picker picker.Key
	fzf    fzf.Key
}{
	{picker: picker.KeyEnter, fzf: fzf.Enter},
	{picker: picker.KeyAltEnter, fzf: fzf.AltEnter},
	{picker: picker.KeyEsc, fzf: fzf.Esc},
	{picker: picker.KeyCtrlC, fzf: fzf.Interrupt},
	{picker: picker.KeyTab, fzf: fzf.Tab},
	{picker: picker.KeyCtrlX, fzf: fzf.CtrlX},
	{picker: picker.KeyAltP, fzf: fzf.AltP},
	{picker: picker.KeyAltN, fzf: fzf.AltN},
	{picker: picker.KeyAltT, fzf: fzf.AltT},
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
	case picker.MainList, picker.TicketList, picker.TicketMenu:
		return fzf.ListMenu, nil
	case picker.DirectoryMenu:
		return fzf.DirectoryMenu, nil
	case picker.ErrorList:
		return fzf.AlertMenu, nil
	case picker.NoticeMenu:
		return fzf.NoticeMenu, nil
	}
	return 0, fmt.Errorf("%w %d", errUnknownMenu, kind)
}

type deadlineRefresher struct {
	tracker *track.Tracker
}

func newRefresher(modelStore *store.Store, settings pickerSettings, panes track.Panes, navigator track.Navigator, errorLog track.ErrorLog) deadlineRefresher {
	return deadlineRefresher{tracker: newTracker(modelStore, settings.dataDir, settings.allowedDirs, settings.maxPending, panes, navigator, errorLog)}
}

func (r deadlineRefresher) Refresh(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return r.tracker.Refresh(ctx, now)
}

func (r deadlineRefresher) PendingInstances(ctx context.Context) ([]model.InstanceID, error) {
	return r.tracker.PendingInstances(ctx)
}

type deadlineLauncher struct {
	launcher *launch.Launcher
	// limits limit only the starts of pending sessions. Nil means no limit.
	limits *model.StartLimits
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

func (l deadlineLauncher) ResumeOnRequest(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return l.launcher.ResumeOnRequest(ctx, sessionID, now)
}

func (l deadlineLauncher) StartPending(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	ctx, cancel := context.WithTimeout(ctx, lockedTmuxTimeout)
	defer cancel()
	return l.launcher.StartPending(ctx, sessionID, l.limits, now)
}
