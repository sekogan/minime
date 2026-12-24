// Package tmux drives a tmux server. It runs the "tmux" program.
//
// Each window of an instance has a tag. The tag is the pane option
// "@minime-instance". It holds the instance ID. The pane option
// "@minime-ticket" records the ticket for which this package placed the
// window. It is empty for a free session. The windows of the ticket
// PROJ-1234 go to the tmux session "mm-PROJ-1234". The window of a free
// session goes to a new tmux session of its own, such as "mm-free-1".
package tmux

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

	"github.com/sekogan/minime/internal/model"
)

const (
	tmuxProgram           = "tmux"
	tagOption             = "@minime-instance"
	tagArgument           = "'#{" + tagOption + "}'"
	ticketOption          = "@minime-ticket"
	ticketFormat          = "#{" + ticketOption + "}"
	sessionNamePrefix     = "mm-"
	freeSessionNamePrefix = sessionNamePrefix + "free-"
	placeholderWindowName = "minime-placeholder"
	placeholderCommand    = "cat"
	windowNameFormat      = "#{pane_title}"
	commandSeparator      = ";"
	hookSlot              = 42
	fieldSeparator        = " "
	flagTrue              = "1"
	insideTmuxVariable    = "TMUX"
	paneVariable          = "TMUX_PANE"
	// formatMarker starts a tmux format in the directory of "-c". tmux
	// reads "##" as one "#".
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
	statusOption          = "@minime-status"
	statusCounter         = "#{E:" + statusOption + "}"
	statusInterval        = "10"
	statusCounterGap      = " · "
	statusCounterTrailing = " "
)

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

var repairTitle = fmt.Sprintf(
	`if-shell -F "#{m:%s,#{pane_title}}" "select-pane -T \"#{%s}\"" "set-option -p -F %s \"#{pane_title}\""`,
	kittyQueryTitlePattern, lastGoodTitleOption, lastGoodTitleOption)

var (
	errBadInstance  = errors.New("bad instance ID")
	errBadTicket    = errors.New("bad ticket ID")
	errBadProgram   = errors.New("bad program path")
	errNoServer     = errors.New("no tmux server")
	errSharedTag    = errors.New("several panes carry the tag")
	errTagInUse     = errors.New("a pane carries the tag already")
	errBadOutput    = errors.New("unexpected output of tmux")
	errNotDirectory = errors.New("work directory is not a directory")
	errNoPane       = errors.New("no pane carries the tag")
	errDeadPane     = errors.New("the command of the pane ended")
	errBadName      = errors.New("bad name of a tmux server")
)

var ErrOtherServer = errors.New("this terminal belongs to another tmux server")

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
}

// New returns the tmux server with the name. It reads the "TMUX" variable
// of the caller.
func New(name ServerName) *Server {
	return &Server{
		name:            string(name),
		serverArguments: []string{"-L", string(name)},
		callerTerminal:  os.Getenv(insideTmuxVariable),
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
	// TicketID is the recorded ticket of the window.
	TicketID model.TicketID
	// IsDead is true when the command of the pane ended with an error.
	IsDead bool
	// IsVisible is true when an attached client shows the window of the pane.
	IsVisible bool
}

// OpenWindow opens a window for the instance in the tmux session of its
// ticket. It creates the tmux session if it does not exist. It tags the
// pane and records the ticket. The pane starts in the work directory. A
// work directory that is missing or not a directory is an error. The
// window stays open as a dead pane if its command fails. tmux then
// scrolls the top row of the pane out of view. The name of the window
// follows the title of its pane. A tmux session that it creates switches
// its client to another tmux session when its last window closes. A pane
// that carries the tag already is an error, also when it is dead.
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
	if err != nil {
		return fmt.Errorf("work directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s", errNotDirectory, window.WorkDir)
	}
	_, found, err := s.FindPane(ctx, window.InstanceID)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("%w %q", errTagInUse, window.InstanceID)
	}
	workDir := strings.ReplaceAll(window.WorkDir, formatMarker, formatMarker+formatMarker)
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
		[]string{"set-option", "-p", "-t", windowTarget, ticketOption, string(window.TicketID)},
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
		TicketID:    model.TicketID(fields[4]),
		SessionName: fields[5],
	}, true, nil
}

// LiveInstances returns each instance whose tagged pane is not dead. The
// value is the recorded ticket of the window. It does not depend on the
// tmux session that holds the window. It is NoTicket for a window without a
// recorded ticket. LiveInstances returns none if no tmux server runs.
func (s *Server) LiveInstances(ctx context.Context) (map[model.InstanceID]model.TicketID, error) {
	recordedTickets, err := s.livePaneValues(ctx, ticketFormat)
	if err != nil {
		return nil, err
	}
	tickets := make(map[model.InstanceID]model.TicketID, len(recordedTickets))
	for instanceID, ticketID := range recordedTickets {
		tickets[instanceID] = model.TicketID(ticketID)
	}
	return tickets, nil
}

// PaneTitles returns the pane title of each instance whose tagged pane
// is not dead. A title can be empty. An instance without such a pane
// has no entry. It returns none if no tmux server runs.
func (s *Server) PaneTitles(ctx context.Context) (map[model.InstanceID]string, error) {
	return s.livePaneValues(ctx, "#{pane_title}")
}

// livePaneValues returns the value of the tmux format for each
// instance whose tagged pane is not dead. Two such panes with one tag are
// an error. It returns none if no tmux server runs.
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
// the ticket and records the ticket. The window can come from any tmux
// session. NoTicket means a new tmux session of its own. MoveToTicket
// creates the tmux session if it does not exist. Each client that shows
// the window follows it. The other clients of the target tmux session
// then show the window too. The active pane and the zoom of the window
// stay. A failed move records nothing. MoveToTicket does nothing if the
// ticket is recorded already, wherever the window is. It also does
// nothing if no pane carries the tag.
func (s *Server) MoveToTicket(ctx context.Context, instanceID model.InstanceID, ticketID model.TicketID) error {
	sessionName, hasSession, err := s.targetSession(ctx, ticketID)
	if err != nil {
		return err
	}
	pane, found, err := s.FindPane(ctx, instanceID)
	if err != nil || !found || pane.TicketID == ticketID {
		return err
	}
	recordArgs := []string{"set-option", "-p", "-t", pane.ID, ticketOption, string(ticketID)}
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
// window of the pane to the tmux session of target. They must run in one
// sequence with the move. Otherwise the hooks can see another window as
// visible. before keeps tmux from detaching the clients when the move ends
// their tmux session. The move must make the window the current one of
// target. after switches each client that shows the window now to target.
// The active pane and the zoom of the window stay. after skips a client
// that is gone by then.
func (s *Server) followCommands(ctx context.Context, pane Pane, target string) (before, after [][]string, err error) {
	if !pane.IsVisible {
		return nil, nil, nil
	}
	output, err := s.run(ctx, "list-clients", "-t", pane.ID, "-F", "#{client_name}")
	if err != nil {
		return nil, nil, err
	}
	before = [][]string{{
		"if-shell", "-F", "-t", pane.ID, "#{==:#{session_windows},1}",
		"set-option -t " + pane.ID + " detach-on-destroy off",
	}}
	for _, client := range outputLines(output) {
		after = append(after, []string{
			"if-shell", "-F", "#{L:#{?#{==:#{client_name}," + client + "},1,}}",
			fmt.Sprintf("switch-client -c '%s' -t '%s'", client, target),
		})
	}
	return before, after, nil
}

// CheckTerminal returns an error that wraps ErrOtherServer if the caller
// runs in a terminal of another tmux server.
func (s *Server) CheckTerminal(ctx context.Context) error {
	if s.callerTerminal == "" {
		return nil
	}
	output, err := s.run(ctx, "display-message", "-p", "#{pid}")
	if err != nil && !errors.Is(err, errNoServer) {
		return err
	}
	fields := strings.Split(s.callerTerminal, ",")
	if err != nil || len(fields) < 3 || fields[len(fields)-2] != strings.TrimSpace(output) {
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

// Show shows the window of the instance to the user and makes its pane
// the active one. Inside tmux it switches the client of the caller.
// Outside tmux it attaches the terminal of the caller and returns when
// the terminal detaches. A pane that is dead is shown too. Inside another
// tmux server the error wraps ErrOtherServer.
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
		_, err = s.run(ctx, "switch-client", "-t", pane.ID)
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
		return Pane{}, fmt.Errorf("%w %q", errNoPane, instanceID)
	}
	return pane, nil
}

// StatusText returns the status counter as plain text without tmux
// styles. It names the asking sessions and the unread ready sessions. A
// count of zero is left out. The text is empty when both counts are
// zero. A non-empty text ends with a space that sets it apart from what
// follows.
func StatusText(counts model.AttentionCounts) string {
	var parts []string
	if counts.Asking > 0 {
		parts = append(parts, fmt.Sprintf("%d asking", counts.Asking))
	}
	if counts.UnreadReady > 0 {
		parts = append(parts, fmt.Sprintf("%d ready", counts.UnreadReady))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, statusCounterGap) + statusCounterTrailing
}

// RefreshStatus redraws the status line of every client. tmux then runs
// the commands in the status line again. It does nothing if no tmux
// server runs or no client is attached.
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

// Setup binds the popup key and sets the hooks. The popup key opens the
// picker in a popup over the whole terminal. The picker acts on that
// terminal, not on the one that the user used last. The popup and its border
// have the background of the terminal. The popup closes when the picker
// ends well. After an error it stays open and shows the error until the
// user closes it. programPath is the path of "mm". The hooks run "mm
// tmux mark-seen" with the tag of the pane that the user sees now. The
// tag is empty for a pane without one. Another hook repairs the pane
// title. A program that does not see tmux may send a Kitty graphics
// query. tmux takes the text of the query as the pane title. The hook
// then restores the last other title of the pane. Setup uses one fixed
// slot of each hook. So a second run replaces its own hooks and keeps
// the hooks of the user. Setup also binds the chooser keys "w" and "s"
// to the tmux default commands. Their lines omit the pane title of a
// window of an instance. That title is already the window name. Setup
// puts the counter of "mm tmux status" in front of the global
// status-right and redraws the status line every 10 seconds. The
// counter of a client gets the tag of the pane that this client shows.
// The user option "@minime-status" holds the command. status-right
// holds a reference to the option. So a new path of the program changes
// only the option. Setup adds the reference only if status-right does
// not hold it yet. The rest of status-right stays.
func (s *Server) Setup(ctx context.Context, programPath string) error {
	if !programPattern.MatchString(programPath) {
		return fmt.Errorf("%w %q", errBadProgram, programPath)
	}
	output, err := s.run(ctx, "show-options", "-gv", "status-right")
	if err != nil {
		return err
	}
	statusRight := strings.TrimSuffix(output, "\n")
	// TODO(design): which key opens the popup. The key "j" after the prefix is a choice of the code.
	// TODO(design): where the error of a plumbing command such as "mm picker rows" goes. The popup stays open only for an error of "mm picker open".
	openPopup := fmt.Sprintf(`display-popup -EE -w 100%% -h 100%% -s bg=terminal -S bg=terminal -e "%s=#{pane_id}" "%s picker open"`, paneVariable, programPath)
	commands := [][]string{{"bind-key", "j", "run-shell", "-C", openPopup}}
	markSeen := fmt.Sprintf(`run-shell "%s tmux mark-seen %s"`, programPath, tagArgument)
	for _, hook := range hookNames {
		commands = append(commands, []string{"set-hook", "-g", fmt.Sprintf("%s[%d]", hook, hookSlot), markSeen})
	}
	commands = append(commands, []string{"set-hook", "-g", fmt.Sprintf("%s[%d]", titleHookName, hookSlot), repairTitle})
	for key, flags := range chooserKeys {
		commands = append(commands, []string{"bind-key", key, "choose-tree", flags, "-F", chooserFormat})
	}
	commands = append(commands,
		[]string{"set-option", "-g", statusOption, fmt.Sprintf("#(%s tmux status %s)", programPath, tagArgument)},
		[]string{"set-option", "-g", "status-interval", statusInterval},
	)
	if !strings.Contains(statusRight, statusCounter) {
		commands = append(commands, []string{"set-option", "-g", "status-right", statusCounter + statusRight})
	}
	return s.runSequence(ctx, commands)
}

// targetSession returns the name of the tmux session for a window of the
// ticket. exists reports whether this tmux session exists. For NoTicket the
// name is an unused one.
func (s *Server) targetSession(ctx context.Context, ticketID model.TicketID) (name string, exists bool, err error) {
	if ticketID != model.NoTicket {
		err = checkName(ticketID, errBadTicket)
		if err != nil {
			return "", false, err
		}
	}
	output, err := s.run(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil && !errors.Is(err, errNoServer) {
		return "", false, err
	}
	names := outputLines(output)
	if ticketID != model.NoTicket {
		name = sessionNamePrefix + string(ticketID)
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
	var args []string
	for index, command := range commands {
		if index > 0 {
			args = append(args, commandSeparator)
		}
		args = append(args, escapeSeparators(command)...)
	}
	_, err := s.runEscaped(ctx, args)
	return err
}

// run runs one command and returns its output.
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
