package picker

import (
	"context"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

// testStartRate gives one token back every 30 minutes.
var testStartRate = model.StartRate{Burst: 2, PerHour: 2}

// emptyUntil returns a bucket of testStartRate that gets its next token at the
// time.
func emptyUntil(nextAt time.Time) model.StartBucket {
	return model.StartBucket{FullAt: nextAt.Add(30 * time.Minute), PerHour: testStartRate.PerHour}
}

func (f fixture) systemStatusLines(t *testing.T, now time.Time) []string {
	t.Helper()
	lines, err := f.picker.systemStatusLines(context.Background(), now)
	require.NoError(t, err)
	return lines
}

func TestSystemStatusLinesShowOnlyWhatMatters(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	require.Empty(t, f.systemStatusLines(t, testNow))

	f.store.bucket = emptyUntil(testNow.Add(29*time.Minute + time.Second))
	require.Equal(t, []string{"No automatic session starts", "until 12:30."}, f.systemStatusLines(t, testNow))
	require.Empty(t, f.systemStatusLines(t, testNow.Add(30*time.Minute)), "a token is back")
}

func TestEmptyBucketMattersOnlyToAPendingSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, openSessions())
	f.store.bucket = emptyUntil(testNow.Add(time.Minute))
	require.Empty(t, f.systemStatusLines(t, testNow))
}

func TestEmptyBucketMattersOnlyWithTheBackgroundWatcher(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	f.store.bucket = emptyUntil(testNow.Add(time.Minute))
	require.Len(t, f.systemStatusLines(t, testNow), 2)
	f.picker.isBackgroundWatcherOn = false
	require.Empty(t, f.systemStatusLines(t, testNow))
}

func TestSystemStatusLinesFitANarrowList(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	now := time.Date(2026, 12, 11, 23, 50, 0, 0, time.UTC)
	f.store.bucket = emptyUntil(now.Add(20 * time.Minute))
	lines := f.systemStatusLines(t, now)
	require.Len(t, lines, 2)
	for _, line := range lines {
		require.LessOrEqual(t, utf8.RuneCountInString(line), errorWidth, line)
	}
}

func TestNextStartOnAnotherDayShowsItsDate(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("test", 2*60*60)
	now := time.Date(2026, 12, 11, 23, 50, 0, 0, zone)
	for nextAt, want := range map[time.Time]string{
		now.Add(5 * time.Minute).UTC():                "23:55",
		now.Add(5*time.Minute + time.Nanosecond):      "23:56",
		now.Add(9*time.Minute + 30*time.Second).UTC(): "2026-12-12 00:00",
		now.Add(20 * time.Minute):                     "2026-12-12 00:10",
	} {
		require.Equal(t, want, clockTime(nextAt, now))
	}
}

func TestOpenListKeepsItsSystemStatusLinesRight(t *testing.T) {
	t.Parallel()
	withOpenList(t, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)), func(l *openList) {
		require.Zero(t, l.headers, "no limit matters")
		l.store.bucket = emptyUntil(l.now.Add(2 * time.Minute))
		l.store.version++
		l.err = errFake
		l.check()
		require.Empty(t, l.header)
		l.err = nil
		l.store.limitsErr = errFake
		l.check()
		require.Empty(t, l.header)
		l.store.limitsErr = nil
		refreshes := l.refresher.calls
		require.Zero(t, l.loadsAfterCheck(), "the rows did not change")
		require.Equal(t, refreshes, l.refresher.calls, "the next try needs no refresh of the model")
		require.Len(t, l.header, 2, "the next try after a failure")
		l.check()
		require.Equal(t, 1, l.headers, "without a change")

		l.store.limitsErr = errFake
		l.setState("build", model.StateAsking)
		require.Equal(t, 1, l.loadsAfterCheck(), "the rows do not need the limits")
		require.Len(t, l.header, 2)
		l.store.limitsErr = nil

		l.now = l.now.Add(2 * time.Minute)
		l.check()
		require.Empty(t, l.header)
	})
}

func TestSystemStatusLinesStandBelowTheErrorOfAChoice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	f.store.bucket = emptyUntil(testNow.Add(time.Minute))
	l := &openList{t: t}
	u := &updater{picker: f.picker, menu: sessionsMenu, header: []string{"an error"}}
	require.True(t, u.updateRows(context.Background(), l, testNow))
	require.Len(t, l.header, 3)
	require.Equal(t, "an error", l.header[0])
}

func TestOnlyTheSessionsViewShowsSystemStatusLines(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1", Title: "One", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	f.store.bucket = emptyUntil(testNow.Add(time.Minute))
	for _, shown := range []Menu{ticketsMenu, ticketListOf(ticket.ID), {Kind: TicketMenu, Mode: TicketsView}} {
		l := &openList{t: t}
		u := &updater{picker: f.picker, menu: shown}
		require.True(t, u.updateRows(context.Background(), l, testNow))
		require.Zero(t, l.headers)
	}
}
