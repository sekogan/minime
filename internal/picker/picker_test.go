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
	testNow        = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	testDefaultDir = "/home/user/work"
	testHomeDir    = "/home/user"
	errFake        = errors.New("fake failure")
)

const (
	rightToLeftOverride rune = 0x202e
	lineSeparator       rune = 0x2028
)

// fakeStore keeps the model in memory. The update with the number
// failingUpdate fails with errFake. The first update has the number 1.
type fakeStore struct {
	t             *testing.T
	model         *model.Model
	isUpdating    bool
	updates       int
	attempts      int
	failingUpdate int
}

func newFakeStore(t *testing.T, tickets []model.Ticket, sessions []model.Session) *fakeStore {
	t.Helper()
	m, err := model.New(tickets, sessions)
	require.NoError(t, err)
	return &fakeStore{t: t, model: m}
}

func (s *fakeStore) copyModel() *model.Model {
	m, err := model.New(s.model.Tickets(), s.model.Sessions())
	require.NoError(s.t, err)
	return m
}

func (s *fakeStore) Load(context.Context) (*model.Model, error) {
	return s.copyModel(), nil
}

func (s *fakeStore) Update(_ context.Context, change func(*model.Model) error) error {
	s.isUpdating = true
	defer func() { s.isUpdating = false }()
	s.attempts++
	if s.attempts == s.failingUpdate {
		return errFake
	}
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
	workDir string
	ticket  model.TicketID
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

func (l *fakeLauncher) Start(ctx context.Context, workDir string, ticket model.TicketID, now time.Time) (model.InstanceID, error) {
	l.starts = append(l.starts, startCall{workDir: workDir, ticket: ticket})
	if l.err != nil {
		return "", l.err
	}
	instance := l.newInstance()
	err := l.store.Update(ctx, func(m *model.Model) error {
		return m.StartSession(model.SessionID("session-"+string(instance)), workDir, ticket, instance, now)
	})
	return instance, err
}

func (l *fakeLauncher) Resume(ctx context.Context, id model.SessionID, now time.Time) (model.InstanceID, error) {
	l.resumes = append(l.resumes, id)
	instance := l.newInstance()
	err := l.store.Update(ctx, func(m *model.Model) error {
		return m.ResumeSession(id, instance, now)
	})
	return instance, err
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
	ticket, exists := f.known[id]
	if !exists {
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

func (s *fakeScreen) Show(_ context.Context, instance model.InstanceID) error {
	require.False(s.t, s.store.isUpdating, "Show runs inside an update of the store")
	s.shown = append(s.shown, instance)
	return nil
}

func (s *fakeScreen) Capture(_ context.Context, instance model.InstanceID) (string, error) {
	text, exists := s.texts[instance]
	if !exists {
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
// ones. The check of a failing path fails. Walk visits the walked paths
// in order and records each root.
type fakeDirectories struct {
	missing map[string]bool
	failing map[string]bool
	walked  []string
	roots   []string
	visits  int
}

func (d *fakeDirectories) IsDirectory(path string) (bool, error) {
	if d.failing[path] {
		return false, errFake
	}
	return !d.missing[path], nil
}

func (d *fakeDirectories) Walk(ctx context.Context, root string, visit func(path string) error) error {
	d.roots = append(d.roots, root)
	for _, path := range d.walked {
		err := ctx.Err()
		if err != nil {
			return err
		}
		d.visits++
		err = visit(path)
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
	back     = Choice{Key: KeyEsc}
	quit     = Choice{Key: KeyCtrlC}
	mainList = Menu{Kind: MainList}
)

func ticketList(ticket model.TicketID) Menu {
	return Menu{Kind: TicketList, Ticket: ticket}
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
		directories: &fakeDirectories{missing: map[string]bool{}, failing: map[string]bool{}},
		chooser:     &fakeChooser{t: t},
	}
	var err error
	f.picker, err = New(testDefaultDir, testHomeDir, f.parts())
	require.NoError(t, err)
	f.list = NewList(f.store, f.refresher, f.screen, f.directories, testHomeDir)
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
	session, exists := f.store.model.Session(id)
	require.True(t, exists, "session %q", id)
	return session
}

// session builds a session whose state began ago before testNow. A
// session that is unread was last seen before its state began.
func session(id string, ticket model.TicketID, state model.SessionState, ago time.Duration, isUnread bool) model.Session {
	since := testNow.Add(-ago)
	seen := since.Add(time.Second)
	if isUnread {
		seen = since.Add(-time.Second)
	}
	s := model.Session{
		ID:         model.SessionID(id),
		TicketID:   ticket,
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
	_, err := New("", testHomeDir, f.parts())
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, err = New(testDefaultDir, "", f.parts())
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, err = New(testDefaultDir, "home/user", f.parts())
	require.ErrorIs(t, err, errRelativeHome)
	_, err = New(testDefaultDir, testHomeDir, Parts{Store: f.store})
	require.ErrorIs(t, err, errMissingPart)
	withoutDirectories := f.parts()
	withoutDirectories.Directories = nil
	_, err = New(testDefaultDir, testHomeDir, withoutDirectories)
	require.ErrorIs(t, err, errMissingPart)
}

func TestOpenRefreshesMarksTheCurrentSessionSeenAndShowsTheMainList(t *testing.T) {
	t.Parallel()
	current := session("current", model.NoTicket, model.StateIdle, time.Minute, true)
	f := newFixture(t, nil, []model.Session{current})
	f.screen.current = current.InstanceID

	require.NoError(t, f.open(back))
	require.Equal(t, 1, f.refresher.calls)
	require.False(t, f.session(t, current.ID).IsUnread())
	require.Equal(t, testNow, f.session(t, current.ID).LastSeenAt)
	require.Equal(t, []chooserRun{{prompt: defaultPrompt, menu: mainList}}, f.chooser.runs)
}

func TestOpenOutsideAWindowOfAnInstanceChangesNoSession(t *testing.T) {
	t.Parallel()
	for _, current := range []model.InstanceID{"", "unknown"} {
		f := newFixture(t, nil, []model.Session{session("a", model.NoTicket, model.StateIdle, time.Minute, true)})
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
	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), quit))
	require.Len(t, f.chooser.runs, 2)
	require.Empty(t, f.screen.shown)
	require.Empty(t, f.launcher.starts)
}

func TestEscInATicketListGoesBackToTheMainList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), back, back))
	require.Equal(t, []chooserRun{
		{prompt: defaultPrompt, menu: mainList},
		{prompt: ticketPrompt(ticket.ID, defaultPrompt), header: ticketHeader(ticket, testHomeDir, false), menu: ticketList(ticket.ID)},
		{prompt: defaultPrompt, menu: mainList},
	}, f.chooser.runs)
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
		_, isSeen := words[hint.Key]
		require.False(t, isSeen, "key %d comes twice in %v", hint.Key, keys)
		words[hint.Key] = hint.Words
	}
	return words
}

func TestEveryMenuOffersEnterAndEscWithAHint(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("in", newSessionInRowID(ticket.ID)),
		accept("all", allDirectoriesRowID()), quit))
	require.Equal(t, []Menu{mainList, ticketList(ticket.ID), directoryMenu(ticket.ID), allDirectoriesMenu(ticket.ID)},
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
	live := session("live", model.NoTicket, model.StateIdle, time.Minute, true)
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

	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), quit))
	require.Len(t, f.laterRuns(), 1)
	require.Equal(t, ticketList(ticket.ID), f.laterRuns()[0].menu)
	require.True(t, strings.HasPrefix(f.laterRuns()[0].prompt, string(ticket.ID)), "%q", f.laterRuns()[0].prompt)
	require.Empty(t, f.screen.shown)
	require.Empty(t, f.launcher.starts)
}

func TestEnterOnAnActionRowStartsASessionAndShowsIt(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	for _, want := range []struct {
		choices []Choice
		ticket  model.TicketID
	}{
		{choices: []Choice{accept("create", newFreeRowID())}, ticket: model.NoTicket},
		{choices: []Choice{accept("", ticketRowID(ticket.ID)), accept("create", newSessionRowID(ticket.ID))}, ticket: ticket.ID},
	} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		require.NoError(t, f.open(want.choices...))
		require.Equal(t, []startCall{{workDir: testDefaultDir, ticket: want.ticket}}, f.launcher.starts)
		require.Len(t, f.screen.shown, 1)
		started, isHeld := f.store.model.SessionOfInstance(f.screen.shown[0])
		require.True(t, isHeld)
		require.Equal(t, want.ticket, started.TicketID)
		require.Len(t, f.chooser.runs, len(want.choices), "the picker ends after the start")
	}
}

func directoryMenu(ticket model.TicketID) Menu {
	return Menu{Kind: DirectoryMenu, Ticket: ticket, Directories: RecentDirectories}
}

func allDirectoriesMenu(ticket model.TicketID) Menu {
	return Menu{Kind: DirectoryMenu, Ticket: ticket, Directories: AllDirectories}
}

func TestInActionRowOpensTheDirectoryMenuAndEscGoesBackToItsOrigin(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(accept("in", newFreeInRowID()), back, quit))
	require.Equal(t, []chooserRun{
		{prompt: directoryPrompt, menu: directoryMenu(model.NoTicket)},
		{prompt: defaultPrompt, menu: mainList},
	}, f.laterRuns())

	f = newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("in", newSessionInRowID(ticket.ID)), back, quit))
	require.Equal(t, []chooserRun{
		{prompt: ticketPrompt(ticket.ID, defaultPrompt), header: ticketHeader(ticket, testHomeDir, false), menu: ticketList(ticket.ID)},
		{prompt: ticketPrompt(ticket.ID, directoryPrompt), menu: directoryMenu(ticket.ID)},
		{prompt: ticketPrompt(ticket.ID, defaultPrompt), header: ticketHeader(ticket, testHomeDir, false), menu: ticketList(ticket.ID)},
	}, f.laterRuns())
	require.Empty(t, f.launcher.starts)
}

func TestShowAllOpensAllDirectoriesAndEscGoesBackToTheRecentOnes(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(accept("in", newFreeInRowID()), accept("all", allDirectoriesRowID()), back, back, quit))
	require.Equal(t, []chooserRun{
		{prompt: directoryPrompt, menu: directoryMenu(model.NoTicket)},
		{prompt: directoryPrompt, menu: allDirectoriesMenu(model.NoTicket)},
		{prompt: directoryPrompt, menu: directoryMenu(model.NoTicket)},
		{prompt: defaultPrompt, menu: mainList},
	}, f.laterRuns())

	f = newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("in", newSessionInRowID(ticket.ID)), accept("all", allDirectoriesRowID()), back, quit))
	require.Equal(t, []chooserRun{
		{prompt: ticketPrompt(ticket.ID, defaultPrompt), header: ticketHeader(ticket, testHomeDir, false), menu: ticketList(ticket.ID)},
		{prompt: ticketPrompt(ticket.ID, directoryPrompt), menu: directoryMenu(ticket.ID)},
		{prompt: ticketPrompt(ticket.ID, directoryPrompt), menu: allDirectoriesMenu(ticket.ID)},
		{prompt: ticketPrompt(ticket.ID, directoryPrompt), menu: directoryMenu(ticket.ID)},
	}, f.laterRuns())
	require.Empty(t, f.launcher.starts)
}

var switchMode = Choice{Key: KeyTab}

func TestTabSwitchesTheDirectoryModeAndKeepsTheTypedText(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	toAll := Choice{Key: KeyTab, Query: "proj"}
	toRecent := Choice{Key: KeyTab, Query: "projects/a"}
	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("in", newSessionInRowID(ticket.ID)), toAll, toRecent, switchMode, back, back, quit))
	withQuery := func(menu Menu, query string) Menu {
		menu.Query = query
		return menu
	}
	require.Equal(t, []Menu{
		ticketList(ticket.ID),
		directoryMenu(ticket.ID),
		withQuery(allDirectoriesMenu(ticket.ID), "proj"),
		withQuery(directoryMenu(ticket.ID), "projects/a"),
		allDirectoriesMenu(ticket.ID),
		directoryMenu(ticket.ID),
		ticketList(ticket.ID),
	}, menusOf(f.laterRuns()))
	require.Empty(t, f.launcher.starts)
}

func TestDirectoryMenuHintsNameTheOtherModeInKeyOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(accept("in", newFreeInRowID()), switchMode, quit))
	for i, want := range map[int]string{1: "all directories", 2: "recent directories"} {
		keys := f.chooser.keys[i]
		require.Equal(t, []Key{KeyEnter, KeyTab, KeyEsc, KeyCtrlC}, keysOf(keys))
		require.Equal(t, want, hintWords(t, keys)[KeyTab])
	}
}

func TestTabOutsideTheDirectoryMenuIsAnError(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.ErrorIs(t, f.open(switchMode), errBadChoice)

	f = newFixture(t, []model.Ticket{ticket}, nil)
	require.ErrorIs(t, f.open(accept("", ticketRowID(ticket.ID)), switchMode), errBadChoice)
	for _, keys := range f.chooser.keys {
		require.NotContains(t, keysOf(keys), KeyTab)
	}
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

func TestShowAllOutsideTheDirectoryMenuIsAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.ErrorIs(t, f.open(accept("", allDirectoriesRowID())), errBadRow)
	require.Empty(t, f.laterRuns())
}

func TestQuitInTheDirectoryMenuEndsOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(accept("in", newFreeInRowID()), quit))
	require.Len(t, f.laterRuns(), 1)
	require.Empty(t, f.launcher.starts)
}

func TestEnterOnADirectoryStartsASessionThereForTheTicketOfTheMenu(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	for _, want := range []struct {
		choices []Choice
		ticket  model.TicketID
	}{
		{choices: []Choice{accept("in", newFreeInRowID()), accept("proj", directoryRowID("/src/project"))}, ticket: model.NoTicket},
		{choices: []Choice{accept("", ticketRowID(ticket.ID)), accept("in", newSessionInRowID(ticket.ID)), accept("proj", directoryRowID("/src/project"))}, ticket: ticket.ID},
	} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		require.NoError(t, f.open(want.choices...))
		require.Equal(t, []startCall{{workDir: "/src/project", ticket: want.ticket}}, f.launcher.starts)
		require.Len(t, f.screen.shown, 1)
		started, isHeld := f.store.model.SessionOfInstance(f.screen.shown[0])
		require.True(t, isHeld)
		require.Equal(t, "/src/project", started.WorkDir)
		require.Len(t, f.chooser.runs, len(want.choices), "the picker ends after the start")
	}
}

func TestEnterOnATypedPathStartsASessionThereInBothModes(t *testing.T) {
	t.Parallel()
	for query, wanted := range map[string]string{
		"~/src/new":       testHomeDir + "/src/new",
		"~/":              testHomeDir,
		"/opt/tools/":     "/opt/tools",
		"/opt/../srv/web": "/srv/web",
	} {
		for _, opening := range [][]Choice{
			{accept("in", newFreeInRowID())},
			{accept("in", newFreeInRowID()), accept("all", allDirectoriesRowID())},
		} {
			f := newFixture(t, nil, nil)
			require.NoError(t, f.open(append(opening, accept(query, ""))...), "%q", query)
			require.Equal(t, []startCall{{workDir: wanted, ticket: model.NoTicket}}, f.launcher.starts, "%q", query)
		}
	}
}

func TestEnterOnATypedPathThatIsNotAnAbsoluteDirectoryIsAnError(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"", "src/project", "~", "~user/src", "./here", "PROJ-1188"} {
		f := newFixture(t, nil, nil)
		err := f.open(accept("in", newFreeInRowID()), accept(query, ""))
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
		err := f.open(accept("in", newFreeInRowID()), choice)
		require.ErrorIs(t, err, errNotDirectory, "%+v", choice)
		require.Empty(t, f.launcher.starts, "%+v", choice)
		require.Empty(t, f.screen.shown, "%+v", choice)
	}
}

func ticketWithWorkDir(workDir string) model.Ticket {
	return model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task", WorkDir: workDir}
}

func TestCreateOnATicketStartsInItsDirectoryAndAFreeSessionInTheDefault(t *testing.T) {
	t.Parallel()
	ticket := ticketWithWorkDir("/src/project")
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("create", newSessionRowID(ticket.ID))))
	require.Equal(t, []startCall{{workDir: "/src/project", ticket: ticket.ID}}, f.launcher.starts)
	require.Len(t, f.screen.shown, 1)

	f = newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(accept("create", newFreeRowID())))
	require.Equal(t, []startCall{{workDir: testDefaultDir, ticket: model.NoTicket}}, f.launcher.starts)
}

func TestCreateOnATicketWhoseDirectoryIsGoneFailsWithoutAStart(t *testing.T) {
	t.Parallel()
	ticket := ticketWithWorkDir("/src/gone")
	f := newFixture(t, []model.Ticket{ticket}, nil)
	f.directories.missing["/src/gone"] = true

	err := f.open(accept("create", newSessionRowID(ticket.ID)))
	require.ErrorIs(t, err, errNotDirectory)
	require.Contains(t, err.Error(), "/src/gone")
	require.Empty(t, f.launcher.starts, "no start in the default directory")
	require.Empty(t, f.screen.shown)
}

func TestStartInAChosenDirectoryMakesItTheTicketDirectory(t *testing.T) {
	t.Parallel()
	ticket := ticketWithWorkDir("/src/old")
	for _, chosen := range []Choice{accept("proj", directoryRowID("/src/project")), accept("~/src/project", "")} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		require.NoError(t, f.open(accept("in", newSessionInRowID(ticket.ID)), chosen), "%+v", chosen)
		stored, _ := f.store.model.Ticket(ticket.ID)
		require.Len(t, f.launcher.starts, 1)
		require.Equal(t, f.launcher.starts[0].workDir, stored.WorkDir, "%+v", chosen)
		require.Len(t, f.screen.shown, 1)
	}
}

func TestFailedStartInAChosenDirectoryStoresNothing(t *testing.T) {
	t.Parallel()
	ticket := ticketWithWorkDir("/src/old")
	f := newFixture(t, []model.Ticket{ticket}, nil)
	f.launcher.err = errFake

	err := f.open(accept("in", newSessionInRowID(ticket.ID)), accept("proj", directoryRowID("/src/project")))
	require.ErrorIs(t, err, errFake)
	stored, _ := f.store.model.Ticket(ticket.ID)
	require.Equal(t, "/src/old", stored.WorkDir)
	require.Empty(t, f.screen.shown)
}

func TestFailureToStoreTheDirectoryStillShowsTheNewSession(t *testing.T) {
	t.Parallel()
	ticket := ticketWithWorkDir("")
	f := newFixture(t, []model.Ticket{ticket}, nil)
	f.store.failingUpdate = 2

	err := f.open(accept("in", newSessionInRowID(ticket.ID)), accept("proj", directoryRowID("/src/project")))
	require.ErrorIs(t, err, errFake)
	require.Len(t, f.launcher.starts, 1)
	require.Len(t, f.screen.shown, 1)
	started, isHeld := f.store.model.SessionOfInstance(f.screen.shown[0])
	require.True(t, isHeld)
	require.Equal(t, "/src/project", started.WorkDir)
	stored, _ := f.store.model.Ticket(ticket.ID)
	require.Empty(t, stored.WorkDir)
}

func TestTicketHeaderOfAMenuMarksAMissingDirectory(t *testing.T) {
	t.Parallel()
	ticket := ticketWithWorkDir(testHomeDir + "/src/project")
	for _, isMissing := range []bool{false, true} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		f.directories.missing[ticket.WorkDir] = isMissing
		require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), quit))
		require.Equal(t, ticketHeader(ticket, testHomeDir, isMissing), f.laterRuns()[0].header)
	}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	f.directories.failing[ticket.WorkDir] = true
	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), quit))
	require.Equal(t, ticketHeader(ticket, testHomeDir, false), f.laterRuns()[0].header, "a failed check shows no mark")
}

func TestForgetRemovesTheTicketAndGoesBackToTheMainList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("forget", forgetTicketRowID(ticket.ID)), quit))
	_, exists := f.store.model.Ticket(ticket.ID)
	require.False(t, exists)
	require.Len(t, f.laterRuns(), 2)
	require.Equal(t, mainList, f.laterRuns()[1].menu)
}

func TestForgetRefusesATicketThatASessionHolds(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{stopped})

	err := f.open(accept("", forgetTicketRowID(ticket.ID)))
	require.ErrorIs(t, err, model.ErrTicketInUse)
	_, exists := f.store.model.Ticket(ticket.ID)
	require.True(t, exists)
	require.Empty(t, f.laterRuns())
}

func TestUpdateReplacesTheTicketDataAndStaysInTheTicketList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task", Kind: model.TicketKindTask}
	tied := session("tied", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{tied})
	fresh := model.Ticket{ID: ticket.ID, Title: "Add export to JSON", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityCritical}
	f.tickets.known[ticket.ID] = fresh

	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("update", updateTicketRowID(ticket.ID)), quit))
	require.Equal(t, []model.TicketID{ticket.ID}, f.tickets.fetched)
	stored, exists := f.store.model.Ticket(ticket.ID)
	require.True(t, exists)
	require.Equal(t, fresh, stored)
	require.Equal(t, ticket.ID, f.session(t, tied.ID).TicketID)
	require.Len(t, f.laterRuns(), 2)
	require.Equal(t, ticketList(ticket.ID), f.laterRuns()[1].menu)
	require.Equal(t, ticketHeader(fresh, testHomeDir, false), f.laterRuns()[1].header, "the header shows the new data")
}

func TestFailedUpdateReportsTheErrorAndChangesNothing(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	err := f.open(accept("", ticketRowID(ticket.ID)), accept("update", updateTicketRowID(ticket.ID)))
	require.ErrorIs(t, err, model.ErrUnknownTicket)
	require.Equal(t, []model.TicketID{ticket.ID}, f.tickets.fetched)
	stored, _ := f.store.model.Ticket(ticket.ID)
	require.Equal(t, ticket, stored)
	require.Zero(t, f.store.updates)
	require.Len(t, f.laterRuns(), 1)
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

func TestEnterOnATypedTicketIDAddsTheTicketAndOpensItsList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1310", Title: "Update docs", Type: "Bug"}
	for _, query := range []string{"PROJ-1310", " proj-1310 "} {
		f := newFixture(t, nil, nil)
		f.tickets.known[ticket.ID] = ticket

		require.NoError(t, f.open(accept(query, ""), quit))
		require.Equal(t, []model.TicketID{ticket.ID}, f.tickets.fetched)
		stored, exists := f.store.model.Ticket(ticket.ID)
		require.True(t, exists)
		require.Equal(t, ticket, stored)
		require.Len(t, f.laterRuns(), 1)
		require.Equal(t, ticketList(ticket.ID), f.laterRuns()[0].menu)
		require.Contains(t, f.laterRuns()[0].prompt, string(ticket.ID))
	}
}

func TestEnterOnATypedTicketIDOfTheModelAsksNoLookup(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1310", Title: "Update docs", Type: "Bug"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	require.NoError(t, f.open(accept("PROJ-1310", ""), quit))
	require.Empty(t, f.tickets.fetched)
	require.Equal(t, []chooserRun{{prompt: ticketPrompt(ticket.ID, defaultPrompt), header: ticketHeader(ticket, testHomeDir, false), menu: ticketList(ticket.ID)}}, f.laterRuns())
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
	for _, row := range []RowID{"session", "session:", "nothing:x", "new-free:x", "ticket:%zz", "forget-ticket:", "update-ticket:", "directory:", "new-free-in:x", "new-session-in:", "all-directories:x"} {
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

func TestPreviewOfCreateNamesTheDirectoryWhereTheSessionStarts(t *testing.T) {
	t.Parallel()
	for workDir, wanted := range map[string]string{
		"":                           "default directory",
		testHomeDir + "/src/project": "~/src/project",
		"/opt/a\nb\x1b[31mred":       cleanLine("/opt/a\nb\x1b[31mred"),
	} {
		ticket := ticketWithWorkDir(workDir)
		f := newFixture(t, []model.Ticket{ticket}, nil)
		lines := previewOf(t, f, newSessionRowID(ticket.ID), testWidth)
		require.Len(t, lines, 1, "%q", workDir)
		require.Contains(t, lines[0], wanted, "%q", workDir)
		require.NotContains(t, lines[0], "\n", "%q", workDir)
	}
	f := newFixture(t, nil, nil)
	err := f.list.Preview(context.Background(), &bytes.Buffer{}, newSessionRowID("PROJ-404"), testWidth, testHeight, testNow)
	require.ErrorIs(t, err, model.ErrUnknownTicket)
}

func TestPreviewOfALiveSessionIsOnlyItsCleanWindowText(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{live})
	f.screen.texts[live.InstanceID] = "first line\n  \x1b[31msecond\x1b[0m line\n"

	var output bytes.Buffer
	require.NoError(t, f.list.Preview(context.Background(), &output, sessionRowID(live.ID), testWidth, testHeight, testNow))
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
		newFreeRowID():               "free session",
		newSessionRowID(ticket.ID):   string(ticket.ID),
		newFreeInRowID():             "Choose a directory",
		newSessionInRowID(ticket.ID): "Choose a directory",
		forgetTicketRowID(ticket.ID): string(ticket.ID),
		updateTicketRowID(ticket.ID): string(ticket.ID),
	} {
		lines := previewOf(t, f, row, testWidth)
		require.Len(t, lines, 1, "%q", row)
		require.Contains(t, lines[0], wanted, "%q", row)
		require.True(t, strings.HasSuffix(lines[0], "."), "%q", row)
	}
	err := f.list.Preview(context.Background(), &bytes.Buffer{}, "bad", testWidth, testHeight, testNow)
	require.ErrorIs(t, err, errBadRow)
}

func stoppedWithTail(id string, tail ...model.TranscriptMessage) model.Session {
	stopped := session(id, model.NoTicket, model.StateStopped, time.Hour, false)
	stopped.TranscriptTail = tail
	return stopped
}

func TestPreviewOfAStoppedSessionIsItsCleanTailThenTheResumeSentence(t *testing.T) {
	t.Parallel()
	stopped := stoppedWithTail("stopped",
		model.TranscriptMessage{Role: model.MessageRoleUser, Text: "fix\x1b[31m the\x1b[0m bug\n"},
		model.TranscriptMessage{Role: model.MessageRoleAssistant, Text: "\nFixed it.\nAll tests pass.\a"},
	)
	f := newFixture(t, nil, []model.Session{stopped})

	var output bytes.Buffer
	require.NoError(t, f.list.Preview(context.Background(), &output, sessionRowID(stopped.ID), testWidth, testHeight, testNow))
	require.NotContains(t, withoutColors(output.String()), "\x1b")
	require.NotContains(t, output.String(), "\a")
	lines := previewOf(t, f, sessionRowID(stopped.ID), testWidth)
	prompt := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "fix the bug") })
	reply := slices.Index(lines, "Fixed it.")
	require.GreaterOrEqual(t, prompt, 0)
	require.Greater(t, reply, prompt)
	require.Equal(t, "All tests pass.", lines[reply+1])
	require.True(t, strings.HasPrefix(lines[prompt], promptMark))
	require.False(t, strings.HasPrefix(lines[reply], promptMark))
	require.Contains(t, lines[len(lines)-1], "resumes")
}

func TestPreviewOfAStoppedSessionWithoutATailSaysSo(t *testing.T) {
	t.Parallel()
	stopped := stoppedWithTail("stopped")
	f := newFixture(t, nil, []model.Session{stopped})
	lines := previewOf(t, f, sessionRowID(stopped.ID), testWidth)
	require.Len(t, lines, 2)
	require.Contains(t, lines[0], "No transcript tail")
	require.Contains(t, lines[1], "resumes")
	for _, line := range lines {
		require.True(t, strings.HasSuffix(line, "."), "%q", line)
	}
}

func TestPreviewOfASessionThatStoppedDuringATurnSaysTheTailMayMissItsEnd(t *testing.T) {
	t.Parallel()
	crashed := stoppedWithTail("crashed", model.TranscriptMessage{Role: model.MessageRoleUser, Text: "go"})
	crashed.HasStoppedDuringTurn = true
	clean := stoppedWithTail("clean", model.TranscriptMessage{Role: model.MessageRoleUser, Text: "go"})
	f := newFixture(t, nil, []model.Session{crashed, clean})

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
	stopped := stoppedWithTail("stopped", model.TranscriptMessage{Role: model.MessageRoleAssistant, Text: strings.Join(texts, "\n")})
	f := newFixture(t, nil, []model.Session{stopped})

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
	stopped := stoppedWithTail("stopped",
		model.TranscriptMessage{Role: model.MessageRoleUser, Text: long},
		model.TranscriptMessage{Role: model.MessageRoleAssistant, Text: long},
	)
	f := newFixture(t, nil, []model.Session{stopped})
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
	free := session("free", model.NoTicket, model.StateIdle, time.Minute, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{live, stopped, free})

	lines := previewOfHeight(t, f, ticketRowID(ticket.ID), testWidth, 2)
	require.Len(t, lines, 3, "the table is never cut to the height")
	require.Equal(t, headerText(ticketListColumns(testWidth)), lines[0])
	require.Contains(t, lines[1], stateStyles[model.StateWorking].glyph)
	require.Contains(t, lines[2], stopped.PromptHead)
}

func TestPreviewDoesNotRepeatTheRow(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Technical task"}
	live := session("live", ticket.ID, model.StateWorking, time.Minute, false)
	unreadable := session("unreadable", ticket.ID, model.StateIdle, time.Minute, false)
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
	require.NoError(t, f.list.Preview(context.Background(), &output, row, width, height, testNow))
	return strings.Split(strings.TrimSuffix(withoutColors(output.String()), "\n"), "\n")
}

func TestDirectoryMenuOfATicketHasNoHeaderAndTheTicketListHasOne(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("in", newSessionInRowID(ticket.ID)), quit))
	runs := f.laterRuns()
	require.Len(t, runs, 2)
	require.NotEmpty(t, runs[0].header)
	require.Empty(t, runs[1].header)
}
