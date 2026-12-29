package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func (m *memory) park(t *testing.T, id SessionID, minutes int) {
	t.Helper()
	session := requireSession(t, m, id)
	session.Park(at(minutes))
	m.sessions[id] = session
	require.NoError(t, m.check())
}

func TestSessionInAnyStateCanBeParked(t *testing.T) {
	t.Parallel()
	pending := newPendingSession(t, NoTicket)
	stopped := newSession(sessionA, "")
	sessions := []Session{pending, stopped}
	for _, state := range LiveStates {
		live := newSession(sessionA, instanceA)
		live.State = state
		sessions = append(sessions, live)
	}
	for _, before := range sessions {
		require.False(t, before.IsParked(), before.State)
		session := before
		session.Park(at(5))
		require.NoError(t, session.Validate(), before.State)
		require.True(t, session.IsParked(), before.State)
		require.Equal(t, at(5), session.ParkedAt, before.State)
		session.Unpark()
		require.Equal(t, before, session, "the park changes nothing else")
	}
}

func TestParkSurvivesAPromptALookAnExitAndAResume(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	m.park(t, sessionA, 1)
	requireParked := func(state SessionState) {
		t.Helper()
		session := requireSession(t, m, sessionA)
		require.Equal(t, state, session.State)
		require.Equal(t, at(1), session.ParkedAt)
	}
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 2), PromptHead: "go on"})
	requireParked(StateWorking)
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: headerWithState(StateAsking, sessionA, 3)})
	requireParked(StateAsking)
	require.NoError(t, m.MarkSeen(sessionA, at(4)))
	requireParked(StateAsking)
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 5)})
	requireParked(StateStopped)
	require.NoError(t, m.ResumeSession(sessionA, instanceB, at(6)))
	requireParked(StateReady)
	m.StopSessionsNotIn(nil, at(7))
	requireParked(StateStopped)
}

func TestParkSurvivesTheStartAndTheFailedStartOfAPendingSession(t *testing.T) {
	t.Parallel()
	session := newPendingSession(t, NoTicket)
	session.Park(at(2))
	instance, err := session.StartPending(instanceA, at(3))
	require.NoError(t, err)
	require.True(t, session.IsLive())
	require.Equal(t, at(2), session.ParkedAt)
	failed := FailStart(instance, []Session{session}, at(4)).Sessions[0]
	require.Equal(t, StatePending, failed.State)
	require.Equal(t, at(2), failed.ParkedAt)
}

func TestNewSessionAfterClearOrBranchIsNotParkedAndTheOldOneStaysParked(t *testing.T) {
	t.Parallel()
	for _, source := range []StartSource{StartSourceClear, StartSourceFork} {
		m := newModelWithLiveSession(t, NoTicket)
		m.park(t, sessionA, 1)
		apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), Source: source})
		require.False(t, requireSession(t, m, sessionB).IsParked(), source)
		require.Equal(t, at(1), requireSession(t, m, sessionA).ParkedAt, source)

		apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 3), Source: StartSourceResume})
		require.True(t, requireSession(t, m, sessionA).IsLive(), source)
		require.Equal(t, at(1), requireSession(t, m, sessionA).ParkedAt, "a switch back by /resume keeps the park")
	}
}
