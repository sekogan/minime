package picker

import (
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func pausedUntil(retryAt time.Time) model.StartFailures {
	return model.StartFailures{Count: 3, LastSessionID: "gone", RetryAt: retryAt}
}

func newPausedFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, nil, []model.Session{pendingSession("waiting", model.NoTicket, time.Minute)})
	f.store.failures = pausedUntil(testNow.Add(10 * time.Minute))
	return f
}

func TestPauseReplacesTheTimeOfTheNextToken(t *testing.T) {
	t.Parallel()
	f := newPausedFixture(t)
	require.Equal(t, []string{"3 starts failed, next try at 12:10."}, f.limitLines(t, testNow))
	f.store.bucket = emptyUntil(testNow.Add(5 * time.Minute))
	require.Equal(t, []string{"3 starts failed, next try at 12:10."}, f.limitLines(t, testNow))
	f.store.bucket = emptyUntil(testNow.Add(20 * time.Minute))
	require.Equal(t, []string{"3 starts failed, next try at 12:20."}, f.limitLines(t, testNow), "the later time counts")
	require.Equal(t, []string{"3 starts failed, next try at 12:20."}, f.limitLines(t, testNow.Add(15*time.Minute)))
	require.Equal(t, []string{"3 starts failed, next try is due."}, f.limitLines(t, testNow.Add(20*time.Minute)))

	f.store.refusals = model.RequestRefusals{Count: 1, LastAt: testNow, LastCreatorID: "gone"}
	require.Len(t, f.limitLines(t, testNow), 3, "the refusals still matter")
	f.store.failures.Count = 2
	require.Contains(t, f.limitLines(t, testNow)[2], "No automatic", "two failures are no pause")
}

func TestPauseLineWaitsUntilTheFirstPendingSessionCanStart(t *testing.T) {
	t.Parallel()
	held := pendingSession("held", model.NoTicket, time.Hour)
	held.StartFailedAt = testNow.Add(-5 * time.Minute)
	heldLonger := pendingSession("held longer", model.NoTicket, time.Hour)
	heldLonger.StartFailedAt = testNow
	f := newFixture(t, nil, []model.Session{heldLonger, held})
	f.store.failures = pausedUntil(testNow.Add(10 * time.Minute))
	for _, now := range []time.Time{testNow, testNow.Add(20 * time.Minute)} {
		require.Equal(t, []string{"3 starts failed, next try at 12:55."}, f.limitLines(t, now))
	}
	require.Equal(t, []string{"3 starts failed, next try is due."}, f.limitLines(t, testNow.Add(55*time.Minute)))
	f.store.save(pendingSession("new", model.NoTicket, time.Minute), model.Instance{})
	require.Equal(t, []string{"3 starts failed, next try at 12:10."}, f.limitLines(t, testNow))
}

func TestPauseLineShowsTheTimeAfterAFailureJustAfterNow(t *testing.T) {
	t.Parallel()
	failed := pendingSession("failed", model.NoTicket, time.Hour)
	failed.StartFailedAt = testNow.Add(time.Millisecond)
	f := newFixture(t, nil, []model.Session{failed})
	f.store.failures = pausedUntil(failed.StartFailedAt.Add(time.Hour))
	require.Equal(t, []string{"3 starts failed, next try at 13:01."}, f.limitLines(t, testNow))
}

func TestPauseShowsOnlyWithAPendingSessionAndTheWatcher(t *testing.T) {
	t.Parallel()
	f := newPausedFixture(t)
	f.picker.isBackgroundWatcherOn = false
	require.Empty(t, f.limitLines(t, testNow))
	f = newFixture(t, nil, openSessions())
	f.store.failures = pausedUntil(testNow.Add(time.Minute))
	require.Empty(t, f.limitLines(t, testNow))
}

func TestPauseLineFitsANarrowList(t *testing.T) {
	t.Parallel()
	f := newPausedFixture(t)
	f.store.failures.Count = 99
	now := time.Date(2026, 12, 11, 23, 50, 0, 0, time.UTC)
	f.store.failures.RetryAt = now.Add(time.Hour)
	lines := f.limitLines(t, now)
	require.Equal(t, []string{"99 starts failed, next try at 00:50."}, lines, "no date after midnight")
	require.LessOrEqual(t, utf8.RuneCountInString(lines[0]), errorWidth)
}

func TestPreviewNamesTheLastFailedStart(t *testing.T) {
	t.Parallel()
	failed := pendingSession("failed", model.NoTicket, time.Hour)
	failed.StartFailedAt = testNow.Add(-12 * time.Minute)
	stopped := session("stopped", model.NoTicket, model.StateStopped, time.Hour, false)
	stopped.StartFailedAt = failed.StartFailedAt
	f := newFixture(t, nil, []model.Session{failed, stopped, pendingSession("new", model.NoTicket, time.Hour)})
	const text = "The last start failed 12m ago."
	require.Contains(t, previewOf(t, f, sessionRowID("failed"), testWidth), text)
	require.NotContains(t, previewOf(t, f, sessionRowID("stopped"), testWidth), text, "the session started later")
	require.Len(t, previewOf(t, f, sessionRowID("new"), testWidth), 2)
}

func TestFailedSessionStandsBelowTheOtherPendingOnes(t *testing.T) {
	t.Parallel()
	failed := pendingSession("a-failed", model.NoTicket, time.Hour)
	failed.StartFailedAt = testNow
	failed.Priority = model.PriorityBlocker
	f := newFixture(t, nil, []model.Session{failed, pendingSession("b-new", model.NoTicket, time.Minute)})
	require.Equal(t, []RowID{sessionRowID("b-new"), sessionRowID("a-failed")}, rowIDs(printRows(t, f.list, sessionsMenu))[:2])
}

func TestEnterStartsASessionDuringThePause(t *testing.T) {
	t.Parallel()
	f := newPausedFixture(t)
	require.NoError(t, f.open(accept("", sessionRowID("waiting"))))
	require.True(t, f.session(t, "waiting").IsLive())
	require.Len(t, f.screen.shown, 1)
}
