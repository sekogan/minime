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
	dismissed  [][]model.UserFacingError
}

func (l *fakeErrorLog) List(context.Context, time.Time) ([]model.UserFacingError, error) {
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
	require.NoError(t, f.list.WritePreview(context.Background(), &preview, row, testWidth, testHeight, false, testNow))
	return preview.String()
}

func (f fixture) errorViewerParts() ErrorViewerParts {
	return ErrorViewerParts{Store: f.store, Refresher: f.refresher, Windows: f.screen, Chooser: f.chooser, ErrorLog: f.errorLog}
}

// openErrors opens the error viewer. The user presses the key.
func (f fixture) openErrors(key Choice) error {
	f.chooser.choices = []Choice{key}
	return f.errorViewer.Open(context.Background(), clock)
}

func TestNewErrorViewerRejectsAMissingPart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, nil)
	for _, remove := range []func(parts *ErrorViewerParts){
		func(parts *ErrorViewerParts) { parts.Store = nil },
		func(parts *ErrorViewerParts) { parts.Refresher = nil },
		func(parts *ErrorViewerParts) { parts.Windows = nil },
		func(parts *ErrorViewerParts) { parts.Chooser = nil },
		func(parts *ErrorViewerParts) { parts.ErrorLog = nil },
	} {
		parts := f.errorViewerParts()
		remove(&parts)
		_, err := NewErrorViewer(parts)
		require.ErrorIs(t, err, errMissingPart)
	}
}

func TestErrorListHasATitleWithTheNumberOfErrors(t *testing.T) {
	t.Parallel()
	for count, title := range map[int]string{1: "THERE IS 1 ERROR:", 2: "THERE ARE 2 ERRORS:"} {
		f := newFixture(t, nil, openSessions())
		f.refresher.change = func() {
			for i := range count {
				f.errorLog.stored = append(f.errorLog.stored, failed("i-build", "", strings.Repeat("x", i+1)))
			}
		}
		require.NoError(t, f.openErrors(back))
		require.Equal(t, []chooserRun{{header: []string{title}, menu: errorList}}, f.chooser.runs)
		require.Equal(t, []Key{KeyEnter, KeyEsc, KeyCtrlC}, keysOf(f.chooser.keys[0]))
	}
}

func TestEnterDismissesExactlyTheListedErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, openSessions())
	listed := []model.UserFacingError{failed("i-build", "build", "one"), failed("i-build", "", "two")}
	f.errorLog.stored = slices.Clone(listed)
	f.chooser.whileOpen = func(Menu, func(context.Context, OpenList)) {
		require.Empty(t, f.errorLog.dismissed)
		f.errorLog.stored = append(f.errorLog.stored, failed("i-build", "", "new"))
	}
	require.NoError(t, f.openErrors(accept("", "")))
	require.Equal(t, [][]model.UserFacingError{listed}, f.errorLog.dismissed)
	require.Len(t, f.chooser.runs, 1)
}

func TestEscAndCtrlCKeepTheErrors(t *testing.T) {
	t.Parallel()
	for _, key := range []Choice{back, quit} {
		f := newFixture(t, nil, openSessions())
		f.errorLog.stored = []model.UserFacingError{failed("i-build", "", "one")}
		require.NoError(t, f.openErrors(key))
		require.Len(t, f.chooser.runs, 1)
		require.Empty(t, f.errorLog.dismissed)
	}
}

func TestWithoutErrorsEveryKeyClosesTheNotice(t *testing.T) {
	t.Parallel()
	for _, key := range []Choice{accept("", ""), back, quit} {
		f := newFixture(t, nil, openSessions())
		require.NoError(t, f.openErrors(key))
		require.Equal(t, []chooserRun{{header: []string{"There are no errors"}, menu: Menu{Kind: NoticeMenu}}}, f.chooser.runs)
		require.ElementsMatch(t, []Key{KeyEnter, KeyEsc, KeyCtrlC}, keysOf(f.chooser.keys[0]))
		require.Empty(t, f.errorLog.dismissed)
	}
}

func TestErrorViewerReturnsEachFailure(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		breakIt  func(f fixture)
		want     string
		wantRuns int
	}{
		"refresh": {func(f fixture) { f.refresher.err = errFake }, "", 0},
		"list":    {func(f fixture) { f.errorLog.listErr = errFake }, "cannot show", 0},
		"names":   {func(f fixture) { f.screen.titlesErr = errFake }, "cannot show", 0},
		"chooser": {func(f fixture) { f.chooser.err = errFake }, "", 1},
		"dismiss": {func(f fixture) { f.errorLog.dismissErr = errFake }, "cannot dismiss", 1},
	} {
		f := newFixture(t, nil, openSessions())
		f.errorLog.stored = []model.UserFacingError{failed("i-build", "", "one")}
		test.breakIt(f)
		err := f.openErrors(accept("", ""))
		require.ErrorIs(t, err, errFake, name)
		require.ErrorContains(t, err, test.want, name)
		require.Len(t, f.chooser.runs, test.wantRuns, name)
		require.Empty(t, f.errorLog.dismissed, name)
	}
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
		{titled.InstanceID, "deleted", "window PROJ-1240", "mm-PROJ-1240"},
		{"k3f9", named.ID, "review the login …", "k3f9, closed"},
		{"k3f9", "", "window k3f9", "k3f9, closed"},
	}
	for _, sender := range senders {
		f.errorLog.stored = append(f.errorLog.stored, failed(sender.instanceID, sender.sessionID, "text"))
	}
	shown := f.recordRows(t)
	require.NoError(t, f.openErrors(quit))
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
	require.NoError(t, f.openErrors(quit))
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
	require.NoError(t, f.openErrors(accept("", "")))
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
	require.NoError(t, f.openErrors(quit))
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
