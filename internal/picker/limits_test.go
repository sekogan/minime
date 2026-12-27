package picker

import (
	"context"
	"strings"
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

func (f fixture) limitLines(t *testing.T, now time.Time) []string {
	t.Helper()
	lines, err := f.picker.limitLines(context.Background(), now)
	require.NoError(t, err)
	return lines
}

func TestLimitLinesShowOnlyWhatMatters(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	f.screen.titles["i-build"] = "watch the inbox"
	require.Empty(t, f.limitLines(t, testNow))

	f.store.refusals = model.RequestRefusals{Count: 1, LastAt: testNow.Add(-2 * time.Hour), LastCreatorID: "build"}
	require.Equal(t, []string{"1 session request was refused,", `2h ago from "watch the inbox".`}, f.limitLines(t, testNow))
	f.store.refusals.Count = 12
	f.store.bucket = emptyUntil(testNow.Add(29*time.Minute + time.Second))
	require.Equal(t, []string{
		"12 session requests were refused,",
		`the last 2h ago from "watch the inbox".`,
		"No automatic session starts",
		"until 12:30.",
	}, f.limitLines(t, testNow))
	require.Len(t, f.limitLines(t, testNow.Add(30*time.Minute)), 2, "a token is back")
	require.Empty(t, f.limitLines(t, testNow.Add(22*time.Hour)), "the refusal is a day old")
}

func TestEmptyBucketMattersOnlyToAPendingSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, openSessions())
	f.store.bucket = emptyUntil(testNow.Add(time.Minute))
	require.Empty(t, f.limitLines(t, testNow))
}

func TestEmptyBucketMattersOnlyWithTheBackgroundWatcher(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	f.store.bucket = emptyUntil(testNow.Add(time.Minute))
	f.store.refusals = model.RequestRefusals{Count: 1, LastAt: testNow, LastCreatorID: "build"}
	require.Len(t, f.limitLines(t, testNow), 4)
	f.picker.isBackgroundWatcherOn = false
	require.Len(t, f.limitLines(t, testNow), 2, "the refusals still matter")
}

func TestLimitLinesFitANarrowList(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	f.screen.titles["i-build"] = "short topic"
	now := time.Date(2026, 12, 11, 23, 50, 0, 0, time.UTC)
	f.store.bucket = emptyUntil(now.Add(20 * time.Minute))
	for _, count := range []int{1, 10000} {
		f.store.refusals = model.RequestRefusals{Count: count, LastAt: now.Add(-23 * time.Hour), LastCreatorID: "build"}
		lines := f.limitLines(t, now)
		require.Len(t, lines, 4)
		for _, line := range lines {
			require.LessOrEqual(t, utf8.RuneCountInString(line), errorWidth, line)
		}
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

func TestCreatorNameCannotBreakTheLimitLine(t *testing.T) {
	t.Parallel()
	for title, want := range map[string]string{
		"a\nb\r\tc":                          "a b  c",
		"\x1b[31mred\x1b[0m\x1b]0;x\a\u202e": "red",
		strings.Repeat("é", 200):             strings.Repeat("é", maxCreatorNameWidth-1) + ellipsis,
		"":                                   "build",
		"\x1b[31m":                           "build",
	} {
		f := newFixture(t, nil, openSessions())
		f.screen.titles["i-build"] = title
		f.store.refusals = model.RequestRefusals{Count: 1, LastAt: testNow, LastCreatorID: "build"}
		require.Equal(t, []string{"1 session request was refused,", `0s ago from "` + want + `".`}, f.limitLines(t, testNow))
		require.LessOrEqual(t, utf8.RuneCountInString(want), maxCreatorNameWidth)
	}
	f := newFixture(t, nil, nil)
	f.store.refusals = model.RequestRefusals{Count: 1, LastAt: testNow, LastCreatorID: "gone"}
	require.Contains(t, f.limitLines(t, testNow)[1], `"gone"`, "a forgotten creator")
}

func TestOpenListKeepsItsLimitLinesRight(t *testing.T) {
	t.Parallel()
	withOpenList(t, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)), func(l *openList) {
		require.Zero(t, l.headers, "no limit matters")
		l.store.refusals = model.RequestRefusals{Count: 1, LastAt: l.now, LastCreatorID: "build"}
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
		require.Len(t, l.header, 4, "the next try after a failure")
		l.check()
		require.Equal(t, 1, l.headers, "without a change")

		l.now = l.now.Add(2 * time.Minute)
		l.check()
		require.Len(t, l.header, 2)
		require.Contains(t, l.header[1], "2m ago")

		l.store.limitsErr = errFake
		l.setState("build", model.StateAsking)
		require.Equal(t, 1, l.loadsAfterCheck(), "the rows do not need the limits")
		require.Len(t, l.header, 2)
		l.store.limitsErr = nil

		l.now = l.now.Add(24 * time.Hour)
		l.check()
		require.Empty(t, l.header)
	})
}

func TestLimitLinesStandBelowTheErrorOfAChoice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, openSessions())
	f.store.refusals = model.RequestRefusals{Count: 1, LastAt: testNow, LastCreatorID: "build"}
	l := &openList{t: t}
	u := &updater{picker: f.picker, menu: sessionsMenu, header: []string{"an error"}}
	require.True(t, u.updateRows(context.Background(), l, testNow))
	require.Len(t, l.header, 3)
	require.Equal(t, "an error", l.header[0])
}

func TestOnlyTheSessionsViewShowsLimitLines(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1", Title: "One", Type: "Task"}
	f := newFixture(t, []model.Ticket{ticket}, append(openSessions(), pendingSession("waiting", model.NoTicket, time.Minute)))
	f.store.refusals = model.RequestRefusals{Count: 1, LastAt: testNow, LastCreatorID: "build"}
	f.store.bucket = emptyUntil(testNow.Add(time.Minute))
	for _, shown := range []Menu{ticketsMenu, ticketListOf(ticket.ID), {Kind: TicketMenu, Mode: TicketsView}} {
		l := &openList{t: t}
		u := &updater{picker: f.picker, menu: shown}
		require.True(t, u.updateRows(context.Background(), l, testNow))
		require.Zero(t, l.headers)
	}
}
