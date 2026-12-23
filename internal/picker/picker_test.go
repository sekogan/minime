package picker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var (
	testNow     = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	testHomeDir = "/home/user"
	errFake     = errors.New("fake failure")
)

const (
	rightToLeftOverride rune = 0x202e
	lineSeparator       rune = 0x2028
)

// fakeStore keeps the model in memory.
type fakeStore struct {
	t          *testing.T
	model      *model.Model
	tails      map[model.SessionID][]model.TranscriptMessage
	isUpdating bool
	updates    int
	tailErr    error
}

func newFakeStore(t *testing.T, tickets []model.Ticket, sessions []model.Session) *fakeStore {
	t.Helper()
	m, err := model.New(tickets, instancesOf(sessions), sessions)
	require.NoError(t, err)
	return &fakeStore{t: t, model: m, tails: map[model.SessionID][]model.TranscriptMessage{}}
}

func instancesOf(sessions []model.Session) []model.Instance {
	var instances []model.Instance
	for _, session := range sessions {
		if session.IsLive() {
			instances = append(instances, model.Instance{ID: session.InstanceID, ForegroundSessionID: session.ID})
		}
	}
	return instances
}

func (s *fakeStore) copyModel() *model.Model {
	m, err := model.New(s.model.Tickets(), s.model.Instances(), s.model.Sessions())
	require.NoError(s.t, err)
	return m
}

func (s *fakeStore) Load(context.Context) (*model.Model, error) {
	return s.copyModel(), nil
}

func (s *fakeStore) TranscriptTail(_ context.Context, id model.SessionID) ([]model.TranscriptMessage, error) {
	if s.tailErr != nil {
		return nil, s.tailErr
	}
	return s.tails[id], nil
}

func (s *fakeStore) Update(_ context.Context, change func(*model.Model) error) error {
	s.isUpdating = true
	defer func() { s.isUpdating = false }()
	m := s.copyModel()
	err := change(m)
	if err != nil {
		return err
	}
	s.model = m
	s.updates++
	return nil
}

// fakeRefresher counts its calls and fails with err if it is set. It
// runs change first if change is set.
type fakeRefresher struct {
	calls  int
	err    error
	change func()
}

func (r *fakeRefresher) Refresh(context.Context, time.Time) error {
	r.calls++
	if r.change != nil {
		r.change()
	}
	return r.err
}

type startCall struct {
	workDir  string
	ticketID model.TicketID
	prompt   string
}

// fakeLauncher starts and resumes sessions in the fake store. A start
// fails with err if it is set.
type fakeLauncher struct {
	store   *fakeStore
	starts  []startCall
	resumes []model.SessionID
	next    int
	err     error
}

func (l *fakeLauncher) newInstance() model.InstanceID {
	l.next++
	return model.InstanceID(fmt.Sprintf("new%d", l.next))
}

func (l *fakeLauncher) Start(ctx context.Context, workDir string, ticketID model.TicketID, prompt string, now time.Time) (model.InstanceID, error) {
	l.starts = append(l.starts, startCall{workDir: workDir, ticketID: ticketID, prompt: prompt})
	if l.err != nil {
		return "", l.err
	}
	instanceID := l.newInstance()
	err := l.store.Update(ctx, func(m *model.Model) error {
		return m.StartSession(model.SessionID("session-"+string(instanceID)), workDir, ticketID, "", instanceID, now)
	})
	return instanceID, err
}

func (l *fakeLauncher) Resume(ctx context.Context, id model.SessionID, now time.Time) (model.InstanceID, error) {
	l.resumes = append(l.resumes, id)
	instanceID := l.newInstance()
	err := l.store.Update(ctx, func(m *model.Model) error {
		return m.ResumeSession(id, instanceID, now)
	})
	return instanceID, err
}

type fakeTickets struct {
	t       *testing.T
	store   *fakeStore
	known   map[model.TicketID]model.Ticket
	fetched []model.TicketID
}

func (f *fakeTickets) Fetch(_ context.Context, id model.TicketID) (model.Ticket, error) {
	require.False(f.t, f.store.isUpdating, "Fetch runs inside an update of the store")
	f.fetched = append(f.fetched, id)
	ticket, ok := f.known[id]
	if !ok {
		return model.Ticket{}, fmt.Errorf("%w %q", model.ErrUnknownTicket, id)
	}
	return ticket, nil
}

type fakeScreen struct {
	t       *testing.T
	store   *fakeStore
	shown   []model.InstanceID
	texts   map[model.InstanceID]string
	titles  map[model.InstanceID]string
	current model.InstanceID
}

func (s *fakeScreen) Show(_ context.Context, instanceID model.InstanceID) error {
	require.False(s.t, s.store.isUpdating, "Show runs inside an update of the store")
	s.shown = append(s.shown, instanceID)
	return nil
}

func (s *fakeScreen) Capture(_ context.Context, instanceID model.InstanceID) (string, error) {
	text, ok := s.texts[instanceID]
	if !ok {
		return "", errFake
	}
	return text, nil
}

func (s *fakeScreen) CurrentInstance(context.Context) (model.InstanceID, error) {
	return s.current, nil
}

func (s *fakeScreen) PaneTitles(context.Context) (map[model.InstanceID]string, error) {
	return s.titles, nil
}

// fakeDirectories holds every path as a directory except the missing
// ones. The check and the resolve of a failing path fail. A link resolves
// to its target. Any other directory resolves to itself. Walk visits the
// walked directories in order and records each root.
type fakeDirectories struct {
	missing    map[string]bool
	failing    map[string]bool
	links      map[string]string
	walkedDirs []string
	rootDirs   []string
	visits     int
}

func (d *fakeDirectories) Resolve(path string) (string, error) {
	if d.failing[path] {
		return "", errFake
	}
	if d.missing[path] {
		return "", fmt.Errorf("%w: %q", ErrNotDirectory, path)
	}
	targetDir, ok := d.links[path]
	if ok {
		return targetDir, nil
	}
	return path, nil
}

func (d *fakeDirectories) IsDir(path string) (bool, error) {
	if d.failing[path] {
		return false, errFake
	}
	return !d.missing[path], nil
}

func (d *fakeDirectories) Walk(ctx context.Context, rootDir string, visit func(dir string) error) error {
	d.rootDirs = append(d.rootDirs, rootDir)
	for _, dir := range d.walkedDirs {
		err := ctx.Err()
		if err != nil {
			return err
		}
		d.visits++
		err = visit(dir)
		if err != nil {
			return err
		}
	}
	return nil
}

type chooserRun struct {
	prompt string
	header []string
	menu   Menu
}

// fakeChooser returns its choices in order. A run after the last
// choice fails the test. A run fails with err if it is set. keys holds
// the keys of each run.
type fakeChooser struct {
	t       *testing.T
	choices []Choice
	runs    []chooserRun
	keys    [][]KeyHint
	err     error
}

func (c *fakeChooser) Run(_ context.Context, prompt string, header []string, keys []KeyHint, menu Menu) (Choice, error) {
	c.runs = append(c.runs, chooserRun{prompt: prompt, header: header, menu: menu})
	c.keys = append(c.keys, keys)
	if c.err != nil {
		return Choice{}, c.err
	}
	require.NotEmpty(c.t, c.choices, "the picker shows a menu after the last choice")
	choice := c.choices[0]
	c.choices = c.choices[1:]
	return choice, nil
}

func accept(query string, row RowID) Choice {
	return Choice{Key: KeyEnter, Query: query, Row: row}
}

var (
	back         = Choice{Key: KeyEsc}
	quit         = Choice{Key: KeyCtrlC}
	switchMode   = Choice{Key: KeyTab}
	sessionsMenu = Menu{Kind: MainList, Mode: SessionsView}
	ticketsMenu  = Menu{Kind: MainList, Mode: TicketsView}
)

// withQuery returns the menu with the typed text.
func withQuery(menu Menu, query string) Menu {
	menu.Query = query
	return menu
}

func ticketList(ticketID model.TicketID, view Mode) Menu {
	return Menu{Kind: TicketList, TicketID: ticketID, Mode: view}
}

func clock() time.Time {
	return testNow
}

type fixture struct {
	store       *fakeStore
	refresher   *fakeRefresher
	launcher    *fakeLauncher
	tickets     *fakeTickets
	screen      *fakeScreen
	directories *fakeDirectories
	chooser     *fakeChooser
	picker      *Picker
	list        *List
}

func newFixture(t *testing.T, tickets []model.Ticket, sessions []model.Session) fixture {
	t.Helper()
	store := newFakeStore(t, tickets, sessions)
	f := fixture{
		store:       store,
		refresher:   &fakeRefresher{},
		launcher:    &fakeLauncher{store: store},
		tickets:     &fakeTickets{t: t, store: store, known: map[model.TicketID]model.Ticket{}},
		screen:      &fakeScreen{t: t, store: store, texts: map[model.InstanceID]string{}, titles: map[model.InstanceID]string{}},
		directories: &fakeDirectories{missing: map[string]bool{}, failing: map[string]bool{}, links: map[string]string{}},
		chooser:     &fakeChooser{t: t},
	}
	var err error
	f.picker, err = New(testHomeDir, f.parts())
	require.NoError(t, err)
	f.list = NewList(f.store, f.refresher, f.screen, f.directories, testHomeDir, nil, nil)
	return f
}

func (f fixture) parts() Parts {
	return Parts{
		Store:       f.store,
		Refresher:   f.refresher,
		Launcher:    f.launcher,
		Tickets:     f.tickets,
		Screen:      f.screen,
		Directories: f.directories,
		Chooser:     f.chooser,
	}
}

// open runs Open. The user makes the choices in order.
func (f fixture) open(choices ...Choice) error {
	f.chooser.choices = choices
	return f.picker.Open(context.Background(), clock)
}

// laterRuns returns the menus that Open showed after the first main
// list.
func (f fixture) laterRuns() []chooserRun {
	return f.chooser.runs[1:]
}

func (f fixture) session(t *testing.T, id model.SessionID) model.Session {
	t.Helper()
	session, found := f.store.model.Session(id)
	require.True(t, found, "session %q", id)
	return session
}

// session builds a session whose state began ago before testNow. A
// session that is unread was last seen before its state began.
func session(id string, ticketID model.TicketID, state model.SessionState, ago time.Duration, isUnread bool) model.Session {
	since := testNow.Add(-ago)
	seen := since.Add(time.Second)
	if isUnread {
		seen = since.Add(-time.Second)
	}
	s := model.Session{
		ID:         model.SessionID(id),
		TicketID:   ticketID,
		WorkDir:    "/work/" + id,
		PromptHead: "prompt of " + id,
		State:      state,
		StateSince: since,
		LastSeenAt: seen,
	}
	if state != model.StateStopped {
		s.InstanceID = model.InstanceID("i-" + id)
	}
	return s
}

func TestNewRejectsAMissingInput(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	_, err := New("", f.parts())
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, err = New("home/user", f.parts())
	require.ErrorIs(t, err, errRelativeHome)
	_, err = New(testHomeDir, Parts{Store: f.store})
	require.ErrorIs(t, err, errMissingPart)
	withoutDirectories := f.parts()
	withoutDirectories.Directories = nil
	_, err = New(testHomeDir, withoutDirectories)
	require.ErrorIs(t, err, errMissingPart)
}

func TestOpenRefreshesMarksTheCurrentSessionSeenAndShowsTheMainList(t *testing.T) {
	t.Parallel()
	current := session("current", model.NoTicket, model.StateReady, time.Minute, true)
	f := newFixture(t, nil, []model.Session{current})
	f.screen.current = current.InstanceID

	require.NoError(t, f.open(back))
	require.Equal(t, 1, f.refresher.calls)
	require.False(t, f.session(t, current.ID).IsUnread())
	require.Equal(t, testNow, f.session(t, current.ID).LastSeenAt)
	require.Equal(t, []chooserRun{{prompt: viewPrompt(SessionsView), menu: sessionsMenu}}, f.chooser.runs)
}

func TestOpenOutsideAWindowOfAnInstanceChangesNoSession(t *testing.T) {
	t.Parallel()
	for _, current := range []model.InstanceID{"", "unknown"} {
		f := newFixture(t, nil, []model.Session{session("a", model.NoTicket, model.StateReady, time.Minute, true)})
		f.screen.current = current
		require.NoError(t, f.open(back))
		require.True(t, f.session(t, "a").IsUnread(), "current %q", current)
		require.Len(t, f.chooser.runs, 1)
	}
}

func TestOpenStopsWhenTheRefreshFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	f.refresher.err = errFake
	require.ErrorIs(t, f.open(), errFake)
	require.Empty(t, f.chooser.runs)
}

func TestQuitEndsOpenWithoutAnErrorInEveryMenu(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(quit))
	require.Len(t, f.chooser.runs, 1)

	f = newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(switchMode, quit))
	require.Len(t, f.chooser.runs, 2)

	f = newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), quit))
	require.Len(t, f.chooser.runs, 3)
	require.Empty(t, f.screen.shown)
	require.Empty(t, f.launcher.starts)
}

func TestEscInEitherViewOfTheMainListClosesThePicker(t *testing.T) {
	t.Parallel()
	for _, opening := range [][]Choice{{}, {switchMode}, {switchMode, switchMode}} {
		f := newFixture(t, nil, nil)
		require.NoError(t, f.open(append(opening, back)...))
		require.Len(t, f.chooser.runs, len(opening)+1)
		require.Equal(t, MainList, f.chooser.runs[len(opening)].menu.Kind)
	}
}

func TestEscInATicketListGoesBackToTheViewThatOpenedIt(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), back, quit))
	require.Equal(t, []chooserRun{
		{prompt: viewPrompt(SessionsView), menu: sessionsMenu},
		{prompt: viewPrompt(TicketsView), menu: ticketsMenu},
		{prompt: ticketPrompt(ticket.ID, defaultPrompt), header: ticketHeader(ticket), menu: ticketList(ticket.ID, TicketsView)},
		{prompt: viewPrompt(TicketsView), menu: ticketsMenu},
	}, f.chooser.runs)

	for _, opening := range [][]Choice{{}, {switchMode}} {
		f = newFixture(t, []model.Ticket{ticket}, nil)
		require.NoError(t, f.open(append(opening, accept(string(ticket.ID), ""), back, quit)...))
		view := f.chooser.runs[len(opening)].menu
		require.Equal(t, []Menu{ticketList(ticket.ID, view.Mode), view}, menusOf(f.chooser.runs[len(opening)+1:]))
	}
}

func TestTabSwitchesTheViewOfTheMainListAndKeepsTheTypedText(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(Choice{Key: KeyTab, Query: "proj"}, Choice{Key: KeyTab, Query: "build"}, quit))
	require.Equal(t, []Menu{sessionsMenu, withQuery(ticketsMenu, "proj"), withQuery(sessionsMenu, "build")}, menusOf(f.chooser.runs))
}

func TestEachViewOfTheMainListNamesItselfAndTheOtherView(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(switchMode, quit))
	for i, want := range map[int]struct{ own, other string }{0: {"sessions", "tickets"}, 1: {"tickets", "sessions"}} {
		run := f.chooser.runs[i]
		require.Contains(t, run.prompt, want.own)
		require.NotContains(t, run.prompt, want.other)
		keys := f.chooser.keys[i]
		require.Equal(t, []Key{KeyEnter, KeyTab, KeyEsc, KeyCtrlC}, keysOf(keys))
		require.Equal(t, want.other, hintWords(t, keys)[KeyTab])
	}
}

func TestOpenRejectsAKeyThatTheMenuDoesNotHave(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.ErrorIs(t, f.open(Choice{}), errBadChoice)
}

// hintWords returns the words of each key. It fails the test on a key
// that comes twice.
func hintWords(t *testing.T, keys []KeyHint) map[Key]string {
	t.Helper()
	words := map[Key]string{}
	for _, hint := range keys {
		_, ok := words[hint.Key]
		require.False(t, ok, "key %d comes twice in %v", hint.Key, keys)
		words[hint.Key] = hint.Words
	}
	return words
}

func TestEveryMenuOffersEnterAndEscWithAHint(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID)),
		switchMode, quit))
	require.Equal(t, []Menu{sessionsMenu, ticketsMenu, ticketList(ticket.ID, TicketsView), directoryMenu(ticket.ID), allDirectoriesMenu(ticket.ID)},
		menusOf(f.chooser.runs))
	for i, keys := range f.chooser.keys {
		words := hintWords(t, keys)
		for _, key := range []Key{KeyEnter, KeyEsc} {
			require.NotEmpty(t, words[key], "key %d in %v", key, f.chooser.runs[i].menu)
		}
	}
}

func TestOpenStopsWhenTheChooserFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	f.chooser.err = errFake
	require.ErrorIs(t, f.open(), errFake)
}

func TestEnterOnALiveSessionShowsItsWindowAndMarksItSeen(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateReady, time.Minute, true)
	f := newFixture(t, nil, []model.Session{live})

	require.NoError(t, f.open(accept("liv", sessionRowID(live.ID))))
	require.Equal(t, 2, f.refresher.calls, "Open refreshes before the menu and before it acts")
	require.Equal(t, []model.InstanceID{live.InstanceID}, f.screen.shown)
	require.Empty(t, f.launcher.resumes)
	require.Empty(t, f.launcher.starts)
	require.False(t, f.session(t, live.ID).IsUnread())
	require.Empty(t, f.laterRuns())
}

func TestEnterOnAStoppedSessionResumesAndShowsIt(t *testing.T) {
	t.Parallel()
	stopped := session("stopped", model.NoTicket, model.StateStopped, time.Hour, false)
	f := newFixture(t, nil, []model.Session{stopped})

	require.NoError(t, f.open(accept("", sessionRowID(stopped.ID))))
	require.Equal(t, []model.SessionID{stopped.ID}, f.launcher.resumes)
	resumed := f.session(t, stopped.ID)
	require.True(t, resumed.IsLive())
	require.Equal(t, []model.InstanceID{resumed.InstanceID}, f.screen.shown)
	require.Empty(t, f.laterRuns())
}

func TestEnterOnATicketOpensItsTicketList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), quit))
	require.Len(t, f.laterRuns(), 2)
	require.Equal(t, ticketList(ticket.ID, TicketsView), f.laterRuns()[1].menu)
	require.True(t, strings.HasPrefix(f.laterRuns()[1].prompt, string(ticket.ID)), "%q", f.laterRuns()[1].prompt)
	require.Empty(t, f.screen.shown)
	require.Empty(t, f.launcher.starts)
}

func directoryMenu(ticketID model.TicketID) Menu {
	return Menu{Kind: DirectoryMenu, TicketID: ticketID, Mode: RecentDirectories}
}

func allDirectoriesMenu(ticketID model.TicketID) Menu {
	return Menu{Kind: DirectoryMenu, TicketID: ticketID, Mode: AllDirectories}
}

func TestCreateRowOpensTheDirectoryMenuAndEscClosesThePicker(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	for _, opening := range [][]Choice{
		{accept("", startFreeSessionRowID())},
		{accept("", startFreeSessionRowID()), switchMode},
		{switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID))},
		{switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID)), switchMode},
	} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		require.NoError(t, f.open(append(opening, back)...))
		require.Len(t, f.chooser.runs, len(opening)+1)
		require.Equal(t, DirectoryMenu, f.chooser.runs[len(opening)].menu.Kind)
		require.Empty(t, f.launcher.starts)
		require.Empty(t, f.screen.shown)
	}
}

func TestTabSwitchesTheDirectoryModeAndKeepsTheTypedText(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	toAll := Choice{Key: KeyTab, Query: "proj"}
	toRecent := Choice{Key: KeyTab, Query: "projects/a"}
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID)), toAll, toRecent, switchMode, back))
	require.Equal(t, []Menu{
		ticketsMenu,
		ticketList(ticket.ID, TicketsView),
		directoryMenu(ticket.ID),
		withQuery(allDirectoriesMenu(ticket.ID), "proj"),
		withQuery(directoryMenu(ticket.ID), "projects/a"),
		allDirectoriesMenu(ticket.ID),
	}, menusOf(f.laterRuns()))
	require.Empty(t, f.launcher.starts)
}

func TestDirectoryMenuHintsNameTheOtherModeInKeyOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(accept("", startFreeSessionRowID()), switchMode, quit))
	for i, want := range map[int]string{1: "all directories", 2: "recent directories"} {
		keys := f.chooser.keys[i]
		require.Equal(t, []Key{KeyEnter, KeyTab, KeyEsc, KeyCtrlC}, keysOf(keys))
		require.Equal(t, want, hintWords(t, keys)[KeyTab])
	}
}

func TestTabInATicketListIsAnError(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.ErrorIs(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), switchMode), errBadChoice)
	require.Len(t, f.chooser.keys, 3)
	require.NotContains(t, keysOf(f.chooser.keys[2]), KeyTab)
}

func menusOf(runs []chooserRun) []Menu {
	menus := make([]Menu, 0, len(runs))
	for _, run := range runs {
		menus = append(menus, run.menu)
	}
	return menus
}

func keysOf(hints []KeyHint) []Key {
	keys := make([]Key, 0, len(hints))
	for _, hint := range hints {
		keys = append(keys, hint.Key)
	}
	return keys
}

func TestQuitInTheDirectoryMenuEndsOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(accept("", startFreeSessionRowID()), quit))
	require.Len(t, f.laterRuns(), 1)
	require.Empty(t, f.launcher.starts)
}

func TestEnterOnADirectoryStartsASessionThereForTheTicketOfTheMenu(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	for _, want := range []struct {
		choices  []Choice
		ticketID model.TicketID
	}{
		{choices: []Choice{accept("", startFreeSessionRowID()), accept("proj", directoryRowID("/src/project"))}, ticketID: model.NoTicket},
		{choices: []Choice{switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID)), accept("proj", directoryRowID("/src/project"))}, ticketID: ticket.ID},
	} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		require.NoError(t, f.open(want.choices...))
		require.Equal(t, []startCall{{workDir: "/src/project", ticketID: want.ticketID}}, f.launcher.starts)
		require.Len(t, f.screen.shown, 1)
		started, found := f.store.model.ForegroundSession(f.screen.shown[0])
		require.True(t, found)
		require.Equal(t, "/src/project", started.WorkDir)
		require.Len(t, f.chooser.runs, len(want.choices), "the picker ends after the start")
	}
}

func TestEnterOnATypedPathStartsASessionThereInBothModes(t *testing.T) {
	t.Parallel()
	for query, wantedDir := range map[string]string{
		"~/src/new":       testHomeDir + "/src/new",
		"~/":              testHomeDir,
		"/opt/tools/":     "/opt/tools",
		"/opt/../srv/web": "/srv/web",
	} {
		for _, opening := range [][]Choice{
			{accept("", startFreeSessionRowID())},
			{accept("", startFreeSessionRowID()), switchMode},
		} {
			f := newFixture(t, nil, nil)
			require.NoError(t, f.open(append(opening, accept(query, ""))...), "%q", query)
			require.Equal(t, []startCall{{workDir: wantedDir, ticketID: model.NoTicket}}, f.launcher.starts, "%q", query)
		}
	}
}

func TestNewSessionWorksInTheResolvedDirectory(t *testing.T) {
	t.Parallel()
	for _, choice := range []Choice{accept("~/link", ""), accept("link", directoryRowID(testHomeDir+"/link"))} {
		f := newFixture(t, nil, nil)
		f.directories.links[testHomeDir+"/link"] = "/srv/target"
		require.NoError(t, f.open(accept("", startFreeSessionRowID()), choice), "%+v", choice)
		require.Equal(t, []startCall{{workDir: "/srv/target", ticketID: model.NoTicket}}, f.launcher.starts, "%+v", choice)
		started, found := f.store.model.ForegroundSession(f.screen.shown[0])
		require.True(t, found)
		require.Equal(t, "/srv/target", started.WorkDir)
	}
}

func TestFailedResolveStartsNoSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	f.directories.failing[testHomeDir+"/link"] = true
	err := f.open(accept("", startFreeSessionRowID()), accept("~/link", ""))
	require.ErrorIs(t, err, errFake)
	require.Empty(t, f.launcher.starts)
	require.Empty(t, f.screen.shown)
}

func TestEnterOnATypedPathThatIsNotAnAbsoluteDirectoryIsAnError(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"", "src/project", "~", "~user/src", "./here", "PROJ-1188"} {
		f := newFixture(t, nil, nil)
		err := f.open(accept("", startFreeSessionRowID()), accept(query, ""))
		require.ErrorIs(t, err, errBadDirectory, "%q", query)
		require.Empty(t, f.launcher.starts, "%q", query)
		require.Empty(t, f.tickets.fetched, "%q", query)
	}
}

func TestStartInAMissingDirectoryIsAnError(t *testing.T) {
	t.Parallel()
	for _, choice := range []Choice{accept("~/gone", ""), accept("gone", directoryRowID(testHomeDir+"/gone"))} {
		f := newFixture(t, nil, nil)
		f.directories.missing[testHomeDir+"/gone"] = true
		err := f.open(accept("", startFreeSessionRowID()), choice)
		require.ErrorIs(t, err, ErrNotDirectory, "%+v", choice)
		require.Empty(t, f.launcher.starts, "%+v", choice)
		require.Empty(t, f.screen.shown, "%+v", choice)
	}
}

func TestFailedStartInAChosenDirectoryShowsNothing(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	f.launcher.err = errFake

	err := f.open(accept("", startTicketSessionRowID(ticket.ID)), accept("proj", directoryRowID("/src/project")))
	require.ErrorIs(t, err, errFake)
	require.Empty(t, f.screen.shown)
}

func TestForgetRemovesTheTicketAndGoesBackToTheViewOfTheTicketList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	for _, opening := range [][]Choice{{switchMode, accept("", ticketRowID(ticket.ID))}, {accept(string(ticket.ID), "")}} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		require.NoError(t, f.open(append(opening, accept("forget", forgetTicketRowID(ticket.ID)), quit)...))
		_, found := f.store.model.Ticket(ticket.ID)
		require.False(t, found)
		runs := f.chooser.runs
		require.Len(t, runs, len(opening)+2)
		require.Equal(t, MainList, runs[len(runs)-1].menu.Kind)
		require.Equal(t, runs[len(runs)-2].menu.Mode, runs[len(runs)-1].menu.Mode)
	}
}

func TestForgetRefusesATicketThatASessionHolds(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{stopped})

	err := f.open(accept("", forgetTicketRowID(ticket.ID)))
	require.ErrorIs(t, err, model.ErrTicketInUse)
	_, found := f.store.model.Ticket(ticket.ID)
	require.True(t, found)
	require.Empty(t, f.laterRuns())
}

func TestUpdateReplacesTheTicketDataAndStaysInTheTicketList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task", Kind: model.TicketKindTask}
	tied := session("tied", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{tied})
	fresh := model.Ticket{ID: ticket.ID, Title: "Add export to JSON", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityCritical}
	f.tickets.known[ticket.ID] = fresh

	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), accept("update", updateTicketRowID(ticket.ID)), quit))
	require.Equal(t, []model.TicketID{ticket.ID}, f.tickets.fetched)
	stored, found := f.store.model.Ticket(ticket.ID)
	require.True(t, found)
	require.Equal(t, fresh, stored)
	require.Equal(t, ticket.ID, f.session(t, tied.ID).TicketID)
	require.Len(t, f.laterRuns(), 3)
	require.Equal(t, ticketList(ticket.ID, TicketsView), f.laterRuns()[2].menu)
	require.Equal(t, ticketHeader(fresh), f.laterRuns()[2].header, "the header shows the new data")
}

func TestFailedUpdateReportsTheErrorAndChangesNothing(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	err := f.open(switchMode, accept("", ticketRowID(ticket.ID)), accept("update", updateTicketRowID(ticket.ID)))
	require.ErrorIs(t, err, model.ErrUnknownTicket)
	require.Equal(t, []model.TicketID{ticket.ID}, f.tickets.fetched)
	stored, _ := f.store.model.Ticket(ticket.ID)
	require.Equal(t, ticket, stored)
	require.Zero(t, f.store.updates)
	require.Len(t, f.laterRuns(), 2)
}

func TestUpdateRejectsAnAnswerForAnotherTicket(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	other := model.Ticket{ID: "PROJ-1189", Title: "Other", Type: "Bug"}
	f := newFixture(t, []model.Ticket{ticket, other}, nil)
	f.tickets.known[ticket.ID] = model.Ticket{ID: other.ID, Title: "Fresh other", Type: "Bug"}

	err := f.open(accept("update", updateTicketRowID(ticket.ID)))
	require.ErrorIs(t, err, errUnexpectedTicket)
	require.Equal(t, []model.Ticket{ticket, other}, f.store.model.Tickets())
	require.Zero(t, f.store.updates)
}

func TestEnterOnATypedTicketIDAddsTheTicketAndOpensItsListInBothViews(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1310", Title: "Update docs", Type: "Bug"}
	for _, query := range []string{"PROJ-1310", " proj-1310 "} {
		for view, opening := range map[Mode][]Choice{SessionsView: nil, TicketsView: {switchMode}} {
			f := newFixture(t, nil, nil)
			f.tickets.known[ticket.ID] = ticket

			require.NoError(t, f.open(append(opening, accept(query, ""), quit)...))
			require.Equal(t, []model.TicketID{ticket.ID}, f.tickets.fetched)
			stored, found := f.store.model.Ticket(ticket.ID)
			require.True(t, found)
			require.Equal(t, ticket, stored)
			runs := f.chooser.runs
			require.Len(t, runs, len(opening)+2)
			require.Equal(t, ticketList(ticket.ID, view), runs[len(runs)-1].menu)
			require.Contains(t, runs[len(runs)-1].prompt, string(ticket.ID))
		}
	}
}

func TestEnterOnATypedTicketIDOfTheModelAsksNoLookup(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1310", Title: "Update docs", Type: "Bug"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	require.NoError(t, f.open(accept("PROJ-1310", ""), quit))
	require.Empty(t, f.tickets.fetched)
	require.Equal(t, []chooserRun{{prompt: ticketPrompt(ticket.ID, defaultPrompt), header: ticketHeader(ticket), menu: ticketList(ticket.ID, SessionsView)}}, f.laterRuns())
}

func TestEnterOnAnUnknownTypedTicketIDAddsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)

	err := f.open(accept("PROJ-9999", ""))
	require.ErrorIs(t, err, model.ErrUnknownTicket)
	require.Empty(t, f.store.model.Tickets())
	require.Empty(t, f.laterRuns())
}

func TestEnterOnOtherTypedTextIsAnErrorAndDoesNothing(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"", "build logs", "PROJ-", "PROJ 12", "1234-PROJ", "PROJ-12;rm"} {
		f := newFixture(t, nil, nil)
		err := f.open(accept(query, ""))
		require.ErrorIs(t, err, errNoAction, "%q", query)
		require.Empty(t, f.tickets.fetched, "%q", query)
		require.Empty(t, f.laterRuns(), "%q", query)
		require.Empty(t, f.launcher.starts, "%q", query)
		require.Zero(t, f.store.updates, "%q", query)
	}
}

func TestEnterRejectsABadRowID(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	for _, row := range []RowID{"session", "session:", "nothing:x", "new-free:x", "ticket:%zz", "forget-ticket:", "update-ticket:", "directory:", "new-session:"} {
		require.ErrorIs(t, f.open(accept("", row)), errBadRow, "%q", row)
	}
	require.ErrorIs(t, f.open(accept("", sessionRowID("missing"))), model.ErrUnknownSession)
	require.ErrorIs(t, f.open(accept("", ticketRowID("PROJ-404"))), model.ErrUnknownTicket)
}

func TestRowIDKeepsAnyValueAndHoldsOnlySafeCharacters(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"2ab00538-1f", "a\tb\nc", "x:y%z", "it's \"q\" {1} $(x)", "\x1b[31mred"} {
		row := sessionRowID(model.SessionID(value))
		require.Regexp(t, `^[A-Za-z0-9._~%+:-]+$`, string(row))
		kind, parsed, err := parseRowID(row)
		require.NoError(t, err)
		require.Equal(t, sessionRow, kind)
		require.Equal(t, value, parsed)
	}
}

func TestPreviewOfALiveSessionIsOnlyItsCleanWindowText(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{live})
	f.screen.texts[live.InstanceID] = "first line\n  \x1b[31msecond\x1b[0m line\n"

	var output bytes.Buffer
	require.NoError(t, f.list.WritePreview(context.Background(), &output, sessionRowID(live.ID), testWidth, testHeight, testNow))
	lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
	require.Len(t, lines, 2)
	require.Contains(t, lines[0], "first line")
	require.Contains(t, lines[1], "second line")
	require.NotContains(t, output.String(), "\x1b")
}

func TestPreviewOfALongWindowTextShowsItsLastLines(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{live})
	var window []string
	for i := range 10 {
		window = append(window, fmt.Sprintf("line %d", i))
	}
	f.screen.texts[live.InstanceID] = strings.Join(window, "\n") + "\n"

	for _, height := range []int{1, 3, 10, 25} {
		lines := previewOfHeight(t, f, sessionRowID(live.ID), testWidth, height)
		require.Equal(t, window[max(len(window)-height, 0):], lines, "height %d", height)
	}
}

func TestPreviewOfAWindowThatCannotBeReadIsOneLineWithTheReason(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{live})

	lines := previewOf(t, f, sessionRowID(live.ID), testWidth)
	require.Len(t, lines, 1)
	require.Contains(t, lines[0], errFake.Error())
}

func TestPreviewOfAnActionIsOneSentence(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	for row, wanted := range map[RowID]string{
		startFreeSessionRowID():            "Choose a directory",
		startTicketSessionRowID(ticket.ID): "Choose a directory",
		forgetTicketRowID(ticket.ID):       string(ticket.ID),
		updateTicketRowID(ticket.ID):       string(ticket.ID),
	} {
		lines := previewOf(t, f, row, testWidth)
		require.Len(t, lines, 1, "%q", row)
		require.Contains(t, lines[0], wanted, "%q", row)
		require.True(t, strings.HasSuffix(lines[0], "."), "%q", row)
	}
	err := f.list.WritePreview(context.Background(), &bytes.Buffer{}, "bad", testWidth, testHeight, testNow)
	require.ErrorIs(t, err, errBadRow)
}

func stoppedSession(id string) model.Session {
	return session(id, model.NoTicket, model.StateStopped, time.Hour, false)
}

func TestPreviewOfAStoppedSessionIsItsCleanTailThenTheResumeSentence(t *testing.T) {
	t.Parallel()
	stopped := stoppedSession("stopped")
	f := newFixture(t, nil, []model.Session{stopped})
	f.store.tails[stopped.ID] = []model.TranscriptMessage{
		{Role: model.MessageRoleUser, Text: "fix\x1b[31m the\x1b[0m bug\n"},
		{Role: model.MessageRoleAssistant, Text: "\nFixed it.\nAll tests pass.\a"},
	}

	var output bytes.Buffer
	require.NoError(t, f.list.WritePreview(context.Background(), &output, sessionRowID(stopped.ID), testWidth, testHeight, testNow))
	require.NotContains(t, withoutColors(output.String()), "\x1b")
	require.NotContains(t, output.String(), "\a")
	lines := previewOf(t, f, sessionRowID(stopped.ID), testWidth)
	prompt := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "fix the bug") })
	response := slices.Index(lines, "Fixed it.")
	require.GreaterOrEqual(t, prompt, 0)
	require.Greater(t, response, prompt)
	require.Equal(t, "All tests pass.", lines[response+1])
	require.True(t, strings.HasPrefix(lines[prompt], promptMark))
	require.False(t, strings.HasPrefix(lines[response], promptMark))
	require.Contains(t, lines[len(lines)-1], "resumes")
}

func TestPreviewOfAStoppedSessionWithoutATailSaysSo(t *testing.T) {
	t.Parallel()
	stopped := stoppedSession("stopped")
	f := newFixture(t, nil, []model.Session{stopped})
	lines := previewOf(t, f, sessionRowID(stopped.ID), testWidth)
	require.Len(t, lines, 2)
	require.Contains(t, lines[0], "No transcript tail")
	require.Contains(t, lines[1], "resumes")
	for _, line := range lines {
		require.True(t, strings.HasSuffix(line, "."), "%q", line)
	}
}

func TestPreviewOfAStoppedSessionFailsWithTheReadOfItsTail(t *testing.T) {
	t.Parallel()
	stopped := stoppedSession("stopped")
	live := session("live", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{stopped, live})
	f.store.tailErr = errFake
	err := f.list.WritePreview(context.Background(), &bytes.Buffer{}, sessionRowID(stopped.ID), testWidth, testHeight, testNow)
	require.ErrorIs(t, err, errFake)
	require.NotEmpty(t, previewOf(t, f, sessionRowID(live.ID), testWidth), "a live session needs no tail")
}

func TestPreviewOfASessionThatStoppedDuringATurnSaysTheTailMayMissItsEnd(t *testing.T) {
	t.Parallel()
	crashed := stoppedSession("crashed")
	crashed.HasStoppedDuringTurn = true
	clean := stoppedSession("clean")
	f := newFixture(t, nil, []model.Session{crashed, clean})
	tail := []model.TranscriptMessage{{Role: model.MessageRoleUser, Text: "go"}}
	f.store.tails[crashed.ID] = tail
	f.store.tails[clean.ID] = tail

	crashedLines := previewOf(t, f, sessionRowID(crashed.ID), testWidth)
	cleanLines := previewOf(t, f, sessionRowID(clean.ID), testWidth)
	require.Len(t, crashedLines, len(cleanLines)+1)
	require.Contains(t, crashedLines[len(crashedLines)-2], "during a turn")
	require.Equal(t, cleanLines[len(cleanLines)-1], crashedLines[len(crashedLines)-1])
}

func TestPreviewOfALongTailShowsItsLastLinesABlankLineAndTheResumeSentence(t *testing.T) {
	t.Parallel()
	var texts []string
	for i := range 10 {
		texts = append(texts, fmt.Sprintf("reply %d", i))
	}
	stopped := stoppedSession("stopped")
	f := newFixture(t, nil, []model.Session{stopped})
	f.store.tails[stopped.ID] = []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: strings.Join(texts, "\n")}}

	for _, height := range []int{1, 3, 11, 25} {
		lines := previewOfHeight(t, f, sessionRowID(stopped.ID), testWidth, height)
		require.Len(t, lines, min(height, len(texts)+2), "height %d", height)
		require.Contains(t, lines[len(lines)-1], "resumes", "height %d", height)
		if height > 1 {
			require.Empty(t, lines[len(lines)-2], "height %d", height)
		}
		if height > 2 {
			require.Equal(t, texts[len(texts)-1], lines[len(lines)-3], "height %d", height)
		}
	}
}

func TestPreviewOfATailWrapsLongLinesAtTheWidth(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("ё", 25)
	stopped := stoppedSession("stopped")
	f := newFixture(t, nil, []model.Session{stopped})
	f.store.tails[stopped.ID] = []model.TranscriptMessage{
		{Role: model.MessageRoleUser, Text: long},
		{Role: model.MessageRoleAssistant, Text: long},
	}
	const width = 10
	lines := previewOf(t, f, sessionRowID(stopped.ID), width)
	var tailText strings.Builder
	for _, line := range lines[:len(lines)-1] {
		require.LessOrEqual(t, utf8.RuneCountInString(line), width, "%q", line)
		tailText.WriteString(strings.TrimPrefix(line, promptMark))
	}
	require.Equal(t, long+long, tailText.String())
}

func TestPreviewOfATicketIsTheTableOfItsSessions(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	live := session("live", ticket.ID, model.StateWorking, time.Minute, false)
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	free := session("free", model.NoTicket, model.StateReady, time.Minute, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{live, stopped, free})

	lines := previewOfHeight(t, f, ticketRowID(ticket.ID), testWidth, 2)
	require.Len(t, lines, 3, "the table is never cut to the height")
	require.Equal(t, ticketListTableOf(f, ticket.ID).header(), lines[0])
	require.Contains(t, lines[1], stateStyles[model.StateWorking].glyph)
	require.Contains(t, lines[2], stopped.PromptHead)
}

func TestPreviewDoesNotRepeatTheRow(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Technical task"}
	live := session("live", ticket.ID, model.StateWorking, time.Minute, false)
	unreadable := session("unreadable", ticket.ID, model.StateReady, time.Minute, false)
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{live, unreadable, stopped})
	f.screen.texts[live.InstanceID] = "window text"

	for _, s := range []model.Session{live, unreadable, stopped} {
		preview := strings.Join(previewOf(t, f, sessionRowID(s.ID), testWidth), "\n")
		repeated := []string{s.WorkDir, s.PromptHead, string(ticket.ID), ticket.Title, string(s.State), stateStyles[s.State].glyph}
		for _, part := range repeated {
			require.NotContains(t, preview, part, "%q", s.ID)
		}
	}
	preview := strings.Join(previewOf(t, f, ticketRowID(ticket.ID), testWidth), "\n")
	require.NotContains(t, preview, ticket.Title)
	require.NotContains(t, preview, string(ticket.Type))
}

func TestCleanLineLeavesOneLineWithoutControlCharacters(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"plain words",
		"tab\there",
		"line\nbreak\r\nand\rreturn",
		"\x1b[1;31mred\x1b[0m words",
		"\x1b]0;window title\x07title",
		"\x1b]8;;http://x\x1b\\link",
		"null\x00byte and del\x7f",
		"c1 \u009b31m control",
		"bidi \xe2\x80\xaeesrever\xe2\x80\xac",
		"line separator",
		"bad utf8 \xff\xfe",
		"cut escape \x1b",
		"cut sequence \x1b[31",
	} {
		line := cleanLine(text)
		require.NotContains(t, line, FieldSeparator, "%q", text)
		require.NotContains(t, line, "\n", "%q", text)
		for _, r := range line {
			require.Falsef(t, r < 0x20 || (r >= 0x7f && r <= 0x9f), "%q keeps %U", text, r)
			require.NotEqual(t, rightToLeftOverride, r, "%q", text)
		}
		require.Equal(t, line, strings.TrimSpace(line))
	}
	require.Equal(t, "red words", cleanLine("\x1b[1;31mred\x1b[0m words"))
	require.Equal(t, "title", cleanLine("\x1b]0;window title\x07title"))
	require.Equal(t, "tab here", cleanLine("tab\there"))
}

func TestTableOfATicketPreviewFillsThePreviewWidth(t *testing.T) {
	t.Parallel()
	f, long := tableFixture(t)
	for _, width := range []int{60, 90, 140} {
		lines := previewOf(t, f, ticketRowID(long), width)
		require.NotEmpty(t, lines)
		for _, line := range lines {
			require.Len(t, cells(line), width, "%q", line)
		}
	}
}

func previewOf(t *testing.T, f fixture, row RowID, width int) []string {
	t.Helper()
	return previewOfHeight(t, f, row, width, testHeight)
}

func previewOfHeight(t *testing.T, f fixture, row RowID, width, height int) []string {
	t.Helper()
	var output bytes.Buffer
	require.NoError(t, f.list.WritePreview(context.Background(), &output, row, width, height, testNow))
	return strings.Split(strings.TrimSuffix(withoutColors(output.String()), "\n"), "\n")
}

func TestOnlyTheTicketListHasAHeader(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID)), quit))
	runs := f.chooser.runs
	require.Len(t, runs, 4)
	require.Empty(t, runs[0].header)
	require.Empty(t, runs[1].header)
	require.NotEmpty(t, runs[2].header)
	require.Empty(t, runs[3].header)
}
