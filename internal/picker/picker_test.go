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

// fakeRefresher counts its calls and fails with err if it is set. It
// runs change first if change is set.
type fakeRefresher struct {
	calls  int
	err    error
	change func()
	// pending are the instances that PendingInstances returns. Refresh
	// clears them.
	pending []model.InstanceID
}

func (r *fakeRefresher) PendingInstances(context.Context) ([]model.InstanceID, error) {
	return r.pending, nil
}

func (r *fakeRefresher) Refresh(context.Context, time.Time) error {
	r.calls++
	r.pending = nil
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
	pending []model.SessionID
	next    int
	err     error
}

func (l *fakeLauncher) newInstance() model.InstanceID {
	l.next++
	return model.InstanceID(fmt.Sprintf("new%d", l.next))
}

func (l *fakeLauncher) Start(_ context.Context, workDir string, ticketID model.TicketID, prompt string, now time.Time) (model.InstanceID, error) {
	l.starts = append(l.starts, startCall{workDir: workDir, ticketID: ticketID, prompt: prompt})
	if l.err != nil {
		return "", l.err
	}
	instanceID := l.newInstance()
	id := model.SessionID("session-" + string(instanceID))
	session, instance, err := model.NewSession(id, workDir, ticketID, "", instanceID, now)
	l.store.save(session, instance)
	return instanceID, err
}

func (l *fakeLauncher) Resume(_ context.Context, id model.SessionID, now time.Time) (model.InstanceID, error) {
	l.resumes = append(l.resumes, id)
	if l.err != nil {
		return "", l.err
	}
	instanceID := l.newInstance()
	session := l.store.sessions[id]
	instance, err := session.Resume(instanceID, now)
	l.store.save(session, instance)
	return instanceID, err
}

func (l *fakeLauncher) StartPending(_ context.Context, id model.SessionID, now time.Time) (model.InstanceID, error) {
	l.pending = append(l.pending, id)
	if l.err != nil {
		return "", l.err
	}
	instanceID := l.newInstance()
	session := l.store.sessions[id]
	instance, err := session.StartPending(instanceID, now)
	l.store.save(session, instance)
	return instanceID, err
}

// fakeScreen fails to show a window with showErr if it is set.
type fakeScreen struct {
	t       *testing.T
	showErr error
	store   *fakeStore
	shown   []model.InstanceID
	texts   map[model.InstanceID]string
	titles  map[model.InstanceID]string
	current model.InstanceID
	// titlesErr makes PaneTitles fail if it is set. beforeTitles runs first
	// if it is set.
	titlesErr    error
	beforeTitles func()
	windowNames  map[model.InstanceID]string
}

func (s *fakeScreen) WindowNames(context.Context) (map[model.InstanceID]string, error) {
	return s.windowNames, nil
}

func (s *fakeScreen) Show(_ context.Context, instanceID model.InstanceID) error {
	require.False(s.t, s.store.isUpdating, "Show runs inside an update of the store")
	s.shown = append(s.shown, instanceID)
	return s.showErr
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
	if s.beforeTitles != nil {
		s.beforeTitles()
	}
	return s.titles, s.titlesErr
}

// fakeDirectories holds every path as a directory except the missing ones.
// The check and the resolve of a failing path fail.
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

// fakeChooser returns its choices in order. A run after the last choice
// fails the test.
type fakeChooser struct {
	t       *testing.T
	choices []Choice
	runs    []chooserRun
	keys    [][]KeyHint
	hints   []string
	err     error
	// whileOpen runs during Run if it is set.
	whileOpen func(menu Menu, update func(context.Context, OpenList))
}

func (c *fakeChooser) Run(_ context.Context, prompt, hint string, header []string, keys []KeyHint, menu Menu, update func(context.Context, OpenList)) (Choice, error) {
	c.runs = append(c.runs, chooserRun{prompt: prompt, header: header, menu: menu})
	c.keys = append(c.keys, keys)
	c.hints = append(c.hints, hint)
	if c.whileOpen != nil {
		c.whileOpen(menu, update)
	}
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

func acceptText(query string, row RowID) Choice {
	return Choice{Key: KeyAltEnter, Query: query, Row: row}
}

var (
	back         = Choice{Key: KeyEsc}
	quit         = Choice{Key: KeyCtrlC}
	switchMode   = Choice{Key: KeyTab}
	sessionsMenu = Menu{Kind: MainList, Mode: SessionsView}
	ticketsMenu  = Menu{Kind: MainList, Mode: TicketsView}
)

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

func never(time.Duration) <-chan time.Time {
	return nil
}

type fixture struct {
	store       *fakeStore
	refresher   *fakeRefresher
	launcher    *fakeLauncher
	screen      *fakeScreen
	directories *fakeDirectories
	chooser     *fakeChooser
	errorLog    *fakeErrorLog
	picker      *Picker
	errorViewer *ErrorViewer
	list        *List
}

func newFixture(t *testing.T, tickets []model.Ticket, sessions []model.Session) fixture {
	t.Helper()
	store := newFakeStore(t, tickets, sessions)
	f := fixture{
		store:       store,
		refresher:   &fakeRefresher{},
		launcher:    &fakeLauncher{store: store},
		screen:      &fakeScreen{t: t, store: store, texts: map[model.InstanceID]string{}, titles: map[model.InstanceID]string{}},
		directories: &fakeDirectories{missing: map[string]bool{}, failing: map[string]bool{}, links: map[string]string{}},
		chooser:     &fakeChooser{t: t},
		errorLog:    &fakeErrorLog{},
	}
	var err error
	f.picker, err = New(testHomeDir, f.parts())
	require.NoError(t, err)
	f.list = f.picker.list
	f.errorViewer, err = NewErrorViewer(f.errorViewerParts())
	require.NoError(t, err)
	return f
}

func (f fixture) parts() Parts {
	return Parts{
		Store:                 f.store,
		Refresher:             f.refresher,
		Launcher:              f.launcher,
		Screen:                f.screen,
		Directories:           f.directories,
		Chooser:               f.chooser,
		StartRate:             testStartRate,
		IsBackgroundWatcherOn: true,
	}
}

// open runs Open. The user makes the choices in order.
func (f fixture) open(choices ...Choice) error {
	f.chooser.choices = choices
	return f.picker.Open(context.Background(), clock, never)
}

// openWithFailure runs Open. The last choice must fail and open its menu
// again with the typed text. openWithFailure returns the error that this menu
// shows.
func (f fixture) openWithFailure(t *testing.T, choices ...Choice) string {
	t.Helper()
	require.NoError(t, f.open(append(slices.Clone(choices), quit)...))
	runs := f.chooser.runs
	require.GreaterOrEqual(t, len(runs), 2)
	failed, reopened := runs[len(runs)-2], runs[len(runs)-1]
	require.Equal(t, reopenedMenu(failed.menu, choices[len(choices)-1]), reopened.menu)
	require.Equal(t, failed.prompt, reopened.prompt)
	errorLines := reopened.header[:len(reopened.header)-len(failed.header)]
	require.NotEmpty(t, errorLines)
	require.Equal(t, slices.Concat(errorLines, failed.header), reopened.header)
	return withoutColors(strings.Join(errorLines, ""))
}

// laterRuns returns the menus that Open showed after the first main
// list.
func (f fixture) laterRuns() []chooserRun {
	return f.chooser.runs[1:]
}

func (f fixture) session(t *testing.T, id model.SessionID) model.Session {
	t.Helper()
	session, ok := f.store.sessions[id]
	require.True(t, ok, "session %q", id)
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
	if state != model.StateStopped && state != model.StatePending {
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
	withoutRate := f.parts()
	withoutRate.StartRate = model.StartRate{}
	_, err = New(testHomeDir, withoutRate)
	require.ErrorIs(t, err, model.ErrInvalidStartRate)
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

func at(position int, choice Choice) Choice {
	choice.Position = position
	return choice
}

func TestEscGoesBackOneMenuWithItsTextAndCursor(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	for name, inDirectories := range map[string][]Choice{
		"at once":        nil,
		"after a Tab":    {{Key: KeyTab, Query: "src"}},
		"after two Tabs": {switchMode, switchMode},
		"after an error": {accept("no path", "")},
	} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		choices := []Choice{
			switchMode,
			at(3, accept("1188", ticketRowID(ticket.ID))),
			at(2, accept("new", startTicketSessionRowID(ticket.ID))),
		}
		choices = append(choices, inDirectories...)
		require.NoError(t, f.open(append(choices, back, back, back)...), name)
		left := withQuery(ticketList(ticket.ID, TicketsView), "new")
		left.Position, left.Row = 2, startTicketSessionRowID(ticket.ID)
		first := withQuery(ticketsMenu, "1188")
		first.Position, first.Row = 3, ticketRowID(ticket.ID)
		menus := menusOf(f.chooser.runs)
		require.Equal(t, []Menu{left, first}, menus[len(menus)-2:], name)
		require.Equal(t, DirectoryMenu, menus[len(menus)-3].Kind, name)
		require.Empty(t, f.launcher.starts, name)
	}
}

func TestEscSkipsAMenuThatCannotOpenAnyMore(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	f.refresher.change = func() {
		if f.refresher.calls > 3 {
			delete(f.store.tickets, ticket.ID)
		}
	}
	require.NoError(t, f.open(
		switchMode,
		accept("1188", ticketRowID(ticket.ID)),
		accept("", startTicketSessionRowID(ticket.ID)),
		accept("no path", ""),
		back,
	))
	runs := f.chooser.runs
	reopened := withQuery(ticketsMenu, "1188")
	reopened.Row = ticketRowID(ticket.ID)
	require.Equal(t, reopened, runs[len(runs)-1].menu)
	require.Contains(t, withoutColors(strings.Join(runs[len(runs)-1].header, "")), model.ErrNotFound.Error())
}

func TestEscInATicketListGoesBackToTheViewThatOpenedIt(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), back, quit))
	reopened := ticketsMenu
	reopened.Row = ticketRowID(ticket.ID)
	require.Equal(t, []chooserRun{
		{prompt: viewPrompt(SessionsView), menu: sessionsMenu},
		{prompt: viewPrompt(TicketsView), menu: ticketsMenu},
		{prompt: ticketPrompt(ticket.ID, defaultPrompt), header: ticketHeader(ticket), menu: ticketList(ticket.ID, TicketsView)},
		{prompt: viewPrompt(TicketsView), menu: reopened},
	}, f.chooser.runs)
}

func TestTheHintOfEachMenuTellsWhatToType(t *testing.T) {
	t.Parallel()
	f := commandFixture(t, "triage=look at {ticket}")
	require.NoError(t, f.open(
		accept("", triageRow), accept("PROJ-9", ""), switchMode, back, back,
		switchMode, accept("", ticketRowID(commandTicket.ID)), quit,
	))
	require.Equal(t, []string{
		"type to filter, ^^ for commands",
		"type to filter or enter a new ID",
		"type to filter or enter a full path",
		"type to filter or enter a full path",
		"type to filter or enter a new ID",
		"type to filter, ^^ for commands",
		"type to filter",
		"type to filter, ^^ for commands",
	}, f.chooser.hints)
}

func TestTabSwitchesTheViewOfTheMainListAndKeepsTheTypedText(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(Choice{Key: KeyTab, Query: "proj"}, Choice{Key: KeyTab, Query: "build"}, quit))
	require.Equal(t, []Menu{sessionsMenu, withQuery(ticketsMenu, "proj"), withQuery(sessionsMenu, "build")}, menusOf(f.chooser.runs))
}

var tabTickets = []model.Ticket{
	{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"},
	{ID: "PROJ-1200", Title: "Fix the login page", Type: "Bug"},
}

// newTabFixture has the session "linked" of the first ticket and the free
// session "free".
func newTabFixture(t *testing.T) fixture {
	t.Helper()
	return newFixture(t, tabTickets, []model.Session{
		session("linked", tabTickets[0].ID, model.StateReady, time.Minute, false),
		session("free", model.NoTicket, model.StateReady, time.Minute, false),
	})
}

func tab(query string, row RowID) Choice {
	return Choice{Key: KeyTab, Query: query, Row: row}
}

func (f fixture) lastMenu() Menu {
	return f.chooser.runs[len(f.chooser.runs)-1].menu
}

func TestTabOnASessionStartsOnItsTicketAndKeepsTheTypedText(t *testing.T) {
	t.Parallel()
	f := newTabFixture(t)
	require.NoError(t, f.open(tab("export", sessionRowID("linked")), quit))
	want := withQuery(ticketsMenu, "export")
	want.Row, want.SessionRow = ticketRowID(tabTickets[0].ID), sessionRowID("linked")
	require.Equal(t, want, f.lastMenu())
}

func TestTabOnARowWithoutATicketStartsOnTheFirstRow(t *testing.T) {
	t.Parallel()
	for _, row := range []RowID{"", sessionRowID("free"), sessionRowID("gone"), startFreeSessionRowID()} {
		f := newTabFixture(t)
		require.NoError(t, f.open(tab("", row), quit))
		require.Equal(t, ticketsMenu, f.lastMenu(), "%q", row)
	}
}

func TestTabBackAfterARowWithoutATicketStartsOnTheFirstRow(t *testing.T) {
	t.Parallel()
	for _, row := range []RowID{"", sessionRowID("free"), startFreeSessionRowID()} {
		f := newTabFixture(t)
		require.NoError(t, f.open(tab("", row), tab("", ticketRowID(tabTickets[0].ID)), quit))
		require.Equal(t, sessionsMenu, f.lastMenu(), "%q", row)
	}
}

func TestTabBackFromTheTicketOfTheSessionStartsOnTheSession(t *testing.T) {
	t.Parallel()
	f := newTabFixture(t)
	require.NoError(t, f.open(tab("", sessionRowID("linked")), tab("csv", ticketRowID(tabTickets[0].ID)), quit))
	want := withQuery(sessionsMenu, "csv")
	want.Row = sessionRowID("linked")
	require.Equal(t, want, f.lastMenu())
}

func TestTabBackFromAnotherRowStartsOnTheFirstRow(t *testing.T) {
	t.Parallel()
	for _, row := range []RowID{"", ticketRowID(tabTickets[1].ID)} {
		f := newTabFixture(t)
		require.NoError(t, f.open(tab("", sessionRowID("linked")), tab("", row), quit))
		require.Equal(t, sessionsMenu, f.lastMenu(), "%q", row)
	}
}

func TestTabBackToASessionThatIsGoneStartsOnTheFirstRow(t *testing.T) {
	t.Parallel()
	f := newTabFixture(t)
	f.chooser.whileOpen = func(menu Menu, _ func(context.Context, OpenList)) {
		if menu.Mode == TicketsView {
			delete(f.store.sessions, "linked")
		}
	}
	require.NoError(t, f.open(tab("", sessionRowID("linked")), tab("", ticketRowID(tabTickets[0].ID)), quit))
	require.Equal(t, sessionsMenu, f.lastMenu())
}

func TestTabBackAfterAVisitOfTheTicketStartsOnTheSession(t *testing.T) {
	t.Parallel()
	f := newTabFixture(t)
	ticket := ticketRowID(tabTickets[0].ID)
	require.NoError(t, f.open(tab("", sessionRowID("linked")), accept("", ticket), back, tab("", ticket), quit))
	want := sessionsMenu
	want.Row = sessionRowID("linked")
	require.Equal(t, want, f.lastMenu())
}

func TestTheListOfATicketDoesNotKeepTheSessionThatTabLeft(t *testing.T) {
	t.Parallel()
	f := newTabFixture(t)
	require.NoError(t, f.open(tab("", sessionRowID("linked")), accept("", ticketRowID(tabTickets[0].ID)), quit))
	require.Equal(t, ticketList(tabTickets[0].ID, TicketsView), f.lastMenu())
}

func TestAStoreErrorAfterTabShowsInTheSameMenu(t *testing.T) {
	t.Parallel()
	for _, opening := range [][]Choice{
		{tab("proj", sessionRowID("linked"))},
		{tab("", sessionRowID("linked")), tab("proj", ticketRowID(tabTickets[0].ID))},
	} {
		f := newTabFixture(t)
		f.chooser.whileOpen = func(Menu, func(context.Context, OpenList)) {
			if len(f.chooser.runs) == len(opening) {
				f.store.sessionErr = errFake
			}
		}
		require.Contains(t, f.openWithFailure(t, opening...), errFake.Error())
	}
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

func TestCreateCommandOpensTheDirectoryMenuAndEscGoesBackToItsList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	for _, opening := range [][]Choice{
		{accept("", startFreeSessionRowID())},
		{accept("", startFreeSessionRowID()), switchMode},
		{switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID))},
		{switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID)), switchMode},
	} {
		f := newFixture(t, []model.Ticket{ticket}, nil)
		require.NoError(t, f.open(append(opening, back, quit)...))
		require.Len(t, f.chooser.runs, len(opening)+2)
		require.Equal(t, DirectoryMenu, f.chooser.runs[len(opening)].menu.Kind)
		list := slices.IndexFunc(f.chooser.runs, func(run chooserRun) bool { return run.menu.Kind == DirectoryMenu }) - 1
		reopened := f.chooser.runs[list]
		reopened.menu.Row = opening[list].Row
		require.Equal(t, reopened, f.chooser.runs[len(opening)+1])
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
	require.NoError(t, f.open(switchMode, accept("", ticketRowID(ticket.ID)), accept("", startTicketSessionRowID(ticket.ID)), toAll, toRecent, switchMode, quit))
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
		require.Equal(t, []Key{KeyEnter, KeyAltEnter, KeyTab, KeyEsc, KeyCtrlC}, keysOf(keys))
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
		started, ok := f.store.foreground(f.screen.shown[0])
		require.True(t, ok)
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

func TestAltEnterStartsASessionInTheTypedDirectoryAlthoughARowMatches(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(accept("", startFreeSessionRowID()), acceptText("/srv/app", directoryRowID("/srv/app-old"))))
	require.Equal(t, []startCall{{workDir: "/srv/app", ticketID: model.NoTicket}}, f.launcher.starts)

	f = newFixture(t, nil, nil)
	shown := f.openWithFailure(t, accept("", startFreeSessionRowID()), acceptText("app", directoryRowID("/srv/app-old")))
	require.Contains(t, shown, errBadDirectory.Error())
	require.Empty(t, f.launcher.starts)
}

func TestNewSessionWorksInTheResolvedDirectory(t *testing.T) {
	t.Parallel()
	for _, choice := range []Choice{accept("~/link", ""), accept("link", directoryRowID(testHomeDir+"/link"))} {
		f := newFixture(t, nil, nil)
		f.directories.links[testHomeDir+"/link"] = "/srv/target"
		require.NoError(t, f.open(accept("", startFreeSessionRowID()), choice), "%+v", choice)
		require.Equal(t, []startCall{{workDir: "/srv/target", ticketID: model.NoTicket}}, f.launcher.starts, "%+v", choice)
		started, ok := f.store.foreground(f.screen.shown[0])
		require.True(t, ok)
		require.Equal(t, "/srv/target", started.WorkDir)
	}
}

func TestFailedResolveStartsNoSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	f.directories.failing[testHomeDir+"/link"] = true
	require.Contains(t, f.openWithFailure(t, accept("", startFreeSessionRowID()), accept("~/link", "")), errFake.Error())
	require.Empty(t, f.launcher.starts)
	require.Empty(t, f.screen.shown)
}

func TestEnterOnATypedPathThatIsNotAnAbsoluteDirectoryIsAnError(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"", "src/project", "~", "~user/src", "./here", "PROJ-1188"} {
		f := newFixture(t, nil, nil)
		shown := f.openWithFailure(t, accept("", startFreeSessionRowID()), accept(query, ""))
		require.Contains(t, shown, errBadDirectory.Error(), "%q", query)
		require.Empty(t, f.launcher.starts, "%q", query)
	}
}

func TestStartInAMissingDirectoryIsAnError(t *testing.T) {
	t.Parallel()
	for _, choice := range []Choice{accept("~/gone", ""), accept("gone", directoryRowID(testHomeDir+"/gone"))} {
		f := newFixture(t, nil, nil)
		f.directories.missing[testHomeDir+"/gone"] = true
		shown := f.openWithFailure(t, accept("", startFreeSessionRowID()), choice)
		require.Contains(t, shown, ErrNotDirectory.Error(), "%+v", choice)
		require.Empty(t, f.launcher.starts, "%+v", choice)
		require.Empty(t, f.screen.shown, "%+v", choice)
	}
}

// startingChoices are the ways to start or resume a session. Two of them need
// a session with the ID "stopped" or "pending".
var startingChoices = map[string][]Choice{
	"new":     {accept("", startFreeSessionRowID()), accept("", directoryRowID("/src/project"))},
	"typed":   {accept("", startFreeSessionRowID()), accept("/src/project", "")},
	"stopped": {accept("", sessionRowID("stopped"))},
	"pending": {accept("", sessionRowID("pending"))},
}

func TestFailedStartOrResumeEndsThePicker(t *testing.T) {
	t.Parallel()
	for name, choices := range startingChoices {
		stopped := session("stopped", model.NoTicket, model.StateStopped, time.Hour, false)
		pending := session("pending", model.NoTicket, model.StatePending, time.Hour, false)
		f := newFixture(t, nil, []model.Session{stopped, pending})
		f.launcher.err = errFake
		require.ErrorIs(t, f.open(choices...), errFake, name)
		require.Empty(t, f.screen.shown, name)
		require.ElementsMatch(t, []model.Session{stopped, pending}, f.store.allSessions(), name)
	}
}

func TestStartedSessionWithoutAShownWindowEndsThePicker(t *testing.T) {
	t.Parallel()
	for name, choices := range startingChoices {
		f := newFixture(t, nil, []model.Session{
			session("stopped", model.NoTicket, model.StateStopped, time.Hour, false),
			session("pending", model.NoTicket, model.StatePending, time.Hour, false),
		})
		f.screen.showErr = errFake
		require.ErrorIs(t, f.open(choices...), errFake, name)
		require.Len(t, f.screen.shown, 1, name)
	}
}

func TestLiveSessionWithoutAShownWindowEndsThePickerAndStaysUnread(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateReady, time.Minute, true)
	f := newFixture(t, nil, []model.Session{live})
	f.screen.showErr = errFake
	require.ErrorIs(t, f.open(accept("liv", sessionRowID(live.ID))), errFake)
	require.True(t, f.session(t, live.ID).IsUnread())
}

func TestListAfterAnErrorKeepsTheCursorAndDropsTheErrorAfterTheNextKey(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.NoError(t, f.open(at(3, accept("build", sessionRowID("missing"))), switchMode, quit))
	reopened := withQuery(sessionsMenu, "build")
	reopened.Position, reopened.Row = 3, sessionRowID("missing")
	require.Equal(t, []Menu{sessionsMenu, reopened, ticketsMenu}, menusOf(f.chooser.runs))
	require.NotEmpty(t, f.chooser.runs[1].header)
	require.Empty(t, f.chooser.runs[2].header)
}

func TestFailedRefreshBeforeAChoiceKeepsTheMenuOpen(t *testing.T) {
	t.Parallel()
	for _, choice := range []Choice{accept("text", startFreeSessionRowID()), forget("text", sessionRowID("stopped"))} {
		stopped := session("stopped", model.NoTicket, model.StateStopped, time.Hour, false)
		f := newFixture(t, nil, []model.Session{stopped})
		f.refresher.change = func() {
			if f.refresher.calls > 1 {
				f.refresher.err = errFake
			}
		}
		require.Contains(t, f.openWithFailure(t, choice), errFake.Error())
		require.Contains(t, f.store.sessions, stopped.ID)
	}
}

func TestEndOfTheContextEndsThePicker(t *testing.T) {
	t.Parallel()
	for _, choice := range []Choice{accept("", startFreeSessionRowID()), forget("", sessionRowID("stopped"))} {
		f := newFixture(t, nil, []model.Session{session("stopped", model.NoTicket, model.StateStopped, time.Hour, false)})
		ctx, cancel := context.WithCancel(context.Background())
		f.refresher.change = func() {
			if f.refresher.calls > 1 {
				cancel()
				f.refresher.err = ctx.Err()
			}
		}
		f.chooser.choices = []Choice{choice}
		require.ErrorIs(t, f.picker.Open(ctx, clock, never), context.Canceled)
		require.Len(t, f.chooser.runs, 1)
	}
}

func TestErrorAboveAListIsCleanAndWhole(t *testing.T) {
	t.Parallel()
	require.Empty(t, errorHeader(nil))
	text := strings.Repeat("word ", errorWidth)
	header := errorHeader(errors.New(text + "\n\x1b[2Jend"))
	require.Greater(t, len(header), 1)
	for _, line := range header {
		require.LessOrEqual(t, utf8.RuneCountInString(withoutColors(line)), errorWidth)
	}
	shown := withoutColors(strings.Join(header, ""))
	require.Equal(t, text+" end", shown)
}

func TestOnlyAnErrorHasTheErrorColor(t *testing.T) {
	t.Parallel()
	require.Contains(t, errorHeader(errFake)[0], errorColor)
	require.Equal(t, []string{noRowText}, errorHeader(errNoRow), "a hint")
}

func TestForgetRemovesTheTicketAndGoesBackToTheViewOfTheTicketList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)
	require.NoError(t, f.open(switchMode, accept("1188", ticketRowID(ticket.ID)), accept("forget", forgetTicketRowID(ticket.ID)), back), "Esc then closes the picker")
	require.NotContains(t, f.store.tickets, ticket.ID)
	require.Equal(t, []Menu{ticketsMenu, ticketList(ticket.ID, TicketsView), ticketsMenu}, menusOf(f.laterRuns()))
}

func TestForgetRefusesATicketThatASessionHolds(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{stopped})

	shown := f.openWithFailure(t, switchMode, accept("", ticketRowID(ticket.ID)), accept("forget", forgetTicketRowID(ticket.ID)))
	require.Contains(t, shown, model.ErrInUse.Error())
	_, ok := f.store.tickets[ticket.ID]
	require.True(t, ok)
}

func TestEnterWithoutAMatchingRowKeepsTheListOpenAndSaysSo(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	for _, query := range []string{"", "build logs", "PROJ-9999", string(ticket.ID)} {
		for _, opening := range [][]Choice{nil, {switchMode}, {switchMode, accept("", ticketRowID(ticket.ID))}} {
			f := newFixture(t, []model.Ticket{ticket}, nil)
			require.Equal(t, "No row matches.", f.openWithFailure(t, append(slices.Clone(opening), accept(query, ""))...), "%q", query)
			require.Empty(t, f.launcher.starts, "%q", query)
			require.Zero(t, f.store.writes, "%q", query)
		}
	}
}

func TestEnterRejectsABadRowID(t *testing.T) {
	t.Parallel()
	for _, row := range []RowID{"session", "session:", "nothing:x", "new-free:x", "ticket:%zz", "forget-ticket:", "directory:", "new-session:"} {
		f := newFixture(t, nil, nil)
		require.Contains(t, f.openWithFailure(t, accept("", row)), errBadRow.Error(), "%q", row)
	}
}

func TestEnterOnARowOfARemovedObjectShowsAnErrorInTheList(t *testing.T) {
	t.Parallel()
	for _, row := range []RowID{sessionRowID("missing"), ticketRowID("PROJ-404"), startTicketSessionRowID("PROJ-404")} {
		f := newFixture(t, nil, nil)
		require.Contains(t, f.openWithFailure(t, at(2, accept("text", row))), model.ErrNotFound.Error(), "%q", row)
	}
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

func TestEachLineOfThePreviewOfACommandIsWholeSentences(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	for row, wanted := range map[RowID]string{
		startFreeSessionRowID():            "Choose a directory",
		startTicketSessionRowID(ticket.ID): "Choose a directory",
		forgetTicketRowID(ticket.ID):       string(ticket.ID),
	} {
		lines := previewOf(t, f, row, testWidth)
		require.Contains(t, lines[0], wanted, "%q", row)
		for _, line := range lines {
			require.True(t, strings.HasSuffix(line, "."), "%q", row)
		}
	}
	require.Contains(t, strings.Join(previewOf(t, f, forgetTicketRowID(ticket.ID), testWidth), "\n"), "tracker")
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
	require.Equal(t, ticketListTableOf(f, ticket.ID).withWidth(testWidth).header(), lines[0])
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
