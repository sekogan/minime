package launch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	bridgesDir     = "/data/bridges"
	testWorkDir    = "/work"
	testTicketID   = model.TicketID("PROJ-1234")
	stoppedSession = model.SessionID("2ab00538-0000-4000-8000-000000000001")
	liveSession    = model.SessionID("2ab00538-0000-4000-8000-000000000002")
	pendingSession = model.SessionID("7cd11649-0000-4000-8000-000000000003")
	liveInstance   = model.InstanceID("k3f9")
)

var (
	errInjected     = errors.New("injected failure")
	uuidPattern     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	uuidPattern5    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-5[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	instancePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

func at(minute int) time.Time {
	return time.Date(2026, 12, 11, 10, minute, 0, 0, time.UTC)
}

func testConfig(t *testing.T) Config {
	t.Helper()
	return Config{
		StartCommand: mustParseStartCommand(t, containerCommand),
		BinaryPath:   "/home/user/.local/bin/mm",
		PluginDir:    "/data/plugin",
		HomeDir:      "/home/user",
	}
}

// fakeStore keeps everything in memory. It checks the first values of a
// test. It checks the values at the end of each Update.
// A session must find its ticket and its instance. An instance must find
// its foreground session.
type fakeStore struct {
	tickets    map[model.TicketID]model.Ticket
	instances  map[model.InstanceID]model.Instance
	sessions   map[model.SessionID]model.Session
	bucket     model.StartBucket
	failures   model.StartFailures
	isUpdating bool
	// writeErr fails each write. commitErr fails the end of an Update.
	writeErr  error
	commitErr error
	// isEachIDStored makes the ID of each new session a stored one.
	isEachIDStored bool
}

func (s *fakeStore) Update(_ context.Context, change func() error) error {
	before := *s
	s.tickets, s.instances, s.sessions = maps.Clone(s.tickets), maps.Clone(s.instances), maps.Clone(s.sessions)
	s.isUpdating = true
	err := cmp.Or(change(), s.commitErr, s.check())
	s.isUpdating = false
	if err != nil {
		*s = before
	}
	return err
}

func (s *fakeStore) SessionByID(_ context.Context, id model.SessionID) (model.Session, error) {
	session, ok := s.sessions[id]
	if !ok {
		return model.Session{}, fmt.Errorf("session %q: %w", id, model.ErrNotFound)
	}
	return session, nil
}

func (s *fakeStore) Instances(context.Context) ([]model.Instance, error) {
	return slices.Collect(maps.Values(s.instances)), nil
}

func (s *fakeStore) StartBucket(context.Context) (model.StartBucket, error) {
	return s.bucket, nil
}

func (s *fakeStore) UpdateStartBucket(_ context.Context, bucket model.StartBucket) error {
	s.bucket = bucket
	return s.writeErr
}

func (s *fakeStore) StartFailures(context.Context) (model.StartFailures, error) {
	return s.failures, nil
}

func (s *fakeStore) UpdateStartFailures(_ context.Context, failures model.StartFailures) error {
	s.failures = failures
	return s.writeErr
}

func (s *fakeStore) TicketByID(ctx context.Context, id model.TicketID) (model.Ticket, error) {
	ticket, _, err := s.TicketWithSessions(ctx, id)
	return ticket, err
}

func (s *fakeStore) UpdateTicket(ctx context.Context, ticket model.Ticket) error {
	_, err := s.TicketByID(ctx, ticket.ID)
	s.tickets[ticket.ID] = ticket
	return cmp.Or(s.writeErr, err)
}

func (s *fakeStore) TicketWithSessions(_ context.Context, id model.TicketID) (model.Ticket, []model.Session, error) {
	ticket, ok := s.tickets[id]
	if !ok {
		return model.Ticket{}, nil, fmt.Errorf("ticket %q: %w", id, model.ErrNotFound)
	}
	var sessions []model.Session
	for _, session := range s.sessions {
		if session.TicketID == id {
			sessions = append(sessions, session)
		}
	}
	return ticket, sessions, nil
}

func (s *fakeStore) AddInstance(_ context.Context, instance model.Instance) error {
	return cmp.Or(s.writeErr, add(s.instances, instance.ID, instance))
}

func (s *fakeStore) AddSession(_ context.Context, session model.Session) error {
	if s.isEachIDStored {
		s.sessions[session.ID] = newSession(session.ID, "")
	}
	return cmp.Or(s.writeErr, add(s.sessions, session.ID, session))
}

func (s *fakeStore) UpdateSession(ctx context.Context, session model.Session) error {
	_, err := s.SessionByID(ctx, session.ID)
	s.sessions[session.ID] = session
	return cmp.Or(s.writeErr, err)
}

func add[ID ~string, Object any](stored map[ID]Object, id ID, object Object) error {
	if _, ok := stored[id]; ok {
		return fmt.Errorf("%q: %w", id, model.ErrAlreadyExists)
	}
	stored[id] = object
	return nil
}

// put stores the sessions before a test starts. Each live session gets an
// instance of its own.
func (s *fakeStore) put(t *testing.T, sessions ...model.Session) {
	t.Helper()
	for _, session := range sessions {
		s.sessions[session.ID] = session
		if session.IsLive() {
			s.instances[session.InstanceID] = model.Instance{ID: session.InstanceID, ForegroundSessionID: session.ID}
		}
	}
	require.NoError(t, s.check())
}

func (s *fakeStore) check() error {
	for _, ticket := range s.tickets {
		if err := ticket.Validate(); err != nil {
			return err
		}
	}
	for id, session := range s.sessions {
		if err := session.Validate(); err != nil {
			return err
		}
		if _, ok := s.tickets[session.TicketID]; !ok && !session.IsFree() {
			return fmt.Errorf("ticket of session %q: %w", id, model.ErrNotFound)
		}
		if _, ok := s.instances[session.InstanceID]; !ok && session.IsLive() {
			return fmt.Errorf("instance of session %q: %w", id, model.ErrNotFound)
		}
	}
	for id, instance := range s.instances {
		if err := instance.Validate(); err != nil {
			return err
		}
		foregroundID := instance.ForegroundSessionID
		if foregroundID != "" && s.sessions[foregroundID].InstanceID != id {
			return fmt.Errorf("foreground session of instance %q: %w", id, model.ErrNotFound)
		}
	}
	return nil
}

func (s *fakeStore) sessionOf(t *testing.T, instanceID model.InstanceID) model.Session {
	t.Helper()
	for _, session := range s.sessions {
		if session.InstanceID == instanceID {
			return session
		}
	}
	require.Failf(t, "no session", "instance %q", instanceID)
	return model.Session{}
}

type fakeBridges struct {
	store         *fakeStore
	created       []model.InstanceID
	isOutsideLock bool
	err           error
}

func (b *fakeBridges) BridgeDir(instanceID model.InstanceID) (string, error) {
	return filepath.Join(bridgesDir, string(instanceID)), nil
}

func (b *fakeBridges) CreateBridge(instanceID model.InstanceID) (string, error) {
	if !b.store.isUpdating {
		b.isOutsideLock = true
	}
	if b.err != nil {
		return "", b.err
	}
	b.created = append(b.created, instanceID)
	return filepath.Join(bridgesDir, string(instanceID)), nil
}

type fakeWindows struct {
	store         *fakeStore
	opened        []Window
	isOutsideLock bool
	err           error
	// programErr is the error of CheckProgram.
	programErr error
}

func (w *fakeWindows) CheckProgram(Window) error {
	return w.programErr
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

// newSession returns a valid session. It is ready in the instance. Without
// an instance it is stopped.
func newSession(id model.SessionID, instanceID model.InstanceID) model.Session {
	session := model.Session{ID: id, WorkDir: testWorkDir, State: model.StateReady, StateSince: at(0), LastSeenAt: at(0), InstanceID: instanceID}
	if instanceID == "" {
		session.State = model.StateStopped
	}
	return session
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	store := &fakeStore{
		tickets:   map[model.TicketID]model.Ticket{testTicketID: {ID: testTicketID, Title: "Fix timeout", Type: "Bug"}},
		instances: map[model.InstanceID]model.Instance{},
		sessions:  map[model.SessionID]model.Session{},
	}
	stopped := newSession(stoppedSession, "")
	stopped.TicketID, stopped.WorkDir = testTicketID, "/work/stopped"
	pending, err := model.NewPendingSession(pendingSession, "/work/pending", model.NoTicket, "given", "do it", "", at(1))
	require.NoError(t, err)
	store.put(t, newSession(liveSession, liveInstance), stopped, pending)
	f := fixture{store: store, bridges: &fakeBridges{store: store}, windows: &fakeWindows{store: store}}
	launcher, err := New(testConfig(t), f.store, f.bridges, f.windows)
	require.NoError(t, err)
	f.launcher = launcher
	return f
}

func (f fixture) requireBridgeAndWindowInsideTheUpdate(t *testing.T) {
	t.Helper()
	require.False(t, f.bridges.isOutsideLock, "the bridge directory was created outside the update")
	require.False(t, f.windows.isOutsideLock, "the window was opened outside the update")
}

func claudeArguments(t *testing.T, command []string) []string {
	t.Helper()
	program := slices.Index(command, "claude")
	require.GreaterOrEqual(t, program, 0, "%q", command)
	return command[program+1:]
}

// requireContainer checks the arguments before the ones of Claude Code and the
// environment.
func requireContainer(t *testing.T, window Window, bridgeDir string) {
	t.Helper()
	config := testConfig(t)
	env := []string{"MINIME_BRIDGE_DIR=" + bridgeDir, "CLAUDE_CODE_DISABLE_AGENT_VIEW=1"}
	require.Equal(t, env, window.Env)
	want := []string{
		"run", "--workdir", window.WorkDir,
		"--mount", bridgeDir + ":rw", "--mount", config.PluginDir + ":ro", "--mount", config.BinaryPath + ":ro",
		"--env", env[0], "--env", env[1], "--", "claude",
	}
	require.Equal(t, want, window.Command[:len(want)])
}

func TestStartAddsTheSessionAndOpensItsWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	instanceID, err := f.launcher.Start(context.Background(), testWorkDir, testTicketID, "", at(5))
	require.NoError(t, err)
	f.requireBridgeAndWindowInsideTheUpdate(t)

	session := f.store.sessionOf(t, instanceID)
	require.Regexp(t, uuidPattern, string(session.ID))
	require.Regexp(t, instancePattern, string(instanceID))
	require.Equal(t, testTicketID, session.TicketID)
	require.Equal(t, testWorkDir, session.WorkDir)
	require.Equal(t, "Fix timeout", session.Name)
	require.Equal(t, at(5), session.LastSeenAt)
	require.Equal(t, []model.InstanceID{instanceID}, f.bridges.created)

	require.Len(t, f.windows.opened, 1)
	window := f.windows.opened[0]
	require.Equal(t, instanceID, window.InstanceID)
	require.Equal(t, testTicketID, window.TicketID)
	require.Equal(t, testWorkDir, window.WorkDir)
	require.Equal(t, session.ID, window.SessionID)
	require.False(t, window.IsResume)
	requireContainer(t, window, filepath.Join(bridgesDir, string(instanceID)))
	require.Equal(t, []string{PluginDirFlag, testConfig(t).PluginDir, SessionIDFlag, string(session.ID), NameFlag + "=Fix timeout"},
		claudeArguments(t, window.Command))
}

func TestStartAndResumePutTheSessionInTheForeground(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	started, err := f.launcher.Start(context.Background(), testWorkDir, testTicketID, "", at(5))
	require.NoError(t, err)
	want := model.Instance{ID: started, ForegroundSessionID: f.store.sessionOf(t, started).ID}
	require.Equal(t, want, f.store.instances[started])
	resumed, err := f.launcher.Resume(context.Background(), stoppedSession, at(5))
	require.NoError(t, err)
	require.Equal(t, model.Instance{ID: resumed, ForegroundSessionID: stoppedSession}, f.store.instances[resumed])
}

func TestEachStartGetsNewIDs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
	require.NoError(t, err)
	second, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	require.NotEqual(t, f.store.sessionOf(t, first).ID, f.store.sessionOf(t, second).ID)
	require.Equal(t, model.NoTicket, f.windows.opened[0].TicketID)
}

func TestResumeGivesTheStoppedSessionANewInstance(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	instanceID, err := f.launcher.Resume(context.Background(), stoppedSession, at(5))
	require.NoError(t, err)
	f.requireBridgeAndWindowInsideTheUpdate(t)

	session := f.store.sessionOf(t, instanceID)
	require.Equal(t, stoppedSession, session.ID)
	require.True(t, session.IsLive())
	require.NotEqual(t, liveInstance, instanceID)
	require.Equal(t, []model.InstanceID{instanceID}, f.bridges.created)

	require.Len(t, f.windows.opened, 1)
	window := f.windows.opened[0]
	require.Equal(t, instanceID, window.InstanceID)
	require.Equal(t, testTicketID, window.TicketID)
	require.Equal(t, "/work/stopped", window.WorkDir)
	require.Equal(t, stoppedSession, window.SessionID)
	require.True(t, window.IsResume)
	requireContainer(t, window, filepath.Join(bridgesDir, string(instanceID)))
	require.Equal(t, []string{PluginDirFlag, testConfig(t).PluginDir, ResumeFlag, string(stoppedSession)},
		claudeArguments(t, window.Command))
}

func TestResumeOfALiveSessionReturnsItsInstanceAndOpensNoWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before := maps.Clone(f.store.sessions)
	instanceID, err := f.launcher.Resume(context.Background(), liveSession, at(5))
	require.NoError(t, err)
	require.Equal(t, liveInstance, instanceID)
	require.Empty(t, f.bridges.created)
	require.Empty(t, f.windows.opened)
	require.Equal(t, before, f.store.sessions)
}

func TestWindowThatFailsToOpenWritesNothing(t *testing.T) {
	t.Parallel()
	for name, launch := range map[string]func(*Launcher) (model.InstanceID, error){
		"start": func(l *Launcher) (model.InstanceID, error) {
			return l.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
		},
		"resume": func(l *Launcher) (model.InstanceID, error) {
			return l.Resume(context.Background(), stoppedSession, at(5))
		},
		"start pending": func(l *Launcher) (model.InstanceID, error) {
			return l.StartPending(context.Background(), pendingSession, nil, at(5))
		},
	} {
		f := newFixture(t)
		f.windows.err = errInjected
		before := maps.Clone(f.store.sessions)
		instanceID, err := launch(f.launcher)
		require.ErrorIs(t, err, errInjected, name)
		require.Empty(t, instanceID, name)
		require.Equal(t, before, f.store.sessions, name)
		require.Len(t, f.bridges.created, 1, name)
	}
}

func TestFailedWriteOpensNoWindowAndFailedCommitWritesNothing(t *testing.T) {
	t.Parallel()
	for name, launch := range map[string]func(*Launcher) (model.InstanceID, error){
		"start": func(l *Launcher) (model.InstanceID, error) {
			return l.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
		},
		"resume": func(l *Launcher) (model.InstanceID, error) {
			return l.Resume(context.Background(), stoppedSession, at(5))
		},
		"start pending": func(l *Launcher) (model.InstanceID, error) {
			return l.StartPending(context.Background(), pendingSession, nil, at(5))
		},
	} {
		failedWrite, failedCommit := newFixture(t), newFixture(t)
		failedWrite.store.writeErr = errInjected
		failedCommit.store.commitErr = errInjected
		for _, f := range []fixture{failedWrite, failedCommit} {
			sessions, instances := maps.Clone(f.store.sessions), maps.Clone(f.store.instances)
			instanceID, err := launch(f.launcher)
			require.ErrorIs(t, err, errInjected, name)
			require.Empty(t, instanceID, name)
			require.Equal(t, sessions, f.store.sessions, name)
			require.Equal(t, instances, f.store.instances, name)
		}
		require.Empty(t, failedWrite.windows.opened, name)
		require.Len(t, failedCommit.windows.opened, 1, name)
	}
}

func TestStartWithAStoredSessionIDOverwritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.store.isEachIDStored = true
	before := maps.Clone(f.store.sessions)
	_, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
	require.ErrorIs(t, err, model.ErrAlreadyExists)
	require.Equal(t, before, f.store.sessions)
	require.Empty(t, f.windows.opened)
}

func TestBridgeThatFailsOpensNoWindowAndWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.bridges.err = errInjected
	before := maps.Clone(f.store.sessions)
	_, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
	require.ErrorIs(t, err, errInjected)
	require.Empty(t, f.windows.opened)
	require.Equal(t, before, f.store.sessions)
}

func TestSessionThatTheModelRejectsGetsNoWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.launcher.Start(context.Background(), testWorkDir, "PROJ-9999", "", at(5))
	require.ErrorIs(t, err, model.ErrNotFound)
	_, err = f.launcher.Start(context.Background(), "", model.NoTicket, "", at(5))
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, err = f.launcher.Resume(context.Background(), "2ab00538-0000-4000-8000-000000000009", at(5))
	require.ErrorIs(t, err, model.ErrNotFound)
	require.Empty(t, f.bridges.created)
	require.Empty(t, f.windows.opened)
}

func TestNewRejectsAMissingOrBadSetting(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Config){
		"no command":      func(c *Config) { c.StartCommand = StartCommand{} },
		"no binary":       func(c *Config) { c.BinaryPath = "" },
		"no plugin":       func(c *Config) { c.PluginDir = "" },
		"relative binary": func(c *Config) { c.BinaryPath = "bin/mm" },
		"no home":         func(c *Config) { c.HomeDir = "" },
		"relative home":   func(c *Config) { c.HomeDir = "home/user" },
		"relative plugin": func(c *Config) { c.PluginDir = "plugin" },
	} {
		config := testConfig(t)
		change(&config)
		_, err := New(config, &fakeStore{}, &fakeBridges{}, &fakeWindows{})
		require.Error(t, err, name)
	}
}

func TestRelativeBridgeDirectoryOpensNoWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	launcher, err := New(testConfig(t), f.store, &relativeBridges{}, f.windows)
	require.NoError(t, err)
	_, err = launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
	require.ErrorIs(t, err, errRelativePath)
	require.Empty(t, f.windows.opened)
}

type relativeBridges struct{ fakeBridges }

func (*relativeBridges) BridgeDir(instanceID model.InstanceID) (string, error) {
	return filepath.Join("bridges", string(instanceID)), nil
}

func nameArguments(command []string) []string {
	var found []string
	for _, argument := range command {
		if strings.HasPrefix(argument, NameFlag+"=") {
			found = append(found, argument)
		}
	}
	return found
}

func startedName(t *testing.T, f fixture) string {
	t.Helper()
	instanceID, err := f.launcher.Start(context.Background(), testWorkDir, testTicketID, "", at(5))
	require.NoError(t, err)
	window := f.windows.opened[len(f.windows.opened)-1]
	names := nameArguments(claudeArguments(t, window.Command))
	name := ""
	if len(names) > 0 {
		require.Len(t, names, 1)
		name = strings.TrimPrefix(names[0], NameFlag+"=")
	}
	require.Equal(t, name, f.store.sessionOf(t, instanceID).Name)
	return name
}

func withTitle(f fixture, title string) fixture {
	ticket := f.store.tickets[testTicketID]
	ticket.Title = title
	f.store.tickets[testTicketID] = ticket
	return f
}

func TestNoNameForAResumeOrAFreeSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.launcher.Resume(context.Background(), stoppedSession, at(5))
	require.NoError(t, err)
	free, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
	require.NoError(t, err)
	require.Empty(t, f.store.sessionOf(t, free).Name)
	require.Len(t, f.windows.opened, 2)
	for _, window := range f.windows.opened {
		require.Empty(t, nameArguments(window.Command))
	}
}

func TestTitleThatCleansToNothingGivesNoNameAndTheStartSucceeds(t *testing.T) {
	t.Parallel()
	for _, title := range []string{"", " \t\n", "\x1b\x07"} {
		f := withTitle(newFixture(t), title)
		require.Empty(t, startedName(t, f), "%q", title)
	}
}

func TestNameIsOneLineOfVisibleText(t *testing.T) {
	t.Parallel()
	for title, want := range map[string]string{
		"  Fix\tthe \n\n login\x1b[31m ": "Fix the login[31m",
		"Drop\u200b hidden\u0000 marks":  "Drop hidden marks",
		"Fix a; b; ":                     "Fix a; b;",
	} {
		f := withTitle(newFixture(t), title)
		require.Equal(t, want, startedName(t, f), "%q", title)
	}
}

func TestNameIsOneArgumentEvenForATitleThatLooksLikeAFlag(t *testing.T) {
	t.Parallel()
	f := withTitle(newFixture(t), "-x")
	_, err := f.launcher.Start(context.Background(), testWorkDir, testTicketID, "", at(5))
	require.NoError(t, err)
	arguments := claudeArguments(t, f.windows.opened[0].Command)
	require.Contains(t, arguments, NameFlag+"=-x")
	require.NotContains(t, arguments, "-x")
	require.NotContains(t, arguments, NameFlag)
}

func TestLongTitleIsCutAndKeepsTheNumber(t *testing.T) {
	t.Parallel()
	title := strings.Repeat("é", maxNameRunes+10)
	f := withTitle(newFixture(t), title)
	first := startedName(t, f)
	require.Equal(t, maxNameRunes, utf8.RuneCountInString(first))
	require.True(t, utf8.ValidString(first))
	require.True(t, strings.HasSuffix(first, nameEllipsis))
	second := startedName(t, f)
	require.Equal(t, maxNameRunes, utf8.RuneCountInString(second))
	require.True(t, strings.HasSuffix(second, nameEllipsis+" (2)"))
}

func TestCutDoesNotLeaveASpaceBeforeTheEllipsis(t *testing.T) {
	t.Parallel()
	title := strings.Repeat("a", maxNameRunes-2) + " " + strings.Repeat("b", 10)
	f := withTitle(newFixture(t), title)
	name := startedName(t, f)
	require.False(t, strings.HasSuffix(name, " "+nameEllipsis), "%q", name)
	require.LessOrEqual(t, utf8.RuneCountInString(name), maxNameRunes)
}

func TestNumberAvoidsTheNamesOfOtherSessionsOfTheTicket(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		names []string
		want  string
	}{
		"first":                {nil, "Fix timeout"},
		"second":               {[]string{"Fix timeout"}, "Fix timeout (2)"},
		"after a deleted one":  {[]string{"Fix timeout", "Fix timeout (3)"}, "Fix timeout (2)"},
		"after the first gone": {[]string{"Fix timeout (2)"}, "Fix timeout"},
		"renamed by the user":  {[]string{"My work", "Fix timeout"}, "Fix timeout (2)"},
		"without a name":       {[]string{""}, "Fix timeout"},
	} {
		f := newFixture(t)
		clear(f.store.instances)
		clear(f.store.sessions)
		for i, sessionName := range test.names {
			named := newSession(model.SessionID(fmt.Sprintf("2ab00538-0000-4000-8000-00000000010%d", i)), "")
			named.TicketID, named.Name = testTicketID, sessionName
			f.store.put(t, named)
		}
		require.Equal(t, test.want, startedName(t, f), name)
	}
}

func (f fixture) remove(t *testing.T, ticketID model.TicketID) {
	t.Helper()
	ticket, sessions, err := f.store.TicketWithSessions(context.Background(), ticketID)
	require.NoError(t, err)
	changed, err := ticket.Remove(sessions, at(2))
	require.NoError(t, err)
	f.store.tickets[ticketID] = ticket
	f.store.put(t, changed...)
}

func TestRemovedSessionsDoNotTakeNames(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	named := f.store.sessions[stoppedSession]
	named.Name = "Fix timeout"
	require.NoError(t, named.Remove(at(2)))
	f.store.put(t, named)
	require.Equal(t, "Fix timeout", startedName(t, f))
}

func TestStartOfASessionRestoresItAndItsTicketOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, start := range map[string]func(fixture) (model.InstanceID, error){
		"new session": func(f fixture) (model.InstanceID, error) {
			return f.launcher.Start(ctx, testWorkDir, testTicketID, "", at(5))
		},
		"stopped session": func(f fixture) (model.InstanceID, error) {
			return f.launcher.Resume(ctx, stoppedSession, at(5))
		},
		"pending session": func(f fixture) (model.InstanceID, error) {
			return f.launcher.StartPending(ctx, pendingSession, nil, at(5))
		},
	} {
		f := newFixture(t)
		pending := f.store.sessions[pendingSession]
		pending.TicketID = testTicketID
		f.store.put(t, pending)
		f.remove(t, testTicketID)
		instanceID, err := start(f)
		require.NoError(t, err, name)
		started := f.store.sessionOf(t, instanceID)
		require.False(t, started.IsRemoved(), name)
		require.False(t, f.store.tickets[testTicketID].IsRemoved(), name)
		for _, id := range []model.SessionID{stoppedSession, pendingSession} {
			require.Equal(t, id != started.ID, f.store.sessions[id].IsRemoved(), name)
		}
	}
}

func TestOnlyTheUserStartsARemovedSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	for _, id := range []model.SessionID{stoppedSession, pendingSession} {
		session := f.store.sessions[id]
		require.NoError(t, session.Remove(at(2)))
		f.store.put(t, session)
	}
	_, err := f.launcher.StartPending(ctx, pendingSession, limitsOf(9), at(5))
	require.ErrorIs(t, err, model.ErrNotFound)
	_, err = f.launcher.ResumeOnRequest(ctx, stoppedSession, at(5))
	require.ErrorIs(t, err, model.ErrNotFound)
	require.Empty(t, f.windows.opened)
	require.Zero(t, f.store.bucket)
	require.True(t, f.store.sessions[pendingSession].IsRemoved())
	require.True(t, f.store.sessions[stoppedSession].IsRemoved())
}

func TestSessionsOfOtherTicketsDoNotTakeNames(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.store.tickets["PROJ-5678"] = model.Ticket{ID: "PROJ-5678", Title: "Fix timeout", Type: "Bug"}
	other := newSession(stoppedSession, "")
	other.TicketID, other.Name = "PROJ-5678", "Fix timeout"
	f.store.put(t, other)
	require.Equal(t, "Fix timeout", startedName(t, f))
}

func TestStartsOneAfterAnotherGetDistinctNames(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := startedName(t, f)
	second := startedName(t, f)
	require.Equal(t, "Fix timeout", first)
	require.Equal(t, "Fix timeout (2)", second)
}

func TestPromptStandsAfterASecondSeparatorAtTheEnd(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		ticketID model.TicketID
		prompt   string
		name     string
	}{
		{ticketID: testTicketID, prompt: "/start-ticket-dev PROJ-1234", name: "Fix timeout"},
		{ticketID: testTicketID, prompt: "-x --resume", name: "Fix timeout"},
		{ticketID: testTicketID, prompt: "--", name: "Fix timeout"},
		{ticketID: model.NoTicket, prompt: "hello"},
	} {
		f := newFixture(t)
		instanceID, err := f.launcher.Start(context.Background(), testWorkDir, test.ticketID, test.prompt, at(5))
		require.NoError(t, err)
		arguments := claudeArguments(t, f.windows.opened[0].Command)
		require.Equal(t, []string{ArgumentSeparator, test.prompt}, arguments[len(arguments)-2:], "%q", test.prompt)
		names := nameArguments(arguments)
		if test.name == "" {
			require.Empty(t, names, "%q", test.prompt)
		} else {
			require.Equal(t, []string{NameFlag + "=" + test.name}, names, "%q", test.prompt)
		}
		require.Equal(t, test.name, f.store.sessionOf(t, instanceID).Name)
	}
}

func TestPromptThatNoProgramCanTakeOpensNoWindow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "a\x00b", at(5))
	require.ErrorIs(t, err, errBadValue)
	require.Empty(t, f.bridges.created)
	require.Empty(t, f.windows.opened)
	require.Len(t, f.store.sessions, 3)
}

func TestNoPromptAddsNoSeparator(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
	require.NoError(t, err)
	_, err = f.launcher.Resume(context.Background(), stoppedSession, at(5))
	require.NoError(t, err)
	for _, window := range f.windows.opened {
		require.NotContains(t, claudeArguments(t, window.Command), ArgumentSeparator)
	}
}

func TestStartPendingOpensTheWindowOfTheStoredSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	want := f.store.sessions[pendingSession]
	instanceID, err := f.launcher.StartPending(context.Background(), pendingSession, nil, at(5))
	require.NoError(t, err)
	f.requireBridgeAndWindowInsideTheUpdate(t)
	require.Equal(t, model.InstanceID("7cd11649"), instanceID)
	want.State, want.StateSince, want.LastSeenAt, want.InstanceID = model.StateReady, at(5), at(5), instanceID
	require.Equal(t, want, f.store.sessions[pendingSession])
	require.Equal(t, model.Instance{ID: instanceID, ForegroundSessionID: pendingSession, IsPendingStart: true}, f.store.instances[instanceID])
	require.Equal(t, []model.InstanceID{instanceID}, f.bridges.created)

	require.Len(t, f.windows.opened, 1)
	window := f.windows.opened[0]
	require.Equal(t, instanceID, window.InstanceID)
	require.Equal(t, model.NoTicket, window.TicketID)
	require.Equal(t, "/work/pending", window.WorkDir)
	require.Equal(t, pendingSession, window.SessionID)
	require.False(t, window.IsResume)
	requireContainer(t, window, filepath.Join(bridgesDir, string(instanceID)))
	require.Equal(t, []string{
		PluginDirFlag, testConfig(t).PluginDir, SessionIDFlag, string(pendingSession), NameFlag + "=given", ArgumentSeparator, "do it",
	}, claudeArguments(t, window.Command))
}

func TestStartPendingOfALiveSessionReturnsItsInstanceAlsoAtTheLimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	instanceID, err := f.launcher.StartPending(context.Background(), liveSession, limitsOf(0), at(5))
	require.NoError(t, err)
	require.Equal(t, liveInstance, instanceID)
	require.Empty(t, f.windows.opened)
}

func TestStartPendingRejectsAStoppedOrUnknownSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.launcher.StartPending(context.Background(), stoppedSession, nil, at(5))
	require.ErrorIs(t, err, model.ErrInvalidSession)
	_, err = f.launcher.StartPending(context.Background(), "2ab00538-0000-4000-8000-000000000009", nil, at(5))
	require.ErrorIs(t, err, model.ErrNotFound)
	require.Empty(t, f.bridges.created)
	require.Empty(t, f.windows.opened)
}

func TestLimitStopsOnlyAPendingStartThatPassesIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before := maps.Clone(f.store.sessions)
	_, err := f.launcher.StartPending(context.Background(), pendingSession, limitsOf(1), at(5))
	require.ErrorIs(t, err, model.ErrSessionLimit)
	require.Equal(t, before, f.store.sessions)
	require.Empty(t, f.bridges.created)
	require.Empty(t, f.windows.opened)
	_, err = f.launcher.StartPending(context.Background(), pendingSession, limitsOf(2), at(5))
	require.NoError(t, err)
	_, err = f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(5))
	require.NoError(t, err)
}

func TestLimitCountsAnInstanceWithoutASession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.store.sessions[liveSession] = newSession(liveSession, "")
	f.store.instances[liveInstance] = model.Instance{ID: liveInstance}
	_, err := f.launcher.StartPending(context.Background(), pendingSession, limitsOf(1), at(5))
	require.ErrorIs(t, err, model.ErrSessionLimit)
	require.Empty(t, f.windows.opened)
}

// limitsOf returns limits with a bucket of two tokens. One comes back each
// minute.
func limitsOf(maxInstances int) *model.StartLimits {
	return &model.StartLimits{MaxInstances: maxInstances, Rate: model.StartRate{Burst: 2, PerHour: 60}}
}

func TestOnlyAnAutomaticStartTakesAToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	empty := model.StartBucket{FullAt: at(7), PerHour: 60}
	for name, start := range map[string]func(*Launcher) (model.InstanceID, error){
		"start": func(l *Launcher) (model.InstanceID, error) {
			return l.Start(ctx, testWorkDir, model.NoTicket, "", at(5))
		},
		"resume":        func(l *Launcher) (model.InstanceID, error) { return l.Resume(ctx, stoppedSession, at(5)) },
		"start pending": func(l *Launcher) (model.InstanceID, error) { return l.StartPending(ctx, pendingSession, nil, at(5)) },
	} {
		f := newFixture(t)
		f.store.bucket = empty
		_, err := start(f.launcher)
		require.NoError(t, err, name)
		require.Equal(t, empty, f.store.bucket, name)
	}
	f := newFixture(t)
	_, err := f.launcher.StartPending(ctx, pendingSession, limitsOf(9), at(5))
	require.NoError(t, err)
	require.Equal(t, model.StartBucket{FullAt: at(6), PerHour: 60}, f.store.bucket)
}

func TestEmptyBucketStopsAnAutomaticStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before := maps.Clone(f.store.sessions)
	f.store.bucket = model.StartBucket{FullAt: at(7), PerHour: 60}
	_, err := f.launcher.StartPending(context.Background(), pendingSession, limitsOf(9), at(5))
	require.ErrorIs(t, err, model.ErrSessionLimit)
	require.Equal(t, before, f.store.sessions)
	require.Empty(t, f.windows.opened)
	_, err = f.launcher.StartPending(context.Background(), pendingSession, limitsOf(9), at(6))
	require.NoError(t, err)
}

func TestRefusedStartStoresTheBucketForANewRate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.store.bucket = model.StartBucket{FullAt: at(7), PerHour: 60}
	limits := &model.StartLimits{MaxInstances: 9, Rate: model.StartRate{Burst: 1, PerHour: 30}}
	_, err := f.launcher.StartPending(context.Background(), pendingSession, limits, at(5))
	require.ErrorIs(t, err, model.ErrSessionLimit)
	require.Equal(t, model.StartBucket{FullAt: at(7), PerHour: 30}, f.store.bucket)
}

func TestStartThatOpensNoWindowTakesNoToken(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(fixture) (*model.StartLimits, model.SessionID){
		"window": func(f fixture) (*model.StartLimits, model.SessionID) {
			f.windows.err = errInjected
			return limitsOf(9), pendingSession
		},
		"commit": func(f fixture) (*model.StartLimits, model.SessionID) {
			f.store.commitErr = errInjected
			return limitsOf(9), pendingSession
		},
		"session limit":   func(fixture) (*model.StartLimits, model.SessionID) { return limitsOf(1), pendingSession },
		"live session":    func(fixture) (*model.StartLimits, model.SessionID) { return limitsOf(9), liveSession },
		"stopped session": func(fixture) (*model.StartLimits, model.SessionID) { return limitsOf(9), stoppedSession },
	} {
		f := newFixture(t)
		limits, sessionID := fail(f)
		_, _ = f.launcher.StartPending(context.Background(), sessionID, limits, at(5))
		require.Zero(t, f.store.bucket, name)
	}
}

func TestClockThatWentBackStopsTheStartsOnlyForAWhile(t *testing.T) {
	t.Parallel()
	for _, maxInstances := range []int{1, 9} {
		f := newFixture(t)
		f.store.bucket = model.StartBucket{FullAt: at(5).AddDate(1, 0, 0), PerHour: 60}
		_, err := f.launcher.StartPending(context.Background(), pendingSession, limitsOf(maxInstances), at(5))
		require.ErrorIs(t, err, model.ErrSessionLimit)
		require.Equal(t, model.StartBucket{FullAt: at(7), PerHour: 60}, f.store.bucket)
		_, err = f.launcher.StartPending(context.Background(), pendingSession, limitsOf(9), at(6))
		require.NoError(t, err)
	}
}

func pausedAt(failedAt time.Time) model.StartFailures {
	var failures model.StartFailures
	for _, sessionID := range []model.SessionID{"a", "b", "c"} {
		failures = failures.Add(sessionID, failedAt)
	}
	return failures
}

func TestPauseStopsOnlyAnAutomaticStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.store.failures = pausedAt(at(4))
	_, err := f.launcher.StartPending(ctx, pendingSession, limitsOf(9), at(5))
	require.ErrorIs(t, err, model.ErrSessionLimit)
	require.Empty(t, f.windows.opened)
	require.Zero(t, f.store.bucket)

	_, err = f.launcher.StartPending(ctx, pendingSession, nil, at(5))
	require.NoError(t, err)
	_, err = f.launcher.Resume(ctx, stoppedSession, at(5))
	require.NoError(t, err)
	_, err = f.launcher.Start(ctx, testWorkDir, model.NoTicket, "", at(5))
	require.NoError(t, err)
	require.Equal(t, pausedAt(at(4)), f.store.failures, "a start by the user is no trial")
}

func TestTrialIsUsedUpOnlyByAnOpenWindow(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(fixture){
		"window": func(f fixture) { f.windows.err = errInjected },
		"commit": func(f fixture) { f.store.commitErr = errInjected },
	} {
		f := newFixture(t)
		f.store.failures = pausedAt(at(0))
		fail(f)
		_, err := f.launcher.StartPending(context.Background(), pendingSession, limitsOf(9), at(60))
		require.ErrorIs(t, err, errInjected, name)
		require.Equal(t, pausedAt(at(0)), f.store.failures, name)
	}
	f := newFixture(t)
	f.store.failures = pausedAt(at(0))
	_, err := f.launcher.StartPending(context.Background(), pendingSession, limitsOf(9), at(60))
	require.NoError(t, err)
	require.Equal(t, at(120), f.store.failures.RetryAt)
	require.True(t, f.store.failures.IsPaused())
	require.Equal(t, at(61), f.store.bucket.FullAt, "a trial takes a token")
}

func TestMissingProgramStopsOnlyAStartWithoutTheUser(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.windows.programErr = errInjected
	f.store.failures = pausedAt(at(0))
	pending := f.store.sessions[pendingSession]
	_, err := f.launcher.StartPending(context.Background(), pendingSession, limitsOf(9), at(60))
	require.ErrorIs(t, err, errInjected)
	require.Equal(t, pausedAt(at(0)), f.store.failures)
	require.Zero(t, f.store.bucket)
	require.Equal(t, pending, f.store.sessions[pendingSession])

	stopped := f.store.sessions[stoppedSession]
	_, err = f.launcher.ResumeOnRequest(context.Background(), stoppedSession, at(60))
	require.ErrorIs(t, err, errInjected)
	require.Equal(t, stopped, f.store.sessions[stoppedSession])
	require.Empty(t, f.bridges.created)
	require.Empty(t, f.windows.opened)

	_, err = f.launcher.StartPending(context.Background(), pendingSession, nil, at(60))
	require.NoError(t, err)
	_, err = f.launcher.Resume(context.Background(), stoppedSession, at(60))
	require.NoError(t, err)
	_, err = f.launcher.Start(context.Background(), testWorkDir, model.NoTicket, "", at(60))
	require.NoError(t, err)
	require.Len(t, f.windows.opened, 3)
}

func TestEmptyBucketUsesUpNoTrial(t *testing.T) {
	t.Parallel()
	for name, limits := range map[string]*model.StartLimits{"token": limitsOf(9), "running windows": limitsOf(1)} {
		f := newFixture(t)
		f.store.failures = pausedAt(at(0))
		if name == "token" {
			f.store.bucket = model.StartBucket{FullAt: at(62), PerHour: 60}
		}
		_, err := f.launcher.StartPending(context.Background(), pendingSession, limits, at(60))
		require.ErrorIs(t, err, model.ErrSessionLimit, name)
		require.Equal(t, pausedAt(at(0)), f.store.failures, name)
	}
}

func TestHeldSessionStartsForTheUser(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	held := f.store.sessions[pendingSession]
	held.StartFailedAt = at(4)
	f.store.put(t, held)
	_, err := f.launcher.StartPending(context.Background(), pendingSession, limitsOf(9), at(5))
	require.ErrorIs(t, err, model.ErrSessionLimit)
	require.Zero(t, f.store.bucket)
	_, err = f.launcher.StartPending(context.Background(), pendingSession, nil, at(5))
	require.NoError(t, err)
	require.Len(t, f.windows.opened, 1)
}

func TestManualStartKeepsThePendingSessionOfTheTicket(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	pending := f.store.sessions[pendingSession]
	pending.TicketID = testTicketID
	f.store.put(t, pending)
	_, err := f.launcher.Start(context.Background(), testWorkDir, testTicketID, "", at(5))
	require.NoError(t, err)
	require.Equal(t, pending, f.store.sessions[pendingSession])
}

func TestKeyGivesOneSessionID(t *testing.T) {
	t.Parallel()
	require.Equal(t, model.SessionID("9a9e9163-4d89-5cda-b7b6-29bab0d82e36"), SessionIDFromKey("PROJ-1234 fix"), "a stored session keeps its key after an update")
	ids := map[model.SessionID]bool{}
	for _, key := range []string{"PROJ-1234 fix", "proj-1234 fix", "PROJ-1234 fix ", "a"} {
		id := SessionIDFromKey(key)
		require.Regexp(t, uuidPattern5, string(id))
		ids[id] = true
	}
	require.Len(t, ids, 4)
}

func TestRequestedSessionHoldsItsRequestAndAFreeName(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: testTicketID, Title: "Fix timeout"}
	event := model.SessionRequestedEvent{
		EventHeader: model.EventHeader{Time: at(5), SessionID: liveSession},
		Request:     model.SessionRequest{Key: "k", WorkDir: "/link", InitialPrompt: "do it\nnow", TicketID: testTicketID},
	}
	want := model.Session{
		ID: SessionIDFromKey("k"), TicketID: testTicketID, WorkDir: testWorkDir, Name: "Fix timeout (2)",
		PromptHead: "do it", InitialPrompt: "do it\nnow", State: model.StatePending, StateSince: at(5),
		CreatorSessionID: liveSession, CreatedAt: at(5),
	}
	session, err := NewRequestedSession(event, testWorkDir, ticket, []model.Session{{Name: "Fix timeout"}})
	require.NoError(t, err)
	require.Equal(t, want, session)

	event.Request.TicketID = model.NoTicket
	want.TicketID, want.Name = model.NoTicket, ""
	session, err = NewRequestedSession(event, testWorkDir, model.Ticket{}, nil)
	require.NoError(t, err)
	require.Equal(t, want, session)
	require.Equal(t, "do it", session.DisplayName())
}
