package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func TestReadsAgreeWithTheModel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stopped := model.Session{ID: "stopped", TicketID: ticketID, WorkDir: "/work/tied", State: model.StateStopped, StateSince: startTime.Add(time.Hour), HasStoppedDuringTurn: true}
	background := liveSession("background", tiedInstance)
	background.Priority = model.PriorityMinor
	tied := model.Session{
		ID: tiedID, TicketID: ticketID, WorkDir: "/work/tied", Name: "a name", PromptHead: "a prompt",
		State: model.StateAsking, StateSince: startTime, StateBeforeDialog: model.StateWaiting,
		LastSeenAt: startTime.Add(-time.Hour), InstanceID: tiedInstance,
	}
	written := newModel(t,
		[]model.Ticket{{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityBlocker}, {ID: "PROJ-2"}},
		[]model.Instance{{ID: tiedInstance, LogOffset: 7, ForegroundSessionID: tiedID}, {ID: freeInstance}},
		[]model.Session{stopped, background, tied},
	)
	store := newStoreWith(t, written)
	loaded := loadModel(t, store)

	live, err := store.LiveSessions(ctx)
	require.NoError(t, err)
	require.Equal(t, loaded.LiveSessions(), live)
	instances, err := store.Instances(ctx)
	require.NoError(t, err)
	require.Equal(t, loaded.Instances(), instances)
	for _, want := range instances {
		instance, err := store.InstanceByID(ctx, want.ID)
		require.NoError(t, err)
		require.Equal(t, want, instance)
	}
	foreground, err := store.ForegroundSession(ctx, tiedInstance)
	require.NoError(t, err)
	want, _ := loaded.ForegroundSession(tiedInstance)
	require.Equal(t, want, foreground)

	summaries, err := store.SessionSummaries(ctx)
	require.NoError(t, err)
	require.Len(t, summaries, len(loaded.Sessions()))
	for i, session := range loaded.Sessions() {
		require.Equal(t, session, summaries[i].Session)
		require.Equal(t, loaded.EffectivePriority(session), summaries[i].EffectivePriority())
		read, err := store.SessionByID(ctx, session.ID)
		require.NoError(t, err)
		require.Equal(t, session, read)
	}
	var ticketSummaries []model.TicketSummary
	for _, ticket := range loaded.Tickets() {
		read, err := store.TicketByID(ctx, ticket.ID)
		require.NoError(t, err)
		require.Equal(t, ticket, read)
		read, sessions, err := store.TicketWithSessions(ctx, ticket.ID)
		require.NoError(t, err)
		require.Equal(t, ticket, read)
		require.Equal(t, loaded.SessionsByTicket(ticket.ID), sessions)
		summary := model.TicketSummary{Ticket: ticket, SessionCount: len(sessions)}
		if len(sessions) > 0 {
			summary.LastActivity = stopped.StateSince
		}
		ticketSummaries = append(ticketSummaries, summary)
	}
	readSummaries, err := store.TicketSummaries(ctx)
	require.NoError(t, err)
	require.Equal(t, ticketSummaries, readSummaries)
	uses, err := store.WorkDirs(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.WorkDirUse{
		{LastActivity: startTime},
		{WorkDir: "/work/tied", TicketID: ticketID, LastActivity: stopped.StateSince},
	}, uses)
}

func TestLookupOfAnUnknownIDIsNotFound(t *testing.T) {
	t.Parallel()
	store := newStoreWith(t, newModel(t, nil, []model.Instance{{ID: tiedInstance}}, nil))
	ctx := context.Background()
	for name, read := range map[string]func() error{
		"session":       func() error { _, err := store.SessionByID(ctx, "x"); return err },
		"instance":      func() error { _, err := store.InstanceByID(ctx, "x"); return err },
		"foreground":    func() error { _, err := store.ForegroundSession(ctx, "x"); return err },
		"no foreground": func() error { _, err := store.ForegroundSession(ctx, tiedInstance); return err },
		"ticket":        func() error { _, err := store.TicketByID(ctx, "x"); return err },
		"ticket's":      func() error { _, _, err := store.TicketWithSessions(ctx, "x"); return err },
		"tail":          func() error { _, err := store.TranscriptTail(ctx, "x"); return err },
	} {
		require.ErrorIs(t, read(), model.ErrNotFound, name)
	}
}
