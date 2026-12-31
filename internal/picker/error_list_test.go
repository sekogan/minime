package picker

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

// fakeErrorLog holds the errors, the newest first. List and Dismiss fail with
// their errors if they are set.
type fakeErrorLog struct {
	stored     []model.UserFacingError
	listErr    error
	dismissErr error
	lists      int
	dismissed  [][]model.UserFacingError
}

func (l *fakeErrorLog) List(context.Context, time.Time) ([]model.UserFacingError, error) {
	l.lists++
	return slices.Clone(l.stored), l.listErr
}

func (l *fakeErrorLog) Dismiss(_ context.Context, listed []model.UserFacingError, _ time.Time) error {
	if l.dismissErr != nil {
		return l.dismissErr
	}
	l.dismissed = append(l.dismissed, listed)
	l.stored = nil
	return nil
}

var errorList = Menu{Kind: ErrorList}

func failed(instanceID model.InstanceID, sessionID model.SessionID, text string) model.UserFacingError {
	return model.NewUserFacingError(instanceID, sessionID, text, "", "raw "+text, testNow.Add(-2*time.Minute))
}

// recordRows keeps the rows of the error list in the returned list.
func (f fixture) recordRows(t *testing.T) *openList {
	t.Helper()
	shown := &openList{t: t}
	f.chooser.whileOpen = func(menu Menu, update func(context.Context, OpenList)) {
		if menu.Kind == ErrorList {
			update(context.Background(), shown)
		}
	}
	return shown
}

func (f fixture) previewText(t *testing.T, row RowID) string {
	t.Helper()
	var preview bytes.Buffer
	require.NoError(t, f.list.WritePreview(context.Background(), &preview, row, testWidth, testHeight, testNow))
	return preview.String()
}

func TestErrorListComesBeforeTheSessionsOnlyIfThereAreErrors(t *testing.T) {
	t.Parallel()
	for count, title := range map[int]string{1: "THERE IS 1 ERROR:", 2: "THERE ARE 2 ERRORS:"} {
		f := newFixture(t, nil, openSessions())
		require.NoError(t, f.open(quit))
		require.Equal(t, []Menu{sessionsMenu}, menusOf(f.chooser.runs))

		f.chooser.runs = nil
		for i := range count {
			f.errorLog.stored = append(f.errorLog.stored, failed("i-build", "", strings.Repeat("x", i+1)))
		}
		require.NoError(t, f.open(back, quit))
		require.Equal(t, []Menu{errorList, sessionsMenu}, menusOf(f.chooser.runs))
		require.Equal(t, []string{title}, f.chooser.runs[0].header)
		require.Empty(t, f.chooser.runs[0].prompt)
		require.Equal(t, []Key{KeyEnter, KeyEsc, KeyCtrlC}, keysOf(f.chooser.keys[1]))
	}
}

func TestEnterDismissesTheListedErrorsBeforeTheSessions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, openSessions())
	listed := []model.UserFacingError{failed("i-build", "build", "one"), failed("i-build", "", "two")}
	f.errorLog.stored = slices.Clone(listed)
	f.chooser.whileOpen = func(menu Menu, _ func(context.Context, OpenList)) {
		if menu.Kind == ErrorList {
			f.errorLog.stored = append(f.errorLog.stored, failed("i-build", "", "new"))
		} else {
			require.Len(t, f.errorLog.dismissed, 1)
		}
	}
	require.NoError(t, f.open(accept("", ""), quit))
	require.Equal(t, [][]model.UserFacingError{listed}, f.errorLog.dismissed)
	require.Equal(t, []Menu{errorList, sessionsMenu}, menusOf(f.chooser.runs))
	require.Empty(t, f.chooser.runs[1].header)
}

func TestEscKeepsTheErrorsAndTheListDoesNotComeBack(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1", Title: "One", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, openSessions())
	f.errorLog.stored = []model.UserFacingError{failed("i-build", "", "one")}
	require.NoError(t, f.open(back, switchMode, accept("", ticketRowID(ticket.ID)), back, back), "the last Esc closes the picker")
	require.Equal(t, []Menu{errorList, sessionsMenu, ticketsMenu, ticketList(ticket.ID, TicketsView)}, menusOf(f.chooser.runs[:4]))
	require.Equal(t, MainList, f.chooser.runs[4].menu.Kind)
	require.Len(t, f.chooser.runs, 5)
	require.Equal(t, 1, f.errorLog.lists)
	require.Empty(t, f.errorLog.dismissed)
}

func TestCtrlCInTheErrorListClosesThePickerAndKeepsTheErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, openSessions())
	f.errorLog.stored = []model.UserFacingError{failed("i-build", "", "one")}
	require.NoError(t, f.open(quit))
	require.Equal(t, []Menu{errorList}, menusOf(f.chooser.runs))
	require.Empty(t, f.errorLog.dismissed)
}

func TestFailureOfTheErrorListShowsAboveTheSessions(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		breakIt func(f fixture)
		choices []Choice
		want    string
	}{
		"list":    {func(f fixture) { f.errorLog.listErr = errFake }, []Choice{quit}, "cannot show"},
		"names":   {func(f fixture) { f.screen.titlesErr = errFake }, []Choice{quit}, "cannot show"},
		"dismiss": {func(f fixture) { f.errorLog.dismissErr = errFake }, []Choice{accept("", ""), quit}, "cannot dismiss"},
		"key":     {func(fixture) {}, []Choice{switchMode, quit}, errBadChoice.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil, openSessions())
			f.errorLog.stored = []model.UserFacingError{failed("i-build", "", "one")}
			test.breakIt(f)
			require.NoError(t, f.open(test.choices...))
			last := f.chooser.runs[len(f.chooser.runs)-1]
			require.Equal(t, sessionsMenu, last.menu)
			require.Contains(t, withoutColors(strings.Join(last.header, "")), test.want)
		})
	}
}

func TestEndOfTheContextInTheErrorListEndsOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, openSessions())
	f.errorLog.stored = []model.UserFacingError{failed("i-build", "", "one")}
	ctx, cancel := context.WithCancel(context.Background())
	f.chooser.whileOpen = func(Menu, func(context.Context, OpenList)) {
		cancel()
		f.chooser.err = ctx.Err()
	}
	require.ErrorIs(t, f.picker.Open(ctx, clock, never), context.Canceled)
	require.Len(t, f.chooser.runs, 1)
}

func TestRowOfAnErrorNamesItsSender(t *testing.T) {
	t.Parallel()
	named, titled := session("named", model.NoTicket, model.StateStopped, time.Hour, false), openSessions()[0]
	named.Name = "review the login page"
	f := newFixture(t, nil, []model.Session{named, titled})
	f.screen.titles[titled.InstanceID] = "fix the parser"
	f.screen.windowNames = map[model.InstanceID]string{titled.InstanceID: "mm-PROJ-1240"}
	senders := []struct {
		instanceID model.InstanceID
		sessionID  model.SessionID
		wantRow    string
		wantWindow string
	}{
		{titled.InstanceID, titled.ID, "fix the parser", "mm-PROJ-1240"},
		{titled.InstanceID, "", "window PROJ-1240", "mm-PROJ-1240"},
		{titled.InstanceID, "forgotten", "window PROJ-1240", "mm-PROJ-1240"},
		{"k3f9", named.ID, "review the login …", "k3f9, closed"},
		{"k3f9", "", "window k3f9", "k3f9, closed"},
	}
	for _, sender := range senders {
		f.errorLog.stored = append(f.errorLog.stored, failed(sender.instanceID, sender.sessionID, "text"))
	}
	shown := f.recordRows(t)
	require.NoError(t, f.open(quit))
	require.Len(t, shown.rows, len(senders))
	for i, sender := range senders {
		require.Contains(t, shown.rows[i].text, "  "+sender.wantRow+"  ")
		preview := withoutColors(f.previewText(t, shown.rows[i].id))
		require.Contains(t, preview, "Window     "+sender.wantWindow+"\n")
	}
	require.Contains(t, withoutColors(f.previewText(t, shown.rows[3].id)), named.Name)
}

func TestErrorListShowsHowOftenAndWhenAnErrorHappened(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	repeated := failed("k3f9", "", "two")
	repeated.Count = 14
	repeated.Cause = "first line\nsecond line"
	f.errorLog.stored = []model.UserFacingError{failed("k3f9", "", "one"), repeated}
	f.errorLog.stored[0].RawData = ""
	shown := f.recordRows(t)
	require.NoError(t, f.open(quit))
	require.NotContains(t, shown.rows[0].text, "1x")
	require.Contains(t, shown.rows[0].text, "2m")
	require.Contains(t, shown.rows[1].text, "14x")

	once, often := withoutColors(f.previewText(t, shown.rows[0].id)), withoutColors(f.previewText(t, shown.rows[1].id))
	require.Contains(t, once, "once, last 2m ago")
	require.NotContains(t, once, "Cause")
	require.Contains(t, once, "an empty line")
	require.Contains(t, often, "14 times, last 2m ago")
	require.Contains(t, often, "Cause      first line\n           second line\n")
	require.Contains(t, often, "raw two")
}

func TestPreviewOfAnErrorStaysAsListedAfterTheErrorIsGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, openSessions())
	f.errorLog.stored = []model.UserFacingError{failed("i-build", "build", "one")}
	shown := f.recordRows(t)
	require.NoError(t, f.open(accept("", ""), quit))
	delete(f.store.sessions, "build")
	require.Empty(t, f.errorLog.stored)
	preview := f.previewText(t, shown.rows[0].id)
	require.Contains(t, preview, "one\n")
	require.Contains(t, preview, "prompt of build")
}

func TestErrorListCleansEveryTextFromOutside(t *testing.T) {
	t.Parallel()
	const dirty = "a\tb\nc\x1b[2J\x1b]0;title\x07\u202ed\x00'$(id)'{q}"
	dirtyError := model.NewUserFacingError("i-build", "build", dirty, dirty, dirty, testNow)
	fromWindow := dirtyError
	fromWindow.SessionID = ""
	f := newFixture(t, nil, openSessions())
	f.screen.titles["i-build"] = dirty
	f.screen.windowNames = map[model.InstanceID]string{"i-build": dirty}
	f.errorLog.stored = []model.UserFacingError{dirtyError, fromWindow}
	shown := f.recordRows(t)
	require.NoError(t, f.open(quit))
	require.Len(t, shown.rows, 2, "no text breaks a row")
	for _, row := range shown.rows {
		require.Regexp(t, `^[A-Za-z0-9_.~%+:-]+$`, string(row.id))
		preview := f.previewText(t, row.id)
		require.Equal(t, 8, strings.Count(preview, "\n"), "only the cause keeps its line break")
		for _, text := range []string{row.text, strings.ReplaceAll(preview, "\n", "")} {
			text = strings.ReplaceAll(withoutColors(text), timesColor, "")
			require.Equal(t, cleanLine(text), strings.TrimSpace(text))
			require.NotContains(t, text, "title")
		}
	}
}
