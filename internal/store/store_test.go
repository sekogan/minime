package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	ticketID       = model.TicketID("PROJ-1")
	linkedID       = model.SessionID("linked-session")
	freeID         = model.SessionID("free-session")
	pendingID      = model.SessionID("pending-session")
	linkedInstance = model.InstanceID("instance-1")
)

var (
	startTime = time.Date(2026, 12, 11, 9, 0, 0, 123000000, time.UTC)
	errChange = errors.New("change failed")
)

func newStore(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := Open(context.Background(), dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func openRaw(t *testing.T, store *Store) *sql.DB {
	t.Helper()
	db, err := openDatabase(store.path)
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

func requireNoPrivateDirectory(t *testing.T, dir string) {
	t.Helper()
	leftDirs, err := filepath.Glob(filepath.Join(dir, privateDirPattern))
	require.NoError(t, err)
	require.Empty(t, leftDirs)
}

// newSession returns a valid session. It is ready in the instance. Without
// an instance it is stopped.
func newSession(id model.SessionID, instanceID model.InstanceID) model.Session {
	session := model.Session{ID: id, WorkDir: "/work", State: model.StateReady, StateSince: startTime, LastSeenAt: startTime, InstanceID: instanceID}
	if instanceID == "" {
		session.State = model.StateStopped
	}
	return session
}

// newSharedStore holds one ticket and one instance with a linked foreground
// session and a free background session.
func newSharedStore(t *testing.T) *Store {
	t.Helper()
	store := newStore(t, t.TempDir())
	ctx := context.Background()
	linked := newSession(linkedID, linkedInstance)
	linked.TicketID = ticketID
	require.NoError(t, store.AddTicket(ctx, model.Ticket{ID: ticketID, Title: "fix it", Priority: model.PriorityMajor}))
	require.NoError(t, store.AddInstance(ctx, model.Instance{ID: linkedInstance}))
	require.NoError(t, store.AddSession(ctx, linked))
	require.NoError(t, store.AddSession(ctx, newSession(freeID, linkedInstance)))
	require.NoError(t, store.UpdateInstance(ctx, model.Instance{ID: linkedInstance, ForegroundSessionID: linkedID}))
	return store
}

// requireEveryFieldSet fails for a field that has the zero value in each of
// the values. Such a field would not be tested.
func requireEveryFieldSet[Value any](t *testing.T, values ...Value) {
	t.Helper()
	for _, field := range reflect.VisibleFields(reflect.TypeFor[Value]()) {
		isSet := slices.ContainsFunc(values, func(value Value) bool {
			return !reflect.ValueOf(value).FieldByIndex(field.Index).IsZero()
		})
		require.True(t, isSet, "%s.%s is not set. Set it in this test", field.Type, field.Name)
	}
}

func instanceWithSessions(ctx context.Context, store *Store, instanceID model.InstanceID) (model.Instance, []model.Session, error) {
	instance, err := store.InstanceByID(ctx, instanceID)
	if err != nil {
		return model.Instance{}, nil, err
	}
	sessions, err := store.LiveSessions(ctx)
	isOther := func(session model.Session) bool { return session.InstanceID != instanceID }
	return instance, slices.DeleteFunc(sessions, isOther), err
}

func TestStoreReadsBackEveryField(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ticket := model.Ticket{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: model.PriorityBlocker, CreatedAt: startTime.Add(-24 * time.Hour), UpdatedAt: startTime, ActivityAt: startTime.Add(time.Minute), ExpiredAt: startTime.Add(time.Hour), RemovedAt: startTime.Add(2 * time.Hour)}
	instance := model.Instance{ID: linkedInstance, LogOffset: 1 << 40, ForegroundSessionID: linkedID, IsPendingStart: true}
	live := model.Session{
		ID: linkedID, TicketID: ticketID, WorkDir: "/work/linked", Name: "a\x00name", PromptHead: "a prompt",
		State: model.StateAsking, StateSince: startTime,
		LastSeenAt: startTime.Add(-time.Hour), InstanceID: linkedInstance, Priority: model.PriorityMinor,
	}
	stopped := model.Session{ID: freeID, State: model.StateStopped, StateSince: startTime, HasStoppedDuringTurn: true, ExpiredAt: startTime.Add(time.Hour), RemovedAt: startTime.Add(2 * time.Hour)}
	pending := model.Session{ID: pendingID, WorkDir: "/work/pending", State: model.StatePending, StateSince: startTime, InitialPrompt: "do it", CreatorSessionID: "deleted-session", CreatedAt: startTime.Add(-time.Minute), StartFailedAt: startTime.Add(-time.Second), ParkedAt: startTime.Add(time.Second)}
	requireEveryFieldSet(t, ticket)
	requireEveryFieldSet(t, instance)
	requireEveryFieldSet(t, live, stopped, pending)

	added := newStore(t, t.TempDir())
	require.NoError(t, added.AddTicket(ctx, ticket))
	require.NoError(t, added.Update(ctx, func() error {
		return errors.Join(added.AddInstance(ctx, instance), added.AddSession(ctx, live), added.AddSession(ctx, stopped), added.AddSession(ctx, pending))
	}))

	updated := newStore(t, t.TempDir())
	require.NoError(t, updated.AddTicket(ctx, model.Ticket{ID: ticket.ID}))
	require.NoError(t, updated.UpdateTicket(ctx, ticket))
	require.NoError(t, updated.AddInstance(ctx, model.Instance{ID: instance.ID}))
	require.NoError(t, updated.AddSession(ctx, model.Session{ID: live.ID, State: model.StateStopped}))
	require.NoError(t, updated.UpdateSession(ctx, live))
	require.NoError(t, updated.AddSession(ctx, newSession(stopped.ID, instance.ID)))
	require.NoError(t, updated.UpdateSession(ctx, stopped))
	require.NoError(t, updated.AddSession(ctx, newSession(pending.ID, "")))
	require.NoError(t, updated.UpdateSession(ctx, pending))
	require.NoError(t, updated.UpdateInstance(ctx, instance))

	for name, store := range map[string]*Store{"added": added, "updated": updated} {
		readTicket, linked, err := store.TicketWithSessions(ctx, ticketID)
		require.NoError(t, err, name)
		require.Equal(t, ticket, readTicket, name)
		require.Equal(t, []model.Session{live}, linked, name)
		readTicket, err = store.TicketByID(ctx, ticketID)
		require.NoError(t, err, name)
		require.Equal(t, ticket, readTicket, name)
		instances, err := store.Instances(ctx)
		require.NoError(t, err, name)
		require.Equal(t, []model.Instance{instance}, instances, name)
		readInstance, err := store.InstanceByID(ctx, linkedInstance)
		require.NoError(t, err, name)
		require.Equal(t, instance, readInstance, name)
		foreground, err := store.ForegroundSession(ctx, linkedInstance)
		require.NoError(t, err, name)
		require.Equal(t, live, foreground, name)
		readStopped, err := store.SessionByID(ctx, stopped.ID)
		require.NoError(t, err, name)
		require.Equal(t, stopped, readStopped, name)
		readPending, err := store.SessionByID(ctx, pending.ID)
		require.NoError(t, err, name)
		require.Equal(t, pending, readPending, name)
		sessions, err := store.LiveSessions(ctx)
		require.NoError(t, err, name)
		require.Equal(t, []model.Session{live}, sessions, name)
		summaries, err := store.SessionSummaries(ctx)
		require.NoError(t, err, name)
		require.Equal(t, []model.SessionSummary{
			{Session: stopped},
			{Session: live, TicketPriority: model.PriorityBlocker, TicketCreatedAt: ticket.CreatedAt},
			{Session: pending},
		}, summaries, name)
		ticketSummaries, err := store.TicketSummaries(ctx)
		require.NoError(t, err, name)
		require.Equal(t, []model.TicketSummary{{Ticket: ticket, SessionCount: 1, LastActivity: startTime}}, ticketSummaries, name)
		uses, err := store.WorkDirs(ctx)
		require.NoError(t, err, name)
		require.Equal(t, []model.WorkDirUse{
			{WorkDir: "/work/linked", TicketID: ticketID, LastActivity: startTime},
			{WorkDir: "/work/pending", LastActivity: startTime},
		}, uses, name)
	}
}

func TestSummariesCountSessionsAndTakeTheLastActivity(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	later := newSession("later", "")
	later.TicketID, later.StateSince = ticketID, startTime.Add(time.Hour)
	require.NoError(t, store.AddSession(ctx, later))
	require.NoError(t, store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"}))
	summaries, err := store.TicketSummaries(ctx)
	require.NoError(t, err)
	require.Len(t, summaries, 2)
	require.Equal(t, 2, summaries[0].SessionCount)
	require.Equal(t, later.StateSince, summaries[0].LastActivity)
	require.Equal(t, model.TicketSummary{Ticket: model.Ticket{ID: "PROJ-2"}}, summaries[1])
	uses, err := store.WorkDirs(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.WorkDirUse{
		{WorkDir: "/work", LastActivity: startTime},
		{WorkDir: "/work", TicketID: ticketID, LastActivity: later.StateSince},
	}, uses)
}

func TestSummariesAndWorkDirectoriesLeaveOutTheRemovedSessions(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	require.NoError(t, store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"}))
	for id, linkedTicketID := range map[model.SessionID]model.TicketID{"mixed": ticketID, "only": "PROJ-2"} {
		session := newSession(id, "")
		session.TicketID, session.WorkDir, session.StateSince = linkedTicketID, "/work/removed", startTime.Add(time.Hour)
		require.NoError(t, session.Remove(startTime.Add(2*time.Hour)))
		require.NoError(t, store.AddSession(ctx, session))
	}
	summaries, err := store.TicketSummaries(ctx)
	require.NoError(t, err)
	require.Len(t, summaries, 2)
	require.Equal(t, 1, summaries[0].SessionCount)
	require.Equal(t, startTime, summaries[0].LastActivity)
	require.Equal(t, 1, summaries[0].RemovedSessionCount)
	require.Equal(t, model.TicketSummary{Ticket: model.Ticket{ID: "PROJ-2"}, RemovedSessionCount: 1}, summaries[1])
	uses, err := store.WorkDirs(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.WorkDirUse{
		{WorkDir: "/work", LastActivity: startTime},
		{WorkDir: "/work", TicketID: ticketID, LastActivity: startTime},
	}, uses)
}

func TestTimesAreKeptInMillisecondsAndUTC(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	ctx := context.Background()
	written := newSession(freeID, "")
	written.StateSince = time.Date(2026, 12, 11, 11, 0, 0, 123999999, time.FixedZone("", 2*60*60))
	written.LastSeenAt = time.Time{}
	require.NoError(t, store.AddSession(ctx, written))
	read, err := store.SessionByID(ctx, freeID)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 11, 9, 0, 0, 123000000, time.UTC), read.StateSince)
	require.True(t, read.LastSeenAt.IsZero())
}

func TestTicketWithoutACreationTimeKeepsTheStoredOne(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	ctx := context.Background()
	ticket := model.Ticket{ID: ticketID, Title: "old", CreatedAt: startTime}
	require.NoError(t, store.AddTicket(ctx, ticket))
	require.NoError(t, store.UpdateTicket(ctx, model.Ticket{ID: ticketID, Title: "new"}))
	ticket.Title = "new"
	read, err := store.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, ticket, read)
	ticket.CreatedAt = startTime.Add(-time.Hour)
	require.NoError(t, store.UpdateTicket(ctx, ticket))
	read, err = store.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, ticket, read)
}

func TestOlderTicketDataGivesOnlyAMissingCreationTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stored := model.Ticket{ID: ticketID, Title: "newer", UpdatedAt: startTime}
	for name, older := range map[string]model.Ticket{
		"older time": {ID: ticketID, Title: "older", CreatedAt: startTime, UpdatedAt: startTime.Add(-time.Millisecond)},
		"no time":    {ID: ticketID, Title: "older", CreatedAt: startTime},
	} {
		store := newStore(t, t.TempDir())
		require.NoError(t, store.AddTicket(ctx, stored), name)
		require.NoError(t, store.UpdateTicket(ctx, older), name)
		require.NoError(t, store.Update(ctx, func() error { return store.UpdateTicket(ctx, older) }), name)
		read, err := store.TicketByID(ctx, ticketID)
		require.NoError(t, err, name)
		want := stored
		want.CreatedAt = older.CreatedAt
		require.Equal(t, want, read, name)
	}
}

func TestTimesOfATicketAreStoredEvenWithOlderTrackerData(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stored := model.Ticket{ID: ticketID, Title: "stored", UpdatedAt: startTime, ActivityAt: startTime, ExpiredAt: startTime.Add(time.Hour), RemovedAt: startTime}
	for name, test := range map[string]struct {
		updatedAt     time.Time
		wantTitle     string
		wantUpdatedAt time.Time
	}{
		"newer": {startTime.Add(time.Minute), "next", startTime.Add(time.Minute)},
		"older": {startTime.Add(-time.Minute), "stored", startTime},
	} {
		store := newStore(t, t.TempDir())
		require.NoError(t, store.AddTicket(ctx, stored), name)
		next := model.Ticket{ID: ticketID, Title: "next", UpdatedAt: test.updatedAt, ActivityAt: startTime.Add(2 * time.Hour)}
		require.NoError(t, store.UpdateTicket(ctx, next), name)
		read, err := store.TicketByID(ctx, ticketID)
		require.NoError(t, err, name)
		require.Equal(t, model.Ticket{ID: ticketID, Title: test.wantTitle, UpdatedAt: test.wantUpdatedAt, ActivityAt: next.ActivityAt}, read, name)
	}
}

func TestTicketDataFinerThanTheStoredTimeAppliesAgain(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	ctx := context.Background()
	ticket := model.Ticket{ID: ticketID, Title: "first", UpdatedAt: startTime.Add(999 * time.Microsecond)}
	require.NoError(t, store.AddTicket(ctx, ticket))
	stored, err := store.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, startTime, stored.UpdatedAt)

	ticket.Title = "second"
	require.NoError(t, store.UpdateTicket(ctx, ticket))
	stored.Title = "third"
	require.Equal(t, "third", ticket.Update(stored).Title)
	require.NoError(t, store.UpdateTicket(ctx, stored))
	read, err := store.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, stored, read)
}

func TestConcurrentTicketUpdatesKeepTheNewestData(t *testing.T) {
	t.Parallel()
	const users, updatesPerUser = 4, 25
	store := newSharedStore(t)
	ctx := context.Background()
	var group sync.WaitGroup
	errs := make(chan error, users*updatesPerUser)
	for user := range users {
		clone, err := store.Clone(ctx)
		require.NoError(t, err)
		group.Go(func() {
			defer func() { _ = clone.Close() }()
			for i := range updatesPerUser {
				age := time.Duration((i*users+user)*37%(users*updatesPerUser)) * time.Second
				errs <- clone.UpdateTicket(ctx, model.Ticket{ID: ticketID, Title: age.String(), UpdatedAt: startTime.Add(-age)})
			}
		})
	}
	group.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	read, err := store.TicketByID(ctx, ticketID)
	require.NoError(t, err)
	require.Equal(t, model.Ticket{ID: ticketID, Title: "0s", UpdatedAt: startTime}, read)
}

func TestDatabaseSortsPrioritiesAsTheModelDoes(t *testing.T) {
	t.Parallel()
	previous := priorityNumbers[model.NoPriority]
	require.Zero(t, previous)
	for _, priority := range model.Priorities {
		number, err := encodePriority(priority)
		require.NoError(t, err)
		require.Greater(t, number, previous, "priority %q", priority)
		previous = number
	}
	require.Len(t, priorityNumbers, len(model.Priorities)+1)
}

func requireTail(t *testing.T, store *Store, id model.SessionID, wanted []model.TranscriptMessage) {
	t.Helper()
	tail, err := store.TranscriptTail(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, wanted, tail)
}

func TestTailChangesOnlyWithItsOwnWriteAndGoesWithItsSession(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	tail := []model.TranscriptMessage{
		{Role: model.MessageRoleUser, Text: "fix it\nnow"},
		{Role: model.MessageRoleAssistant, Text: "\x1b[31mDone.\x1b[0m \u0451 \x00"},
	}
	requireTail(t, store, freeID, nil)
	require.NoError(t, store.UpdateTranscriptTail(ctx, freeID, tail))
	requireTail(t, store, freeID, tail)
	requireTail(t, store, linkedID, nil)
	changed := newSession(freeID, "")
	changed.TicketID = ticketID
	require.NoError(t, store.UpdateSession(ctx, changed))
	require.NoError(t, store.UpdateTicket(ctx, model.Ticket{ID: ticketID, Title: "new title"}))
	requireTail(t, store, freeID, tail)
	require.NoError(t, store.UpdateTranscriptTail(ctx, freeID, nil))
	requireTail(t, store, freeID, nil)

	require.NoError(t, store.UpdateTranscriptTail(ctx, freeID, tail))
	require.NoError(t, store.DeleteSession(ctx, freeID))
	require.NoError(t, store.AddSession(ctx, newSession(freeID, "")))
	requireTail(t, store, freeID, nil)
}

func TestBadTranscriptTailFailsOnlyItsOwnRead(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	executeRaw(t, store, "UPDATE sessions SET transcript_tail = '{}' WHERE id = 'linked-session'")
	_, err := store.SessionByID(ctx, linkedID)
	require.NoError(t, err)
	requireTail(t, store, freeID, nil)
	_, err = store.TranscriptTail(ctx, linkedID)
	require.ErrorContains(t, err, store.path)
	require.ErrorContains(t, err, string(linkedID))
}

func TestBrokenReferenceIsAnErrorAndWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	unknownTicket := newSession("x", linkedInstance)
	unknownTicket.TicketID = "PROJ-9"
	leaving := newSession(linkedID, "")
	for name, test := range map[string]struct {
		write func(*Store) error
		want  error
	}{
		"foreground is not stored": {func(s *Store) error {
			return s.UpdateInstance(ctx, model.Instance{ID: linkedInstance, ForegroundSessionID: "x"})
		}, errBrokenReference},
		"foreground is in another instance": {func(s *Store) error {
			return s.AddInstance(ctx, model.Instance{ID: "x", ForegroundSessionID: linkedID})
		}, errBrokenReference},
		"remove an instance with sessions": {func(s *Store) error { return s.RemoveInstance(ctx, linkedInstance) }, model.ErrInUse},
		"session of an unknown ticket":     {func(s *Store) error { return s.AddSession(ctx, unknownTicket) }, errBrokenReference},
		"session of an unknown instance":   {func(s *Store) error { return s.AddSession(ctx, newSession("x", "x")) }, errBrokenReference},
		"foreground session leaves":        {func(s *Store) error { return s.UpdateSession(ctx, leaving) }, errBrokenReference},
		"delete a foreground session":      {func(s *Store) error { return s.DeleteSession(ctx, linkedID) }, model.ErrInUse},
		"delete a ticket with a session":   {func(s *Store) error { return s.DeleteTicket(ctx, ticketID) }, model.ErrInUse},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := newSharedStore(t)
			require.ErrorIs(t, store.Update(ctx, func() error { return test.write(store) }), errBrokenReference)
			require.ErrorIs(t, test.write(store), test.want, "a write outside Update is checked at once")
			instance, sessions, err := instanceWithSessions(ctx, store, linkedInstance)
			require.NoError(t, err)
			require.Equal(t, model.Instance{ID: linkedInstance, ForegroundSessionID: linkedID}, instance)
			require.Len(t, sessions, 2)
			_, err = store.TicketByID(ctx, ticketID)
			require.NoError(t, err)
			require.NoError(t, store.Update(ctx, func() error { return nil }))
		})
	}
}

func TestAddOfAStoredIDKeepsTheStoredSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, instanceID := range map[string]model.InstanceID{"same instance": linkedInstance, "new instance": "i-new"} {
		store := newSharedStore(t)
		before, err := store.SessionByID(ctx, linkedID)
		require.NoError(t, err, name)
		err = store.Update(ctx, func() error {
			if instanceID != linkedInstance {
				require.NoError(t, store.AddInstance(ctx, model.Instance{ID: instanceID, ForegroundSessionID: linkedID}))
			}
			return store.AddSession(ctx, newSession(linkedID, instanceID))
		})
		require.ErrorIs(t, err, model.ErrAlreadyExists, name)
		after, err := store.SessionByID(ctx, linkedID)
		require.NoError(t, err, name)
		require.Equal(t, before, after, name)
	}
}

func TestEachBrokenRuleHasItsError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, test := range map[string]struct {
		write func(*Store) error
		want  error
	}{
		"add a stored ticket":           {func(s *Store) error { return s.AddTicket(ctx, model.Ticket{ID: ticketID}) }, model.ErrAlreadyExists},
		"add a stored instance":         {func(s *Store) error { return s.AddInstance(ctx, model.Instance{ID: linkedInstance}) }, model.ErrAlreadyExists},
		"add a stored session":          {func(s *Store) error { return s.AddSession(ctx, newSession(linkedID, linkedInstance)) }, model.ErrAlreadyExists},
		"add a stored session, stopped": {func(s *Store) error { return s.AddSession(ctx, newSession(linkedID, "")) }, model.ErrAlreadyExists},
		"update an unknown ticket":      {func(s *Store) error { return s.UpdateTicket(ctx, model.Ticket{ID: "PROJ-9"}) }, model.ErrNotFound},
		"delete an unknown ticket":      {func(s *Store) error { return s.DeleteTicket(ctx, "PROJ-9") }, model.ErrNotFound},
		"invalid ticket":                {func(s *Store) error { return s.UpdateTicket(ctx, model.Ticket{ID: ticketID, Kind: "x"}) }, model.ErrUnknownTicketKind},
		"add an instance without an ID": {func(s *Store) error { return s.AddInstance(ctx, model.Instance{}) }, model.ErrMissingInput},
		"update an unknown instance":    {func(s *Store) error { return s.UpdateInstance(ctx, model.Instance{ID: "x"}) }, model.ErrNotFound},
		"remove an unknown instance":    {func(s *Store) error { return s.RemoveInstance(ctx, "x") }, model.ErrNotFound},
		"invalid instance":              {func(s *Store) error { return s.UpdateInstance(ctx, model.Instance{}) }, model.ErrMissingInput},
		"update an unknown session":     {func(s *Store) error { return s.UpdateSession(ctx, newSession("x", linkedInstance)) }, model.ErrNotFound},
		"delete an unknown session":     {func(s *Store) error { return s.DeleteSession(ctx, "x") }, model.ErrNotFound},
		"tail of an unknown session":    {func(s *Store) error { return s.UpdateTranscriptTail(ctx, "x", nil) }, model.ErrNotFound},
		"invalid session":               {func(s *Store) error { return s.UpdateSession(ctx, model.Session{ID: linkedID}) }, model.ErrInvalidSession},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := newSharedStore(t)
			require.ErrorIs(t, test.write(store), test.want)
			require.NoError(t, store.Update(ctx, func() error {
				require.ErrorIs(t, test.write(store), test.want)
				return store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"})
			}))
			summaries, err := store.TicketSummaries(ctx)
			require.NoError(t, err)
			require.Len(t, summaries, 2, "a failed write does not end the Update")
			instance, sessions, err := instanceWithSessions(ctx, store, linkedInstance)
			require.NoError(t, err)
			require.Equal(t, model.Instance{ID: linkedInstance, ForegroundSessionID: linkedID}, instance)
			require.Len(t, sessions, 2)
		})
	}
}

func TestInstanceStaysWithoutASession(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	want := model.Instance{ID: linkedInstance, LogOffset: 7}
	require.NoError(t, store.UpdateInstance(ctx, want))
	require.NoError(t, store.DeleteSession(ctx, linkedID))
	require.NoError(t, store.UpdateSession(ctx, newSession(freeID, "")))
	instance, sessions, err := instanceWithSessions(ctx, store, linkedInstance)
	require.NoError(t, err)
	require.Equal(t, want, instance)
	require.Empty(t, sessions)
	require.NoError(t, store.RemoveInstance(ctx, linkedInstance))
}

func TestLookupOfAnUnknownIDIsNotFound(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	ctx := context.Background()
	require.NoError(t, store.AddInstance(ctx, model.Instance{ID: linkedInstance}))
	for name, read := range map[string]func() error{
		"session":       func() error { _, err := store.SessionByID(ctx, "x"); return err },
		"instance":      func() error { _, err := store.InstanceByID(ctx, "x"); return err },
		"foreground":    func() error { _, err := store.ForegroundSession(ctx, "x"); return err },
		"no foreground": func() error { _, err := store.ForegroundSession(ctx, linkedInstance); return err },
		"ticket":        func() error { _, err := store.TicketByID(ctx, "x"); return err },
		"ticket's":      func() error { _, _, err := store.TicketWithSessions(ctx, "x"); return err },
		"tail":          func() error { _, err := store.TranscriptTail(ctx, "x"); return err },
	} {
		require.ErrorIs(t, read(), model.ErrNotFound, name)
	}
}

func TestErrorOrPanicInsideUpdateWritesNothing(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	err := store.Update(ctx, func() error {
		require.NoError(t, store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"}))
		return errChange
	})
	require.ErrorIs(t, err, errChange)
	require.Panics(t, func() {
		_ = store.Update(ctx, func() error {
			require.NoError(t, store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"}))
			panic("stop")
		})
	})
	_, err = store.TicketByID(ctx, "PROJ-2")
	require.ErrorIs(t, err, model.ErrNotFound)
	require.NoError(t, store.Update(ctx, func() error { return store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"}) }))
}

func TestUpdateInsideUpdateIsAnErrorAndKeepsTheOuterOneUsable(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	require.NoError(t, store.Update(ctx, func() error {
		require.ErrorIs(t, store.Update(ctx, func() error { return nil }), errNestedUpdate)
		return store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"})
	}))
	_, err := store.TicketByID(ctx, "PROJ-2")
	require.NoError(t, err)
}

func TestCloneReadsTheLastCommitAndWaitsForTheUpdate(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	clone, err := store.Clone(ctx)
	require.NoError(t, err)
	defer func() { _ = clone.Close() }()
	written := make(chan error, 1)
	require.NoError(t, store.Update(ctx, func() error {
		require.NoError(t, store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"}))
		_, err := clone.TicketByID(ctx, "PROJ-2")
		require.ErrorIs(t, err, model.ErrNotFound)
		go func() { written <- clone.UpdateTicket(ctx, model.Ticket{ID: "PROJ-2", Title: "from the clone"}) }()
		select {
		case err := <-written:
			require.NoError(t, err)
			require.Fail(t, "the clone did not wait")
		case <-time.After(50 * time.Millisecond):
		}
		return nil
	}))
	require.NoError(t, <-written)
	ticket, err := store.TicketByID(ctx, "PROJ-2")
	require.NoError(t, err)
	require.Equal(t, "from the clone", ticket.Title)
}

func TestContextThatEndsInsideTheChangeKeepsTheCommit(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, store.Update(ctx, func() error {
		defer cancel()
		return store.AddTicket(ctx, model.Ticket{ID: ticketID})
	}))
	require.ErrorIs(t, store.Update(ctx, func() error { return nil }), context.Canceled)
	_, err := store.TicketByID(context.Background(), ticketID)
	require.NoError(t, err)
}

func TestClosedStoreReportsIt(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Close())
	_, err := store.TicketByID(context.Background(), ticketID)
	require.ErrorIs(t, err, errClosed)
}

func TestBadRowIsAnErrorOnlyForItsOwnRead(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]string{
		"stopped but in an instance": "UPDATE sessions SET state = 'stopped' WHERE id = 'free-session'",
		"unknown state":              "UPDATE sessions SET state = 'sleeping' WHERE id = 'free-session'",
		"unknown priority":           "UPDATE sessions SET priority = 15 WHERE id = 'free-session'",
		"live after a stop in turn":  "UPDATE sessions SET has_stopped_during_turn = 1 WHERE id = 'free-session'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := newSharedStore(t)
			ctx := context.Background()
			executeRaw(t, store, query)
			_, err := store.SessionByID(ctx, freeID)
			require.ErrorContains(t, err, string(freeID))
			require.ErrorContains(t, err, store.path)
			_, err = store.SessionByID(ctx, linkedID)
			require.NoError(t, err)
		})
	}
	store := newSharedStore(t)
	executeRaw(t, store, "UPDATE tickets SET kind = 'chore'")
	_, err := store.TicketByID(context.Background(), ticketID)
	require.ErrorIs(t, err, model.ErrUnknownTicketKind)
}

func TestStoresOfOneDirectoryDoNotLoseAChange(t *testing.T) {
	t.Parallel()
	const users, updatesPerUser = 4, 25
	store := newSharedStore(t)
	ctx := context.Background()
	var group sync.WaitGroup
	errs := make(chan error, users*updatesPerUser)
	for range users {
		clone, err := store.Clone(ctx)
		require.NoError(t, err)
		group.Go(func() {
			defer func() { _ = clone.Close() }()
			for range updatesPerUser {
				errs <- clone.Update(ctx, func() error {
					instance, _, err := instanceWithSessions(ctx, clone, linkedInstance)
					if err != nil {
						return err
					}
					err = instance.AdvanceLog(instance.LogOffset + 1)
					if err != nil {
						return err
					}
					return clone.UpdateInstance(ctx, instance)
				})
			}
		})
	}
	group.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	instance, _, err := instanceWithSessions(ctx, store, linkedInstance)
	require.NoError(t, err)
	require.Equal(t, model.LogOffset(users*updatesPerUser), instance.LogOffset)
}

func TestContextThatEndsDuringTheWaitRunsNoChange(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	waiting, err := store.Clone(context.Background())
	require.NoError(t, err)
	defer func() { _ = waiting.Close() }()
	require.NoError(t, store.Update(context.Background(), func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		err := waiting.Update(ctx, func() error {
			require.Fail(t, "the change ran without the lock")
			return nil
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		return nil
	}))
	require.NoError(t, waiting.Update(context.Background(), func() error { return nil }))
}

func TestStoreStaysUsableAfterAContextThatEndsAtAnyMoment(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	for i := range 200 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i)*2*time.Microsecond)
		_, _ = store.SessionByID(ctx, linkedID)
		_ = store.UpdateTicket(ctx, model.Ticket{ID: ticketID, Title: "single"})
		_ = store.Update(ctx, func() error { return store.UpdateTicket(ctx, model.Ticket{ID: ticketID, Title: "inside"}) })
		cancel()
		require.NoError(t, store.Update(context.Background(), func() error { return nil }), "round %d", i)
	}
}

func TestWritesOfAnUpdateCanStandInAnyOrder(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	ctx := context.Background()
	stopped := newSession(linkedID, "")
	stopped.TicketID = "PROJ-2"
	const newInstance = model.InstanceID("i-new")
	require.NoError(t, store.Update(ctx, func() error {
		return errors.Join(
			store.RemoveInstance(ctx, linkedInstance),
			store.DeleteTicket(ctx, ticketID),
			store.UpdateSession(ctx, stopped),
			store.AddInstance(ctx, model.Instance{ID: newInstance, ForegroundSessionID: freeID}),
			store.UpdateSession(ctx, newSession(freeID, newInstance)),
			store.AddTicket(ctx, model.Ticket{ID: "PROJ-2"}),
		)
	}))
	read, err := store.SessionByID(ctx, linkedID)
	require.NoError(t, err)
	require.Equal(t, stopped, read)
	require.ErrorIs(t, store.DeleteTicket(ctx, "PROJ-2"), model.ErrInUse, "the next write is checked at once")
	require.NoError(t, store.UpdateSession(ctx, newSession(linkedID, "")))
	require.NoError(t, store.DeleteTicket(ctx, "PROJ-2"))
}

func TestOpenCreatesAPrivateDirectoryAndDatabase(t *testing.T) {
	t.Parallel()
	_, err := Open(context.Background(), "")
	require.ErrorIs(t, err, errMissingDir)
	dir := filepath.Join(t.TempDir(), "a?mode=memory&b%41#c d")
	store := newStore(t, dir)
	directory, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o700), directory.Mode().Perm())
	database, err := os.Stat(filepath.Join(dir, "model.db"))
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o600), database.Mode().Perm())
	var mode string
	require.NoError(t, openRaw(t, store).QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode))
	require.Equal(t, "wal", mode)
	requireNoPrivateDirectory(t, dir)
}

func TestCreateKeepsAnExistingDatabase(t *testing.T) {
	t.Parallel()
	store := newSharedStore(t)
	require.FileExists(t, store.path+"-wal")
	require.ErrorIs(t, create(context.Background(), filepath.Dir(store.path)), fs.ErrExist)
	_, err := store.SessionByID(context.Background(), linkedID)
	require.NoError(t, err)
	requireNoPrivateDirectory(t, filepath.Dir(store.path))
}

func TestCloneOfAMissingDatabaseIsAnErrorAndCreatesNoFile(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	require.NoError(t, store.Close())
	require.NoError(t, os.Remove(store.path))
	_, err := store.Clone(context.Background())
	require.ErrorContains(t, err, store.path)
	require.NoFileExists(t, store.path)
}

func TestOpenRejectsAnotherSchemaVersion(t *testing.T) {
	t.Parallel()
	for change, wanted := range map[string]string{
		"PRAGMA user_version = 13": "Install a newer",
		"PRAGMA user_version = 11": "Run \"mm store upgrade\"",
		"PRAGMA user_version = 10": "Run \"mm store upgrade\"",
		"PRAGMA user_version = 9":  "version 9: this \"mm\" needs version 12",
		"PRAGMA user_version = 0":  "needs version 12",
	} {
		dir := t.TempDir()
		executeRaw(t, newStore(t, dir), change)
		_, err := Open(context.Background(), dir)
		require.ErrorIs(t, err, errSchemaVersion)
		require.ErrorContains(t, err, dir)
		require.ErrorContains(t, err, wanted)
	}
}

func TestOpenRejectsAFileThatIsNoDatabase(t *testing.T) {
	t.Parallel()
	for _, content := range []string{"this is a text file and no database", ""} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, databaseFileName), []byte(content), 0o600))
		_, err := Open(context.Background(), dir)
		require.ErrorContains(t, err, dir, "%q", content)
	}
}

func TestFilesOfAMissingDatabaseAreAnError(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{"-wal", "-shm"} {
		dir := t.TempDir()
		stalePath := filepath.Join(dir, databaseFileName) + suffix
		require.NoError(t, os.WriteFile(stalePath, []byte("old"), 0o600))
		_, err := Open(context.Background(), dir)
		require.ErrorIs(t, err, errStaleFile)
		require.ErrorContains(t, err, stalePath)
		require.NoFileExists(t, filepath.Join(dir, databaseFileName))
		requireNoPrivateDirectory(t, dir)
	}
}

func TestWriteAfterAnUpgradeByANewerProgramChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	store := newStore(t, dir)
	require.NoError(t, addTicket(store, "PROJ-1"))
	executeRaw(t, store, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion+1))

	err := store.Update(ctx, func() error {
		require.FailNow(t, "the change runs")
		return nil
	})
	require.ErrorIs(t, err, errSchemaVersion)
	require.ErrorIs(t, store.DeleteTicket(ctx, "PROJ-1"), errSchemaVersion, "a write outside Update")
	_, err = store.TicketByID(ctx, "PROJ-1")
	require.NoError(t, err)
}

func TestStoreKnowsWhenItsFileIsReplaced(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := newStore(t, dir)
	requireReplaced := func(want bool) {
		isReplaced, err := store.IsReplaced()
		require.NoError(t, err)
		require.Equal(t, want, isReplaced)
	}
	requireReplaced(false)
	path := filepath.Join(dir, databaseFileName)
	require.NoError(t, os.Rename(path, path+".old"))
	requireReplaced(true)
	require.NoError(t, os.WriteFile(path, nil, databasePerm))
	requireReplaced(true)
}

func TestVersionChangesOnlyAfterACommitOfAnotherStore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, other := newStore(t, dir), newStore(t, dir)
	ctx := context.Background()
	last, err := store.Version(ctx)
	require.NoError(t, err)
	requireChange := func(want bool, what string) {
		t.Helper()
		version, err := store.Version(ctx)
		require.NoError(t, err)
		require.Equal(t, want, version != last, what)
		last = version
	}
	requireChange(false, "nothing")
	require.NoError(t, addTicket(store, "PROJ-1"))
	requireChange(false, "own commit")
	require.NoError(t, other.Update(ctx, func() error { return nil }))
	requireChange(false, "commit without a write")
	require.ErrorIs(t, other.Update(ctx, func() error { return errors.Join(addTicket(other, "PROJ-2"), errChange) }), errChange)
	requireChange(false, "change that was undone")
	require.NoError(t, other.Update(ctx, func() error {
		require.NoError(t, addTicket(other, "PROJ-2"))
		requireChange(false, "change that is not committed")
		return nil
	}))
	requireChange(true, "commit")
	require.NoError(t, addTicket(other, "PROJ-3"))
	requireChange(true, "second commit")
}

func TestStoreKeepsTheStateOfTheLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	store := newStore(t, dir)
	bucket := model.StartBucket{FullAt: startTime, PerHour: 2}
	failures := model.StartFailures{Count: 2, LastSessionID: "gone", RetryAt: startTime.Add(2 * time.Hour)}
	requireEveryFieldSet(t, bucket)
	requireEveryFieldSet(t, failures)
	requireStored := func(wantBucket model.StartBucket, wantFailures model.StartFailures) {
		t.Helper()
		reader := newStore(t, dir)
		storedBucket, err := reader.StartBucket(ctx)
		require.NoError(t, err)
		require.Equal(t, wantBucket, storedBucket)
		storedFailures, err := reader.StartFailures(ctx)
		require.NoError(t, err)
		require.Equal(t, wantFailures, storedFailures)
	}
	requireStored(model.StartBucket{}, model.StartFailures{})
	require.NoError(t, store.UpdateStartBucket(ctx, bucket))
	requireStored(bucket, model.StartFailures{})
	require.NoError(t, store.UpdateStartFailures(ctx, failures))
	requireStored(bucket, failures)
	require.ErrorIs(t, store.Update(ctx, func() error {
		require.NoError(t, store.UpdateStartBucket(ctx, model.StartBucket{}))
		require.NoError(t, store.UpdateStartFailures(ctx, model.StartFailures{}))
		return errChange
	}), errChange)
	requireStored(bucket, failures)
	require.NoError(t, store.UpdateStartBucket(ctx, model.StartBucket{}))
	require.NoError(t, store.UpdateStartFailures(ctx, model.StartFailures{}))
	requireStored(model.StartBucket{}, model.StartFailures{})
}

func TestStoreRejectsAnInvalidStartBucket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newStore(t, t.TempDir())
	require.ErrorIs(t, store.UpdateStartBucket(ctx, model.StartBucket{FullAt: startTime}), model.ErrInvalidStartBucket)
	executeRaw(t, store, "UPDATE limits SET starts_full_at = 1")
	_, err := store.StartBucket(ctx)
	require.ErrorIs(t, err, model.ErrInvalidStartBucket)
}

func TestBadStartFailuresAreAnError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newStore(t, t.TempDir())
	require.ErrorIs(t, store.UpdateStartFailures(ctx, model.StartFailures{Count: 1}), model.ErrInvalidStartFailures)
	executeRaw(t, store, "UPDATE limits SET start_failure_count = 1")
	_, err := store.StartFailures(ctx)
	require.ErrorIs(t, err, model.ErrInvalidStartFailures)
}

func TestPendingByCreatorCountsOnlyTheWaitingSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newSharedStore(t)
	require.NoError(t, store.AddSession(ctx, newSession("stopped", "")))
	counts, err := store.PendingByCreator(ctx)
	require.NoError(t, err)
	require.Empty(t, counts)
	for id, creatorID := range map[model.SessionID]model.SessionID{"a": linkedID, "b": linkedID, "c": ""} {
		session, err := model.NewPendingSession(id, "/work", ticketID, "", "do it", creatorID, startTime)
		require.NoError(t, err)
		require.NoError(t, store.AddSession(ctx, session))
	}
	removed, err := model.NewPendingSession("removed", "/work", ticketID, "", "do it", linkedID, startTime)
	require.NoError(t, err)
	require.NoError(t, removed.Remove(startTime))
	require.NoError(t, store.AddSession(ctx, removed))
	counts, err = store.PendingByCreator(ctx)
	require.NoError(t, err)
	require.Equal(t, map[model.SessionID]int{linkedID: 2, "": 1}, counts)
}
