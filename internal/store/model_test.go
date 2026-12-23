package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const freeInstance = model.InstanceID("instance-2")

var firstTail = []model.TranscriptMessage{
	{Role: model.MessageRoleUser, Text: "fix it\nnow"},
	{Role: model.MessageRoleAssistant, Text: "\x1b[31mDone.\x1b[0m ё \x00"},
}

var secondTail = []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Next?"}}

// newStoreWith returns a store that holds the model.
func newStoreWith(t *testing.T, m *model.Model) *Store {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, Create(context.Background(), dir, m))
	return newStore(t, dir)
}

func loadModel(t *testing.T, store *Store) *model.Model {
	t.Helper()
	loaded, err := store.Load(context.Background())
	require.NoError(t, err)
	return loaded
}

func newModel(t *testing.T, tickets []model.Ticket, instances []model.Instance, sessions []model.Session) *model.Model {
	t.Helper()
	m, err := model.New(tickets, instances, sessions)
	require.NoError(t, err)
	return m
}

func addTicketAndTwoSessions(m *model.Model) error {
	err := m.AddTicket(model.Ticket{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug})
	if err != nil {
		return err
	}
	err = m.StartSession(tiedID, "/work/tied", ticketID, "", tiedInstance, startTime)
	if err != nil {
		return err
	}
	return m.StartSession(freeID, "/work/free", model.NoTicket, "", freeInstance, startTime)
}

func newFilledStore(t *testing.T) *Store {
	t.Helper()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.UpdateModel(context.Background(), addTicketAndTwoSessions))
	return store
}

func changeNothing(*model.Model) error {
	return nil
}

func TestStoreReadsBackAllFields(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 12, 11, 9, 0, 0, 123000000, time.UTC)
	seen := since.Add(-time.Hour)
	written := newModel(t,
		[]model.Ticket{
			{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityBlocker},
			{ID: "PROJ-2", Title: "", Type: "", Kind: model.TicketKindOther},
			{ID: "PROJ-3", Title: "a ticket without a kind"},
		},
		[]model.Instance{{ID: tiedInstance, LogOffset: 1 << 40, ForegroundSessionID: tiedID}},
		[]model.Session{
			{
				ID: tiedID, TicketID: ticketID, WorkDir: "/work/tied", Name: "a\x00name", PromptHead: "a prompt",
				State: model.StateAsking, StateSince: since, StateBeforeDialog: model.StateWaiting, LastSeenAt: seen,
				InstanceID: tiedInstance, Priority: model.PriorityMinor,
			},
			{ID: freeID, State: model.StateStopped, StateSince: since, LastSeenAt: seen, HasStoppedDuringTurn: true},
		})
	store := newStoreWith(t, written)
	loaded := loadModel(t, store)
	require.Equal(t, written.Tickets(), loaded.Tickets())
	require.Equal(t, written.Instances(), loaded.Instances())
	require.Equal(t, written.Sessions(), loaded.Sessions())

	updated := newStore(t, t.TempDir())
	require.NoError(t, updated.UpdateModel(context.Background(), func(m *model.Model) error {
		*m = *written
		return nil
	}))
	loaded = loadModel(t, updated)
	require.Equal(t, written.Tickets(), loaded.Tickets())
	require.Equal(t, written.Instances(), loaded.Instances())
	require.Equal(t, written.Sessions(), loaded.Sessions())
}

func TestUpdateOfATicketKeepsItsSessions(t *testing.T) {
	t.Parallel()
	store := newFilledStore(t)
	changed := model.Ticket{ID: ticketID, Title: "new title", Type: "Task", Kind: model.TicketKindTask, Priority: model.PriorityMajor}
	require.NoError(t, store.UpdateModel(context.Background(), func(m *model.Model) error {
		return m.UpdateTicket(changed)
	}))

	loaded := loadModel(t, store)
	require.Equal(t, []model.Ticket{changed}, loaded.Tickets())
	require.Len(t, loaded.SessionsByTicket(ticketID), 1)
}

func TestUpdateThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	store := newFilledStore(t)
	watcher := openRaw(t, store)
	readVersion := func() int {
		var version int
		require.NoError(t, watcher.QueryRowContext(context.Background(), "PRAGMA data_version").Scan(&version))
		return version
	}
	before := readVersion()

	require.NoError(t, store.UpdateModel(context.Background(), changeNothing))
	require.Equal(t, before, readVersion())
	require.NoError(t, store.UpdateModel(context.Background(), func(m *model.Model) error {
		return m.MarkSeen(freeID, startTime.Add(time.Hour))
	}))
	require.NotEqual(t, before, readVersion())
}

func TestRunningUpdateBlocksAnUpdateAndNoLoad(t *testing.T) {
	t.Parallel()
	holder := newFilledStore(t)
	other, err := holder.Clone(context.Background())
	require.NoError(t, err)
	defer func() { _ = other.Close() }()
	holding := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- holder.UpdateModel(context.Background(), func(m *model.Model) error {
			m.StopSessionsNotIn(nil, startTime.Add(time.Hour))
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding

	require.Len(t, loadModel(t, other).LiveSessions(), 2)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	err = other.UpdateModel(ctx, changeNothing)
	waited := time.Since(started)
	close(release)
	require.NoError(t, <-done)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, waited, 10*time.Second)
	require.Empty(t, loadModel(t, holder).LiveSessions())
}

func TestInstanceMovesBetweenSessionsInBothOrders(t *testing.T) {
	t.Parallel()
	for name, order := range map[string][2]model.SessionID{
		"to the later ID":   {"a", "b"},
		"to the earlier ID": {"b", "a"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			from, to := order[0], order[1]
			store := newStoreWith(t, newModel(t, nil, []model.Instance{{ID: tiedInstance, ForegroundSessionID: from}}, []model.Session{
				{ID: from, State: model.StateReady, InstanceID: tiedInstance},
				{ID: to, State: model.StateStopped},
			}))
			require.NoError(t, store.UpdateModel(context.Background(), func(m *model.Model) error {
				return m.Apply(tiedInstance, model.SessionStartedEvent{
					EventHeader: model.EventHeader{Time: startTime, SessionID: to},
					Source:      model.StartSourceResume,
				})
			}))
			current, found := loadModel(t, store).ForegroundSession(tiedInstance)
			require.True(t, found)
			require.Equal(t, to, current.ID)
		})
	}
}

func eventHeader(id model.SessionID) model.EventHeader {
	return model.EventHeader{Time: startTime.Add(time.Minute), SessionID: id}
}

func applyEvents(t *testing.T, store *Store, instanceID model.InstanceID, events ...model.SessionEvent) {
	t.Helper()
	require.NoError(t, store.UpdateModel(context.Background(), func(m *model.Model) error {
		for _, event := range events {
			err := m.Apply(instanceID, event)
			if err != nil {
				return err
			}
		}
		return nil
	}))
}

func newStoreWithTails(t *testing.T) *Store {
	t.Helper()
	store := newFilledStore(t)
	applyEvents(t, store, tiedInstance, model.TurnEndedEvent{EventHeader: eventHeader(tiedID), TranscriptTail: firstTail})
	applyEvents(t, store, freeInstance, model.TurnEndedEvent{EventHeader: eventHeader(freeID), TranscriptTail: secondTail})
	return store
}

func TestTranscriptTailSurvivesEveryOtherChange(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*model.Model) error{
		"seen": func(m *model.Model) error {
			return m.MarkSeen(tiedID, startTime.Add(time.Hour))
		},
		"log offset": func(m *model.Model) error {
			return m.AdvanceLog(tiedInstance, 7)
		},
		"untie": func(m *model.Model) error {
			return m.Apply(tiedInstance, model.TicketUntiedEvent{EventHeader: eventHeader(tiedID)})
		},
		"tie to a new ticket": func(m *model.Model) error {
			return m.Apply(tiedInstance, model.TicketTiedEvent{EventHeader: eventHeader(tiedID), Ticket: model.Ticket{ID: "PROJ-2"}})
		},
		"new data of its ticket": func(m *model.Model) error {
			return m.UpdateTicket(model.Ticket{ID: ticketID, Title: "new title"})
		},
		"stop": func(m *model.Model) error {
			m.StopSessionsNotIn(nil, startTime.Add(time.Hour))
			return nil
		},
		"stop and resume in another instance": func(m *model.Model) error {
			m.StopSessionsNotIn(nil, startTime.Add(time.Hour))
			return m.ResumeSession(tiedID, "instance-3", startTime.Add(time.Hour))
		},
		"instance moves to a new session": func(m *model.Model) error {
			return m.Apply(tiedInstance, model.SessionStartedEvent{EventHeader: eventHeader("new"), Source: model.StartSourceClear})
		},
		"instance moves to the other session": func(m *model.Model) error {
			return m.Apply(tiedInstance, model.SessionStartedEvent{EventHeader: eventHeader(freeID), Source: model.StartSourceResume})
		},
		"instance comes from the other session": func(m *model.Model) error {
			return m.Apply(freeInstance, model.SessionStartedEvent{EventHeader: eventHeader(tiedID), Source: model.StartSourceResume})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := newStoreWithTails(t)
			before := loadModel(t, store)
			require.NoError(t, store.UpdateModel(context.Background(), change))
			require.NotEqual(t, before, loadModel(t, store))
			requireTail(t, store, tiedID, firstTail)
			requireTail(t, store, freeID, secondTail)
		})
	}
}

func TestTwoSessionsSwapTheirInstancesAndKeepTheirTails(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	require.NoError(t, store.UpdateModel(context.Background(), func(m *model.Model) error {
		m.StopSessionsNotIn(nil, startTime.Add(time.Hour))
		return errors.Join(
			m.ResumeSession(tiedID, freeInstance, startTime.Add(time.Hour)),
			m.ResumeSession(freeID, tiedInstance, startTime.Add(time.Hour)),
		)
	}))

	loaded := loadModel(t, store)
	tied, _ := loaded.Session(tiedID)
	free, _ := loaded.Session(freeID)
	require.Equal(t, freeInstance, tied.InstanceID)
	require.Equal(t, tiedInstance, free.InstanceID)
	requireTail(t, store, tiedID, firstTail)
	requireTail(t, store, freeID, secondTail)
}

func TestTurnEndReplacesTheTailOfItsSessionOnly(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	applyEvents(t, store, tiedInstance, model.TurnEndedEvent{EventHeader: eventHeader(tiedID), TranscriptTail: secondTail})
	requireTail(t, store, tiedID, secondTail)
	applyEvents(t, store, tiedInstance, model.TurnEndedEvent{EventHeader: eventHeader(tiedID)})
	requireTail(t, store, tiedID, nil)
	requireTail(t, store, freeID, secondTail)
}

func TestTwoTurnEndsInOneUpdateKeepTheLastTail(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	last := []model.TranscriptMessage{{Role: model.MessageRoleUser, Text: "the last one"}}
	applyEvents(t, store, tiedInstance,
		model.TurnEndedEvent{EventHeader: eventHeader(tiedID), TranscriptTail: secondTail},
		model.TurnEndedEvent{EventHeader: eventHeader(tiedID), TranscriptTail: last},
	)
	requireTail(t, store, tiedID, last)
}

func TestTailOfANewSessionArrivesInItsFirstUpdate(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	applyEvents(t, store, tiedInstance,
		model.SessionStartedEvent{EventHeader: eventHeader("new"), Source: model.StartSourceClear},
		model.TurnEndedEvent{EventHeader: eventHeader("new"), TranscriptTail: secondTail},
	)
	requireTail(t, store, "new", secondTail)
	requireTail(t, store, tiedID, firstTail)
}

func TestTailAndStateOfATurnEndArriveTogetherOrNotAtAll(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	endTurn := func(m *model.Model) error {
		return m.Apply(tiedInstance, model.TurnEndedEvent{
			EventHeader: eventHeader(tiedID), ResponseTail: "Next?", TranscriptTail: secondTail,
		})
	}
	before := loadModel(t, store)
	executeRaw(t, store, `CREATE TRIGGER fail BEFORE UPDATE OF transcript_tail ON sessions
BEGIN SELECT RAISE(ABORT, 'injected failure'); END`)
	require.ErrorContains(t, store.UpdateModel(context.Background(), endTurn), "injected failure")
	require.Equal(t, before, loadModel(t, store))
	requireTail(t, store, tiedID, firstTail)

	executeRaw(t, store, "DROP TRIGGER fail")
	require.NoError(t, store.UpdateModel(context.Background(), endTurn))
	session, found := loadModel(t, store).Session(tiedID)
	require.True(t, found)
	require.Equal(t, model.StateAsking, session.State)
	requireTail(t, store, tiedID, secondTail)
}

func TestRemovedSessionLeavesNoTail(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	end := model.SessionEndedEvent{EventHeader: eventHeader(tiedID), HasNoTranscript: true}
	require.NoError(t, store.UpdateModel(context.Background(), func(m *model.Model) error {
		return errors.Join(
			m.Apply(tiedInstance, end),
			m.Apply(freeInstance, model.SessionStartedEvent{EventHeader: eventHeader(tiedID), Source: model.StartSourceResume}),
		)
	}))
	requireTail(t, store, tiedID, nil)

	applyEvents(t, store, freeInstance, end)
	_, err := store.TranscriptTail(context.Background(), tiedID)
	require.ErrorIs(t, err, model.ErrNotFound)
	requireTail(t, store, freeID, secondTail)
}

func TestCreateWritesTheChangedTailsOfTheModel(t *testing.T) {
	t.Parallel()
	m := newModel(t, nil, nil, nil)
	require.NoError(t, addTicketAndTwoSessions(m))
	require.NoError(t, m.Apply(tiedInstance, model.TurnEndedEvent{EventHeader: eventHeader(tiedID), TranscriptTail: firstTail}))
	store := newStoreWith(t, m)
	requireTail(t, store, tiedID, firstTail)
	requireTail(t, store, freeID, nil)
}

func TestTicketAndItsSessionArriveAndGoInOneUpdate(t *testing.T) {
	t.Parallel()
	store := newFilledStore(t)
	require.Len(t, loadModel(t, store).SessionsByTicket(ticketID), 1)

	require.NoError(t, store.UpdateModel(context.Background(), func(m *model.Model) error {
		err := m.Apply(tiedInstance, model.SessionEndedEvent{
			EventHeader:     model.EventHeader{Time: startTime, SessionID: tiedID},
			HasNoTranscript: true,
		})
		if err != nil {
			return err
		}
		return m.RemoveTicket(ticketID)
	}))
	loaded := loadModel(t, store)
	require.Empty(t, loaded.Tickets())
	require.Len(t, loaded.Sessions(), 1)
}

func TestStoreRejectsRowsThatBreakTheModel(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]string{
		"unknown ticket kind":      "UPDATE tickets SET kind = 'chore'",
		"unknown ticket priority":  "UPDATE tickets SET priority = 15",
		"unknown session priority": "UPDATE sessions SET priority = 15",
		"unknown state":            "UPDATE sessions SET state = 'idle'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := newFilledStore(t)
			executeRaw(t, store, change)
			_, err := store.Load(context.Background())
			require.ErrorContains(t, err, store.path)
			require.ErrorContains(t, store.UpdateModel(context.Background(), changeNothing), store.path)
		})
	}
}

func TestConnectionChecksForeignKeys(t *testing.T) {
	t.Parallel()
	store := newFilledStore(t)
	_, err := openRaw(t, store).ExecContext(context.Background(), "DELETE FROM tickets")
	require.ErrorContains(t, err, "FOREIGN KEY")
	require.Len(t, loadModel(t, store).Tickets(), 1)
}
