// Package tmux drives a tmux server. It runs the "tmux" program.
//
// Each window of an instance has a tag. The tag is the pane option
// "@minime-instance". It holds the instance ID. The pane option
// "@minime-ticket" records the ticket for which this package placed the
// window. It is empty for a free session. The windows of the ticket
// PROJ-1234 go to the tmux session "mm-PROJ-1234". The window of a free
// session goes to a new tmux session of its own, such as "mm-free-1".
//
// The option and the session name hold the ticket ID in an encoded form.
// Each byte other than an ASCII letter, a digit, "_" and "-" is "%" and two
// hex digits there. So the ticket group/project#5 has the tmux session
// "mm-group%2Fproject%235".
package tmux

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const killedClientOutputTimeout = 100 * time.Millisecond

const (
	tmuxProgram  = "tmux"
	tagOption    = "@minime-instance"
	tagArgument  = "'#{" + tagOption + "}'"
	ticketOption = "@minime-ticket"
	// ticketFormat gives an empty text for an option with a character that
	// an encoded ticket ID cannot hold. A space or a line break would
	// break the output of tmux.
	ticketFormat          = "#{?#{m/r:^[A-Za-z0-9_%-]*$,#{" + ticketOption + "}},#{" + ticketOption + "},}"
	sessionNamePrefix     = "mm-"
	freeSessionNamePrefix = sessionNamePrefix + "free-"
	placeholderWindowName = "minime-placeholder"
	placeholderCommand    = "cat"
	windowNameFormat      = "#{pane_title}"
	commandSeparator      = ";"
	hookSlot              = 42
	wakeLoopFormat        = `run-shell -b "%s watcher wake >/dev/null 2>&1 || true"`
	fieldSeparator        = " "
	flagTrue              = "1"
	insideTmuxVariable    = "TMUX"
	paneVariable          = "TMUX_PANE"
	clientVariable        = "MM_TMUX_CLIENT"
	// formatMarker starts a tmux format in the directory of "-c". tmux reads
	// "##" as one "#".
	formatMarker = "#"
)

var hookNames = []string{"session-window-changed", "client-session-changed"}

const (
	titleHookName       = "pane-title-changed"
	lastGoodTitleOption = "@minime-title"
	// kittyQueryTitlePattern matches the title that tmux takes from the
	// Kitty graphics query "ESC _ G i=31,s=1,v=1,a=q,t=d,f=24;AAAA ESC \".
	// tmux reads "#," as a comma that does not end the pattern.
	kittyQueryTitlePattern = "Gi=*#,a=q#,*"
)

const (
	// statusOption holds the command of the status counter. status-right
	// refers to the option. So a new program path changes only the option.
	statusOption          = "@minime-status"
	statusCounter         = "#{E:" + statusOption + "}"
	statusInterval        = "10"
	statusCounterGap      = "  "
	statusCounterTrailing = " "
	errorCounterFormat    = "#[bg=colour160,fg=colour231] %s" + errorsKeyHint + " #[default] "
	// errorsKeyHint is a tmux format that names the keys of the errors popup. It is
	// empty without a prefix key. tmux expands it in the output of a "#()" command,
	// so it always names the prefix key of the session that the client shows.
	errorsKeyHint = "#{?#{==:#{prefix},None},, (#{prefix} " + errorsKey + ")}"
	// setupMarkOption holds the mark of the last complete setup.
	setupMarkOption = "@minime-setup"
)

// The keys that open a popup after the prefix key.
const (
	pickerKey = "j"
	errorsKey = "e"
)

// paneEndHookNames are the hooks that tmux runs after the end of a pane.
var paneEndHookNames = []string{"pane-exited", "pane-died", "after-kill-pane", "window-unlinked"}

var chooserKeys = map[string]string{"w": "-Zw", "s": "-Zs"}

// chooserFormat is the line format of "choose-tree" in tmux 3.8. One
// change sets it apart from the default. The line of a window of an
// instance shows no pane title, because the window name is that title.
var chooserFormat = "#{?pane_format," +
	`#{?pane_marked,#[fg=thememagenta],}#{?pane_floating_flag,#[underscore],}#{pane_current_command}#[fg=themelightgrey]#{pane_flags}#{?#{&&:#{pane_title},#{!=:#{pane_title},#{host_short}}},: "#{pane_title}",}` +
	",window_format," +
	`#{?window_marked_flag,#[fg=thememagenta],}#{window_name}#[fg=themelightgrey]#{window_flags}#{?#{` + tagOption + `},,#{?#{&&:#{==:#{window_panes},1},#{&&:#{pane_title},#{!=:#{pane_title},#{host_short}}}},: "#{pane_title}",}}` +
	"," +
	`#[fg=themelightgrey]#{session_windows} windows#{?session_grouped, (group #{session_group}: #{session_group_list}),}#{?session_attached, (attached),}` +
	"}"

// repairTitle restores the last good title of a pane. A program that does
// not see tmux may send a Kitty graphics query. tmux takes the text of the
// query as the pane title.
var repairTitle = fmt.Sprintf(
	`if-shell -F "#{m:%s,#{pane_title}}" "select-pane -T \"#{%s}\"" "set-option -p -F %s \"#{pane_title}\""`,
	kittyQueryTitlePattern, lastGoodTitleOption, lastGoodTitleOption)

var (
	errBadInstance = errors.New("bad instance ID")
	errBadProgram  = errors.New("bad program path")
	errNoServer    = errors.New("no tmux server")
	errSharedTag   = errors.New("several panes carry the tag")
	errTagInUse    = errors.New("a running pane carries the tag already")
	errBadOutput   = errors.New("unexpected output of tmux")
	errDeadPane    = errors.New("the command of the pane ended")
	errBadName     = errors.New("bad name of a tmux server")
)

var (
	ErrOtherServer  = errors.New("this terminal belongs to another tmux server")
	ErrNoPane       = errors.New("no pane carries the tag")
	ErrNotDirectory = errors.New("work directory is not a directory")
)

var (
	namePattern    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	programPattern = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
)

// ServerName is the name of a tmux server. It is the value of "tmux -L".
// ParseServerName makes one.
type ServerName string

// ParseServerName checks the name. It must not be empty. It holds only
// letters, digits, "_" and "-".
func ParseServerName(text string) (ServerName, error) {
	name := ServerName(text)
	return name, checkName(name, errBadName)
}

// Server is one tmux server.
type Server struct {
	// name is the socket path for a server of NewOnSocket.
	name string
	// serverArguments select the server in each call of tmux. Without them
	// tmux takes the server of the "TMUX" variable.
	serverArguments []string
	// callerTerminal is the "TMUX" variable of the caller. It is empty
	// outside tmux. Its format is "<socket path>,<server PID>,<session>". One
	// socket can have several paths. So only the PID identifies the server.
	callerTerminal string
	// callerClient is the name of the client whose popup runs the caller. It is
	// empty outside the popup of Setup.
	callerClient string
}

// New returns the tmux server with the name. It reads the "TMUX" variable
// of the caller. It also reads "MM_TMUX_CLIENT", which the popup of Setup sets
// to the name of its client.
func New(name ServerName) *Server {
	return &Server{
		name:            string(name),
		serverArguments: []string{"-L", string(name)},
		callerTerminal:  os.Getenv(insideTmuxVariable),
		callerClient:    os.Getenv(clientVariable),
	}
}

// NewOnSocket returns the tmux server on the socket at socketPath. The
// caller does not run inside tmux.
func NewOnSocket(socketPath string) (*Server, error) {
	if socketPath == "" {
		return nil, fmt.Errorf("%w: socket path", model.ErrMissingInput)
	}
	return &Server{name: socketPath, serverArguments: []string{"-S", socketPath}}, nil
}

// Window describes a window to open for an instance.
type Window struct {
	InstanceID model.InstanceID
	// TicketID selects the tmux session of the window. NoTicket means a
	// new tmux session of its own.
	TicketID model.TicketID
	WorkDir  string
	// Command is the program and its arguments. The window has no shell
	// around it. A command of one element runs in the shell.
	Command []string
}

// Pane is the pane of an instance.
type Pane struct {
	// ID is the pane ID of tmux, for example "%3". It is valid until the
	// tmux server ends.
	ID          string
	SessionName string
	// TicketID is the recorded ticket of the window. It is NoTicket if the
	// record is not readable.
	TicketID model.TicketID
	// IsDead is true when the command of the pane ended with an error.
	IsDead bool
	// IsVisible is true when an attached client shows the window of the pane.
	IsVisible bool
}

// OpenWindow opens a window for the instance in the tmux session of its
// ticket. A work directory that is missing or is no directory is an error that
// wraps ErrNotDirectory. The window stays open as a dead pane if its command
// fails. tmux then scrolls the top row of the pane out of view.
//
// If a dead pane carries the tag already, the command runs in that pane. Its
// window stays where it is and keeps its recorded ticket. A pane with the tag
// whose command still runs is an error.
func (s *Server) OpenWindow(ctx context.Context, window Window) error {
	err := checkName(window.InstanceID, errBadInstance)
	if err != nil {
		return err
	}
	switch {
	case window.WorkDir == "":
		return fmt.Errorf("%w: work directory", model.ErrMissingInput)
	case len(window.Command) == 0:
		return fmt.Errorf("%w: window command", model.ErrMissingInput)
	}
	info, err := os.Stat(window.WorkDir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return fmt.Errorf("%w: %w", ErrNotDirectory, err)
	}
	if err != nil {
		return fmt.Errorf("work directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s", ErrNotDirectory, window.WorkDir)
	}
	pane, found, err := s.FindPane(ctx, window.InstanceID)
	if err != nil {
		return err
	}
	if found && !pane.IsDead {
		return fmt.Errorf("%w %q", errTagInUse, window.InstanceID)
	}
	workDir := strings.ReplaceAll(window.WorkDir, formatMarker, formatMarker+formatMarker)
	if found {
		respawnPane := []string{"respawn-pane", "-t", pane.ID, "-c", workDir, "--"}
		_, err = s.run(ctx, append(respawnPane, window.Command...)...)
		return err
	}
	sessionName, hasSession, err := s.targetSession(ctx, window.TicketID)
	if err != nil {
		return err
	}
	windowName := string(window.InstanceID)
	windowTarget := sessionTarget(sessionName) + "=" + windowName
	var commands [][]string
	if hasSession {
		newWindow := []string{"new-window", "-d", "-n", windowName, "-t", sessionTarget(sessionName), "-c", workDir, "--"}
		commands = [][]string{append(newWindow, window.Command...)}
	} else {
		newSession := []string{"new-session", "-d", "-s", sessionName, "-n", windowName, "-c", workDir, "--"}
		commands = [][]string{
			append(newSession, window.Command...),
			{"set-option", "-t", sessionTarget(sessionName), "detach-on-destroy", "off"},
		}
	}
	commands = append(commands,
		[]string{"set-option", "-w", "-t", windowTarget, "remain-on-exit", "failed"},
		[]string{"set-option", "-p", "-t", windowTarget, ticketOption, encodeTicketID(window.TicketID)},
		[]string{"set-option", "-p", "-t", windowTarget, tagOption, string(window.InstanceID)},
		[]string{"set-option", "-w", "-t", windowTarget, "automatic-rename-format", windowNameFormat},
		[]string{"set-option", "-w", "-t", windowTarget, "automatic-rename", "on"},
	)
	return s.runSequence(ctx, commands)
}

// FindPane returns the pane that carries the tag of the instance. It
// returns false if no pane carries it or if no tmux server runs.
func (s *Server) FindPane(ctx context.Context, instanceID model.InstanceID) (Pane, bool, error) {
	err := checkName(instanceID, errBadInstance)
	if err != nil {
		return Pane{}, false, err
	}
	output, err := s.run(ctx, "list-panes", "-a",
		"-f", "#{==:#{"+tagOption+"},"+string(instanceID)+"}",
		"-F", "#{pane_id} #{pane_dead} #{window_active} #{session_attached} "+ticketFormat+" #{session_name}")
	if errors.Is(err, errNoServer) {
		return Pane{}, false, nil
	}
	if err != nil {
		return Pane{}, false, err
	}
	lines := outputLines(output)
	switch len(lines) {
	case 0:
		return Pane{}, false, nil
	case 1:
	default:
		return Pane{}, false, fmt.Errorf("%w %q: %q", errSharedTag, instanceID, lines)
	}
	fields := strings.SplitN(lines[0], fieldSeparator, 6)
	if len(fields) != 6 {
		return Pane{}, false, fmt.Errorf("%w: %q", errBadOutput, lines[0])
	}
	return Pane{
		ID:          fields[0],
		IsDead:      fields[1] == flagTrue,
		IsVisible:   fields[2] == flagTrue && fields[3] != "0",
		TicketID:    decodeTicketID(fields[4]),
		SessionName: fields[5],
	}, true, nil
}

// HasDeadPane reports whether the window of the instance is still open after
// its command failed.
func (s *Server) HasDeadPane(ctx context.Context, instanceID model.InstanceID) (bool, error) {
	pane, found, err := s.FindPane(ctx, instanceID)
	if err != nil {
		return false, err
	}
	return found && pane.IsDead, nil
}

// LiveInstances returns the recorded ticket of each instance whose tagged
// pane is not dead. The ticket does not depend on the tmux session that
// holds the window. It is NoTicket if the record is not readable.
// LiveInstances returns a nil map if no tmux server runs.
func (s *Server) LiveInstances(ctx context.Context) (map[model.InstanceID]model.TicketID, error) {
	recordedTickets, err := s.livePaneValues(ctx, ticketFormat)
	if err != nil {
		return nil, err
	}
	if recordedTickets == nil {
		return nil, nil
	}
	tickets := make(map[model.InstanceID]model.TicketID, len(recordedTickets))
	for instanceID, encodedID := range recordedTickets {
		tickets[instanceID] = decodeTicketID(encodedID)
	}
	return tickets, nil
}

// PaneTitles returns the pane title of each instance whose tagged pane is
// not dead. A title can be empty. PaneTitles returns none if no tmux
// server runs.
func (s *Server) PaneTitles(ctx context.Context) (map[model.InstanceID]string, error) {
	return s.livePaneValues(ctx, "#{pane_title}")
}

// WindowNames returns the name of the tmux session that holds the window of each
// instance whose tagged pane is not dead. WindowNames returns none if no tmux
// server runs.
func (s *Server) WindowNames(ctx context.Context) (map[model.InstanceID]string, error) {
	return s.livePaneValues(ctx, "#{session_name}")
}

// livePaneValues returns the value of the tmux format for each instance
// whose tagged pane is not dead.
func (s *Server) livePaneValues(ctx context.Context, format string) (map[model.InstanceID]string, error) {
	output, err := s.run(ctx, "list-panes", "-a",
		"-f", "#{!=:#{"+tagOption+"},}",
		"-F", "#{pane_dead} #{"+tagOption+"} "+format)
	if errors.Is(err, errNoServer) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	values := map[model.InstanceID]string{}
	for _, line := range outputLines(output) {
		fields := strings.SplitN(line, fieldSeparator, 3)
		if len(fields) != 3 || fields[1] == "" {
			return nil, fmt.Errorf("%w: %q", errBadOutput, line)
		}
		if fields[0] == flagTrue {
			continue
		}
		instanceID := model.InstanceID(fields[1])
		if _, ok := values[instanceID]; ok {
			return nil, fmt.Errorf("%w %q", errSharedTag, instanceID)
		}
		values[instanceID] = fields[2]
	}
	return values, nil
}

// IsVisible reports whether an attached client shows the window of the
// instance now.
func (s *Server) IsVisible(ctx context.Context, instanceID model.InstanceID) (bool, error) {
	pane, found, err := s.FindPane(ctx, instanceID)
	if err != nil {
		return false, err
	}
	return found && pane.IsVisible, nil
}

// MoveToTicket moves the window of the instance into the tmux session of
// the ticket and records the ticket. NoTicket means a new tmux session of
// its own. Each client that shows the window follows it. The other clients
// of the target tmux session then show the window too. A failed move
// records nothing.
//
// MoveToTicket does nothing if the ticket is recorded already, wherever
// the window is. It also does nothing if no pane carries the tag.
func (s *Server) MoveToTicket(ctx context.Context, instanceID model.InstanceID, ticketID model.TicketID) error {
	sessionName, hasSession, err := s.targetSession(ctx, ticketID)
	if err != nil {
		return err
	}
	pane, found, err := s.FindPane(ctx, instanceID)
	if err != nil || !found || pane.TicketID == ticketID {
		return err
	}
	recordArgs := []string{"set-option", "-p", "-t", pane.ID, ticketOption, encodeTicketID(ticketID)}
	if pane.SessionName == sessionName {
		_, err = s.run(ctx, recordArgs...)
		return err
	}
	target := sessionTarget(sessionName)
	keepClients, followWindow, err := s.followCommands(ctx, pane, target)
	if err != nil {
		return err
	}
	var createSession, removePlaceholder [][]string
	if !hasSession {
		createSession = [][]string{
			{"new-session", "-d", "-s", sessionName, "-n", placeholderWindowName, placeholderCommand},
			{"set-option", "-t", target, "detach-on-destroy", "off"},
		}
		removePlaceholder = [][]string{{"kill-window", "-t", target + "=" + placeholderWindowName}}
	}
	moveArgs := []string{"move-window", "-s", pane.ID, "-t", target}
	if !pane.IsVisible {
		moveArgs = append(moveArgs, "-d")
	}
	return s.runSequence(ctx, slices.Concat(createSession, keepClients, [][]string{moveArgs, recordArgs}, removePlaceholder, followWindow))
}

// followCommands returns the commands that let the clients follow the
// window of the pane to target. They must run in one sequence with the
// move. Otherwise the hooks can see another window as visible. The move
// must make the window the current one of target.
//
// before keeps tmux from detaching the clients when the move ends their
// tmux session. after skips a client that is gone by then.
func (s *Server) followCommands(ctx context.Context, pane Pane, target string) (before, after [][]string, err error) {
	if !pane.IsVisible {
		return nil, nil, nil
	}
	clients, err := s.clientsOfVisiblePane(ctx, pane)
	if err != nil {
		return nil, nil, err
	}
	before = [][]string{{
		"if-shell", "-F", "-t", pane.ID, "#{==:#{session_windows},1}",
		"set-option -t " + pane.ID + " detach-on-destroy off",
	}}
	return before, switchCommands(clients, target), nil
}

// clientsOfVisiblePane returns the names of the clients that show the window
// of the pane. The pane must be visible. Otherwise the clients show another
// window of its tmux session.
func (s *Server) clientsOfVisiblePane(ctx context.Context, pane Pane) ([]string, error) {
	output, err := s.run(ctx, "list-clients", "-t", pane.ID, "-F", "#{client_name}")
	return outputLines(output), err
}

// switchCommands returns the commands that switch the clients to target. They
// skip a client that is gone.
func switchCommands(clients []string, target string) [][]string {
	var commands [][]string
	for _, client := range clients {
		commands = append(commands, []string{
			"if-shell", "-F", "#{L:#{?#{==:#{client_name}," + client + "},1,}}",
			fmt.Sprintf("switch-client -c '%s' -t '%s'", client, target),
		})
	}
	return commands
}

// SwitchClients switches each client that shows the window of the instance
// from to the window of the instance to, also when the pane there is dead. The
// other clients of the target tmux session then show the window too.
// SwitchClients does nothing if no client shows the window of from. A missing
// pane of to is an error that wraps ErrNoPane, even then.
func (s *Server) SwitchClients(ctx context.Context, from, to model.InstanceID) error {
	target, err := s.requirePane(ctx, to)
	if err != nil {
		return err
	}
	clients, err := s.clientsShowing(ctx, from)
	if err != nil || len(clients) == 0 {
		return err
	}
	return s.runSequence(ctx, switchCommands(clients, target.ID))
}

func (s *Server) clientsShowing(ctx context.Context, instanceID model.InstanceID) ([]string, error) {
	pane, found, err := s.FindPane(ctx, instanceID)
	if err != nil || !found || !pane.IsVisible {
		return nil, err
	}
	return s.clientsOfVisiblePane(ctx, pane)
}

// CheckTerminal returns an error that wraps ErrOtherServer if the caller
// runs in a terminal of another tmux server.
func (s *Server) CheckTerminal(ctx context.Context) error {
	if s.callerTerminal == "" {
		return nil
	}
	pid, found, err := s.PID(ctx)
	if err != nil {
		return err
	}
	fields := strings.Split(s.callerTerminal, ",")
	if !found || len(fields) < 3 || fields[len(fields)-2] != strconv.Itoa(pid) {
		return fmt.Errorf("%w, not to %q. Run \"mm\" in a terminal outside tmux", ErrOtherServer, s.name)
	}
	return nil
}

// IsRunning reports whether the tmux server answers.
func (s *Server) IsRunning(ctx context.Context) (bool, error) {
	_, err := s.run(ctx, "list-sessions", "-F", "#{session_id}")
	if errors.Is(err, errNoServer) {
		return false, nil
	}
	return err == nil, err
}

// Show shows the window of the instance to the user, also when its pane is
// dead. In the popup of Setup it switches the terminal of the popup. It is an
// error if that terminal is gone. Outside tmux it attaches the terminal of the
// caller and returns when the terminal detaches. Inside another tmux server the error wraps
// ErrOtherServer.
func (s *Server) Show(ctx context.Context, instanceID model.InstanceID) error {
	pane, err := s.requirePane(ctx, instanceID)
	if err != nil {
		return err
	}
	err = s.CheckTerminal(ctx)
	if err != nil {
		return err
	}
	if s.callerTerminal != "" {
		args := []string{"switch-client", "-t", pane.ID}
		if s.callerClient != "" {
			args = append(args, "-c", s.callerClient)
		}
		_, err = s.run(ctx, args...)
		return err
	}
	command := exec.CommandContext(ctx, tmuxProgram, s.arguments("attach-session", "-t", pane.ID)...)
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	err = command.Run()
	if err != nil {
		return fmt.Errorf("tmux attach-session: %w", err)
	}
	return nil
}

// Capture returns the visible text of the pane of the instance, without
// colors. A dead pane is an error. Some builds of tmux end the server
// when a client reads a dead pane.
func (s *Server) Capture(ctx context.Context, instanceID model.InstanceID) (string, error) {
	pane, err := s.requirePane(ctx, instanceID)
	if err != nil {
		return "", err
	}
	if pane.IsDead {
		return "", fmt.Errorf("%w %q", errDeadPane, instanceID)
	}
	return s.run(ctx, "capture-pane", "-p", "-t", pane.ID)
}

// CurrentInstance returns the tag of the pane that the client of the
// caller shows. The ID is empty for a pane without a tag and for a
// caller outside tmux. Inside another tmux server the error wraps
// ErrOtherServer.
func (s *Server) CurrentInstance(ctx context.Context) (model.InstanceID, error) {
	if s.callerTerminal == "" {
		return "", nil
	}
	err := s.CheckTerminal(ctx)
	if err != nil {
		return "", err
	}
	output, err := s.run(ctx, "display-message", "-p", "#{"+tagOption+"}")
	if err != nil {
		return "", err
	}
	return model.InstanceID(strings.TrimSpace(output)), nil
}

func (s *Server) requirePane(ctx context.Context, instanceID model.InstanceID) (Pane, error) {
	pane, found, err := s.FindPane(ctx, instanceID)
	if err != nil {
		return Pane{}, err
	}
	if !found {
		return Pane{}, fmt.Errorf("%w %q", ErrNoPane, instanceID)
	}
	return pane, nil
}

// StatusText returns the status counter as a tmux format. The number of errors
// comes first, with the keys that show them. This part has a tmux style that ends
// with it. The rest has no style. The text is empty if there is no error and no
// session needs the user. Otherwise it ends with a space that sets it apart from
// what follows.
func StatusText(errorCount int, counts model.AttentionCounts) string {
	return errorCountText(errorCount) + attentionText(counts)
}

func errorCountText(count int) string {
	switch count {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf(errorCounterFormat, "1 error")
	default:
		return fmt.Sprintf(errorCounterFormat, fmt.Sprintf("%d errors", count))
	}
}

func attentionText(counts model.AttentionCounts) string {
	var parts []string
	if counts.Asking > 0 {
		parts = append(parts, fmt.Sprintf("%d asking", counts.Asking))
	}
	if counts.UnreadReady > 0 {
		parts = append(parts, fmt.Sprintf("%d unread", counts.UnreadReady))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, statusCounterGap) + statusCounterTrailing
}

// RefreshStatus redraws the status line of every client. tmux then runs
// the commands in the status line again. Without a tmux server it does
// nothing.
func (s *Server) RefreshStatus(ctx context.Context) error {
	output, err := s.run(ctx, "list-clients", "-F", "#{client_name}")
	if errors.Is(err, errNoServer) {
		return nil
	}
	if err != nil {
		return err
	}
	var commands [][]string
	for _, client := range outputLines(output) {
		commands = append(commands, []string{"refresh-client", "-S", "-t", client})
	}
	if len(commands) == 0 {
		return nil
	}
	return s.runSequence(ctx, commands)
}

// SetupConfig describes a setup of the tmux server.
type SetupConfig struct {
	// ProgramPath is the path of "mm".
	ProgramPath string
	// IsBackgroundWatcherOn makes the setup start "mm watcher loop" in the
	// background. Otherwise the setup removes the hooks that wake the loop.
	IsBackgroundWatcherOn bool
	// Version is any text. After a change of it SetupUnlessDone runs the
	// setup again.
	Version string
}

// SetupUnlessDone runs Setup unless the last Setup of the running server
// succeeded with an equal config. It does not notice a later change of the
// settings in tmux or the end of the loop. It does nothing if no tmux server
// runs.
func (s *Server) SetupUnlessDone(ctx context.Context, config SetupConfig) error {
	output, err := s.run(ctx, "list-sessions", "-F", "#{"+setupMarkOption+"}")
	if errors.Is(err, errNoServer) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.Contains(output, setupMark(setupCommands(config), config.Version)) {
		return nil
	}
	return s.Setup(ctx, config)
}

// Setup sets the popup keys and the chooser keys. It also sets the hooks
// and the status counter. The picker in its popup acts on the terminal that
// shows the popup, not on the one used last. Setup keeps the hooks and the
// status-right of the user. It is safe to repeat.
func (s *Server) Setup(ctx context.Context, config SetupConfig) error {
	if !programPattern.MatchString(config.ProgramPath) {
		return fmt.Errorf("%w %q", errBadProgram, config.ProgramPath)
	}
	statusRight, wakeHooks, err := s.readSetupState(ctx)
	if err != nil {
		return err
	}
	configCommands := setupCommands(config)
	commands := append([][]string{{"set-option", "-g", "-u", setupMarkOption}}, configCommands...)
	if !strings.Contains(statusRight, statusCounter) {
		commands = append(commands, []string{"set-option", "-g", "status-right", statusCounter + statusRight})
	}
	if !config.IsBackgroundWatcherOn {
		for _, hook := range wakeHooks {
			commands = append(commands, []string{"set-hook", "-g", "-u", hook})
		}
	}
	commands = append(commands, []string{"set-option", "-g", setupMarkOption, setupMark(configCommands, config.Version)})
	return s.runSequence(ctx, commands)
}

// setupMark returns a text without spaces that identifies the version and all
// that Setup sets. The commands are those of setupCommands.
func setupMark(commands [][]string, version string) string {
	hash := sha256.Sum256(fmt.Appendf(nil, "%q", append(commands, []string{statusCounter, version})))
	return hex.EncodeToString(hash[:])
}

// setupCommands returns the commands of a setup that do not depend on the
// state of the server. Equal configs give equal commands in the same order.
func setupCommands(config SetupConfig) [][]string {
	commands := [][]string{
		popupBinding(pickerKey, config.ProgramPath+" picker open"),
		popupBinding(errorsKey, config.ProgramPath+" errors show"),
	}
	markSeen := fmt.Sprintf(`run-shell "%s tmux mark-seen %s"`, config.ProgramPath, tagArgument)
	for _, hook := range hookNames {
		commands = append(commands, []string{"set-hook", "-g", fmt.Sprintf("%s[%d]", hook, hookSlot), markSeen})
	}
	commands = append(commands, []string{"set-hook", "-g", fmt.Sprintf("%s[%d]", titleHookName, hookSlot), repairTitle})
	for _, key := range slices.Sorted(maps.Keys(chooserKeys)) {
		commands = append(commands, []string{"bind-key", key, "choose-tree", chooserKeys[key], "-F", chooserFormat})
	}
	commands = append(commands,
		[]string{"set-option", "-g", statusOption, fmt.Sprintf("#(%s tmux status %s)", config.ProgramPath, tagArgument)},
		[]string{"set-option", "-g", "status-interval", statusInterval},
	)
	if config.IsBackgroundWatcherOn {
		wakeLoop := fmt.Sprintf(wakeLoopFormat, config.ProgramPath)
		for _, hook := range paneEndHookNames {
			commands = append(commands, []string{"set-hook", "-g", fmt.Sprintf("%s[%d]", hook, hookSlot), wakeLoop})
		}
		startLoop := fmt.Sprintf("%s watcher loop </dev/null >/dev/null 2>&1 &", config.ProgramPath)
		commands = append(commands, []string{"run-shell", "-b", startLoop})
	}
	return commands
}

// popupBinding returns the command that makes the prefix key and the key open the
// shell command in a popup.
func popupBinding(key, shellCommand string) []string {
	openPopup := fmt.Sprintf(`display-popup -EE -w 100%% -h 100%% -s bg=terminal -S bg=terminal -e "%s=#{pane_id}" -e "%s=#{q:client_name}" "%s"`, paneVariable, clientVariable, shellCommand)
	return []string{"bind-key", key, "run-shell", "-C", openPopup}
}

// readSetupState returns the status-right of the user. It also returns the
// hooks of an earlier Setup that wake the background watcher.
//
// tmux prints each hook on one line and escapes the line breaks in it. The
// text of status-right can have several lines, so it comes last.
func (s *Server) readSetupState(ctx context.Context) (statusRight string, wakeHooks []string, err error) {
	var hooks []string
	var commands [][]string
	for _, name := range paneEndHookNames {
		hook := fmt.Sprintf("%s[%d]", name, hookSlot)
		hooks = append(hooks, hook)
		commands = append(commands, []string{"show-hooks", "-g", hook})
	}
	commands = append(commands, []string{"show-options", "-gv", "status-right"})
	output, err := s.runEscaped(ctx, joinCommands(commands))
	if err != nil {
		return "", nil, err
	}
	for _, hook := range hooks {
		line, rest, _ := strings.Cut(output, "\n")
		command, ok := strings.CutPrefix(line, hook+" ")
		if !ok {
			return "", nil, fmt.Errorf("%w: %q", errBadOutput, line)
		}
		if isWakeHook(command) {
			wakeHooks = append(wakeHooks, hook)
		}
		output = rest
	}
	return strings.TrimSuffix(output, "\n"), wakeHooks, nil
}

// isWakeHook reports whether Setup made the hook, for any path of "mm".
func isWakeHook(command string) bool {
	start, end, _ := strings.Cut(wakeLoopFormat, "%s")
	programPath, hasStart := strings.CutPrefix(command, start)
	programPath, hasEnd := strings.CutSuffix(programPath, end)
	return hasStart && hasEnd && programPattern.MatchString(programPath)
}

// PID returns the process ID of the tmux server. It returns false if no
// tmux server runs.
func (s *Server) PID(ctx context.Context) (int, bool, error) {
	output, err := s.run(ctx, "display-message", "-p", "#{pid}")
	if errors.Is(err, errNoServer) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(output))
	if err != nil {
		return 0, false, fmt.Errorf("%w: %q", errBadOutput, output)
	}
	return pid, true, nil
}

// targetSession returns the name of the tmux session for a window of the
// ticket. For NoTicket the name is an unused one.
func (s *Server) targetSession(ctx context.Context, ticketID model.TicketID) (name string, exists bool, err error) {
	output, err := s.run(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil && !errors.Is(err, errNoServer) {
		return "", false, err
	}
	names := outputLines(output)
	if ticketID != model.NoTicket {
		name = sessionNamePrefix + encodeTicketID(ticketID)
		return name, slices.Contains(names, name), nil
	}
	for number := 1; ; number++ {
		name = freeSessionNamePrefix + strconv.Itoa(number)
		if !slices.Contains(names, name) {
			return name, false, nil
		}
	}
}

func (s *Server) arguments(args ...string) []string {
	return slices.Concat(s.serverArguments, args)
}

// runSequence runs the commands in one call of tmux. The commands after a
// failed one do not run.
func (s *Server) runSequence(ctx context.Context, commands [][]string) error {
	_, err := s.runEscaped(ctx, joinCommands(commands))
	return err
}

// joinCommands returns the arguments that make tmux run the commands in one
// call.
func joinCommands(commands [][]string) []string {
	var args []string
	for index, command := range commands {
		if index > 0 {
			args = append(args, commandSeparator)
		}
		args = append(args, escapeSeparators(command)...)
	}
	return args
}

func (s *Server) run(ctx context.Context, args ...string) (string, error) {
	return s.runEscaped(ctx, escapeSeparators(args))
}

// escapeSeparators returns the arguments in the form that tmux reads as
// the given text. tmux takes a ";" at the end of an argument for the end
// of the command. It reads a final "\;" as a plain ";".
func escapeSeparators(args []string) []string {
	escaped := slices.Clone(args)
	for index, arg := range escaped {
		if text, ok := strings.CutSuffix(arg, commandSeparator); ok {
			escaped[index] = text + `\` + commandSeparator
		}
	}
	return escaped
}

func (s *Server) runEscaped(ctx context.Context, args []string) (string, error) {
	command := exec.CommandContext(ctx, tmuxProgram, s.arguments(args...)...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	command.WaitDelay = killedClientOutputTimeout
	err := command.Run()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if isNoServerMessage(message) {
			return "", fmt.Errorf("%w: %s", errNoServer, message)
		}
		return "", fmt.Errorf("tmux %s: %w: %s", args[0], err, message)
	}
	return stdout.String(), nil
}

// isNoServerMessage reports whether tmux failed because no server runs.
// tmux prints "no server running on <socket>" when the socket exists but
// no server listens. It prints "error connecting to <socket> (No such
// file or directory)" when the socket does not exist. It prints "server
// exited unexpectedly" when the server ends while the client waits for
// its answer. "kill-server" returns before the server ends. So a client
// right after it can see this.
func isNoServerMessage(message string) bool {
	if strings.HasPrefix(message, "no server running on ") || message == "server exited unexpectedly" {
		return true
	}
	return strings.HasPrefix(message, "error connecting to ") &&
		strings.HasSuffix(message, "(No such file or directory)")
}

// encodeTicketID returns the encoded form that the package comment
// describes. decodeTicketID reverses it.
func encodeTicketID(ticketID model.TicketID) string {
	var encoded strings.Builder
	for _, char := range []byte(ticketID) {
		if namePattern.Match([]byte{char}) {
			encoded.WriteByte(char)
		} else {
			fmt.Fprintf(&encoded, "%%%02X", char)
		}
	}
	return encoded.String()
}

// decodeTicketID returns NoTicket for a text that is no encoded ticket ID.
func decodeTicketID(encoded string) model.TicketID {
	decoded, err := url.PathUnescape(encoded)
	if err != nil {
		return model.NoTicket
	}
	return model.TicketID(decoded)
}

func sessionTarget(name string) string {
	return "=" + name + ":"
}

func checkName[Name ~string](name Name, errBad error) error {
	if !namePattern.MatchString(string(name)) {
		return fmt.Errorf("%w %q", errBad, name)
	}
	return nil
}

func outputLines(output string) []string {
	return strings.FieldsFunc(output, func(r rune) bool { return r == '\n' })
}
