package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTrackerDataDoesNotChangeTheActivityOrTheRemovalOfATicket(t *testing.T) {
	t.Parallel()
	stored := Ticket{ID: ticketA, Title: "old", UpdatedAt: at(5), ActivityAt: at(1), ExpiredAt: at(2), RemovedAt: at(3)}
	for name, next := range map[string]Ticket{
		"newer data":          {ID: ticketA, Title: "new", UpdatedAt: at(6)},
		"older data":          {ID: ticketA, Title: "new", UpdatedAt: at(4)},
		"data with the times": {ID: ticketA, Title: "new", UpdatedAt: at(6), ActivityAt: at(7), ExpiredAt: at(8)},
	} {
		updated := stored.Update(next)
		require.Equal(t, at(1), updated.ActivityAt, name)
		require.Equal(t, at(2), updated.ExpiredAt, name)
		require.Equal(t, at(3), updated.RemovedAt, name)
	}
}

func TestTicketKeepsTheLatestActivityOfTheSessionsThatLeaveIt(t *testing.T) {
	t.Parallel()
	ticket := Ticket{ID: ticketA, Title: "fix it", ActivityAt: at(5)}
	for _, step := range []struct{ stateSince, want int }{{4, 5}, {7, 7}, {6, 7}} {
		ticket.ExpiredAt = at(8)
		session := newSession(sessionA, "")
		session.StateSince = at(step.stateSince)
		ticket.ReleaseSession(session)
		require.Equal(t, Ticket{ID: ticketA, Title: "fix it", ActivityAt: at(step.want)}, ticket)
	}
}

func TestSyncGivesTheActivityTimeOfANewTicket(t *testing.T) {
	t.Parallel()
	event := TicketSyncedEvent{EventHeader: header(sessionA, 1), Ticket: Ticket{ID: ticketA, Title: "fix it", Type: "Bug", Kind: TicketKindBug, CreatedAt: at(0), UpdatedAt: at(1)}}
	m := newModelWithLiveSession(t, NoTicket)
	changes, err := ApplyEvent(m.instances[instanceA], m.sessionsByInstance(instanceA), event, m.sessionByID, m.instanceByID, m.ticketByID, at(3))
	require.NoError(t, err)
	require.Equal(t, at(3), changes.Ticket.ActivityAt)
}

func TestParkAndResumeEndTheGracePeriod(t *testing.T) {
	t.Parallel()
	stopped := newSession(sessionA, "")
	stopped.ExpiredAt = at(1)
	require.NoError(t, stopped.Validate())

	parked := stopped
	parked.Park(at(2))
	parked.Unpark()
	require.Zero(t, parked.ExpiredAt)

	resumed := stopped
	_, err := resumed.Resume(instanceA, at(2))
	require.NoError(t, err)
	require.Zero(t, resumed.ExpiredAt)
}

func TestOnlyAStoppedOrRemovedSessionThatIsNotParkedHasAGracePeriod(t *testing.T) {
	t.Parallel()
	parked := newSession(sessionA, "")
	parked.ParkedAt = at(1)
	for _, session := range []Session{newSession(sessionA, instanceA), newPendingSession(t, NoTicket), parked} {
		require.NoError(t, session.Validate())
		session.ExpiredAt = at(2)
		require.ErrorIs(t, session.Validate(), ErrInvalidSession, session.State)
	}
	removed := newPendingSession(t, NoTicket)
	require.NoError(t, removed.Remove(at(1)))
	removed.ExpiredAt = at(2)
	require.NoError(t, removed.Validate())
}

func TestStateFromTheLogEndsTheGracePeriod(t *testing.T) {
	t.Parallel()
	stopped := newSession(sessionB, "")
	stopped.ExpiredAt = at(1)
	m, err := newMemory(nil, []Instance{{ID: instanceA, ForegroundSessionID: sessionA}}, []Session{newSession(sessionA, instanceA), stopped})
	require.NoError(t, err)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), Source: StartSourceResume})
	require.Equal(t, time.Time{}, requireSession(t, m, sessionB).ExpiredAt)
}

const testPeriod = 30 * 24 * time.Hour

func TestOnlyAStoppedOrRemovedSessionOlderThanThePeriodGetsAGracePeriod(t *testing.T) {
	t.Parallel()
	now := at(0).Add(testPeriod)
	parked := newSession(sessionA, "")
	parked.Park(at(1))
	removedPending, removedStopped := newPendingSession(t, NoTicket), newSession(sessionA, "")
	require.NoError(t, removedPending.Remove(at(2)))
	require.NoError(t, removedStopped.Remove(at(2)))
	older := now.Add(time.Hour)
	for name, test := range map[string]struct {
		session Session
		now     time.Time
		want    time.Time
	}{
		"older":                  {newSession(sessionA, ""), now.Add(time.Millisecond), now.Add(time.Millisecond)},
		"as old as the period":   {newSession(sessionA, ""), now, time.Time{}},
		"state begins after now": {newSession(sessionA, ""), at(0).Add(-time.Hour), time.Time{}},
		"parked":                 {parked, now.Add(time.Hour), time.Time{}},
		"live":                   {newSession(sessionA, instanceA), now.Add(time.Hour), time.Time{}},
		"pending":                {newPendingSession(t, NoTicket), now.Add(time.Hour), time.Time{}},
		"removed pending":        {removedPending, older, older},
		"removed stopped":        {removedStopped, older, older},
		"young removed pending":  {removedPending, now, time.Time{}},
	} {
		session := test.session
		wantAction := RetentionActionNone
		if !test.want.IsZero() {
			wantAction = RetentionActionUpdate
		}
		require.Equal(t, wantAction, session.CheckRetention(testPeriod, test.now), name)
		require.Equal(t, test.want, session.ExpiredAt, name)
		session.ExpiredAt = test.session.ExpiredAt
		require.Equal(t, test.session, session, "%s: nothing else changes", name)
	}
}

func TestOnlyATicketWithoutSessionsGetsAGracePeriod(t *testing.T) {
	t.Parallel()
	now := at(0).Add(testPeriod)
	for name, test := range map[string]struct {
		activityAt   time.Time
		sessionCount int
		now          time.Time
		want         time.Time
	}{
		"older":                 {at(0), 0, now.Add(time.Millisecond), now.Add(time.Millisecond)},
		"as old as the period":  {at(0), 0, now, time.Time{}},
		"with a session":        {at(0), 1, now.Add(time.Hour), time.Time{}},
		"unknown activity time": {time.Time{}, 0, now.Add(time.Hour), time.Time{}},
	} {
		ticket := Ticket{ID: ticketA, ActivityAt: test.activityAt}
		wantAction := RetentionActionNone
		if !test.want.IsZero() {
			wantAction = RetentionActionUpdate
		}
		require.Equal(t, wantAction, ticket.CheckRetention(test.sessionCount, testPeriod, test.now), name)
		require.Equal(t, Ticket{ID: ticketA, ActivityAt: test.activityAt, ExpiredAt: test.want}, ticket, name)
	}
}

func TestGracePeriodTakes24HoursAndNeedsAnOldObject(t *testing.T) {
	t.Parallel()
	now := at(0).Add(2 * testPeriod)
	for name, test := range map[string]struct {
		expiredAt  time.Time
		isOld      bool
		want       time.Time
		wantAction RetentionAction
	}{
		"just started":           {now, true, now, RetentionActionNone},
		"almost over":            {now.Add(-24*time.Hour + time.Millisecond), true, now.Add(-24*time.Hour + time.Millisecond), RetentionActionNone},
		"over":                   {now.Add(-24 * time.Hour), true, now.Add(-24 * time.Hour), RetentionActionDelete},
		"start after now":        {now.Add(time.Millisecond), true, now, RetentionActionUpdate},
		"over but no longer old": {now.Add(-24 * time.Hour), false, time.Time{}, RetentionActionUpdate},
	} {
		session, ticket := newSession(sessionA, ""), Ticket{ID: ticketA, ActivityAt: at(0)}
		session.ExpiredAt, ticket.ExpiredAt = test.expiredAt, test.expiredAt
		if !test.isOld {
			session.StateSince, ticket.ActivityAt = now, now
		}
		require.Equal(t, test.wantAction, session.CheckRetention(testPeriod, now), name)
		require.Equal(t, test.want, session.ExpiredAt, name)
		require.Equal(t, test.wantAction, ticket.CheckRetention(0, testPeriod, now), name)
		require.Equal(t, test.want, ticket.ExpiredAt, name)
	}
}
