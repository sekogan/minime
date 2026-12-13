package picker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var (
	testNow        = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	testDefaultDir = "/home/user/work"
	errFake        = errors.New("fake failure")
)

const (
	rightToLeftOverride rune = 0x202e
	lineSeparator       rune = 0x2028
)

type fakeStore struct {
	t          *testing.T
	model      *model.Model
	isUpdating bool
	updates    int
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
	m := s.copyModel()
	err := change(m)
	if err != nil {
		return err
	}
	s.model = m
	s.updates++
	return nil
}

type fakeRefresher struct {
	calls int
	err   error
}

func (r *fakeRefresher) Refresh(context.Context, time.Time) error {
	r.calls++
	return r.err
}

type startCall struct {
	workDir string
	ticket  model.TicketID
}

type fakeLauncher struct {
	store   *fakeStore
	starts  []startCall
	resumes []model.SessionID
	next    int
}

func (l *fakeLauncher) newInstance() model.InstanceID {
	l.next++
	return model.InstanceID(fmt.Sprintf("new%d", l.next))
}

func (l *fakeLauncher) Start(ctx context.Context, workDir string, ticket model.TicketID, now time.Time) (model.InstanceID, error) {
	l.starts = append(l.starts, startCall{workDir: workDir, ticket: ticket})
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
	known   map[model.TicketID]model.Ticket
	fetched []model.TicketID
}

func (f *fakeTickets) Fetch(_ context.Context, id model.TicketID) (model.Ticket, error) {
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

type chooserRun struct {
	prompt string
	ticket model.TicketID
}

// fakeChooser returns its choices in order. A run after the last
// choice fails the test. A run fails with err if it is set.
type fakeChooser struct {
	t       *testing.T
	choices []Choice
	runs    []chooserRun
	err     error
}

func (c *fakeChooser) Run(_ context.Context, prompt string, ticket model.TicketID) (Choice, error) {
	c.runs = append(c.runs, chooserRun{prompt: prompt, ticket: ticket})
	if c.err != nil {
		return Choice{}, c.err
	}
	require.NotEmpty(c.t, c.choices, "the picker shows a menu after the last choice")
	choice := c.choices[0]
	c.choices = c.choices[1:]
	return choice, nil
}

func accept(query string, row RowID) Choice {
	return Choice{Action: ActionAccept, Query: query, Row: row}
}

var (
	back = Choice{Action: ActionBack}
	quit = Choice{Action: ActionQuit}
)

func clock() time.Time {
	return testNow
}

type fixture struct {
	store     *fakeStore
	refresher *fakeRefresher
	launcher  *fakeLauncher
	tickets   *fakeTickets
	screen    *fakeScreen
	chooser   *fakeChooser
	picker    *Picker
	list      *List
}

func newFixture(t *testing.T, tickets []model.Ticket, sessions []model.Session) fixture {
	t.Helper()
	store := newFakeStore(t, tickets, sessions)
	f := fixture{
		store:     store,
		refresher: &fakeRefresher{},
		launcher:  &fakeLauncher{store: store},
		tickets:   &fakeTickets{known: map[model.TicketID]model.Ticket{}},
		screen:    &fakeScreen{t: t, store: store, texts: map[model.InstanceID]string{}, titles: map[model.InstanceID]string{}},
		chooser:   &fakeChooser{t: t},
	}
	var err error
	f.picker, err = New(testDefaultDir, Parts{
		Store:     f.store,
		Refresher: f.refresher,
		Launcher:  f.launcher,
		Tickets:   f.tickets,
		Screen:    f.screen,
		Chooser:   f.chooser,
	})
	require.NoError(t, err)
	f.list = NewList(f.store, f.screen)
	return f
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
	_, err := New("", Parts{Store: f.store, Refresher: f.refresher, Launcher: f.launcher, Tickets: f.tickets, Screen: f.screen, Chooser: f.chooser})
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, err = New(testDefaultDir, Parts{Store: f.store})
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
	require.Equal(t, []chooserRun{{prompt: defaultPrompt, ticket: model.NoTicket}}, f.chooser.runs)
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
		{prompt: defaultPrompt, ticket: model.NoTicket},
		{prompt: ticketPrompt(ticket.ID), ticket: ticket.ID},
		{prompt: defaultPrompt, ticket: model.NoTicket},
	}, f.chooser.runs)
}

func TestOpenRejectsAnUnknownAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	require.ErrorIs(t, f.open(Choice{}), errBadChoice)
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
	require.Equal(t, ticket.ID, f.laterRuns()[0].ticket)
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

func TestForgetRemovesTheTicketAndGoesBackToTheMainList(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	require.NoError(t, f.open(accept("", ticketRowID(ticket.ID)), accept("forget", forgetTicketRowID(ticket.ID)), quit))
	_, exists := f.store.model.Ticket(ticket.ID)
	require.False(t, exists)
	require.Len(t, f.laterRuns(), 2)
	require.Equal(t, model.NoTicket, f.laterRuns()[1].ticket)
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
		require.Equal(t, ticket.ID, f.laterRuns()[0].ticket)
		require.Contains(t, f.laterRuns()[0].prompt, string(ticket.ID))
	}
}

func TestEnterOnATypedTicketIDOfTheModelAsksNoLookup(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1310", Title: "Update docs", Type: "Bug"}
	f := newFixture(t, []model.Ticket{ticket}, nil)

	require.NoError(t, f.open(accept("PROJ-1310", ""), quit))
	require.Empty(t, f.tickets.fetched)
	require.Equal(t, []chooserRun{{prompt: ticketPrompt(ticket.ID), ticket: ticket.ID}}, f.laterRuns())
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
	for _, row := range []RowID{"session", "session:", "nothing:x", "new-free:x", "ticket:%zz", "forget-ticket:"} {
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

func TestPreviewOfALiveSessionShowsItsWindow(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{live})
	f.screen.texts[live.InstanceID] = "first line\n  \x1b[31msecond\x1b[0m line\n"

	var output bytes.Buffer
	require.NoError(t, f.list.Preview(context.Background(), &output, sessionRowID(live.ID), testWidth, testNow))
	require.Contains(t, output.String(), "first line\n  second line")
	require.NotContains(t, withoutColors(output.String()), "\x1b")
}

func TestPreviewOfAWindowThatCannotBeReadShowsNoPaneContent(t *testing.T) {
	t.Parallel()
	live := session("live", model.NoTicket, model.StateWorking, time.Minute, false)
	f := newFixture(t, nil, []model.Session{live})

	var output bytes.Buffer
	require.NoError(t, f.list.Preview(context.Background(), &output, sessionRowID(live.ID), testWidth, testNow))
	require.Contains(t, output.String(), live.WorkDir)
	require.Contains(t, output.String(), errFake.Error())
}

func TestPreviewOfOtherRowsNamesTheirObject(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{stopped})

	for row, wanted := range map[RowID][]string{
		sessionRowID(stopped.ID):     {stopped.WorkDir, stopped.PromptHead, string(ticket.ID), ticket.Title},
		ticketRowID(ticket.ID):       {ticket.Title, string(ticket.Type), stopped.PromptHead},
		newFreeRowID():               {"free session"},
		newSessionRowID(ticket.ID):   {string(ticket.ID)},
		forgetTicketRowID(ticket.ID): {string(ticket.ID)},
	} {
		var output bytes.Buffer
		require.NoError(t, f.list.Preview(context.Background(), &output, row, testWidth, testNow))
		for _, part := range wanted {
			require.Contains(t, output.String(), part, "%q", row)
		}
	}
	err := f.list.Preview(context.Background(), &bytes.Buffer{}, "bad", testWidth, testNow)
	require.ErrorIs(t, err, errBadRow)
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

func TestPreviewValuesOfSessionsAndTicketsStartInOneColumn(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{stopped})

	values := map[string]string{
		nameLabel:      stopped.PromptHead,
		directoryLabel: stopped.WorkDir,
		titleLabel:     ticket.Title,
		typeLabel:      string(ticket.Type),
	}
	valueStarts := map[int]bool{}
	for _, row := range []RowID{sessionRowID(stopped.ID), ticketRowID(ticket.ID)} {
		for _, line := range previewOf(t, f, row, testWidth) {
			for label, value := range values {
				if strings.HasPrefix(line, label) {
					valueStarts[strings.Index(line, value)] = true
				}
			}
		}
	}
	require.Len(t, valueStarts, 1)
}

func TestPreviewRowsOfATicketTakeTheFullWidth(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{stopped})

	var output bytes.Buffer
	require.NoError(t, f.list.Preview(context.Background(), &output, ticketRowID(ticket.ID), testWidth, testNow))
	require.Contains(t, "\n"+output.String(), "\n"+stateStyles[model.StateStopped].glyph)
}

func TestTableOfATicketPreviewFillsThePreviewWidth(t *testing.T) {
	t.Parallel()
	f, long := tableFixture(t)
	for _, width := range []int{60, 90, 140} {
		lines := previewOf(t, f, ticketRowID(long), width)
		require.Greater(t, len(lines), PreviewHeadLines)
		for _, line := range lines[PreviewHeadLines-1:] {
			require.Len(t, cells(line), width, "%q", line)
		}
	}
}

func previewOf(t *testing.T, f fixture, row RowID, width int) []string {
	t.Helper()
	var output bytes.Buffer
	require.NoError(t, f.list.Preview(context.Background(), &output, row, width, testNow))
	return strings.Split(strings.TrimSuffix(withoutColors(output.String()), "\n"), "\n")
}

func TestPreviewHeadHoldsTheFieldsAndTheContentFollowsIt(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	live := session("live", ticket.ID, model.StateWorking, time.Minute, false)
	unreadable := session("unreadable", ticket.ID, model.StateIdle, time.Minute, false)
	stopped := session("stopped", ticket.ID, model.StateStopped, time.Hour, false)
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{live, unreadable, stopped})
	f.screen.texts[live.InstanceID] = "window text"

	sessionLabels := []string{nameLabel, ticketLabel, directoryLabel}
	for row, wanted := range map[RowID]string{
		sessionRowID(live.ID):       "window text",
		sessionRowID(unreadable.ID): errFake.Error(),
	} {
		lines := previewOf(t, f, row, testWidth)
		require.Len(t, lines, PreviewHeadLines+1, "%q", row)
		for i, label := range sessionLabels {
			require.True(t, strings.HasPrefix(lines[i], label), "%q", row)
		}
		require.Empty(t, lines[PreviewHeadLines-1], "%q", row)
		require.Contains(t, lines[PreviewHeadLines], wanted, "%q", row)
	}

	require.Len(t, previewOf(t, f, sessionRowID(stopped.ID), testWidth), len(sessionLabels))

	lines := previewOf(t, f, ticketRowID(ticket.ID), testWidth)
	require.Len(t, lines, PreviewHeadLines+3)
	require.Equal(t, headerText(ticketListColumns(testWidth)), lines[PreviewHeadLines-1])
}

func TestPreviewOfASessionDoesNotRepeatTheStateOfItsRow(t *testing.T) {
	t.Parallel()
	stopped := session("resting", model.NoTicket, model.StateStopped, time.Hour, false)
	f := newFixture(t, nil, []model.Session{stopped})

	for _, line := range previewOf(t, f, sessionRowID(stopped.ID), testWidth) {
		require.NotContains(t, line, string(model.StateStopped))
		require.NotContains(t, line, stateStyles[model.StateStopped].glyph)
	}
}
