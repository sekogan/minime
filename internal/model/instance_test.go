package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstanceStaysWithoutASessionUntilItsWindowIsGone(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(t *testing.T, m *Model){
		"end": func(t *testing.T, m *Model) {
			t.Helper()
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1)})
		},
		"end without a transcript": func(t *testing.T, m *Model) {
			t.Helper()
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1), HasNoTranscript: true})
		},
		"resume in another instance": func(t *testing.T, m *Model) {
			t.Helper()
			require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
			apply(t, m, instanceB, SessionStartedEvent{EventHeader: header(sessionA, 2), Source: StartSourceResume})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			require.NoError(t, m.AdvanceLog(instanceA, 42))
			leave(t, m)
			m.StopSessionsNotIn([]InstanceID{instanceA, instanceB}, at(3))
			require.Equal(t, Instance{ID: instanceA, LogOffset: 42}, requireInstance(t, m, instanceA))
			require.ErrorIs(t, m.StartSession(sessionC, workDirA, NoTicket, "", instanceA, at(3)), ErrAlreadyExists)
			m.StopSessionsNotIn([]InstanceID{instanceB}, at(4))
			_, found := m.Instance(instanceA)
			require.False(t, found)
			requireInvariants(t, m)
		})
	}
}

func TestNewRejectsAnInvalidInstance(t *testing.T) {
	t.Parallel()
	live := Session{ID: sessionA, WorkDir: workDirA, State: StateReady, InstanceID: instanceA}
	for name, testCase := range map[string]struct {
		instances []Instance
		want      error
	}{
		"no ID":                        {instances: []Instance{{}}, want: ErrMissingInput},
		"duplicate":                    {instances: []Instance{{ID: instanceA}, {ID: instanceA}}, want: ErrAlreadyExists},
		"unknown to the session":       {instances: []Instance{{ID: instanceB}}, want: ErrNotFound},
		"unknown foreground":           {instances: []Instance{{ID: instanceA, ForegroundSessionID: sessionB}}, want: ErrInvalidInstance},
		"foreground is somewhere else": {instances: []Instance{{ID: instanceA}, {ID: instanceB, ForegroundSessionID: sessionA}}, want: ErrInvalidInstance},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := New(nil, testCase.instances, []Session{live})
			require.ErrorIs(t, err, testCase.want)
		})
	}
}

func newSharedInstance(t *testing.T) *Model {
	t.Helper()
	m, err := New([]Ticket{{ID: ticketA}}, []Instance{{ID: instanceA, LogOffset: 7, ForegroundSessionID: sessionA}}, []Session{
		{ID: sessionA, WorkDir: workDirA, State: StateReady, StateSince: at(0), InstanceID: instanceA},
		{ID: sessionB, WorkDir: "/work/background", TicketID: ticketA, Priority: PriorityMajor, State: StateReady, StateSince: at(0), InstanceID: instanceA},
	})
	require.NoError(t, err)
	return m
}

func TestEventChangesOnlyTheSessionThatItNames(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	foreground := requireSession(t, m, sessionA)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 1), Source: StartSourceResume, SessionName: "a name"})
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionB, 2)})
	apply(t, m, instanceA, TicketUntiedEvent{EventHeader: header(sessionB, 3)})
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionB, 4), Priority: PriorityMinor})
	background := requireSession(t, m, sessionB)
	require.Equal(t, "a name", background.Name)
	require.Equal(t, StateAsking, background.State)
	require.True(t, background.IsFree())
	require.Equal(t, PriorityMinor, background.Priority)
	apply(t, m, instanceA, TicketTiedEvent{EventHeader: header(sessionB, 5), Ticket: Ticket{ID: ticketA}})
	require.Equal(t, ticketA, requireSession(t, m, sessionB).TicketID)
	require.Equal(t, foreground, requireSession(t, m, sessionA))
	require.Equal(t, sessionA, requireInstance(t, m, instanceA).ForegroundSessionID)
}

func TestClearResumeAndForkStopOnlyTheForegroundSession(t *testing.T) {
	t.Parallel()
	for _, source := range []StartSource{StartSourceClear, StartSourceResume, StartSourceFork} {
		t.Run(string(source), func(t *testing.T) {
			t.Parallel()
			m := newSharedInstance(t)
			background := requireSession(t, m, sessionB)
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionC, 1), Source: source})
			require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
			require.Equal(t, background, requireSession(t, m, sessionB))
			require.Equal(t, workDirA, requireSession(t, m, sessionC).WorkDir)
			require.True(t, requireSession(t, m, sessionC).IsFree())
			require.Equal(t, Instance{ID: instanceA, LogOffset: 7, ForegroundSessionID: sessionC}, requireInstance(t, m, instanceA))
			requireInvariants(t, m)
		})
	}
}

func TestResumeTakesTheForegroundSessionOfASharedInstance(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	background := requireSession(t, m, sessionB)
	require.NoError(t, m.StartSession(sessionC, workDirA, NoTicket, "", instanceB, at(1)))
	apply(t, m, instanceB, SessionStartedEvent{EventHeader: header(sessionA, 2), Source: StartSourceResume})
	require.Equal(t, sessionA, requireInstance(t, m, instanceB).ForegroundSessionID)
	require.Equal(t, Instance{ID: instanceA, LogOffset: 7}, requireInstance(t, m, instanceA))
	require.Equal(t, background, requireSession(t, m, sessionB))
	requireInvariants(t, m)
}

func newInstanceWithoutAForegroundSession(t *testing.T) *Model {
	t.Helper()
	m, err := New([]Ticket{{ID: ticketA}}, []Instance{{ID: instanceA}}, []Session{
		{ID: sessionB, WorkDir: "/work/other", State: StateWorking, StateSince: at(0), InstanceID: instanceA},
		{ID: sessionA, WorkDir: workDirA, TicketID: ticketA, Priority: PriorityMajor, State: StateReady, StateSince: at(0), InstanceID: instanceA},
	})
	require.NoError(t, err)
	return m
}

func TestClearOrForkWithoutAForegroundSessionInheritsFromTheLowestSessionID(t *testing.T) {
	t.Parallel()
	for _, source := range []StartSource{StartSourceClear, StartSourceFork} {
		t.Run(string(source), func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutAForegroundSession(t)
			remaining := m.LiveSessions()
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionC, 1), Source: source})
			added := requireSession(t, m, sessionC)
			require.Equal(t, ticketA, added.TicketID)
			require.Equal(t, workDirA, added.WorkDir)
			require.Equal(t, PriorityMajor, added.Priority)
			require.Equal(t, sessionC, requireInstance(t, m, instanceA).ForegroundSessionID)
			require.Equal(t, append(remaining, added), m.LiveSessions(), "no session stops")
			requireInvariants(t, m)
		})
	}
}

func TestResumeWithoutAForegroundSessionStopsNoSession(t *testing.T) {
	t.Parallel()
	known := Session{ID: sessionC, WorkDir: "/work/known", Name: "a name", Priority: PriorityBlocker, State: StateStopped, StateSince: at(0)}
	for name, stored := range map[string][]Session{"known session": {known}, "unknown session": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutAForegroundSession(t)
			want := Session{WorkDir: workDirA}
			for _, session := range stored {
				m.sessions[session.ID] = session
				want = session
			}
			remaining := m.LiveSessions()
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionC, 1), Source: StartSourceResume})
			added := requireSession(t, m, sessionC)
			require.True(t, added.IsFree())
			require.Equal(t, want.WorkDir, added.WorkDir)
			require.Equal(t, want.Name, added.Name)
			require.Equal(t, want.Priority, added.Priority)
			require.Equal(t, sessionC, requireInstance(t, m, instanceA).ForegroundSessionID)
			require.Equal(t, append(remaining, added), m.LiveSessions(), "no session stops")
			requireInvariants(t, m)
		})
	}
}

func TestInstanceWithoutAForegroundSessionIsNotFree(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1)})
	require.ErrorIs(t, m.StartSession(sessionC, workDirA, NoTicket, "", instanceA, at(2)), ErrAlreadyExists)
	require.ErrorIs(t, m.ResumeSession(sessionA, instanceA, at(2)), ErrAlreadyExists)
}

func TestEndsInASharedInstanceKeepTheInstance(t *testing.T) {
	t.Parallel()
	for _, hasNoTranscript := range []bool{false, true} {
		m := newSharedInstance(t)
		apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1), HasNoTranscript: hasNoTranscript})
		require.Equal(t, Instance{ID: instanceA, LogOffset: 7}, requireInstance(t, m, instanceA))
		require.True(t, requireSession(t, m, sessionB).IsLive())
		requireInvariants(t, m)
		apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionB, 2), HasNoTranscript: hasNoTranscript})
		require.Equal(t, Instance{ID: instanceA, LogOffset: 7}, requireInstance(t, m, instanceA))
		require.Empty(t, m.LiveSessions())
	}
}

func TestEndOfABackgroundSessionKeepsTheForegroundSession(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionB, 1)})
	require.Equal(t, Instance{ID: instanceA, LogOffset: 7, ForegroundSessionID: sessionA}, requireInstance(t, m, instanceA))
	require.Equal(t, StateStopped, requireSession(t, m, sessionB).State)
	require.True(t, requireSession(t, m, sessionA).IsLive())
}

func TestSessionsOfASharedInstanceStopWithItsWindow(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionB, 1)})
	m.StopSessionsNotIn(nil, at(2))
	require.Empty(t, m.LiveSessions())
	require.Empty(t, m.Instances())
	require.False(t, requireSession(t, m, sessionA).HasStoppedDuringTurn)
	require.True(t, requireSession(t, m, sessionB).HasStoppedDuringTurn)
}

func TestAttentionCountsKeepTheBackgroundSessionsOfExcludedInstances(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 1)})
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionB, 1)})
	require.Equal(t, AttentionCounts{Asking: 2}, m.AttentionCounts())
	require.Equal(t, AttentionCounts{Asking: 1}, m.AttentionCounts(instanceA))
}

func newInstanceWithoutASession(t *testing.T) *Model {
	t.Helper()
	m, err := New(nil, []Instance{{ID: instanceA, LogOffset: 7}, {ID: instanceB, ForegroundSessionID: sessionB}}, []Session{
		{ID: sessionA, WorkDir: workDirA, State: StateStopped, StateSince: at(0), HasStoppedDuringTurn: true},
		{ID: sessionB, WorkDir: workDirA, State: StateReady, StateSince: at(0), InstanceID: instanceB},
	})
	require.NoError(t, err)
	return m
}

func TestEventGivesAStoppedSessionBackToAnInstanceWithoutASession(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		event      SessionEvent
		want       SessionState
		wantUnread bool
	}{
		"prompt":        {event: WorkStartedEvent{EventHeader: header(sessionA, 1)}, want: StateWorking},
		"dialog":        {event: DialogOpenedEvent{EventHeader: header(sessionA, 1)}, want: StateAsking, wantUnread: true},
		"closed dialog": {event: DialogClosedEvent{EventHeader: header(sessionA, 1)}, want: StateWorking},
		"turn end":      {event: TurnEndedEvent{EventHeader: header(sessionA, 1), ResponseTail: "Done."}, want: StateReady, wantUnread: true},
		"priority":      {event: PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: PriorityMinor}, want: StateWorking},
		"clear":         {event: SessionStartedEvent{EventHeader: header(sessionA, 1), Source: StartSourceClear}, want: StateReady},
		"resume":        {event: SessionStartedEvent{EventHeader: header(sessionA, 1), Source: StartSourceResume}, want: StateReady},
		"branch":        {event: SessionStartedEvent{EventHeader: header(sessionA, 1), Source: StartSourceFork}, want: StateReady},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutASession(t)
			apply(t, m, instanceA, testCase.event)
			session := requireSession(t, m, sessionA)
			require.Equal(t, instanceA, session.InstanceID)
			require.Equal(t, testCase.want, session.State)
			require.Equal(t, at(1), session.StateSince)
			require.Equal(t, testCase.wantUnread, session.IsUnread())
			require.False(t, session.HasStoppedDuringTurn)
			require.Equal(t, Instance{ID: instanceA, LogOffset: 7, ForegroundSessionID: sessionA}, requireInstance(t, m, instanceA))
		})
	}
}

func TestEndInAnInstanceWithoutASessionKeepsTheSessionStopped(t *testing.T) {
	t.Parallel()
	m := newInstanceWithoutASession(t)
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1), SessionName: "renamed"})
	require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
	require.Equal(t, "renamed", requireSession(t, m, sessionA).Name)
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 2), HasNoTranscript: true})
	_, found := m.Session(sessionA)
	require.False(t, found)
	require.Equal(t, Instance{ID: instanceA, LogOffset: 7}, requireInstance(t, m, instanceA))
}

func TestInstanceWithoutASessionTakesNoLiveSession(t *testing.T) {
	t.Parallel()
	m := newInstanceWithoutASession(t)
	before := m.Sessions()
	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionB, 1)})
	for _, source := range []StartSource{StartSourceStartup, StartSourceClear, StartSourceResume, StartSourceFork} {
		apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 1), Source: source})
	}
	require.Equal(t, before, m.Sessions())
}

func TestInstanceWithASessionTakesNoStoppedSessionBack(t *testing.T) {
	t.Parallel()
	m := newInstanceWithoutASession(t)
	before := m.Sessions()
	apply(t, m, instanceB, WorkStartedEvent{EventHeader: header(sessionA, 1)})
	require.Equal(t, before, m.Sessions())
}

func TestLastSessionComesBackInTheStateOfItsLastEvent(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		last       SessionEvent
		want       SessionState
		wantUnread bool
	}{
		"start":    {last: SessionStartedEvent{EventHeader: header(sessionA, 1), Source: StartSourceResume}, want: StateReady},
		"prompt":   {last: WorkStartedEvent{EventHeader: header(sessionA, 1)}, want: StateWorking},
		"dialog":   {last: DialogOpenedEvent{EventHeader: header(sessionA, 1)}, want: StateAsking, wantUnread: true},
		"question": {last: TurnEndedEvent{EventHeader: header(sessionA, 1), ResponseTail: "Shall I go on?"}, want: StateAsking, wantUnread: true},
		"turn end": {last: TurnEndedEvent{EventHeader: header(sessionA, 1), ResponseTail: "Done."}, want: StateReady, wantUnread: true},
		"tie":      {last: TicketTiedEvent{EventHeader: header(sessionA, 1), Ticket: Ticket{ID: ticketA}}, want: StateWorking},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutASession(t)
			require.NoError(t, m.ReturnLastSession(instanceA, testCase.last))
			requireInvariants(t, m)
			session := requireSession(t, m, sessionA)
			require.Equal(t, instanceA, session.InstanceID)
			require.Equal(t, testCase.want, session.State)
			require.Equal(t, at(1), session.StateSince)
			require.Equal(t, testCase.wantUnread, session.IsUnread())
			require.True(t, session.IsFree(), "the tie is not applied again")
			require.Empty(t, m.ChangedTranscriptTails())
			require.Equal(t, sessionA, requireInstance(t, m, instanceA).ForegroundSessionID)
		})
	}
}

func TestLastSessionDoesNotComeBack(t *testing.T) {
	t.Parallel()
	for name, last := range map[string]SessionEvent{
		"ended":               SessionEndedEvent{EventHeader: header(sessionA, 1)},
		"live somewhere else": WorkStartedEvent{EventHeader: header(sessionB, 1)},
		"unknown":             WorkStartedEvent{EventHeader: header(sessionC, 1)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutASession(t)
			before := m.Sessions()
			require.NoError(t, m.ReturnLastSession(instanceA, last))
			require.Equal(t, before, m.Sessions())
			require.Equal(t, Instance{ID: instanceA, LogOffset: 7}, requireInstance(t, m, instanceA))
		})
	}
}

func TestLastSessionDoesNotComeBackToAnInstanceWithASession(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1)})
	before := m.Sessions()
	require.NoError(t, m.ReturnLastSession(instanceA, WorkStartedEvent{EventHeader: header(sessionA, 0)}))
	require.Equal(t, before, m.Sessions())
}
