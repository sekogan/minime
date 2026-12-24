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
// ArgumentSeparator ends the flags of Claude Code.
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
	errBadPrompt   = errors.New("bad prompt")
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
	// TicketID names the tmux session of the window. NoTicket means a free
	// session.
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

// New returns a launcher. It rejects a config with a missing value. It
// also rejects a host path that is not absolute or that holds a colon.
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
// The session starts in workDir. It is tied to the ticket unless the
// ticket is NoTicket. The ticket must be in the store.
//
// Start adds the session, creates the bridge directory and opens the
// window inside one Update of the store. If one of them fails, nothing is
// written. A bridge directory that Start created then stays until the
// next refresh removes it. If the window opens and the write of the
// model fails, the window runs without a session in the model.
//
// A session tied to a ticket gets a name from the cleaned ticket title.
// A number keeps it apart from the names of the other sessions of the
// ticket. Start stores the name in the model and passes it to Claude
// Code. A free session gets no name. A title that cleans to nothing
// gives no name, and the start still succeeds.
//
// A prompt that is not empty is the first message of the session. It
// stands after a second ArgumentSeparator. So Claude Code never reads it
// as a flag. The prompt does not change the name.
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

// Resume gives a stopped session a new instance and returns the
// instance. The session keeps its ID, its ticket and its directory. For
// a session that has an instance, Resume opens no window and returns
// that instance. Resume writes the model as Start does.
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

// NewPendingSession returns a pending session for a new ticket. It gets
// an ID and the name that Start gives to the first session of the ticket.
// A ticket without an ID gives a free session. The prompt can be empty. A
// prompt that ends in ";" is an error.
func NewPendingSession(ticket model.Ticket, workDir, prompt string, now time.Time) (model.Session, error) {
	if strings.HasSuffix(prompt, ";") {
		return model.Session{}, fmt.Errorf("%w: %q ends in %q", errBadPrompt, prompt, ";")
	}
	return model.NewPendingSession(newSessionID(), workDir, ticket.ID, newSessionName(ticket, nil), prompt, now)
}

// StartPending starts a pending session in a new instance and returns the
// instance. The session keeps its ID, its name and its initial prompt.
// For a session that has an instance, StartPending opens no window and
// returns that instance. If maxLive or more sessions are live, it returns
// an error that wraps model.ErrSessionLimit. NoLimit allows every start.
//
// After any error the session is still pending. A window can then stay
// open without a session in the model. A later StartPending fails while
// that window is open.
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

// newSessionNameByID returns the name for a new session of the stored
// ticket.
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

// newSessionName returns the name for a new session of the ticket.
// sessions are the other sessions of the ticket.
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

// numberedName returns the title with the ASCII suffix. It cuts the title
// so that the name fits maxNameRunes.
func numberedName(title, suffix string) string {
	room := maxNameRunes - len(suffix)
	runes := []rune(title)
	if len(runes) > room {
		title = strings.TrimRight(string(runes[:room-1]), " ") + nameEllipsis
	}
	return title + suffix
}

// cleanTitle turns a ticket title into one line of visible text. It drops
// characters that are not visible and joins runs of white space into one
// space. The result does not end in ";" because tmux reads such an
// argument as the end of a command.
func cleanTitle(title string) string {
	visible := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsGraphic(r) {
			return r
		}
		return -1
	}, title)
	return strings.TrimRight(strings.Join(strings.Fields(visible), " "), "; ")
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
