package track

import (
	"context"
	"fmt"
	"maps"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func TestSharedInstanceIsReadOnceAndItsWindowFollowsTheForegroundSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.store.tickets[testTicketID] = model.Ticket{ID: testTicketID}
	linked := newSession(secondSession, firstInstance)
	linked.TicketID = testTicketID
	f.store.put(t, model.Instance{ID: firstInstance, ForegroundSessionID: secondSession}, newSession(firstSession, firstInstance), linked)
	f.logs.append(firstInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession), PromptHead: "fix it"})
	pending, err := f.tracker.PendingInstances(context.Background())
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{firstInstance}, pending)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, []string{"scan", "move " + string(firstInstance), "scan"}, f.panes.calls)
	require.Equal(t, []model.LogOffset{0, 0, 1}, f.logs.reads[firstInstance])
	require.Equal(t, model.StateWorking, f.store.session(t, firstSession).State)
}

func TestSessionOpenInTwoWindows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, secondSession, firstInstance)
	f.startSession(t, firstSession, secondInstance)
	ctx := context.Background()
	refresh := func(minute int) {
		t.Helper()
		require.NoError(t, f.tracker.Refresh(ctx, at(minute)))
	}
	f.logs.append(secondInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 1, firstSession), Source: model.StartSourceResume})
	refresh(1)
	require.Equal(t, secondInstance, f.store.session(t, firstSession).InstanceID)

	f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 2, firstSession), Source: model.StartSourceResume})
	refresh(2)
	require.Equal(t, firstInstance, f.store.session(t, firstSession).InstanceID)
	require.Equal(t, model.StateStopped, f.store.session(t, secondSession).State)
	require.Equal(t, model.Instance{ID: secondInstance, LogOffset: 1}, f.store.instance(t, secondInstance))

	f.logs.append(firstInstance, model.SessionEndedEvent{EventHeader: header(3, firstSession)})
	refresh(3)
	returned := f.store.session(t, firstSession)
	require.Equal(t, secondInstance, returned.InstanceID)
	require.Equal(t, model.StateReady, returned.State)
	require.Equal(t, at(1), returned.StateSince)
	require.False(t, returned.IsUnread())
	require.Equal(t, model.Instance{ID: secondInstance, LogOffset: 1, ForegroundSessionID: firstSession}, f.store.instance(t, secondInstance))
	delete(f.panes.ticketOf, firstInstance)
	refresh(4)
	require.Equal(t, returned, f.store.session(t, firstSession))
	require.Equal(t, []model.InstanceID{firstInstance}, f.logs.removed)

	f.logs.append(secondInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 5, firstSession), PromptHead: "go on"})
	pending, err := f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Equal(t, []model.InstanceID{secondInstance}, pending)
	refresh(5)
	returned = f.store.session(t, firstSession)
	require.Equal(t, secondInstance, returned.InstanceID)
	require.Equal(t, model.StateWorking, returned.State)

	f.logs.append(secondInstance, model.SessionEndedEvent{EventHeader: header(6, firstSession)})
	refresh(6)
	refresh(7)
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, map[model.InstanceID]model.Instance{secondInstance: {ID: secondInstance, LogOffset: 3}}, f.store.instances)

	delete(f.panes.ticketOf, secondInstance)
	refresh(8)
	require.Empty(t, f.store.instances)
	require.Equal(t, []model.InstanceID{firstInstance, secondInstance}, f.logs.removed)
}

func TestSessionThatReturnsToItsFirstWindowKeepsItsDialog(t *testing.T) {
	t.Parallel()
	for name, windows := range map[string][2]model.InstanceID{
		"first window is read first": {firstInstance, secondInstance},
		"first window is read last":  {secondInstance, firstInstance},
	} {
		for _, inOneRefresh := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, one refresh %t", name, inOneRefresh), func(t *testing.T) {
				t.Parallel()
				first, second := windows[0], windows[1]
				f := newFixture(t, first, second)
				f.startSession(t, firstSession, first)
				f.startSession(t, secondSession, second)
				refresh := func(minute int) {
					t.Helper()
					require.NoError(t, f.tracker.Refresh(context.Background(), at(minute)))
				}
				f.logs.append(first, model.StateChangedEvent{EventHeader: headerWithState(model.StateAsking, 1, firstSession)})
				f.logs.append(second, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 2, firstSession), Source: model.StartSourceResume})
				refresh(2)
				require.Equal(t, second, f.store.session(t, firstSession).InstanceID)

				f.logs.append(first, model.TurnEndedEvent{EventHeader: headerWithState(model.StateAsking, 3, firstSession)})
				if !inOneRefresh {
					refresh(3)
				}
				f.logs.append(first, model.TicketSyncedEvent{EventHeader: header(4, firstSession), Ticket: model.Ticket{
					ID: testTicketID, Title: "Fix it", Type: "Bug", Kind: model.TicketKindBug, CreatedAt: at(0), UpdatedAt: at(1),
				}})
				f.logs.append(second, model.SessionEndedEvent{EventHeader: header(5, firstSession)})
				refresh(5)
				session := f.store.session(t, firstSession)
				require.Equal(t, first, session.InstanceID)
				require.Equal(t, model.StateAsking, session.State)

				f.logs.append(first, model.StateChangedEvent{EventHeader: headerWithState(model.StateWaiting, 6, firstSession)})
				refresh(6)
				require.Equal(t, model.StateWaiting, f.store.session(t, firstSession).State)
			})
		}
	}
}

func newFixtureWithoutLiveSessions(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, firstInstance, secondInstance)
	f.store.tickets[testTicketID] = model.Ticket{ID: testTicketID}
	stopped := newSession(firstSession, "")
	stopped.TicketID, stopped.StateSince = testTicketID, at(5)
	f.store.put(t, model.Instance{ID: firstInstance, LogOffset: 1}, stopped)
	f.store.put(t, model.Instance{ID: secondInstance, LogOffset: 1})
	f.logs.append(firstInstance, model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 1, firstSession)})
	f.logs.append(secondInstance, model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 2, firstSession)})
	return f
}

func TestOnlyOneInstanceGetsTheLastSessionBackAndItsWindowMoves(t *testing.T) {
	t.Parallel()
	f := newFixtureWithoutLiveSessions(t)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
	require.Equal(t, firstInstance, f.store.session(t, firstSession).InstanceID)
	require.Equal(t, model.Instance{ID: secondInstance, LogOffset: 1}, f.store.instance(t, secondInstance))
	require.Equal(t, testTicketID, f.panes.ticketOf[firstInstance])

	delete(f.panes.ticketOf, firstInstance)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(7)))
	require.Equal(t, secondInstance, f.store.session(t, firstSession).InstanceID)
}

func TestClearAfterTheReturnOfTheLastSessionIsTracked(t *testing.T) {
	t.Parallel()
	f := newFixtureWithoutLiveSessions(t)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
	f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 7, clearedSession), Source: model.StartSourceClear})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(7)))
	cleared := f.store.session(t, clearedSession)
	require.Equal(t, firstInstance, cleared.InstanceID)
	require.Equal(t, testTicketID, cleared.TicketID)
}

type growingLogs struct {
	*fakeLogs
	late model.SessionEvent
}

func (l growingLogs) Events(instanceID model.InstanceID, from model.LogOffset) ([]model.SessionEvent, []error, model.LogOffset, error) {
	events, badLines, next, err := l.fakeLogs.Events(instanceID, from)
	l.append(instanceID, l.late)
	return events, badLines, next, err
}

func TestLineAfterTheOffsetIsLeftToTheNextRefresh(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]model.SessionEvent{
		"end":    model.SessionEndedEvent{EventHeader: header(6, firstSession)},
		"prompt": model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 6, firstSession)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixtureWithoutLiveSessions(t)
			tracker := New(f.store, growingLogs{fakeLogs: f.logs, late: late}, f.panes, fakeRequests(), f.navigator, f.errorSink)
			require.NoError(t, tracker.Refresh(context.Background(), at(6)))
			require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
			require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset)
		})
	}
}

func TestInstanceWithoutASessionAndWithoutALogIsNoError(t *testing.T) {
	t.Parallel()
	f := newFixtureWithoutLiveSessions(t)
	f.logs.logless[firstInstance] = true
	require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
	require.Empty(t, f.store.instance(t, firstInstance).ForegroundSessionID)
	require.Equal(t, secondInstance, f.store.session(t, firstSession).InstanceID)
}

func TestEventsAfterTheReturnOfASessionReachIt(t *testing.T) {
	t.Parallel()
	f := newFixtureWithoutLiveSessions(t)
	tail := []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Go on?"}}
	f.logs.append(firstInstance,
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 6, firstSession), PromptHead: "go on"},
		model.TurnEndedEvent{EventHeader: headerWithState(model.StateAsking, 7, firstSession), TranscriptTail: tail},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(8)))
	session := f.store.session(t, firstSession)
	require.Equal(t, "go on", session.PromptHead)
	require.Equal(t, model.StateAsking, session.State)
	require.Equal(t, at(7), session.StateSince)
	require.Equal(t, tail, f.store.tails[firstSession])
	require.Equal(t, model.Instance{ID: firstInstance, LogOffset: 3, ForegroundSessionID: firstSession}, f.store.instance(t, firstInstance))
}

func newSharedFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, firstInstance, secondInstance)
	first, second := newSession(firstSession, firstInstance), newSession(secondSession, firstInstance)
	first.State, second.State = model.StateWorking, model.StateWorking
	f.store.put(t, model.Instance{ID: firstInstance, ForegroundSessionID: firstSession}, first, second)
	f.logs.bridges[firstInstance] = nil
	return f
}

func TestInstanceIsReadUntilItsWindowIsGone(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	f.logs.append(firstInstance,
		model.SessionEndedEvent{EventHeader: header(1, firstSession)},
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 2, secondSession), PromptHead: "still here"},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, model.Instance{ID: firstInstance, LogOffset: 2}, f.store.instance(t, firstInstance))
	require.Equal(t, "still here", f.store.session(t, secondSession).PromptHead)

	f.logs.append(firstInstance, model.SessionEndedEvent{EventHeader: header(4, secondSession), HasNoTranscript: true})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(5)))
	require.Equal(t, model.Instance{ID: firstInstance, LogOffset: 3}, f.store.instance(t, firstInstance))
	require.NotContains(t, f.store.sessions, secondSession)
}

func TestTwoWindowsCanSwapTheirSessionsInOneRefresh(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(firstInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 1, secondSession), Source: model.StartSourceResume})
	f.logs.append(secondInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 2, firstSession), Source: model.StartSourceResume})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, secondSession, f.store.instance(t, firstInstance).ForegroundSessionID)
	require.Equal(t, firstSession, f.store.instance(t, secondInstance).ForegroundSessionID)
	require.Equal(t, firstInstance, f.store.session(t, secondSession).InstanceID)
	require.Equal(t, secondInstance, f.store.session(t, firstSession).InstanceID)
	require.Len(t, f.store.writes, 4)
}

func TestSessionThatIsRemovedAndStartsAgainHasNoTranscriptTail(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	f.store.tails[firstSession] = []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Done."}}
	f.logs.append(firstInstance,
		model.SessionEndedEvent{EventHeader: header(1, firstSession), HasNoTranscript: true},
		model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 2, firstSession), Source: model.StartSourceResume},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, model.StateReady, f.store.session(t, firstSession).State)
	require.Empty(t, f.store.tails[firstSession])
}

func TestResumeOfABackgroundSessionKeepsTheForegroundSessionOfItsInstance(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	f.startSession(t, clearedSession, secondInstance)
	f.logs.append(secondInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 1, secondSession), Source: model.StartSourceResume})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Equal(t, firstSession, f.store.instance(t, firstInstance).ForegroundSessionID)
	require.Equal(t, secondSession, f.store.instance(t, secondInstance).ForegroundSessionID)
}

func TestResumeTakesASessionOutOfASharedInstance(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	f.startSession(t, clearedSession, secondInstance)
	f.logs.append(secondInstance, model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 1, firstSession), Source: model.StartSourceResume})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Empty(t, f.store.instance(t, firstInstance).ForegroundSessionID)
	require.Equal(t, firstSession, f.store.instance(t, secondInstance).ForegroundSessionID)
	require.Equal(t, model.StateStopped, f.store.session(t, clearedSession).State)
	require.Equal(t, firstInstance, f.store.session(t, secondSession).InstanceID)
}

func TestAllSessionsOfAnInstanceStopWithItsWindow(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	delete(f.panes.ticketOf, firstInstance)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Empty(t, f.store.instances)
	for _, session := range f.store.sessions {
		require.True(t, session.HasStoppedDuringTurn)
	}
}

func TestTurnEndReplacesTheTranscriptTailOfItsSession(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	tail := []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Done."}}
	f.store.tails[firstSession] = tail
	f.logs.append(firstInstance, model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 1, secondSession), TranscriptTail: tail})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	require.Equal(t, tail, f.store.tails[secondSession])

	f.logs.append(firstInstance, model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 3, secondSession)})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(4)))
	require.Empty(t, f.store.tails[secondSession])
	require.Equal(t, tail, f.store.tails[firstSession])
}

func TestLogThatGoesBackIsAnErrorAndWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.store.put(t, model.Instance{ID: firstInstance, LogOffset: 1, ForegroundSessionID: firstSession}, newSession(firstSession, firstInstance))
	f.logs.append(firstInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession)})
	f.logs.next = map[model.InstanceID]model.LogOffset{firstInstance: 0}
	before := maps.Clone(f.store.instances)
	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(2)), model.ErrInvalidInstance)
	require.Equal(t, before, f.store.instances)
}

func TestRefreshWithoutNewsWritesNothing(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	f.logs.append(firstInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession)})
	require.NoError(t, f.tracker.Refresh(context.Background(), at(2)))
	writes := f.store.writes
	require.NoError(t, f.tracker.Refresh(context.Background(), at(3)))
	require.Equal(t, writes, f.store.writes)
}

func TestEventAfterTheEndOfABackgroundSessionChangesNothing(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	f.logs.append(firstInstance,
		model.SessionEndedEvent{EventHeader: header(1, secondSession)},
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 2, secondSession), PromptHead: "too late"},
		model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 3, firstSession)},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(4)))
	ended := newSession(secondSession, "")
	ended.StateSince = at(1)
	require.Equal(t, ended, f.store.session(t, secondSession))
	require.Equal(t, model.StateReady, f.store.session(t, firstSession).State)
	require.Equal(t, model.Instance{ID: firstInstance, LogOffset: 3, ForegroundSessionID: firstSession}, f.store.instance(t, firstInstance))
}

func TestEventsAfterASwitchReachOnlyTheSessionsOfTheInstance(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	f.logs.append(firstInstance,
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 1, firstSession), SessionName: "before"},
		model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 2, clearedSession), Source: model.StartSourceClear},
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 3, clearedSession), PromptHead: "next"},
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 4, firstSession), SessionName: "too late"},
		model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, 5, secondSession)},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(6)))
	next, previous := f.store.session(t, clearedSession), f.store.session(t, firstSession)
	require.Equal(t, model.StateWorking, next.State)
	require.Equal(t, "next", next.PromptHead)
	require.Equal(t, model.StateStopped, previous.State)
	require.Equal(t, "before", previous.Name)
	require.Equal(t, model.StateReady, f.store.session(t, secondSession).State)
	require.Equal(t, model.Instance{ID: firstInstance, LogOffset: 5, ForegroundSessionID: clearedSession}, f.store.instance(t, firstInstance))
}

func TestManyEventsWriteEachChangedObjectOnce(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	tail := []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Done."}}
	for i := range 20 {
		f.logs.append(firstInstance,
			model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, i, firstSession), PromptHead: "first prompt"},
			model.TurnEndedEvent{EventHeader: headerWithState(model.StateReady, i, secondSession), TranscriptTail: tail},
			model.TicketSyncedEvent{EventHeader: header(i, secondSession), Ticket: completeTicket("Fix it", i)},
			model.TicketLinkedEvent{EventHeader: header(i, secondSession), TicketID: testTicketID},
			model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, i, clearedSession)},
		)
	}
	f.logs.append(firstInstance,
		model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 20, clearedSession), Source: model.StartSourceClear},
		model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 21, clearedSession), PromptHead: "next"},
	)
	require.NoError(t, f.tracker.Refresh(context.Background(), at(22)))
	require.ElementsMatch(t, []string{
		"ticket " + string(testTicketID),
		"session " + string(firstSession), "session " + string(secondSession), "session " + string(clearedSession),
		"instance " + string(firstInstance),
		"tail " + string(secondSession),
	}, f.store.writes)
	require.Equal(t, "first prompt", f.store.session(t, firstSession).PromptHead)
	require.Equal(t, "next", f.store.session(t, clearedSession).PromptHead)
	require.Equal(t, model.StateReady, f.store.session(t, secondSession).State)
	require.Equal(t, tail, f.store.tails[secondSession])
}
