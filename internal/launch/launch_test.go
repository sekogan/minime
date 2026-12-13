package launch

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	bridgeRoot     = "/data/bridges"
	testWorkDir    = "/work"
	testTicketID   = model.TicketID("PROJ-1234")
	stoppedSession = model.SessionID("2ab00538-0000-4000-8000-000000000001")
	liveSession    = model.SessionID("2ab00538-0000-4000-8000-000000000002")
	liveInstance   = model.InstanceID("k3f9")
)

var (
	errInjected     = errors.New("injected failure")
	uuidPattern     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	instancePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

func at(minute int) time.Time {
	return time.Date(2026, 12, 11, 10, minute, 0, 0, time.UTC)
}

func testConfig() Config {
	return Config{
		InstanceCommand: []string{"curb", "claude"},
		BinaryPath:      "/home/user/.local/bin/mm",
		PluginDir:       "/data/plugin",
		JiraTokenPath:   "/home/user/.config/jira-token",
		JiraURL:         "https://api.atlassian.com/ex/jira/cloud-id",
		JiraUser:        "user@example.com",
	}
}

type fakeStore struct {
	tickets    []model.Ticket
	sessions   []model.Session
	isUpdating bool
	writeErr   error
}

func (s *fakeStore) Update(_ context.Context, change func(*model.Model) error) error {
	loaded, err := model.New(s.tickets, s.sessions)
	if err != nil {
		return err
	}
	s.isUpdating = true
	err = change(loaded)
	s.isUpdating = false
	if err != nil {
		return err
	}
	if s.writeErr != nil {
		return s.writeErr
	}
	s.tickets = loaded.Tickets()
	s.sessions = loaded.Sessions()
	return nil
}

func (s *fakeStore) sessionOf(t *testing.T, instance model.InstanceID) model.Session {
	t.Helper()
	for _, session := range s.sessions {
		if session.InstanceID == instance {
			return session
		}
	}
	require.Failf(t, "no session", "instance %q", instance)
	return model.Session{}
}

type fakeBridges struct {
	store         *fakeStore
	created       []model.InstanceID
	settings      []ContainerSettings
	isOutsideLock bool
	err           error
}

func (b *fakeBridges) CreateBridge(instance model.InstanceID, settings ContainerSettings) (string, error) {
	if !b.store.isUpdating {
		b.isOutsideLock = true
	}
	if b.err != nil {
		return "", b.err
	}
	b.created = append(b.created, instance)
	b.settings = append(b.settings, settings)
	return filepath.Join(bridgeRoot, string(instance)), nil
}

type fakeWindows struct {
	store         *fakeStore
	opened        []Window
	isOutsideLock bool
	err           error
}

func (w *fakeWindows) OpenWindow(_ context.Context, window Window) error {
	if !w.store.isUpdating {
		w.isOutsideLock = true
	}
	if w.err != nil {
		return w.err
	}
	w.opened = append(w.opened, window)
	return nil
}

type fixture struct {
	store    *fakeStore
	bridges  *fakeBridges
	windows  *fakeWindows
	launcher *Launcher
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	store := &fakeStore{
		tickets: []model.Ticket{{ID: testTicketID, Title: "Fix timeout", Type: "Bug"}},
		sessions: []model.Session{
			{ID: stoppedSession, TicketID: testTicketID, WorkDir: "/work/stopped", State: model.StateStopped, StateSince: at(0)},
			{ID: liveSession, WorkDir: testWorkDir, State: model.StateWorking, StateSince: at(0), InstanceID: liveInstance, LogOffset: 7},
		},
	}
	f := fixture{store: store, bridges: &fakeBridges{store: store}, windows: &fakeWindows{store: store}}
	launcher, err := New(testConfig(), f.store, f.bridges, f.windows)
	require.NoError(t, err)
	f.launcher = launcher
	return f
}

func (f fixture) requireBridgeAndWindowInsideTheUpdate(t *testing.T) {
	t.Helper()
	require.False(t, f.bridges.isOutsideLock, "the bridge directory was created outside the update")
	require.False(t, f.windows.isOutsideLock, "the window was opened outside the update")
}

// claudeArguments returns the arguments after the separator.
func claudeArguments(t *testing.T, command []string) []string {
	t.Helper()
	separator := slices.Index(command, ArgumentSeparator)
	require.GreaterOrEqual(t, separator, 0, "%q", command)
	return command[separator+1:]
}

// mounts returns the mounts of the command by their container path.
func mounts(t *testing.T, command []string) map[string]string {
	t.Helper()
	found := map[string]string{}
	separator := slices.Index(command, ArgumentSeparator)
	for i, argument := range command[:separator] {
		if argument != MountOption {
			continue
		}
		require.Less(t, i+1, separator, "%q", command)
		fields := strings.Split(command[i+1], mountSeparator)
		require.Len(t, fields, 3, "%q", command[i+1])
		require.NotContains(t, found, fields[1], "two mounts at one path")
		found[fields[1]] = fields[0] + mountSeparator + fields[2]
	}
	return found
}

func requireMounts(t *testing.T, command []string, bridgeDir string) {
	t.Helper()
	config := testConfig()
	require.Equal(t, map[string]string{
		ContainerBridgeDirectory: bridgeDir + mountSeparator + ReadWriteMode,
		ContainerPluginDirectory: config.PluginDir + mountSeparator + ReadOnlyMode,
		ContainerBinaryPath:      config.BinaryPath + mountSeparator + ReadOnlyMode,
		ContainerJiraTokenPath:   config.JiraTokenPath + mountSeparator + ReadOnlyMode,
	}, mounts(t, command))
}

// requireJiraSettings checks that the one bridge directory got the Jira
// settings of the config.
func requireJiraSettings(t *testing.T, settings []ContainerSettings) {
	t.Helper()
	config := testConfig()
	require.Equal(t, []ContainerSettings{{JiraURL: config.JiraURL, JiraUser: config.JiraUser}}, settings)
}

func TestStartAddsTheSessionAndOpensItsWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	instance, err := f.launcher.Start(context.Background(), testWorkDir, testTicketID, at(5))
	require.NoError(t, err)
	f.requireBridgeAndWindowInsideTheUpdate(t)

	session := f.store.sessionOf(t, instance)
	require.Regexp(t, uuidPattern, string(session.ID))
	require.Regexp(t, instancePattern, string(instance))
	require.Equal(t, testTicketID, session.TicketID)
	require.Equal(t, testWorkDir, session.WorkDir)
	require.Equal(t, at(5), session.LastSeenAt)
	require.Equal(t, []model.InstanceID{instance}, f.bridges.created)
	requireJiraSettings(t, f.bridges.settings)

	require.Len(t, f.windows.opened, 1)
	window := f.windows.opened[0]
	require.Equal(t, instance, window.Instance)
	require.Equal(t, testTicketID, window.Ticket)
	require.Equal(t, testWorkDir, window.WorkDir)
	require.Equal(t, session.ID, window.Session)
	require.False(t, window.IsResume)
	require.Equal(t, testConfig().InstanceCommand, window.Command[:len(testConfig().InstanceCommand)])
	requireMounts(t, window.Command, filepath.Join(bridgeRoot, string(instance)))
	require.Equal(t, []string{PluginDirOption, ContainerPluginDirectory, SessionIDOption, string(session.ID)},
		claudeArguments(t, window.Command))
}

func TestEachStartGetsNewIDs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, at(5))
	require.NoError(t, err)
	second, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, at(5))
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	require.NotEqual(t, f.store.sessionOf(t, first).ID, f.store.sessionOf(t, second).ID)
	require.Equal(t, model.NoTicket, f.windows.opened[0].Ticket)
}

func TestResumeGivesTheStoppedSessionANewInstance(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	instance, err := f.launcher.Resume(context.Background(), stoppedSession, at(5))
	require.NoError(t, err)
	f.requireBridgeAndWindowInsideTheUpdate(t)

	session := f.store.sessionOf(t, instance)
	require.Equal(t, stoppedSession, session.ID)
	require.True(t, session.IsLive())
	require.NotEqual(t, liveInstance, instance)
	require.Equal(t, []model.InstanceID{instance}, f.bridges.created)
	requireJiraSettings(t, f.bridges.settings)

	require.Len(t, f.windows.opened, 1)
	window := f.windows.opened[0]
	require.Equal(t, instance, window.Instance)
	require.Equal(t, testTicketID, window.Ticket)
	require.Equal(t, "/work/stopped", window.WorkDir)
	require.Equal(t, stoppedSession, window.Session)
	require.True(t, window.IsResume)
	requireMounts(t, window.Command, filepath.Join(bridgeRoot, string(instance)))
	require.Equal(t, []string{PluginDirOption, ContainerPluginDirectory, ResumeOption, string(stoppedSession)},
		claudeArguments(t, window.Command))
}

func TestResumeOfALiveSessionReturnsItsInstanceAndOpensNoWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before := slices.Clone(f.store.sessions)
	instance, err := f.launcher.Resume(context.Background(), liveSession, at(5))
	require.NoError(t, err)
	require.Equal(t, liveInstance, instance)
	require.Empty(t, f.bridges.created)
	require.Empty(t, f.windows.opened)
	require.Equal(t, before, f.store.sessions)
}

func TestWindowThatFailsToOpenWritesNothing(t *testing.T) {
	t.Parallel()
	for name, launch := range map[string]func(*Launcher) (model.InstanceID, error){
		"start": func(l *Launcher) (model.InstanceID, error) {
			return l.Start(context.Background(), testWorkDir, model.NoTicket, at(5))
		},
		"resume": func(l *Launcher) (model.InstanceID, error) {
			return l.Resume(context.Background(), stoppedSession, at(5))
		},
	} {
		f := newFixture(t)
		f.windows.err = errInjected
		before := slices.Clone(f.store.sessions)
		instance, err := launch(f.launcher)
		require.ErrorIs(t, err, errInjected, name)
		require.Empty(t, instance, name)
		require.Equal(t, before, f.store.sessions, name)
		require.Len(t, f.bridges.created, 1, name)
	}
}

func TestBridgeThatFailsOpensNoWindowAndWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.bridges.err = errInjected
	before := slices.Clone(f.store.sessions)
	_, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, at(5))
	require.ErrorIs(t, err, errInjected)
	require.Empty(t, f.windows.opened)
	require.Equal(t, before, f.store.sessions)
}

func TestSessionThatTheModelRejectsGetsNoWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.launcher.Start(context.Background(), testWorkDir, "PROJ-9999", at(5))
	require.ErrorIs(t, err, model.ErrUnknownTicket)
	_, err = f.launcher.Start(context.Background(), "", model.NoTicket, at(5))
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, err = f.launcher.Resume(context.Background(), "2ab00538-0000-4000-8000-000000000009", at(5))
	require.ErrorIs(t, err, model.ErrUnknownSession)
	require.Empty(t, f.bridges.created)
	require.Empty(t, f.windows.opened)
}

func TestNewRejectsAMissingOrBadSetting(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Config){
		"no command":        func(c *Config) { c.InstanceCommand = nil },
		"empty program":     func(c *Config) { c.InstanceCommand = []string{""} },
		"no binary":         func(c *Config) { c.BinaryPath = "" },
		"no plugin":         func(c *Config) { c.PluginDir = "" },
		"no token":          func(c *Config) { c.JiraTokenPath = "" },
		"no Jira address":   func(c *Config) { c.JiraURL = "" },
		"no Jira user":      func(c *Config) { c.JiraUser = "" },
		"relative binary":   func(c *Config) { c.BinaryPath = "bin/mm" },
		"colon in a plugin": func(c *Config) { c.PluginDir = "/data/a:b" },
	} {
		config := testConfig()
		change(&config)
		_, err := New(config, &fakeStore{}, &fakeBridges{}, &fakeWindows{})
		require.Error(t, err, name)
	}
}

func TestBridgeDirectoryThatCannotBeMountedOpensNoWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	launcher, err := New(testConfig(), f.store, relativeBridges{}, f.windows)
	require.NoError(t, err)
	_, err = launcher.Start(context.Background(), testWorkDir, model.NoTicket, at(5))
	require.ErrorIs(t, err, errBadHostPath)
	require.Empty(t, f.windows.opened)
}

type relativeBridges struct{}

func (relativeBridges) CreateBridge(instance model.InstanceID, _ ContainerSettings) (string, error) {
	return filepath.Join("bridges", string(instance)), nil
}
