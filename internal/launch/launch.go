// Package launch starts and resumes instances of Claude Code. Each
// instance runs in its own tmux window and in its own container.
package launch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/sekogan/minime/internal/model"
)

// The paths inside the container of an instance. The launcher mounts
// the bridge directory, the plugin directory, the "mm" binary and the
// Jira token file there.
//
// TODO(design): the paths of the plugin directory and of the Jira token file inside the container.
const (
	ContainerBridgeDir     = "/minime"
	ContainerPluginDir     = "/opt/minime/plugin"
	ContainerBinaryPath    = "/usr/local/bin/mm"
	ContainerJiraTokenPath = "/opt/minime/jira-token"
)

// The arguments of the instance command line. MountFlag takes one
// mount in the form "<host path>:<container path>:<mode>". The arguments
// after the first ArgumentSeparator go to Claude Code. A second
// ArgumentSeparator ends the flags of Claude Code. So Claude Code never
// reads a prompt after it as a flag.
const (
	MountFlag         = "--mount"
	ArgumentSeparator = "--"
	PluginDirFlag     = "--plugin-dir"
	SessionIDFlag     = "--session-id"
	ResumeFlag        = "--resume"
	NameFlag          = "--name"
	ReadWriteMode     = "rw"
	ReadOnlyMode      = "ro"
	mountSeparator    = ":"
)

const instanceIDBytes = 4

const NoLimit = math.MaxInt

// maxNameRunes is the most runes in a session name, the number included.
// nameEllipsis ends a title that is cut to fit.
const (
	maxNameRunes = 60
	nameEllipsis = "…"
)

var (
	errBadHostPath = errors.New("bad host path")
)

// Store keeps the sessions, the tickets and the instances. An unknown ID
// is an error that wraps model.ErrNotFound.
type Store interface {
	// Update runs change in one write transaction. If change returns an
	// error, nothing is written.
	Update(ctx context.Context, change func() error) error

	SessionByID(ctx context.Context, sessionID model.SessionID) (model.Session, error)
	TicketWithSessions(ctx context.Context, ticketID model.TicketID) (model.Ticket, []model.Session, error)
	// LiveSessions returns the sessions that have an instance.
	LiveSessions(ctx context.Context) ([]model.Session, error)

	AddInstance(ctx context.Context, instance model.Instance) error
	AddSession(ctx context.Context, session model.Session) error
	UpdateSession(ctx context.Context, session model.Session) error
}

// Bridges makes the bridge directories of new instances.
type Bridges interface {
	// CreateBridge creates the bridge directory of the instance with an
	// empty log and the settings of the container. It returns the path of
	// the directory on the host. An existing directory is an error.
	CreateBridge(instanceID model.InstanceID, settings ContainerSettings) (string, error)
}

// ContainerSettings are the values that the commands inside the
// container of an instance read from its bridge directory.
//
// TODO(design): how the Jira address and the account email reach the container. A file in the bridge directory needs no change of curb. Is it the right way?
type ContainerSettings struct {
	// JiraURL is the base address for Jira API calls.
	JiraURL string
	// JiraUser is the account email that goes with the Jira token.
	JiraUser string
}

// Windows opens the tmux windows of instances.
type Windows interface {
	// OpenWindow opens a tagged window that runs the command of the
	// window. The window stays open if the command fails. An open window
	// of the same instance is an error.
	OpenWindow(ctx context.Context, window Window) error
}

// Window describes the window of a new instance.
type Window struct {
	InstanceID model.InstanceID
	// TicketID selects the tmux session of the window. NoTicket means a new
	// tmux session of its own.
	TicketID model.TicketID
	WorkDir  string
	// SessionID names the session that the instance starts or resumes.
	SessionID model.SessionID
	// IsResume is true when the instance resumes a stopped session.
	IsResume bool
	// Command is the program and its arguments. It has no shell around it.
	Command []string
}

// Config holds the values that every start of an instance needs. All
// paths are absolute paths on the host.
type Config struct {
	// InstanceCommand is the program that starts the container and its
	// first arguments, for example "curb" and "claude".
	InstanceCommand []string
	// BinaryPath is the "mm" binary.
	BinaryPath string
	// PluginDir holds the files of the Claude Code plugin.
	PluginDir string
	// JiraTokenPath is the file that holds the Jira token.
	JiraTokenPath string
	// JiraURL is the base address for Jira API calls.
	JiraURL string
	// JiraUser is the account email that goes with the Jira token.
	JiraUser string
}

// Launcher starts and resumes instances.
type Launcher struct {
	config  Config
	store   Store
	bridges Bridges
	windows Windows
}

// New returns a launcher. Every value of the config is required. A host
// path must be absolute and must not hold a colon.
func New(config Config, store Store, bridges Bridges, windows Windows) (*Launcher, error) {
	switch {
	case len(config.InstanceCommand) == 0 || config.InstanceCommand[0] == "":
		return nil, fmt.Errorf("%w: instance command", model.ErrMissingInput)
	case config.JiraURL == "":
		return nil, fmt.Errorf("%w: Jira address", model.ErrMissingInput)
	case config.JiraUser == "":
		return nil, fmt.Errorf("%w: Jira account email", model.ErrMissingInput)
	}
	for _, setting := range []struct{ name, path string }{
		{"binary path", config.BinaryPath},
		{"plugin directory", config.PluginDir},
		{"Jira token path", config.JiraTokenPath},
	} {
		err := checkHostPath(setting.name, setting.path)
		if err != nil {
			return nil, err
		}
	}
	return &Launcher{config: config, store: store, bridges: bridges, windows: windows}, nil
}

// Start starts a new session in a new instance and returns the instance.
// The ticket must be in the store. NoTicket starts a free session. A
// prompt that is not empty is the first message of the session.
//
// If the window opens and the write of the model fails, the window runs
// without a session in the model.
func (l *Launcher) Start(ctx context.Context, workDir string, ticketID model.TicketID, prompt string, now time.Time) (model.InstanceID, error) {
	sessionID := newSessionID()
	instanceID := newInstanceID()
	err := l.store.Update(ctx, func() error {
		name, err := l.newSessionNameByID(ctx, ticketID)
		if err != nil {
			return err
		}
		session, instance, err := model.NewSession(sessionID, workDir, ticketID, name, instanceID, now)
		if err != nil {
			return err
		}
		err = l.store.AddInstance(ctx, instance)
		if err != nil {
			return err
		}
		err = l.store.AddSession(ctx, session)
		if err != nil {
			return err
		}
		return l.openInstance(ctx, Window{InstanceID: instanceID, TicketID: ticketID, WorkDir: workDir, SessionID: sessionID}, claudeStart{name: name, prompt: prompt})
	})
	if err != nil {
		return "", fmt.Errorf("start a session in %q: %w", workDir, err)
	}
	return instanceID, nil
}

// Resume gives a stopped session a new instance and returns the instance.
// For a live session it opens no window and returns the instance of the
// session.
func (l *Launcher) Resume(ctx context.Context, sessionID model.SessionID, now time.Time) (model.InstanceID, error) {
	var instanceID model.InstanceID
	err := l.store.Update(ctx, func() error {
		session, err := l.store.SessionByID(ctx, sessionID)
		if err != nil {
			return err
		}
		if session.IsLive() {
			instanceID = session.InstanceID
			return nil
		}
		instanceID = newInstanceID()
		instance, err := session.Resume(instanceID, now)
		if err != nil {
			return err
		}
		err = l.store.AddInstance(ctx, instance)
		if err != nil {
			return err
		}
		err = l.store.UpdateSession(ctx, session)
		if err != nil {
			return err
		}
		return l.openInstance(ctx, Window{InstanceID: instanceID, TicketID: session.TicketID, WorkDir: session.WorkDir, SessionID: sessionID, IsResume: true}, claudeStart{})
	})
	if err != nil {
		return "", fmt.Errorf("resume session %q: %w", sessionID, err)
	}
	return instanceID, nil
}

// NewPendingSession returns a pending session for a new ticket. A ticket
// without an ID gives a free session. The prompt can be empty.
func NewPendingSession(ticket model.Ticket, workDir, prompt string, now time.Time) (model.Session, error) {
	return model.NewPendingSession(newSessionID(), workDir, ticket.ID, newSessionName(ticket, nil), prompt, now)
}

// StartPending starts a pending session in a new instance and returns the
// instance. For a live session it opens no window and returns the instance
// of the session. If maxLive or more sessions are live, the error wraps
// model.ErrSessionLimit.
//
// After an error a window can stay open without a session in the model. A
// later StartPending fails while that window is open.
func (l *Launcher) StartPending(ctx context.Context, sessionID model.SessionID, maxLive int, now time.Time) (model.InstanceID, error) {
	var instanceID model.InstanceID
	err := l.store.Update(ctx, func() error {
		session, err := l.store.SessionByID(ctx, sessionID)
		if err != nil {
			return err
		}
		if session.IsLive() {
			instanceID = session.InstanceID
			return nil
		}
		live, err := l.store.LiveSessions(ctx)
		if err != nil {
			return err
		}
		if len(live) >= maxLive {
			return fmt.Errorf("%w: %d live sessions, at most %d allowed", model.ErrSessionLimit, len(live), maxLive)
		}
		instanceID = firstInstanceID(sessionID)
		instance, err := session.StartPending(instanceID, now)
		if err != nil {
			return err
		}
		err = l.store.AddInstance(ctx, instance)
		if err != nil {
			return err
		}
		err = l.store.UpdateSession(ctx, session)
		if err != nil {
			return err
		}
		return l.openInstance(ctx, Window{InstanceID: instanceID, TicketID: session.TicketID, WorkDir: session.WorkDir, SessionID: sessionID}, claudeStart{name: session.Name, prompt: session.InitialPrompt})
	})
	if err != nil {
		return "", fmt.Errorf("start pending session %q: %w", sessionID, err)
	}
	return instanceID, nil
}

// claudeStart holds the session name and the first message that a new
// session passes to Claude Code. A resume passes neither.
type claudeStart struct {
	name   string
	prompt string
}

func (l *Launcher) openInstance(ctx context.Context, window Window, start claudeStart) error {
	bridgeDir, err := l.bridges.CreateBridge(window.InstanceID, ContainerSettings{
		JiraURL:  l.config.JiraURL,
		JiraUser: l.config.JiraUser,
	})
	if err != nil {
		return err
	}
	err = checkHostPath("bridge directory", bridgeDir)
	if err != nil {
		return err
	}
	window.Command = l.command(bridgeDir, window, start)
	return l.windows.OpenWindow(ctx, window)
}

func (l *Launcher) command(bridgeDir string, window Window, start claudeStart) []string {
	sessionFlag := SessionIDFlag
	if window.IsResume {
		sessionFlag = ResumeFlag
	}
	command := append([]string{}, l.config.InstanceCommand...)
	command = append(command,
		MountFlag, mount(bridgeDir, ContainerBridgeDir, ReadWriteMode),
		MountFlag, mount(l.config.PluginDir, ContainerPluginDir, ReadOnlyMode),
		MountFlag, mount(l.config.BinaryPath, ContainerBinaryPath, ReadOnlyMode),
		MountFlag, mount(l.config.JiraTokenPath, ContainerJiraTokenPath, ReadOnlyMode),
		ArgumentSeparator,
		PluginDirFlag, ContainerPluginDir,
		sessionFlag, string(window.SessionID),
	)
	if start.name != "" {
		command = append(command, NameFlag+"="+start.name)
	}
	if start.prompt != "" {
		command = append(command, ArgumentSeparator, start.prompt)
	}
	return command
}

func (l *Launcher) newSessionNameByID(ctx context.Context, ticketID model.TicketID) (string, error) {
	if ticketID == model.NoTicket {
		return "", nil
	}
	ticket, sessions, err := l.store.TicketWithSessions(ctx, ticketID)
	if err != nil {
		return "", err
	}
	return newSessionName(ticket, sessions), nil
}

// newSessionName returns a name that none of the sessions has. The name is
// empty if the title has no visible text.
func newSessionName(ticket model.Ticket, sessions []model.Session) string {
	title := cleanTitle(ticket.Title)
	if title == "" {
		return ""
	}
	taken := map[string]bool{}
	for _, session := range sessions {
		taken[session.Name] = true
	}
	name := numberedName(title, "")
	for number := 2; taken[name]; number++ {
		name = numberedName(title, fmt.Sprintf(" (%d)", number))
	}
	return name
}

// numberedName cuts the title so that the name fits maxNameRunes. The
// suffix must be ASCII.
func numberedName(title, suffix string) string {
	room := maxNameRunes - len(suffix)
	runes := []rune(title)
	if len(runes) > room {
		title = strings.TrimRight(string(runes[:room-1]), " ") + nameEllipsis
	}
	return title + suffix
}

// cleanTitle turns a ticket title into one line of visible text.
func cleanTitle(title string) string {
	visible := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsGraphic(r) {
			return r
		}
		return -1
	}, title)
	return strings.Join(strings.Fields(visible), " ")
}

func mount(hostPath, containerPath, mode string) string {
	return strings.Join([]string{hostPath, containerPath, mode}, mountSeparator)
}

func checkHostPath(name, path string) error {
	switch {
	case path == "":
		return fmt.Errorf("%w: %s", model.ErrMissingInput, name)
	case !filepath.IsAbs(path):
		return fmt.Errorf("%w: %s %q is not absolute", errBadHostPath, name, path)
	case strings.Contains(path, mountSeparator):
		return fmt.Errorf("%w: %s %q holds %q", errBadHostPath, name, path, mountSeparator)
	}
	return nil
}

// newSessionID returns a random UUID of version 4. Claude Code takes only
// a UUID as the ID of a new session.
func newSessionID() model.SessionID {
	var uuid [16]byte
	_, _ = rand.Read(uuid[:])
	uuid[6] = uuid[6]&0x0f | 0x40
	uuid[8] = uuid[8]&0x3f | 0x80
	text := hex.EncodeToString(uuid[:])
	return model.SessionID(text[0:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:32])
}

// firstInstanceID returns the ID of the first instance of a pending
// session. It is the same for each try to start the session.
func firstInstanceID(sessionID model.SessionID) model.InstanceID {
	length := min(len(sessionID), hex.EncodedLen(instanceIDBytes))
	return model.InstanceID(sessionID[:length])
}

func newInstanceID() model.InstanceID {
	id := make([]byte, instanceIDBytes)
	_, _ = rand.Read(id)
	return model.InstanceID(hex.EncodeToString(id))
}
