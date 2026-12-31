package model

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEventGivesTheSessionTheStateThatItSays(t *testing.T) {
	t.Parallel()
	for _, before := range LiveStates {
		for _, state := range LiveStates {
			said := headerWithState(state, sessionA, 2)
			for _, event := range []SessionEvent{
				SessionStartedEvent{EventHeader: said, Source: "compact"},
				PromptSubmittedEvent{EventHeader: said, PromptHead: "go on"},
				StateChangedEvent{EventHeader: said},
				TurnEndedEvent{EventHeader: said},
			} {
				m := newModelWithLiveSession(t, NoTicket)
				moveToState(t, m, before, 1)
				since := requireSession(t, m, sessionA).StateSince
				if state != before {
					since = at(2)
				}
				apply(t, m, instanceA, event)
				session := requireSession(t, m, sessionA)
				require.Equal(t, state, session.State, "%T after %s", event, before)
				require.Equal(t, since, session.StateSince, "%T after %s", event, before)
			}
		}
	}
}

func TestEventWithoutAStateKeepsTheState(t *testing.T) {
	t.Parallel()
	for _, state := range LiveStates {
		m := newModelWithLiveSession(t, NoTicket)
		moveToState(t, m, state, 1)
		want := requireSession(t, m, sessionA)
		apply(t, m, instanceA, TicketSyncedEvent{EventHeader: header(sessionA, 2), Ticket: syncedTicket(1)})
		apply(t, m, instanceA, TicketUnlinkedEvent{EventHeader: header(sessionA, 3)})
		require.Equal(t, want, requireSession(t, m, sessionA))
	}
}

func TestApplyRejectsAnEventThatMissesItsState(t *testing.T) {
	t.Parallel()
	for _, event := range []SessionEvent{
		SessionStartedEvent{EventHeader: header(sessionB, 1), Source: StartSourceClear},
		PromptSubmittedEvent{EventHeader: header(sessionA, 1), PromptHead: "go on"},
		StateChangedEvent{EventHeader: header(sessionA, 1)},
		TurnEndedEvent{EventHeader: header(sessionA, 1)},
	} {
		m := newModelWithLiveSession(t, NoTicket)
		before := m.Sessions()
		require.ErrorIs(t, m.Apply(instanceA, event), ErrInvalidEvent, "%T", event)
		require.Equal(t, before, m.Sessions())
	}
}

func TestApplyRejectsAStateThatNoLiveSessionHas(t *testing.T) {
	t.Parallel()
	for _, state := range []SessionState{StateStopped, StatePending, "sleeping"} {
		m := newModelWithLiveSession(t, NoTicket)
		before := m.Sessions()
		require.ErrorIs(t, m.Apply(instanceA, StateChangedEvent{EventHeader: headerWithState(state, sessionA, 1)}), ErrInvalidEvent, state)
		require.Equal(t, before, m.Sessions())
	}
}

func TestApplyRejectsAStateInAnEventThatCannotHaveOne(t *testing.T) {
	t.Parallel()
	stated := headerWithState(StateReady, sessionA, 1)
	for _, event := range []SessionEvent{
		SessionEndedEvent{EventHeader: stated},
		PrioritySetEvent{EventHeader: stated, Priority: PriorityMinor},
		TicketLinkedEvent{EventHeader: stated, TicketID: ticketA},
		TicketUnlinkedEvent{EventHeader: stated},
		TicketSyncedEvent{EventHeader: stated, Ticket: syncedTicket(1)},
	} {
		m := newModelWithLiveSession(t, NoTicket)
		before := m.Sessions()
		require.ErrorIs(t, m.Apply(instanceA, event), ErrInvalidEvent, "%T", event)
		require.Equal(t, before, m.Sessions())
	}
}

func TestSessionThatTheUserStartsAgainIsRead(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	moveToState(t, m, StateWaiting, 1)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 2), Source: StartSourceResume})
	session := requireSession(t, m, sessionA)
	require.Equal(t, StateReady, session.State)
	require.False(t, session.IsUnread())
}

func TestStartWithTheSameStateKeepsTheSessionUnread(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	moveToState(t, m, StateAsking, 1)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateAsking, sessionA, 2), Source: "compact"})
	require.True(t, requireSession(t, m, sessionA).IsUnread())
}

func TestSessionThatAsksWhenItIsResumedAsksSinceTheResume(t *testing.T) {
	t.Parallel()
	for name, isLive := range map[string]bool{"live": true, "stopped": false} {
		m := newModelWithLiveSession(t, NoTicket)
		moveToState(t, m, StateAsking, 1)
		require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
		if !isLive {
			m.StopSessionsNotIn([]InstanceID{instanceB}, at(2))
		}
		apply(t, m, instanceB, SessionStartedEvent{EventHeader: headerWithState(StateAsking, sessionA, 3), Source: StartSourceResume})
		session := requireSession(t, m, sessionA)
		require.Equal(t, instanceB, session.InstanceID, name)
		require.Equal(t, StateAsking, session.State, name)
		require.Equal(t, at(3), session.StateSince, name)
		require.False(t, session.IsUnread(), name)
	}
}

func headerWithState(state SessionState, sessionID SessionID, minutes int) EventHeader {
	stated := header(sessionID, minutes)
	stated.State, stated.IsInTurn = state, state == StateWorking
	return stated
}

func moveToState(t *testing.T, m *memory, state SessionState, minutes int) {
	t.Helper()
	for _, next := range []SessionState{StateWorking, state} {
		apply(t, m, instanceA, StateChangedEvent{EventHeader: headerWithState(next, sessionA, minutes)})
	}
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
	apply(t, m, instanceA, StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 7)})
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
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 1), Source: StartSourceClear})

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
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), Source: StartSourceClear})
	require.Equal(t, PriorityBlocker, requireSession(t, m, sessionB).Priority)
}

func TestClearRejectsASessionThatIsNotNew(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	err := m.Apply(instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), Source: StartSourceClear})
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
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), Source: StartSourceFork, SessionName: "work (Branch)"})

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
	require.NoError(t, m.AddTicket(Ticket{ID: ticketB}))
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 1), Source: StartSourceFork})
	previous := requireSession(t, m, sessionA)
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionB, 2), PromptHead: "try another way"})
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionB, 3), TicketID: ticketB})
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
	require.NoError(t, m.AddTicket(Ticket{ID: ticketB}))
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 1), Source: StartSourceFork})
	apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionB, 2), TicketID: ticketB})
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 3), Source: StartSourceResume})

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
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 3), Source: StartSourceFork})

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
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 3), Source: StartSourceResume})

	require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
	loaded := requireSession(t, m, sessionB)
	require.Equal(t, instanceA, loaded.InstanceID)
	require.Equal(t, ticketB, loaded.TicketID)
	require.Equal(t, "/work/b", loaded.WorkDir)
}

func TestResumeOfAnUnknownSessionAddsAFreeSession(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 1), Source: StartSourceResume, SessionName: "old work"})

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
	apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), Source: StartSourceResume})
	require.Equal(t, NoPriority, requireSession(t, m, sessionB).Priority)
}

func TestResumeOfALiveSessionMovesItToTheLastLoader(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	apply(t, m, instanceB, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 2), Source: StartSourceResume})

	moved := requireSession(t, m, sessionA)
	require.Equal(t, instanceB, moved.InstanceID)
	require.Equal(t, ticketA, moved.TicketID)
	require.Equal(t, StateStopped, requireSession(t, m, sessionB).State)
	require.Equal(t, Instance{ID: instanceA}, requireInstance(t, m, instanceA))

	before := m.Sessions()
	for _, event := range []SessionEvent{
		PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 3), PromptHead: "x"},
		StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 3)},
		TurnEndedEvent{EventHeader: headerWithState(StateAsking, sessionA, 3)},
		SessionEndedEvent{EventHeader: header(sessionA, 3)},
		SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionC, 3), Source: StartSourceClear},
		SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionC, 3), Source: StartSourceResume},
	} {
		apply(t, m, instanceA, event)
	}
	require.Equal(t, before, m.Sessions(), "events from the other instance change nothing")
}

func TestEventAboutAnotherSessionChangesNothing(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	before := m.Sessions()
	apply(t, m, instanceA, StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionB, 2)})
	require.Equal(t, before, m.Sessions())
}

func TestStartOfAnotherSessionWithAnUnexpectedSourceIsRejected(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	sessions, instances := m.Sessions(), m.Instances()
	for _, sessionID := range []SessionID{sessionB, sessionC} {
		for _, source := range []StartSource{StartSourceStartup, "compact", "unknown"} {
			err := m.Apply(instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionID, 2), Source: source})
			require.ErrorIs(t, err, ErrInvalidEvent, "%s: %s", sessionID, source)
			require.ErrorContains(t, err, string(sessionID))
			require.ErrorContains(t, err, string(source))
		}
	}
	require.Equal(t, sessions, m.Sessions())
	require.Equal(t, instances, m.Instances())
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

	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 3), PromptHead: "late"})
	_, found = m.Session(sessionA)
	require.False(t, found)
}

func TestStartOfTheCurrentSessionChangesOnlyTheNameForAnySource(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	moveToState(t, m, StateWorking, 1)
	for _, source := range []StartSource{StartSourceStartup, StartSourceClear, StartSourceResume, StartSourceFork, "compact"} {
		apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateWorking, sessionA, 2), Source: source, SessionName: "named"})
		session := requireSession(t, m, sessionA)
		require.Equal(t, StateWorking, session.State)
		require.Equal(t, instanceA, session.InstanceID)
		require.Equal(t, "named", session.Name)
	}
}

func TestLinkToAnUnknownTicketIsRejected(t *testing.T) {
	t.Parallel()
	linked := func(sessionID SessionID) SessionEvent {
		return TicketLinkedEvent{EventHeader: header(sessionID, 1), TicketID: ticketB}
	}
	for name, test := range map[string]struct {
		m         *memory
		sessionID SessionID
	}{
		"session with a ticket": {newModelWithLiveSession(t, ticketA), sessionA},
		"background session":    {newSharedInstance(t), sessionB},
		"stopped session":       {newInstanceWithoutASession(t), sessionA},
	} {
		sessions, instances := test.m.Sessions(), test.m.Instances()
		err := test.m.Apply(instanceA, linked(test.sessionID))
		require.ErrorIs(t, err, ErrInvalidEvent, name)
		require.ErrorContains(t, err, string(ticketB), name)
		require.Equal(t, sessions, test.m.Sessions(), name)
		require.Equal(t, instances, test.m.Instances(), name)
		_, found := test.m.Ticket(ticketB)
		require.False(t, found, name)
	}
}

func TestRequestForASessionOfAnotherInstanceIsRejected(t *testing.T) {
	t.Parallel()
	newModel := map[string]func(t *testing.T) *memory{
		"with a session": func(t *testing.T) *memory {
			t.Helper()
			m := newModelWithLiveSession(t, ticketA)
			require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
			return m
		},
		"without a session": newInstanceWithoutASession,
	}
	for name, sessionID := range map[string]SessionID{"session of another instance": sessionB, "session nobody knows": sessionC} {
		for _, event := range []SessionEvent{
			TicketLinkedEvent{EventHeader: header(sessionID, 2), TicketID: ticketB},
			TicketUnlinkedEvent{EventHeader: header(sessionID, 2)},
			PrioritySetEvent{EventHeader: header(sessionID, 2), Priority: PriorityMinor},
		} {
			for instance, create := range newModel {
				m := create(t)
				before := m.Sessions()
				err := m.Apply(instanceA, event)
				require.ErrorIs(t, err, ErrInvalidEvent, "%s, instance %s, %T", name, instance, event)
				require.ErrorIs(t, err, ErrForeignSession, "%s, instance %s, %T", name, instance, event)
				require.Equal(t, before, m.Sessions(), name)
			}
		}
	}
}

func TestRequestChangesAStoppedSessionInAnInstanceWithoutOne(t *testing.T) {
	t.Parallel()
	m := newInstanceWithoutASession(t)
	apply(t, m, instanceA, PrioritySetEvent{EventHeader: header(sessionA, 2), Priority: PriorityMinor})
	require.Equal(t, PriorityMinor, requireSession(t, m, sessionA).Priority)
	require.Equal(t, StateStopped, requireSession(t, m, sessionA).State)
}

func TestFailedTicketLookupIsNoInvalidEvent(t *testing.T) {
	t.Parallel()
	errLookup := errors.New("lookup failed")
	m := newModelWithLiveSession(t, NoTicket)
	event := TicketLinkedEvent{EventHeader: header(sessionA, 1), TicketID: ticketA}
	ticketByID := func(TicketID) (Ticket, error) { return Ticket{}, errLookup }
	changes, err := ApplyEvent(m.instances[instanceA], m.sessionsByInstance(instanceA), event, m.sessionByID, m.instanceByID, ticketByID, at(2))
	require.ErrorIs(t, err, errLookup)
	require.NotErrorIs(t, err, ErrInvalidEvent)
	require.Equal(t, SessionChanges{}, changes)
}

func TestLinkMovesTheSessionToAKnownTicketAndKeepsItsData(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	require.NoError(t, m.AddTicket(syncedTicket(1)))
	for range 2 {
		apply(t, m, instanceA, TicketLinkedEvent{EventHeader: header(sessionA, 1), TicketID: ticketB})
		ticket, _ := m.Ticket(ticketB)
		require.Equal(t, syncedTicket(1), ticket)
		require.Equal(t, ticketB, requireSession(t, m, sessionA).TicketID)
		require.Empty(t, m.sessionsWhere(func(s Session) bool { return s.TicketID == ticketA }))
	}
}

func TestLinkIsCaseSensitive(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.AddTicket(Ticket{ID: "proj-1"}))
	require.ErrorIs(t, m.Apply(instanceA, TicketLinkedEvent{EventHeader: header(sessionA, 1), TicketID: "PROJ-1"}), ErrInvalidEvent)
	require.True(t, requireSession(t, m, sessionA).IsFree())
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
		"no session":       {instanceID: instanceA, event: StateChangedEvent{EventHeader: headerWithState(StateAsking, "", 1)}, want: ErrMissingInput},
		"link without ID":  {instanceID: instanceA, event: TicketLinkedEvent{EventHeader: header(sessionA, 1)}, want: ErrMissingInput},
		"sync, no kind":    {instanceID: instanceA, event: TicketSyncedEvent{EventHeader: header(sessionA, 1), Ticket: Ticket{ID: ticketB, Title: "t", Type: "Bug", CreatedAt: at(1), UpdatedAt: at(1)}}, want: ErrMissingInput},
		"go-to request":    {instanceID: instanceA, event: GoToSessionRequestedEvent{EventHeader: header(sessionA, 1), TicketID: ticketA}, want: ErrInvalidEvent},
		"request":          {instanceID: instanceA, event: SessionRequestedEvent{EventHeader: header(sessionA, 1), Request: validRequest()}, want: ErrInvalidEvent},
		"pointer to event": {instanceID: instanceA, event: &StateChangedEvent{EventHeader: headerWithState(StateAsking, sessionA, 1)}, want: ErrInvalidEvent},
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
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 1), TranscriptTail: first})
	require.Equal(t, map[SessionID][]TranscriptMessage{sessionA: first}, m.tails)

	second := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Next?"}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 2), TranscriptTail: second})
	require.Equal(t, map[SessionID][]TranscriptMessage{sessionA: second}, m.tails)

	apply(t, m, instanceA, TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 3)})
	require.Empty(t, m.tails[sessionA])
}

func TestOnlyATurnEndOfTheCurrentSessionGivesATranscriptTail(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	tail := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1)})
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionB, 2), TranscriptTail: tail})
	m.StopSessionsNotIn(nil, at(3))
	require.Empty(t, m.tails)
}

func TestNewTranscriptTailOutlivesTheStopAndOtherEvents(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	tail := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 1), TranscriptTail: tail})
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 2)})
	m.StopSessionsNotIn(nil, at(3))
	require.Equal(t, map[SessionID][]TranscriptMessage{sessionA: tail}, m.tails)
}

func TestRemovedSessionHasAnEmptyTranscriptTail(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	tail := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 1), TranscriptTail: tail})
	apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 2), HasNoTranscript: true})
	require.Empty(t, m.tails[sessionA])
}

func TestTranscriptTailIsACopyOfTheEvent(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	tail := []TranscriptMessage{{Role: MessageRoleAssistant, Text: "Done."}}
	apply(t, m, instanceA, TurnEndedEvent{EventHeader: headerWithState(StateReady, sessionA, 1), TranscriptTail: tail})
	tail[0].Text = "changed"
	require.Equal(t, "Done.", m.tails[sessionA][0].Text)
}

func TestSessionStopsDuringATurnIfItsLastStateSaysSo(t *testing.T) {
	t.Parallel()
	last := func(sessionID SessionID, state SessionState, isInTurn bool) SessionEvent {
		stated := headerWithState(state, sessionID, 1)
		stated.IsInTurn = isInTurn
		return StateChangedEvent{EventHeader: stated}
	}
	command := TicketUnlinkedEvent{EventHeader: header(sessionA, 2)}
	for name, testCase := range map[string]struct {
		state  SessionState
		events []SessionEvent
		want   bool
	}{
		"working":                    {StateWorking, []SessionEvent{last(sessionA, StateWorking, true)}, true},
		"asking in a turn":           {StateAsking, []SessionEvent{last(sessionA, StateAsking, true)}, true},
		"asking after a turn":        {StateAsking, []SessionEvent{last(sessionA, StateWorking, true), last(sessionA, StateAsking, false)}, false},
		"command after it":           {StateAsking, []SessionEvent{last(sessionA, StateAsking, true), command}, true},
		"another session after it":   {StateAsking, []SessionEvent{last(sessionA, StateAsking, true), last(sessionB, StateReady, false)}, true},
		"working, no state in a log": {StateWorking, []SessionEvent{command}, true},
		"asking, no state in a log":  {StateAsking, []SessionEvent{command}, false},
		"working, no log":            {StateWorking, nil, true},
		"asking, no log":             {StateAsking, nil, false},
	} {
		m := newModelWithLiveSession(t, NoTicket)
		moveToState(t, m, testCase.state, 1)
		m.stopSessionsNotIn(nil, testCase.events, at(3))
		require.Equal(t, testCase.want, requireSession(t, m, sessionA).HasStoppedDuringTurn, name)
	}
}

func TestCleanStopOfAWorkingSessionIsNoStopDuringATurn(t *testing.T) {
	t.Parallel()
	stopCleanly := map[string]func(*testing.T, *memory){
		"end": func(t *testing.T, m *memory) {
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 4)})
		},
		"switch by /clear": func(t *testing.T, m *memory) {
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 4), Source: StartSourceClear})
		},
		"switch by /branch": func(t *testing.T, m *memory) {
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 4), Source: StartSourceFork})
		},
		"switch by /resume": func(t *testing.T, m *memory) {
			apply(t, m, instanceA, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionB, 4), Source: StartSourceResume})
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
	apply(t, m, instanceB, SessionStartedEvent{EventHeader: headerWithState(StateReady, sessionA, 6), Source: StartSourceResume})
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

func TestUnknownTicketTimeIsValid(t *testing.T) {
	t.Parallel()
	require.NoError(t, ValidateReportedTime(time.Time{}, at(1)))
}

func applyAt(t *testing.T, event SessionEvent, now time.Time) (SessionChanges, error) {
	t.Helper()
	m := newModelWithLiveSession(t, NoTicket)
	return ApplyEvent(m.instances[instanceA], m.sessionsByInstance(instanceA), event, m.sessionByID, m.instanceByID, m.ticketByID, now)
}
