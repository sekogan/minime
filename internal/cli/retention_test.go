package cli

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/watch"
)

func TestOldObjectsLeaveTheDatabaseAndAnIdleCheckWritesNothing(t *testing.T) {
	t.Parallel()
	const ticketID = model.TicketID("PROJ-1234")
	ctx := context.Background()
	modelStore, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	defer func() { require.NoError(t, modelStore.Close()) }()
	reader, err := modelStore.Clone(ctx)
	require.NoError(t, err)
	defer func() { require.NoError(t, reader.Close()) }()
	begin := time.Date(2026, 12, 11, 10, 0, 0, 123456789, time.UTC)
	require.NoError(t, modelStore.AddTicket(ctx, model.Ticket{ID: ticketID, ActivityAt: begin.Add(-time.Hour)}))
	require.NoError(t, modelStore.AddSession(ctx, model.Session{ID: "old", TicketID: ticketID, State: model.StateStopped, StateSince: begin}))

	cleaner := watch.NewCleaner(modelStore, testRetention)
	requireCheck := func(now time.Time, hasWrite bool, sessions, tickets int) {
		t.Helper()
		before, err := reader.Version(ctx)
		require.NoError(t, err)
		require.NoError(t, cleaner.Clean(ctx, now))
		after, err := reader.Version(ctx)
		require.NoError(t, err)
		require.Equal(t, hasWrite, before != after)
		sessionSummaries, err := reader.SessionSummaries(ctx)
		require.NoError(t, err)
		require.Len(t, sessionSummaries, sessions)
		ticketSummaries, err := reader.TicketSummaries(ctx)
		require.NoError(t, err)
		require.Len(t, ticketSummaries, tickets)
	}
	sessionsOld, ticketsOld := begin.Add(31*day), begin.Add(366*day)
	requireCheck(begin.Add(29*day), false, 1, 1)
	requireCheck(sessionsOld, true, 1, 1)
	requireCheck(sessionsOld, false, 1, 1)
	requireCheck(sessionsOld.Add(day), true, 0, 1)
	ticket, err := reader.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, begin.Truncate(time.Millisecond), ticket.ActivityAt)
	requireCheck(ticketsOld, true, 0, 1)
	requireCheck(ticketsOld.Add(day-time.Second), false, 0, 1)
	requireCheck(ticketsOld.Add(day), true, 0, 0)
}

func TestBackgroundPassStartsTheGracePeriodOfAnOldSession(t *testing.T) {
	t.Parallel()
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	for id, age := range map[model.SessionID]time.Duration{"old": 31 * day, "young": 29 * day} {
		require.NoError(t, f.store.AddSession(ctx, model.Session{ID: id, State: model.StateStopped, StateSince: time.Now().Add(-age)}))
	}
	addPendingSession(t, ctx, f, "5b0d1c2e-0000-4000-8000-000000000001", model.NoTicket, t.TempDir())
	require.NoError(t, runBackgroundWork(ctx, f, f.server, 1))
	require.NotZero(t, f.loadSession(t, ctx, "old").ExpiredAt)
	require.Zero(t, f.loadSession(t, ctx, "young").ExpiredAt)
}
