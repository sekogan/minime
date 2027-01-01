package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstanceStaysWithoutASessionUntilItsWindowIsGone(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(t *testing.T, m *memory){
		"end": func(t *testing.T, m *memory) {
			t.Helper()
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1)})
		},
		"end without a transcript": func(t *testing.T, m *memory) {
			t.Helper()
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1), HasNoTranscript: true})
		},
		"resume in another instance": func(t *testing.T, m *memory) {
			t.Helper()
			require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
			apply(t, m, instanceB, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 2), Source: StartSourceResume})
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

func newSharedInstance(t *testing.T) *memory {
	t.Helper()
	background := newSession(sessionB, instanceA)
	background.WorkDir, background.TicketID, background.Priority = "/work/background", ticketA, PriorityMajor
	m, err := newMemory(
		[]Ticket{{ID: ticketA}},
		[]Instance{{ID: instanceA, LogOffset: 7, ForegroundSessionID: sessionA}},
		[]Session{newSession(sessionA, instanceA), background},
	)
	require.NoError(t, err)
	return m
}

func TestEventChangesOnlyTheSessionThatItNames(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	foreground := requireSession(t, m, sessionA)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 1), Source: StartSourceResume, SessionName: "a name"})
	apply(t, m, instanceA, StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionB, 2)})
	apply(t, m, instanceA, TicketUnlinkedEvent{EventHeader: header(sessionB, 3)})
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionB, 4), Priority: PriorityMinor})
	background := requireSession(t, m, sessionB)
	require.Equal(t, "a name", background.Name)
	require.Equal(t, StateAsking, background.State)
	require.True(t, background.IsFree())
	require.Equal(t, PriorityMinor, background.Priority)
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionB, 5), TicketID: ticketA})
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
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionC, 1), Source: source})
			require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
			require.Equal(t, background, requireSession(t, m, sessionB))
			require.Equal(t, workDirA, requireSession(t, m, sessionC).WorkDir)
			require.True(t, requireSession(t, m, sessionC).IsFree())
			require.Equal(t, Instance{ID: instanceA, LogOffset: 7, ForegroundSessionID: sessionC}, requireInstance(t, m, instanceA))
			requireInvariants(t, m)
		})
	}
}

func TestSwitchTakesTheLastNameOfThePreviousSession(t *testing.T) {
	t.Parallel()
	for _, source := range []StartSource{StartSourceClear, StartSourceResume, StartSourceFork} {
		for name, test := range map[string]struct {
			previous PreviousSession
			want     string
		}{
			"new name":        {PreviousSession{ID: sessionA, Name: "last name"}, "last name"},
			"no name":         {PreviousSession{ID: sessionA}, "stored name"},
			"no report":       {PreviousSession{}, "stored name"},
			"another session": {PreviousSession{ID: sessionB, Name: "last name", HasNoTranscript: true}, "stored name"},
		} {
			m := newSharedInstance(t)
			apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1), SessionName: "stored name"})
			background := requireSession(t, m, sessionB)
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionC, 2), Source: source, Previous: test.previous})
			previous := requireSession(t, m, sessionA)
			require.Equal(t, StateStopped, previous.State, "%s, %s", name, source)
			require.Equal(t, test.want, previous.Name, "%s, %s", name, source)
			require.Equal(t, background, requireSession(t, m, sessionB), "%s, %s", name, source)
			requireInvariants(t, m)
		}
	}
}

func TestSwitchRemovesAPreviousSessionWithoutATranscript(t *testing.T) {
	t.Parallel()
	for _, source := range []StartSource{StartSourceClear, StartSourceResume, StartSourceFork} {
		m, err := newMemory([]Ticket{{ID: ticketA}}, nil, nil)
		require.NoError(t, err)
		require.NoError(t, m.StartSession(sessionA, workDirA, ticketA, "", instanceA, at(0)))
		apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: PriorityMinor})
		apply(t, m, instanceA, SessionStartedEvent{
			EventHeader: headerWithState(StateReady, sessionB, 2),
			Source:      source,
			Previous:    PreviousSession{ID: sessionA, HasNoTranscript: true},
		})
		_, found := m.Session(sessionA)
		require.False(t, found, source)
		next := requireSession(t, m, sessionB)
		require.Equal(t, workDirA, next.WorkDir, source)
		if source == StartSourceFork {
			require.Equal(t, ticketA, next.TicketID, source)
			require.Equal(t, PriorityMinor, next.Priority, source)
		} else {
			require.True(t, next.IsFree(), source)
			require.Empty(t, next.Priority, source)
		}
		require.Equal(t, sessionB, requireInstance(t, m, instanceA).ForegroundSessionID, source)
		requireInvariants(t, m)
	}
}

func TestResumeTakesTheForegroundSessionOfASharedInstance(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	background := requireSession(t, m, sessionB)
	require.NoError(t, m.StartSession(sessionC, workDirA, NoTicket, "", instanceB, at(1)))
	apply(t, m, instanceB, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 2), Source: StartSourceResume})
	require.Equal(t, sessionA, requireInstance(t, m, instanceB).ForegroundSessionID)
	require.Equal(t, Instance{ID: instanceA, LogOffset: 7}, requireInstance(t, m, instanceA))
	require.Equal(t, background, requireSession(t, m, sessionB))
	requireInvariants(t, m)
}

func newInstanceWithoutAForegroundSession(t *testing.T) *memory {
	t.Helper()
	other := newSession(sessionB, instanceA)
	other.WorkDir, other.State = "/work/other", StateWorking
	linked := newSession(sessionA, instanceA)
	linked.TicketID, linked.Priority = ticketA, PriorityMajor
	m, err := newMemory([]Ticket{{ID: ticketA}}, []Instance{{ID: instanceA}}, []Session{other, linked})
	require.NoError(t, err)
	return m
}

func TestClearOrForkWithoutAForegroundSessionTakesValuesFromTheLowestSessionID(t *testing.T) {
	t.Parallel()
	for source, want := range map[StartSource]Session{
		StartSourceClear: {TicketID: NoTicket},
		StartSourceFork:  {TicketID: ticketA, Priority: PriorityMajor},
	} {
		t.Run(string(source), func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutAForegroundSession(t)
			remaining := m.LiveSessions()
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionC, 1), Source: source})
			added := requireSession(t, m, sessionC)
			require.Equal(t, want.TicketID, added.TicketID)
			require.Equal(t, workDirA, added.WorkDir)
			require.Equal(t, want.Priority, added.Priority)
			require.Equal(t, sessionC, requireInstance(t, m, instanceA).ForegroundSessionID)
			require.Equal(t, append(remaining, added), m.LiveSessions(), "no session stops")
			requireInvariants(t, m)
		})
	}
}

func TestResumeWithoutAForegroundSessionStopsNoSession(t *testing.T) {
	t.Parallel()
	known := newSession(sessionC, "")
	known.WorkDir, known.Name, known.Priority = "/work/known", "a name", PriorityBlocker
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
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionC, 1), Source: StartSourceResume})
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
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionB, 1)})
	m.StopSessionsNotIn(nil, at(2))
	require.Empty(t, m.LiveSessions())
	require.Empty(t, m.Instances())
	require.False(t, requireSession(t, m, sessionA).HasStoppedDuringTurn)
	require.True(t, requireSession(t, m, sessionB).HasStoppedDuringTurn)
}

func TestAttentionCountsKeepTheBackgroundSessionsOfExcludedInstances(t *testing.T) {
	t.Parallel()
	m := newSharedInstance(t)
	apply(t, m, instanceA, StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 1)})
	apply(t, m, instanceA, StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionB, 1)})
	require.Equal(t, AttentionCounts{Asking: 2}, m.AttentionCounts())
	require.Equal(t, AttentionCounts{Asking: 1}, m.AttentionCounts(instanceA))
}

func newInstanceWithoutASession(t *testing.T) *memory {
	t.Helper()
	stopped := newSession(sessionA, "")
	stopped.HasStoppedDuringTurn = true
	m, err := newMemory(nil,
		[]Instance{{ID: instanceA, LogOffset: 7}, {ID: instanceB, ForegroundSessionID: sessionB}},
		[]Session{stopped, newSession(sessionB, instanceB)},
	)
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
		"prompt":   {event: PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1)}, want: StateWorking},
		"state":    {event: StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 1)}, want: StateAsking, wantUnread: true},
		"turn end": {event: TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 1)}, want: StateReady, wantUnread: true},
		"clear":    {event: SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 1), Source: StartSourceClear}, want: StateReady},
		"resume":   {event: SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 1), Source: StartSourceResume}, want: StateReady},
		"branch":   {event: SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 1), Source: StartSourceFork}, want: StateReady},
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

func TestEventWithoutAStateChangesTheDataOfAStoppedSessionOnly(t *testing.T) {
	t.Parallel()
	m := newInstanceWithoutASession(t)
	require.NoError(t, m.AddTicket(Ticket{ID: ticketA}))
	want := requireSession(t, m, sessionA)
	want.Priority, want.TicketID = PriorityMinor, ticketA
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: PriorityMinor})
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionA, 2), TicketID: ticketA})
	apply(t, m, instanceA, TicketSyncedEvent{EventHeader: header(sessionA, 3), Ticket: syncedTicket(1)})
	require.Equal(t, want, requireSession(t, m, sessionA))
	require.Empty(t, requireInstance(t, m, instanceA).ForegroundSessionID)
	_, found := m.Ticket(ticketB)
	require.True(t, found)
}

func TestEventThatNamesAPendingSessionMakesItLive(t *testing.T) {
	t.Parallel()
	pending := newPendingSession(t, NoTicket)
	event := PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 2)}
	resume := SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 2), Source: StartSourceResume}
	for name, test := range map[string]struct {
		instanceID InstanceID
		change     func(*memory) error
		want       SessionState
	}{
		"event":        {instanceA, func(m *memory) error { return m.Apply(instanceA, event) }, StateWorking},
		"last event":   {instanceA, func(m *memory) error { return m.returnLastSession(instanceA, event) }, StateWorking},
		"switch to it": {instanceB, func(m *memory) error { return m.Apply(instanceB, resume) }, StateReady},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, err := newMemory(nil,
				[]Instance{{ID: instanceA}, {ID: instanceB, ForegroundSessionID: sessionB}},
				[]Session{pending, newSession(sessionB, instanceB)},
			)
			require.NoError(t, err)
			require.NoError(t, test.change(m))
			requireInvariants(t, m)
			session := requireSession(t, m, sessionA)
			require.Equal(t, test.instanceID, session.InstanceID)
			require.Equal(t, test.want, session.State)
			require.Equal(t, pending.InitialPrompt, session.InitialPrompt)
			require.Equal(t, pending.Name, session.Name)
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
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionB, 1)})
	for _, source := range []StartSource{StartSourceStartup, StartSourceClear, StartSourceResume, StartSourceFork} {
		apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 1), Source: source})
	}
	require.Equal(t, before, m.Sessions())
}

func TestInstanceWithASessionTakesNoStoppedSessionBack(t *testing.T) {
	t.Parallel()
	m := newInstanceWithoutASession(t)
	before := m.Sessions()
	apply(t, m, instanceB, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1)})
	require.Equal(t, before, m.Sessions())
}

func TestLastSessionComesBackInTheStateOfItsLastEvent(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		last       SessionEvent
		want       SessionState
		wantUnread bool
	}{
		"start":    {last: SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 1), Source: StartSourceResume}, want: StateReady},
		"prompt":   {last: PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1)}, want: StateWorking},
		"state":    {last: StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 1)}, want: StateAsking, wantUnread: true},
		"question": {last: TurnEndedEvent{EventHeader: headerWithState(StateAsking, sessionA, 1)}, want: StateAsking, wantUnread: true},
		"turn end": {last: TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 1)}, want: StateReady, wantUnread: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutASession(t)
			require.NoError(t, m.returnLastSession(instanceA, testCase.last))
			requireInvariants(t, m)
			session := requireSession(t, m, sessionA)
			require.Equal(t, instanceA, session.InstanceID)
			require.Equal(t, testCase.want, session.State)
			require.Equal(t, at(1), session.StateSince)
			require.Equal(t, testCase.wantUnread, session.IsUnread())
			require.Empty(t, m.tails)
			require.Equal(t, sessionA, requireInstance(t, m, instanceA).ForegroundSessionID)
		})
	}
}

func TestLastSessionKeepsItsStateBehindOtherEvents(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		events    []SessionEvent
		want      SessionState
		wantSince int
	}{
		"commands": {[]SessionEvent{
			StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 1)},
			PrioritySetEvent{EventHeader: header(sessionA, 2), Priority: PriorityMinor},
			TicketLinkedEvent{EventHeader: header(sessionA, 3), TicketID: ticketA},
			TicketSyncedEvent{EventHeader: header(sessionC, 4), Ticket: syncedTicket(1)},
			SessionRequestedEvent{EventHeader: header(sessionA, 5), Request: validRequest()},
		}, StateAsking, 1},
		"turn under a dialog": {[]SessionEvent{
			PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1)},
			StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 2)},
			TurnEndedEvent{EventHeader: headerWithState(StateAsking, sessionA, 3)},
			PromptSubmittedEvent{EventHeader: headerWithState(StateAsking, sessionA, 4)},
		}, StateAsking, 2},
		"another session before": {[]SessionEvent{
			StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionC, 1)},
			SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 2), Source: StartSourceClear},
		}, StateReady, 2},
		"end before": {[]SessionEvent{
			StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 1)},
			SessionEndedEvent{EventHeader: header(sessionA, 2)},
			SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 3), Source: StartSourceResume},
		}, StateReady, 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutASession(t)
			require.NoError(t, m.returnLastSession(instanceA, testCase.events...))
			requireInvariants(t, m)
			session := requireSession(t, m, sessionA)
			require.Equal(t, instanceA, session.InstanceID)
			require.Equal(t, testCase.want, session.State)
			require.Equal(t, at(testCase.wantSince), session.StateSince)
			require.Equal(t, testCase.want == StateAsking, session.IsUnread())
			require.True(t, session.IsFree(), "the ticket link is not applied again")
			require.Equal(t, NoPriority, session.Priority, "the priority is not applied again")
		})
	}
}

func TestLastSessionThatWasLeftAndEnteredAgainStartsAnew(t *testing.T) {
	t.Parallel()
	enteredAgain := SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 4), Source: StartSourceResume}
	for name, events := range map[string][]SessionEvent{
		"left by a start of another session": {
			TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 1)},
			SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionC, 2), Source: StartSourceClear},
			enteredAgain,
		},
		"left by its end": {
			TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 1)},
			SessionEndedEvent{EventHeader: header(sessionA, 2)},
			enteredAgain,
		},
	} {
		m := newInstanceWithoutASession(t)
		require.NoError(t, m.returnLastSession(instanceA, events...))
		requireInvariants(t, m)
		session := requireSession(t, m, sessionA)
		require.Equal(t, StateReady, session.State, name)
		require.Equal(t, at(4), session.StateSince, name)
		require.False(t, session.IsUnread(), name)
	}
}

func TestLastSessionDoesNotComeBack(t *testing.T) {
	t.Parallel()
	working := StateChangedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1)}
	for name, events := range map[string][]SessionEvent{
		"no event":            nil,
		"no state":            {PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: PriorityMinor}},
		"ended":               {working, SessionEndedEvent{EventHeader: header(sessionA, 2)}},
		"command after end":   {working, SessionEndedEvent{EventHeader: header(sessionA, 2)}, TicketUnlinkedEvent{EventHeader: header(sessionA, 3)}},
		"live somewhere else": {PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionB, 1)}},
		"unknown":             {PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionC, 1)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newInstanceWithoutASession(t)
			before := m.Sessions()
			require.NoError(t, m.returnLastSession(instanceA, events...))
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
	require.NoError(t, m.returnLastSession(instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 0)}))
	require.Equal(t, before, m.Sessions())
}
