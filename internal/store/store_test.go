package store

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	ticketID     model.TicketID   = "PROJ-1"
	tiedID       model.SessionID  = "tied-session"
	freeID       model.SessionID  = "free-session"
	tiedInstance model.InstanceID = "instance-1"
	freeInstance model.InstanceID = "instance-2"
)

var startTime = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

func newStore(t *testing.T, root string) *Store {
	t.Helper()
	store, err := New(root)
	require.NoError(t, err)
	return store
}

func loadModel(t *testing.T, store *Store) *model.Model {
	t.Helper()
	loaded, err := store.Load(context.Background())
	require.NoError(t, err)
	return loaded
}

func newModel(t *testing.T, tickets []model.Ticket, sessions []model.Session) *model.Model {
	t.Helper()
	m, err := model.New(tickets, sessions)
	require.NoError(t, err)
	return m
}

func openRaw(t *testing.T, store *Store) *sql.DB {
	t.Helper()
	db, err := openDatabase(store.path())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func executeRaw(t *testing.T, store *Store, query string) {
	t.Helper()
	db := openRaw(t, store)
	_, err := db.ExecContext(context.Background(), query)
	require.NoError(t, err)
	require.NoError(t, db.Close())
}

func requireNoPrivateDirectory(t *testing.T, root string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(root, privateDirectoryPattern))
	require.NoError(t, err)
	require.Empty(t, left)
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

func changeNothing(*model.Model) error {
	return nil
}

func TestNewRejectsAnEmptyDirectory(t *testing.T) {
	t.Parallel()
	_, err := New("")
	require.ErrorIs(t, err, errMissingRoot)
}

func TestLoadOfAMissingStoreCreatesAnEmptyOne(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "minime")
	store := newStore(t, root)
	loaded := loadModel(t, store)
	require.Empty(t, loaded.Tickets())
	require.Empty(t, loaded.Sessions())

	directory, err := os.Stat(root)
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o700), directory.Mode().Perm())
	database, err := os.Stat(store.path())
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o600), database.Mode().Perm())
	var mode string
	require.NoError(t, openRaw(t, store).QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode))
	require.Equal(t, "wal", mode)
	requireNoPrivateDirectory(t, root)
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
		[]model.Session{
			{
				ID: tiedID, TicketID: ticketID, WorkDir: "/work/tied", Name: "a\x00name", PromptHead: "a prompt",
				State: model.StateAsking, StateSince: since, StateBeforeDialog: model.StateWaiting, LastSeenAt: seen,
				InstanceID: tiedInstance, LogOffset: 1 << 40, Priority: model.PriorityMinor,
			},
			{ID: freeID, State: model.StateStopped, StateSince: since, LastSeenAt: seen, HasStoppedDuringTurn: true},
		})
	store := newStore(t, t.TempDir())
	require.NoError(t, Create(context.Background(), store.root, written))
	loaded := loadModel(t, store)
	require.Equal(t, written.Tickets(), loaded.Tickets())
	require.Equal(t, written.Sessions(), loaded.Sessions())

	updated := newStore(t, t.TempDir())
	require.NoError(t, updated.Update(context.Background(), func(m *model.Model) error {
		*m = *written
		return nil
	}))
	loaded = loadModel(t, updated)
	require.Equal(t, written.Tickets(), loaded.Tickets())
	require.Equal(t, written.Sessions(), loaded.Sessions())
}

func TestTimesAreKeptInMillisecondsAndUTC(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("", 2*60*60)
	store := newStore(t, t.TempDir())
	written := newModel(t, nil, []model.Session{{
		ID: freeID, State: model.StateStopped,
		StateSince: time.Date(2026, 12, 11, 11, 0, 0, 123999999, zone),
	}})
	require.NoError(t, Create(context.Background(), store.root, written))
	session, exists := loadModel(t, store).Session(freeID)
	require.True(t, exists)
	require.Equal(t, time.Date(2026, 12, 11, 9, 0, 0, 123000000, time.UTC), session.StateSince)
	require.True(t, session.LastSeenAt.IsZero())
}

func TestDatabaseSortsPrioritiesAsTheModelDoes(t *testing.T) {
	t.Parallel()
	previous := priorityNumbers[model.NoPriority]
	require.Zero(t, previous)
	for _, priority := range model.Priorities {
		number, err := numberOfPriority(priority)
		require.NoError(t, err)
		require.Greater(t, number, previous, "priority %q", priority)
		previous = number
	}
	require.Len(t, priorityNumbers, len(model.Priorities)+1)
}

func TestUpdateOfATicketKeepsItsSessions(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	changed := model.Ticket{ID: ticketID, Title: "new title", Type: "Task", Kind: model.TicketKindTask, Priority: model.PriorityMajor}
	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		return m.UpdateTicket(changed)
	}))

	loaded := loadModel(t, store)
	require.Equal(t, []model.Ticket{changed}, loaded.Tickets())
	require.Len(t, loaded.SessionsOfTicket(ticketID), 1)
}

func TestCreateKeepsAnExistingDatabase(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	require.ErrorIs(t, Create(context.Background(), store.root, newModel(t, nil, nil)), fs.ErrExist)
	require.Len(t, loadModel(t, store).Sessions(), 2)
	requireNoPrivateDirectory(t, store.root)
}

func TestErrorInsideUpdateWritesNothing(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	before := loadModel(t, store)
	errChange := errors.New("change failed")

	err := store.Update(context.Background(), func(m *model.Model) error {
		m.StopSessionsNotIn(nil, startTime.Add(time.Hour))
		return errors.Join(m.AddTicket(model.Ticket{ID: "PROJ-2"}), errChange)
	})
	require.ErrorIs(t, err, errChange)
	require.Equal(t, before, loadModel(t, store))
}

func TestUpdateThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	watcher := openRaw(t, store)
	readVersion := func() int {
		var version int
		require.NoError(t, watcher.QueryRowContext(context.Background(), "PRAGMA data_version").Scan(&version))
		return version
	}
	before := readVersion()

	require.NoError(t, store.Update(context.Background(), changeNothing))
	require.Equal(t, before, readVersion())
	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		return m.MarkSeen(freeID, startTime.Add(time.Hour))
	}))
	require.NotEqual(t, before, readVersion())
}

func TestTwoStoreUsersAtOnceDoNotLoseAChange(t *testing.T) {
	t.Parallel()
	const (
		users          = 4
		updatesPerUser = 25
	)
	root := t.TempDir()
	require.NoError(t, newStore(t, root).Update(context.Background(), addTicketAndTwoSessions))

	var group sync.WaitGroup
	errs := make(chan error, users*updatesPerUser)
	for range users {
		store := newStore(t, root)
		group.Go(func() {
			for range updatesPerUser {
				errs <- store.Update(context.Background(), func(m *model.Model) error {
					session, _ := m.SessionOfInstance(tiedInstance)
					m.AdvanceLog(tiedInstance, session.LogOffset+1)
					return nil
				})
			}
		})
	}
	group.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	session, exists := loadModel(t, newStore(t, root)).Session(tiedID)
	require.True(t, exists)
	require.Equal(t, model.LogOffset(users*updatesPerUser), session.LogOffset)
}

func TestRunningUpdateBlocksAnUpdateAndNoLoad(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	holder := newStore(t, root)
	require.NoError(t, holder.Update(context.Background(), addTicketAndTwoSessions))
	holding := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- holder.Update(context.Background(), func(m *model.Model) error {
			m.StopSessionsNotIn(nil, startTime.Add(time.Hour))
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding

	require.Len(t, loadModel(t, newStore(t, root)).LiveSessions(), 2)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := newStore(t, root).Update(ctx, changeNothing)
	waited := time.Since(started)
	close(release)
	require.NoError(t, <-done)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, waited, 10*time.Second)
	require.Empty(t, loadModel(t, holder).LiveSessions())
}

func TestContextThatEndsInsideTheChangeKeepsTheCommit(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, store.Update(ctx, func(m *model.Model) error {
		cancel()
		return addTicketAndTwoSessions(m)
	}))
	require.Len(t, loadModel(t, store).Sessions(), 2)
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
			store := newStore(t, t.TempDir())
			require.NoError(t, Create(context.Background(), store.root, newModel(t, nil, []model.Session{
				{ID: from, State: model.StateReady, InstanceID: tiedInstance},
				{ID: to, State: model.StateStopped},
			})))
			require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
				return m.Apply(tiedInstance, model.SessionStartedEvent{
					EventHeader: model.EventHeader{Time: startTime, SessionID: to},
					Source:      model.StartSourceResume,
				})
			}))
			holder, isHeld := loadModel(t, store).SessionOfInstance(tiedInstance)
			require.True(t, isHeld)
			require.Equal(t, to, holder.ID)
		})
	}
}

var firstTail = []model.TranscriptMessage{
	{Role: model.MessageRoleUser, Text: "fix it\nnow"},
	{Role: model.MessageRoleAssistant, Text: "\x1b[31mDone.\x1b[0m ё \x00"},
}

var secondTail = []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Next?"}}

func eventHeader(id model.SessionID) model.EventHeader {
	return model.EventHeader{Time: startTime.Add(time.Minute), SessionID: id}
}

func applyEvents(t *testing.T, store *Store, instance model.InstanceID, events ...model.SessionEvent) {
	t.Helper()
	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		for _, event := range events {
			err := m.Apply(instance, event)
			if err != nil {
				return err
			}
		}
		return nil
	}))
}

func requireTail(t *testing.T, store *Store, id model.SessionID, wanted []model.TranscriptMessage) {
	t.Helper()
	tail, err := store.TranscriptTail(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, wanted, tail)
}

func newStoreWithTails(t *testing.T) *Store {
	t.Helper()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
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
			m.AdvanceLog(tiedInstance, 7)
			return nil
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
			require.NoError(t, store.Update(context.Background(), change))
			require.NotEqual(t, before, loadModel(t, store))
			requireTail(t, store, tiedID, firstTail)
			requireTail(t, store, freeID, secondTail)
		})
	}
}

func TestTwoSessionsSwapTheirInstancesAndKeepTheirTails(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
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
	require.ErrorContains(t, store.Update(context.Background(), endTurn), "injected failure")
	require.Equal(t, before, loadModel(t, store))
	requireTail(t, store, tiedID, firstTail)

	executeRaw(t, store, "DROP TRIGGER fail")
	require.NoError(t, store.Update(context.Background(), endTurn))
	session, exists := loadModel(t, store).Session(tiedID)
	require.True(t, exists)
	require.Equal(t, model.StateAsking, session.State)
	requireTail(t, store, tiedID, secondTail)
}

func TestRemovedSessionLeavesNoTail(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	end := model.SessionEndedEvent{EventHeader: eventHeader(tiedID), HasNoTranscript: true}
	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		return errors.Join(
			m.Apply(tiedInstance, end),
			m.Apply(freeInstance, model.SessionStartedEvent{EventHeader: eventHeader(tiedID), Source: model.StartSourceResume}),
		)
	}))
	requireTail(t, store, tiedID, nil)

	applyEvents(t, store, freeInstance, end)
	_, err := store.TranscriptTail(context.Background(), tiedID)
	require.ErrorIs(t, err, model.ErrUnknownSession)
	requireTail(t, store, freeID, secondTail)
}

func TestCreateWritesTheNewTailsOfTheModel(t *testing.T) {
	t.Parallel()
	m := newModel(t, nil, nil)
	require.NoError(t, addTicketAndTwoSessions(m))
	require.NoError(t, m.Apply(tiedInstance, model.TurnEndedEvent{EventHeader: eventHeader(tiedID), TranscriptTail: firstTail}))
	store := newStore(t, t.TempDir())
	require.NoError(t, Create(context.Background(), store.root, m))
	requireTail(t, store, tiedID, firstTail)
	requireTail(t, store, freeID, nil)
}

func TestBadTranscriptTailFailsOnlyItsOwnRead(t *testing.T) {
	t.Parallel()
	store := newStoreWithTails(t)
	executeRaw(t, store, "UPDATE sessions SET transcript_tail = '{}' WHERE id = '"+string(tiedID)+"'")
	require.Len(t, loadModel(t, store).Sessions(), 2)
	requireTail(t, store, freeID, secondTail)
	_, err := store.TranscriptTail(context.Background(), tiedID)
	require.ErrorContains(t, err, store.path())
	require.ErrorContains(t, err, string(tiedID))
}

func TestTicketAndItsSessionArriveAndGoInOneUpdate(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	require.Len(t, loadModel(t, store).SessionsOfTicket(ticketID), 1)

	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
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

func TestDirectoryNameMayHoldCharactersOfAURI(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "a?mode=memory&b%41#c d")
	store := newStore(t, root)
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	require.Len(t, loadModel(t, newStore(t, root)).Sessions(), 2)
	require.FileExists(t, filepath.Join(root, "model.db"))
}

func TestStoreRejectsAnotherSchemaVersion(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		change string
		wanted string
	}{
		"newer":   {change: "PRAGMA user_version = 2", wanted: "Install a newer"},
		"missing": {change: "PRAGMA user_version = 0", wanted: "needs version 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := newStore(t, t.TempDir())
			require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
			executeRaw(t, store, testCase.change)

			_, err := store.Load(context.Background())
			require.ErrorIs(t, err, errSchemaVersion)
			require.ErrorContains(t, err, store.path())
			require.ErrorContains(t, err, testCase.wanted)
			require.ErrorIs(t, store.Update(context.Background(), changeNothing), errSchemaVersion)
		})
	}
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
			store := newStore(t, t.TempDir())
			require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
			executeRaw(t, store, change)
			_, err := store.Load(context.Background())
			require.ErrorContains(t, err, store.path())
			require.ErrorContains(t, store.Update(context.Background(), changeNothing), store.path())
		})
	}
}

func TestStoreRejectsAFileThatIsNoDatabase(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"text":  "this is a text file and no database",
		"empty": "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := newStore(t, t.TempDir())
			require.NoError(t, os.WriteFile(store.path(), []byte(content), 0o600))
			_, err := store.Load(context.Background())
			require.ErrorContains(t, err, store.path())
			require.ErrorContains(t, store.Update(context.Background(), changeNothing), store.path())
		})
	}
}

func TestStoreRejectsDataOfTheOldFormat(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"tickets", "sessions"} {
		t.Run(directory, func(t *testing.T) {
			t.Parallel()
			store := newStore(t, t.TempDir())
			require.NoError(t, os.Mkdir(filepath.Join(store.root, directory), 0o700))
			_, err := store.Load(context.Background())
			require.ErrorIs(t, err, errOldFormat)
			require.ErrorContains(t, err, "mm-import")
			require.ErrorIs(t, store.Update(context.Background(), changeNothing), errOldFormat)
			require.NoFileExists(t, store.path())
		})
	}
}

func TestFilesOfAMissingDatabaseAreAnError(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{"-wal", "-shm"} {
		t.Run(suffix, func(t *testing.T) {
			t.Parallel()
			store := newStore(t, t.TempDir())
			stale := store.path() + suffix
			require.NoError(t, os.WriteFile(stale, []byte("old"), 0o600))

			_, err := store.Load(context.Background())
			require.ErrorIs(t, err, errStaleFile)
			require.ErrorContains(t, err, stale)
			require.ErrorIs(t, store.Update(context.Background(), changeNothing), errStaleFile)
			require.ErrorIs(t, Create(context.Background(), store.root, newModel(t, nil, nil)), errStaleFile)
			require.NoFileExists(t, store.path())
			requireNoPrivateDirectory(t, store.root)
		})
	}
}

func TestCreateAcceptsTheFilesOfAnOpenDatabase(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	require.NoError(t, openRaw(t, store).PingContext(context.Background()))
	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		return m.MarkSeen(freeID, startTime.Add(time.Hour))
	}))
	require.FileExists(t, store.path()+"-wal")

	require.ErrorIs(t, Create(context.Background(), store.root, newModel(t, nil, nil)), fs.ErrExist)
	require.NoError(t, store.createEmpty(context.Background()))
	require.Len(t, loadModel(t, store).Sessions(), 2)
}

func TestConnectionChecksForeignKeys(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	_, err := openRaw(t, store).ExecContext(context.Background(), "DELETE FROM tickets")
	require.ErrorContains(t, err, "FOREIGN KEY")
	require.Len(t, loadModel(t, store).Tickets(), 1)
}

func TestConnectionCreatesNoFile(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.Error(t, openRaw(t, store).PingContext(context.Background()))
	require.NoFileExists(t, store.path())
}
