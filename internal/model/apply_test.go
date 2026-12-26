package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPromptMakesTheSessionWorking(t *testing.T) {
	t.Parallel()
	for _, before := range []SessionState{StateReady, StateAsking, StateWaiting} {
		t.Run(string(before), func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, before, 1)
			require.Equal(t, before, requireSession(t, m, sessionA).State)
			apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionA, 2), PromptHead: "go on"})
			require.Equal(t, StateWorking, requireSession(t, m, sessionA).State)
		})
	}
}

func moveToState(t *testing.T, m *memory, state SessionState, minutes int) {
	t.Helper()
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionA, minutes)})
	switch state {
	case StateWorking:
	case StateAsking:
		apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, minutes)})
	case StateWaiting:
		apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, minutes), IsWaiting: true})
	case StateReady:
		apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, minutes), ResponseTail: "Done."})
	default:
		require.FailNow(t, "no way to reach state", state)
	}
}

func TestDialogMakesTheSessionAskingWhateverRuns(t *testing.T) {
	t.Parallel()
	for _, before := range []SessionState{StateWorking, StateWaiting} {
		t.Run(string(before), func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, before, 1)
			apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 2)})
			require.Equal(t, StateAsking, requireSession(t, m, sessionA).State)
		})
	}
}

func TestClosedDialogRestoresTheStateBeforeIt(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		before SessionState
		agent  string
	}{
		"main agent":        {before: StateWorking},
		"subagent, working": {before: StateWorking, agent: "agent-1"},
		"subagent, waiting": {before: StateWaiting, agent: "agent-1"},
		"subagent, ready":   {before: StateReady, agent: "agent-1"},
	} {
		before := testCase.before
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, before, 1)
			apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 2), Tool: "Bash", AgentID: testCase.agent})
			require.Equal(t, StateAsking, requireSession(t, m, sessionA).State)
			apply(t, m, instanceA, DialogClosedEvent{EventHeader: header(sessionA, 3), AgentID: testCase.agent})
			session := requireSession(t, m, sessionA)
			require.Equal(t, before, session.State)
			require.Equal(t, at(3), session.StateSince)
			require.Empty(t, session.StateBeforeDialog)
		})
	}
}

func TestSecondDialogKeepsTheStateBeforeTheFirst(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	moveToState(t, m, StateWaiting, 1)
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 2), Tool: "Bash", AgentID: "agent-1"})
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 3), Tool: "Bash", AgentID: "agent-2"})
	apply(t, m, instanceA, DialogClosedEvent{EventHeader: header(sessionA, 4), AgentID: "agent-2"})
	require.Equal(t, StateWaiting, requireSession(t, m, sessionA).State)
}

func TestClosedDialogKeepsAQuestionAsking(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionA, 1)})
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, 2), ResponseTail: "Shall I go on?", IsWaiting: true})
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 3), Tool: "Bash", AgentID: "agent-1"})
	apply(t, m, instanceA, DialogClosedEvent{EventHeader: header(sessionA, 4), AgentID: "agent-1"})
	session := requireSession(t, m, sessionA)
	require.Equal(t, StateAsking, session.State)
	require.Equal(t, at(2), session.StateSince)
}

func TestClosedDialogChangesNothingAfterAnotherEventChangedTheState(t *testing.T) {
	t.Parallel()
	cases := map[string]SessionEvent{
		"prompt":   PromptSubmittedEvent{EventHeader: header(sessionA, 3), PromptHead: "go on"},
		"turn end": TurnEndedEvent{EventHeader: header(sessionA, 3), ResponseTail: "Done."},
		"question": TurnEndedEvent{EventHeader: header(sessionA, 3), ResponseTail: "Shall I go on?"},
	}
	for name, event := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, StateWorking, 1)
			apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 2), Tool: "Bash", AgentID: "agent-1"})
			apply(t, m, instanceA, event)
			want := requireSession(t, m, sessionA)
			require.Empty(t, want.StateBeforeDialog)
			apply(t, m, instanceA, DialogClosedEvent{EventHeader: header(sessionA, 4), AgentID: "agent-1"})
			session := requireSession(t, m, sessionA)
			require.Equal(t, want.State, session.State)
			require.Equal(t, want.StateSince, session.StateSince)
		})
	}
}

func TestStopForgetsTheStateBeforeADialog(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	moveToState(t, m, StateWaiting, 1)
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 2), Tool: "Bash", AgentID: "agent-1"})
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 3)})
	session := requireSession(t, m, sessionA)
	require.Equal(t, StateStopped, session.State)
	require.Empty(t, session.StateBeforeDialog)
}

func TestTurnEndFollowsThePrecedence(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		tail      string
		isWaiting bool
		want      SessionState
	}{
		"question":                         {tail: "Shall I go on?", want: StateAsking},
		"question with space after it":     {tail: "Shall I go on?\n", want: StateAsking},
		"question while the agent waits":   {tail: "Shall I go on?", isWaiting: true, want: StateAsking},
		"agent waits":                      {tail: "Started.", isWaiting: true, want: StateWaiting},
		"no question and nothing to wake":  {tail: "Done.", want: StateReady},
		"question mark inside the message": {tail: "Why? Because.", want: StateReady},
		"empty response":                   {want: StateReady},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionA, 1)})
			apply(t, m, instanceA, TurnEndedEvent{
				EventHeader:  header(sessionA, 2),
				ResponseTail: testCase.tail,
				IsWaiting:    testCase.isWaiting,
			})
			require.Equal(t, testCase.want, requireSession(t, m, sessionA).State)
		})
	}
}

func TestWaitingSessionWorksWhenTheAgentIsWoken(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	moveToState(t, m, StateWaiting, 1)
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionA, 2)})
	require.Equal(t, StateWorking, requireSession(t, m, sessionA).State)
}

func TestSessionWithoutInstanceIsStopped(t *testing.T) {
	t.Parallel()
	for _, before := range []SessionState{StateWorking, StateAsking, StateReady, StateWaiting} {
		t.Run(string(before)+" without a window", func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, before, 1)
			m.StopSessionsNotIn([]InstanceID{instanceB}, at(2))
			requireInvariants(t, m)
			session := requireSession(t, m, sessionA)
			require.Equal(t, StateStopped, session.State)
			require.Equal(t, at(2), session.StateSince)
		})
		t.Run(string(before)+" ended", func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, before, 1)
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 2)})
			require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
		})
	}
}

func TestStopKeepsSessionsWithALiveInstance(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	m.StopSessionsNotIn([]InstanceID{instanceA}, at(1))
	require.Equal(t, StateReady, requireSession(t, m, sessionA).State)
}

func TestSessionThatBecomesAskingOrReadyUnseenIsUnread(t *testing.T) {
	t.Parallel()
	for _, state := range []SessionState{StateAsking, StateReady} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, state, 5)
			require.True(t, requireSession(t, m, sessionA).IsUnread())

			require.NoError(t, m.MarkSeen(sessionA, at(6)))
			session := requireSession(t, m, sessionA)
			require.False(t, session.IsUnread())
			require.Equal(t, state, session.State, "reading does not change the state")
		})
	}
}

func TestSessionThatTheUserLooksAtStaysRead(t *testing.T) {
	t.Parallel()
	for _, state := range []SessionState{StateAsking, StateReady} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, state, 5)
			require.NoError(t, m.MarkSeen(sessionA, at(5)))
			require.False(t, requireSession(t, m, sessionA).IsUnread())
		})
	}
}

func TestWorkingWaitingAndStoppedSessionsAreNeverUnread(t *testing.T) {
	t.Parallel()
	for _, state := range []SessionState{StateWorking, StateWaiting} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			moveToState(t, m, state, 5)
			require.False(t, requireSession(t, m, sessionA).IsUnread())
		})
	}
	t.Run(string(StateStopped), func(t *testing.T) {
		t.Parallel()
		m := newModelWithLiveSession(t, NoTicket)
		m.StopSessionsNotIn(nil, at(5))
		require.False(t, requireSession(t, m, sessionA).IsUnread())
	})
}

func TestSessionThatStaysAskingStaysRead(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	moveToState(t, m, StateAsking, 5)
	require.NoError(t, m.MarkSeen(sessionA, at(6)))
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionA, 7)})
	require.False(t, requireSession(t, m, sessionA).IsUnread())
}

func TestStartedOrResumedSessionIsRead(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.False(t, requireSession(t, m, sessionA).IsUnread())
	m.StopSessionsNotIn(nil, at(1))
	require.NoError(t, m.ResumeSession(sessionA, instanceB, at(2)))
	require.False(t, requireSession(t, m, sessionA).IsUnread())
}

func TestClearInheritsTheTicketLinkOfThePreviousSession(t *testing.T) {
	t.Parallel()
	for _, ticketID := range []TicketID{ticketA, NoTicket} {
		t.Run("ticket "+string(ticketID), func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, ticketID)
			require.NoError(t, m.AdvanceLog(instanceA, 100))
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 1), Source: StartSourceClear})

			previous := requireSession(t, m, sessionA)
			require.Equal(t, StateStopped, previous.State)
			next := requireSession(t, m, sessionB)
			require.Equal(t, instanceA, next.InstanceID)
			require.Equal(t, ticketID, next.TicketID)
			require.Equal(t, workDirA, next.WorkDir)
			require.Equal(t, LogOffset(100), requireInstance(t, m, instanceA).LogOffset, "the log of the instance stays applied")
			require.False(t, next.IsUnread())
		})
	}
}

func TestClearInheritsThePriorityOfThePreviousSession(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: PriorityBlocker})
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 2), Source: StartSourceClear})
	require.Equal(t, PriorityBlocker, requireSession(t, m, sessionB).Priority)
}

func TestClearRejectsASessionThatIsNotNew(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	err := m.Apply(instanceA, SessionStartedEvent{EventHeader: header(sessionB, 2), Source: StartSourceClear})
	require.ErrorIs(t, err, ErrAlreadyExists)
	require.ErrorIs(t, err, ErrInvalidEvent)
}

func TestForkInheritsTheDataOfThePreviousSession(t *testing.T) {
	t.Parallel()
	for _, ticketID := range []TicketID{ticketA, NoTicket} {
		t.Run("ticket "+string(ticketID), func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, ticketID)
			apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: PriorityBlocker})
			require.NoError(t, m.AdvanceLog(instanceA, 100))
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 2), Source: StartSourceFork, SessionName: "work (Branch)"})

			require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
			fork := requireSession(t, m, sessionB)
			require.Equal(t, instanceA, fork.InstanceID)
			require.Equal(t, ticketID, fork.TicketID)
			require.Equal(t, PriorityBlocker, fork.Priority)
			require.Equal(t, workDirA, fork.WorkDir)
			require.Equal(t, "work (Branch)", fork.Name)
			require.False(t, fork.IsUnread())
			require.Equal(t, Instance{ID: instanceA, LogOffset: 100, ForegroundSessionID: sessionB}, requireInstance(t, m, instanceA))
		})
	}
}

func TestEventsAfterAForkChangeOnlyTheNewSession(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 1), Source: StartSourceFork})
	previous := requireSession(t, m, sessionA)
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionB, 2), PromptHead: "try another way"})
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionB, 3), Ticket: Ticket{ID: ticketB}})
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionB, 4), Priority: PriorityMinor})

	fork := requireSession(t, m, sessionB)
	require.Equal(t, StateWorking, fork.State)
	require.Equal(t, "try another way", fork.PromptHead)
	require.Equal(t, ticketB, fork.TicketID)
	require.Equal(t, PriorityMinor, fork.Priority)
	require.Equal(t, previous, requireSession(t, m, sessionA))
}

func TestResumeAfterAForkGoesBackToTheOldSession(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 1), Source: StartSourceFork})
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionB, 2), Ticket: Ticket{ID: ticketB}})
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionA, 3), Source: StartSourceResume})

	require.Equal(t, ticketA, requireSession(t, m, sessionA).TicketID)
	require.Equal(t, sessionA, requireInstance(t, m, instanceA).ForegroundSessionID)
	fork := requireSession(t, m, sessionB)
	require.Equal(t, StateStopped, fork.State)
	require.Equal(t, ticketB, fork.TicketID)
}

func TestForkOfAKnownSessionKeepsItsOwnData(t *testing.T) {
	t.Parallel()
	for name, live := range map[string][]InstanceID{"stopped": {instanceA}, "live": {instanceA, instanceB}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, ticketA)
			require.NoError(t, m.AddTicket(Ticket{ID: ticketB}))
			require.NoError(t, m.StartSession(sessionB, "/work/b", ticketB, "", instanceB, at(1)))
			apply(t, m, instanceB, PrioritySetEvent{EventHeader: header(sessionB, 1), Priority: PriorityMinor})
			m.StopSessionsNotIn(live, at(2))
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 3), Source: StartSourceFork})

			require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
			known := requireSession(t, m, sessionB)
			require.Equal(t, instanceA, known.InstanceID)
			require.Equal(t, ticketB, known.TicketID)
			require.Equal(t, PriorityMinor, known.Priority)
			require.Equal(t, "/work/b", known.WorkDir)
		})
	}
}

func TestResumeOfAKnownSessionKeepsItsOwnTicketLink(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	require.NoError(t, m.AddTicket(Ticket{ID: ticketB}))
	require.NoError(t, m.StartSession(sessionB, "/work/b", ticketB, "", instanceB, at(1)))
	m.StopSessionsNotIn([]InstanceID{instanceA}, at(2))
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 3), Source: StartSourceResume})

	require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
	loaded := requireSession(t, m, sessionB)
	require.Equal(t, instanceA, loaded.InstanceID)
	require.Equal(t, ticketB, loaded.TicketID)
	require.Equal(t, "/work/b", loaded.WorkDir)
}

func TestResumeOfAnUnknownSessionAddsAFreeSession(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 1), Source: StartSourceResume, SessionName: "old work"})

	require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
	added := requireSession(t, m, sessionB)
	require.True(t, added.IsFree())
	require.Equal(t, workDirA, added.WorkDir)
	require.Equal(t, instanceA, added.InstanceID)
	require.Equal(t, "old work", added.DisplayName())
}

func TestResumeOfAnUnknownSessionHasNoPriority(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: PriorityBlocker})
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 2), Source: StartSourceResume})
	require.Equal(t, NoPriority, requireSession(t, m, sessionB).Priority)
}

func TestResumeOfALiveSessionMovesItToTheLastLoader(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	apply(t, m, instanceB, SessionStartedEvent{EventHeader: header(sessionA, 2), Source: StartSourceResume})

	moved := requireSession(t, m, sessionA)
	require.Equal(t, instanceB, moved.InstanceID)
	require.Equal(t, ticketA, moved.TicketID)
	require.Equal(t, StateStopped, requireSession(t, m, sessionB).State)
	require.Equal(t, Instance{ID: instanceA}, requireInstance(t, m, instanceA))

	before := m.Sessions()
	for _, event := range []SessionEvent{
		PromptSubmittedEvent{EventHeader: header(sessionA, 3), PromptHead: "x"},
		DialogOpenedEvent{EventHeader: header(sessionA, 3)},
		TurnEndedEvent{EventHeader: header(sessionA, 3), ResponseTail: "?"},
		TicketLinkedEvent{EventHeader: header(sessionA, 3), Ticket: Ticket{ID: ticketB}},
		TicketUnlinkedEvent{EventHeader: header(sessionA, 3)},
		PrioritySetEvent{EventHeader: header(sessionA, 3), Priority: PriorityBlocker},
		SessionEndedEvent{EventHeader: header(sessionA, 3)},
		SessionStartedEvent{EventHeader: header(sessionC, 3), Source: StartSourceClear},
		SessionStartedEvent{EventHeader: header(sessionC, 3), Source: StartSourceResume},
	} {
		apply(t, m, instanceA, event)
	}
	require.Equal(t, before, m.Sessions(), "events from the other instance change nothing")
	_, ticketFound := m.Ticket(ticketB)
	require.False(t, ticketFound)
}

func TestEventAboutAnotherSessionChangesNothing(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	before := m.Sessions()
	apply(t, m, instanceA, DialogOpenedEvent{EventHeader: header(sessionB, 2)})
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 2), Source: StartSourceStartup})
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 2), Source: "compact"})
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionC, 2), Source: StartSourceStartup})
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionC, 2), Source: "compact"})
	require.Equal(t, before, m.Sessions())
}

func TestPriorityOfAnotherSessionChangesNothing(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	before := m.Sessions()
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionB, 2), Priority: PriorityBlocker})
	require.Equal(t, before, m.Sessions())
}

func TestEndOfTheSessionSetsItsNameIfSet(t *testing.T) {
	t.Parallel()
	m := newEmptyModel(t)
	require.NoError(t, m.StartSession(sessionA, workDirA, NoTicket, "named", instanceA, at(0)))
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 2), SessionName: "renamed"})
	require.Equal(t, "renamed", requireSession(t, m, sessionA).Name)

	m = newEmptyModel(t)
	require.NoError(t, m.StartSession(sessionA, workDirA, NoTicket, "named", instanceA, at(0)))
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 2)})
	require.Equal(t, "named", requireSession(t, m, sessionA).Name)
}

func TestEndWithoutTranscriptRemovesOnlyTheCurrentSession(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionB, 2), HasNoTranscript: true})
	requireSession(t, m, sessionA)
	requireSession(t, m, sessionB)

	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 2), HasNoTranscript: true})
	_, found := m.Session(sessionA)
	require.False(t, found)
	require.True(t, requireSession(t, m, sessionB).IsLive())
	requireInvariants(t, m)

	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionA, 3), PromptHead: "late"})
	_, found = m.Session(sessionA)
	require.False(t, found)
}

func TestStartOfTheCurrentSessionChangesOnlyTheNameForAnySource(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	moveToState(t, m, StateWorking, 1)
	for _, source := range []StartSource{StartSourceStartup, StartSourceClear, StartSourceResume, StartSourceFork, "compact"} {
		apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionA, 2), Source: source, SessionName: "named"})
		session := requireSession(t, m, sessionA)
		require.Equal(t, StateWorking, session.State)
		require.Equal(t, instanceA, session.InstanceID)
		require.Equal(t, "named", session.Name)
	}
}

func TestLinkAddsAnUnknownTicket(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	linked := Ticket{ID: ticketA, Title: "fix it", Type: "Bug"}
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionA, 1), Ticket: linked})
	ticket, found := m.Ticket(ticketA)
	require.True(t, found)
	require.Equal(t, linked, ticket)
	require.Equal(t, ticketA, requireSession(t, m, sessionA).TicketID)
	require.Empty(t, m.sessionsWhere(Session.IsFree))
}

func TestLinkToAKnownTicketUpdatesItsData(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionA, 1), Ticket: Ticket{ID: ticketB, Title: "first"}})
	second := Ticket{ID: ticketB, Title: "second", Type: "Task", Kind: TicketKindTask, Priority: PriorityCritical}
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionA, 2), Ticket: second})
	ticket, _ := m.Ticket(ticketB)
	require.Equal(t, second, ticket)
	require.Equal(t, ticketB, requireSession(t, m, sessionA).TicketID)
	require.Empty(t, m.sessionsWhere(func(s Session) bool { return s.TicketID == ticketA }))
}

func syncedTicket(minute int) Ticket {
	return Ticket{ID: ticketB, Title: "synced", Type: "Task", Kind: TicketKindTask, CreatedAt: at(0), UpdatedAt: at(minute)}
}

func TestSyncReplacesTheTicketAndLinksNoSession(t *testing.T) {
	t.Parallel()
	for name, sessionID := range map[string]SessionID{
		"session of the instance": sessionA,
		"session of another one":  sessionB,
		"session nobody knows":    sessionC,
	} {
		m := newModelWithLiveSession(t, ticketA)
		require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
		before := m.Sessions()
		first := syncedTicket(1)
		first.Priority = PriorityBlocker
		for _, ticket := range []Ticket{first, syncedTicket(2)} {
			apply(t, m, instanceA, TicketSyncedEvent{EventHeader: header(sessionID, 3), Ticket: ticket})
			stored, found := m.Ticket(ticketB)
			require.True(t, found, name)
			require.Equal(t, ticket, stored, name)
			require.Equal(t, before, m.Sessions(), name)
		}
	}
}

func TestSyncBringsAStoppedSessionBackWithoutALink(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1)})
	apply(t, m, instanceA, TicketSyncedEvent{EventHeader: header(sessionA, 2), Ticket: syncedTicket(1)})
	session := requireSession(t, m, sessionA)
	require.Equal(t, instanceA, session.InstanceID)
	require.Equal(t, StateWorking, session.State)
	require.Equal(t, ticketA, session.TicketID)
	stored, _ := m.Ticket(ticketB)
	require.Equal(t, syncedTicket(1), stored)
}

func TestPriorityLineSetsTheSessionPriority(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	for _, priority := range Priorities {
		apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: priority})
		require.Equal(t, priority, requireSession(t, m, sessionA).Priority)
	}
}

func TestApplyRejectsAPriorityEventWithoutAKnownPriority(t *testing.T) {
	t.Parallel()
	for _, priority := range []Priority{NoPriority, "urgent"} {
		m := newModelWithLiveSession(t, NoTicket)
		before := m.Sessions()
		err := m.Apply(instanceA, PrioritySetEvent{EventHeader: header(sessionA, 1), Priority: priority})
		require.ErrorIs(t, err, ErrInvalidEvent, "%q", priority)
		require.Equal(t, before, m.Sessions())
	}
}

func TestUnlinkFreesTheSessionAndKeepsTheTicket(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	apply(t, m, instanceA, TicketUnlinkedEvent{EventHeader: header(sessionA, 1)})
	require.True(t, requireSession(t, m, sessionA).IsFree())
	_, found := m.Ticket(ticketA)
	require.True(t, found)
	require.Empty(t, m.sessionsWhere(func(s Session) bool { return s.TicketID == ticketA }))
	requireInvariants(t, m)

	apply(t, m, instanceA, TicketUnlinkedEvent{EventHeader: header(sessionA, 2)})
	require.True(t, requireSession(t, m, sessionA).IsFree())
}

func TestApplyRejectsAnInvalidEvent(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		instanceID InstanceID
		event      SessionEvent
		want       error
	}{
		"no event":         {instanceID: instanceA, want: ErrInvalidEvent},
		"no session":       {instanceID: instanceA, event: DialogOpenedEvent{EventHeader: header("", 1)}, want: ErrMissingInput},
		"link without ID":  {instanceID: instanceA, event: TicketLinkedEvent{EventHeader: header(sessionA, 1)}, want: ErrMissingInput},
		"link, odd kind":   {instanceID: instanceA, event: TicketLinkedEvent{EventHeader: header(sessionA, 1), Ticket: Ticket{ID: ticketA, Kind: "chore"}}, want: ErrUnknownTicketKind},
		"sync, no kind":    {instanceID: instanceA, event: TicketSyncedEvent{EventHeader: header(sessionA, 1), Ticket: Ticket{ID: ticketB, Title: "t", Type: "Bug", CreatedAt: at(1), UpdatedAt: at(1)}}, want: ErrMissingInput},
		"pointer to event": {instanceID: instanceA, event: &DialogOpenedEvent{EventHeader: header(sessionA, 1)}, want: ErrInvalidEvent},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			before := m.Sessions()
			err := m.Apply(testCase.instanceID, testCase.event)
			require.ErrorIs(t, err, testCase.want)
			require.ErrorIs(t, err, ErrInvalidEvent)
			require.Equal(t, before, m.Sessions())
		})
	}
}

func TestLastTurnEndGivesTheNewTranscriptTail(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.Empty(t, m.tails)
	first := []TranscriptMessage{{Role: MessageRoleUser, Text: "go"}, {Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, 1), TranscriptTail: first})
	require.Equal(t, map[SessionID][]TranscriptMessage{sessionA: first}, m.tails)

	second := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Next?"}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, 2), TranscriptTail: second})
	require.Equal(t, map[SessionID][]TranscriptMessage{sessionA: second}, m.tails)

	apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, 3)})
	require.Empty(t, m.tails[sessionA])
}

func TestOnlyATurnEndOfTheCurrentSessionGivesATranscriptTail(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	tail := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionA, 1)})
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionB, 2), TranscriptTail: tail})
	m.StopSessionsNotIn(nil, at(3))
	require.Empty(t, m.tails)
}

func TestNewTranscriptTailOutlivesTheStopAndOtherEvents(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	tail := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, 1), TranscriptTail: tail})
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: header(sessionA, 2)})
	m.StopSessionsNotIn(nil, at(3))
	require.Equal(t, map[SessionID][]TranscriptMessage{sessionA: tail}, m.tails)
}

func TestRemovedSessionHasAnEmptyTranscriptTail(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	tail := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, 1), TranscriptTail: tail})
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 2), HasNoTranscript: true})
	require.Empty(t, m.tails[sessionA])
}

func TestTranscriptTailIsACopyOfTheEvent(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	tail := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: header(sessionA, 1), TranscriptTail: tail})
	tail[0].Text = "changed"
	require.Equal(t, "Done.", m.tails[sessionA][0].Text)
}

func TestOnlyAWorkingSessionWithoutAWindowStopsDuringATurn(t *testing.T) {
	t.Parallel()
	for _, before := range []SessionState{StateWorking, StateAsking, StateReady, StateWaiting} {
		m := newModelWithLiveSession(t, NoTicket)
		moveToState(t, m, before, 1)
		m.StopSessionsNotIn(nil, at(2))
		require.Equal(t, before == StateWorking, requireSession(t, m, sessionA).HasStoppedDuringTurn, before)
	}
}

func TestCleanStopOfAWorkingSessionIsNoStopDuringATurn(t *testing.T) {
	t.Parallel()
	stopCleanly := map[string]func(*testing.T, *memory){
		"end": func(t *testing.T, m *memory) {
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 4)})
		},
		"switch by /clear": func(t *testing.T, m *memory) {
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 4), Source: StartSourceClear})
		},
		"switch by /branch": func(t *testing.T, m *memory) {
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 4), Source: StartSourceFork})
		},
		"switch by /resume": func(t *testing.T, m *memory) {
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: header(sessionB, 4), Source: StartSourceResume})
		},
	}
	for name, stop := range stopCleanly {
		m := newModelWithLiveSession(t, NoTicket)
		moveToState(t, m, StateWorking, 3)
		stop(t, m)
		session := requireSession(t, m, sessionA)
		require.Equal(t, StateStopped, session.State, name)
		require.False(t, session.HasStoppedDuringTurn, name)
	}
}

func TestStartOrResumeClearsTheStopDuringATurn(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	moveToState(t, m, StateWorking, 1)
	m.StopSessionsNotIn(nil, at(2))
	require.True(t, requireSession(t, m, sessionA).HasStoppedDuringTurn)
	require.NoError(t, m.ResumeSession(sessionA, instanceA, at(3)))
	require.False(t, requireSession(t, m, sessionA).HasStoppedDuringTurn)

	moveToState(t, m, StateWorking, 3)
	m.StopSessionsNotIn(nil, at(4))
	require.True(t, requireSession(t, m, sessionA).HasStoppedDuringTurn)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(5)))
	apply(t, m, instanceB, SessionStartedEvent{EventHeader: header(sessionA, 6), Source: StartSourceResume})
	require.True(t, requireSession(t, m, sessionA).IsLive())
	require.False(t, requireSession(t, m, sessionA).HasStoppedDuringTurn)
}

func TestTicketTimeMayLieAtMostFiveMinutesInTheFuture(t *testing.T) {
	t.Parallel()
	now := at(10)
	limit := now.Add(5 * time.Minute)
	for name, test := range map[string]struct {
		time    time.Time
		isValid bool
	}{
		"now":       {now, true},
		"limit":     {limit, true},
		"over it":   {limit.Add(time.Nanosecond), false},
		"far ahead": {now.AddDate(100, 0, 0), false},
	} {
		created := Ticket{ID: ticketB, Title: "t", Type: "Bug", Kind: TicketKindBug, CreatedAt: test.time, UpdatedAt: at(1)}
		updated := Ticket{ID: ticketB, Title: "t", Type: "Bug", Kind: TicketKindBug, CreatedAt: at(1), UpdatedAt: test.time}
		for _, event := range []SessionEvent{
			TicketLinkedEvent{EventHeader: header(sessionA, 1), Ticket: created},
			TicketLinkedEvent{EventHeader: header(sessionA, 1), Ticket: updated},
			TicketSyncedEvent{EventHeader: header(sessionA, 1), Ticket: created},
			TicketSyncedEvent{EventHeader: header(sessionA, 1), Ticket: updated},
		} {
			changes, err := applyAt(t, event, now)
			if test.isValid {
				require.NoError(t, err, "%s: %#v", name, event)
				require.NotNil(t, changes.Ticket)
				continue
			}
			require.ErrorIs(t, err, ErrInvalidEvent, "%s: %#v", name, event)
			require.ErrorIs(t, err, ErrFutureTime, "%s: %#v", name, event)
			require.Equal(t, SessionChanges{}, changes)
		}
	}
}

func TestLinkedTicketWithoutTimesIsValid(t *testing.T) {
	t.Parallel()
	require.NoError(t, ValidateTicketTime(time.Time{}, at(1)))
	_, err := applyAt(t, TicketLinkedEvent{EventHeader: header(sessionA, 1), Ticket: Ticket{ID: ticketB}}, at(1))
	require.NoError(t, err)
}

func applyAt(t *testing.T, event SessionEvent, now time.Time) (SessionChanges, error) {
	t.Helper()
	m := newModelWithLiveSession(t, NoTicket)
	return ApplyEvent(m.instances[instanceA], m.sessionsByInstance(instanceA), event, m.sessionByID, m.instanceByID, now)
}
