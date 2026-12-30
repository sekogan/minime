package track

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func pausedFailures() model.StartFailures {
	return model.StartFailures{Count: 3, LastSessionID: "another", RetryAt: at(30)}
}

func startedState(minute int, sessionID model.SessionID) model.SessionEvent {
	return model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, minute, sessionID), Source: model.StartSourceStartup}
}

// startPending stores a pending session that got its first instance. It
// returns the session from before the start.
func (f fixture) startPending(t *testing.T, id model.SessionID, instanceID model.InstanceID) model.Session {
	t.Helper()
	f.store.tickets[testTicketID] = completeTicket("Fix timeout", 0)
	pending, err := model.NewPendingSession(id, workDir, testTicketID, "a name", "do it", "creator", at(0))
	require.NoError(t, err)
	pending.Priority = model.PriorityBlocker
	started := pending
	instance, err := started.StartPending(instanceID, at(1))
	require.NoError(t, err)
	f.store.put(t, instance, started)
	f.logs.bridges[instanceID] = nil
	return pending
}

func TestSessionWhoseProgramNeverStartedIsPendingAgain(t *testing.T) {
	t.Parallel()
	for name, isLogMissing := range map[string]bool{"empty log": false, "missing log": true} {
		f := newFixture(t)
		want := f.startPending(t, firstSession, firstInstance)
		f.logs.logless[firstInstance] = isLogMissing
		f.panes.dead[firstInstance] = true
		f.refresh(t, 2)
		want.StateSince, want.LastSeenAt, want.StartFailedAt = at(2), at(1), at(2)
		require.Equal(t, want, f.store.session(t, firstSession), name)
		require.Empty(t, f.store.instances, name)
		require.Equal(t, []model.InstanceID{firstInstance}, f.logs.removed, name)
		require.Equal(t, model.StartFailures{Count: 1, LastSessionID: firstSession, RetryAt: at(62)}, f.store.failures, name)
	}
}

func TestStartIsOpenWhileItsPaneLives(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startPending(t, firstSession, firstInstance)
	f.panes.ticketOf[firstInstance] = testTicketID
	f.refresh(t, 50)
	require.True(t, f.store.session(t, firstSession).IsLive())
	require.Zero(t, f.store.failures)
}

func TestSessionWithALogLineIsStopped(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]model.SessionEvent{"valid line": startedState(1, firstSession), "bad line": badLine} {
		for _, isReadBefore := range []bool{false, true} {
			f := newFixture(t)
			f.startPending(t, firstSession, firstInstance)
			f.logs.append(firstInstance, line)
			f.panes.dead[firstInstance] = true
			if isReadBefore {
				f.panes.ticketOf[firstInstance] = testTicketID
				f.refresh(t, 2)
				delete(f.panes.ticketOf, firstInstance)
				f.logs.bridges[firstInstance] = nil
				f.logs.badLog[firstInstance] = true
				require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(3)), errInjected, name)
			} else {
				f.refresh(t, 2)
			}
			require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State, name)
			require.Zero(t, f.store.failures, name)
		}
	}
}

func TestLineAfterTheFirstReadOfTheLogIsNoFailedStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startPending(t, firstSession, firstInstance)
	f.panes.dead[firstInstance] = true
	f.tracker = New(f.store, growingLogs{fakeLogs: f.logs, late: startedState(1, firstSession)}, f.panes, fakeRequests(), f.navigator, f.errorSink)
	f.refresh(t, 2)
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Zero(t, f.store.failures)
}

func TestUnreadableOrMissingLogIsNoFailedStart(t *testing.T) {
	t.Parallel()
	for name, breakLog := range map[string]func(*fakeLogs){
		"unreadable log": func(l *fakeLogs) { l.badLog[firstInstance] = true },
		"missing bridge": func(l *fakeLogs) { delete(l.bridges, firstInstance) },
	} {
		f := newFixture(t)
		f.startPending(t, firstSession, firstInstance)
		f.panes.dead[firstInstance] = true
		breakLog(f.logs)
		_ = f.tracker.Refresh(context.Background(), at(2))
		require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State, name)
		require.Zero(t, f.store.failures, name)
	}
}

func TestOnlyADeadWindowCountsForThePause(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startPending(t, firstSession, firstInstance)
	f.refresh(t, 2)
	failed := f.store.session(t, firstSession)
	require.Equal(t, model.StatePending, failed.State)
	require.Equal(t, at(2), failed.StartFailedAt, "the session is held")
	require.Zero(t, f.store.failures)
}

func TestFailedResumeIsStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stopped := newSession(firstSession, "")
	stopped.StartFailedAt = at(0)
	instance, err := stopped.Resume(firstInstance, at(1))
	require.NoError(t, err)
	f.requireStopsAfterAFailure(t, instance, stopped)
}

func TestFailedNewSessionIsStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	session, instance, err := model.NewSession(firstSession, workDir, model.NoTicket, "", firstInstance, at(1))
	require.NoError(t, err)
	f.requireStopsAfterAFailure(t, instance, session)
}

func (f fixture) requireStopsAfterAFailure(t *testing.T, instance model.Instance, session model.Session) {
	t.Helper()
	f.store.put(t, instance, session)
	f.logs.bridges[instance.ID] = nil
	f.panes.dead[instance.ID] = true
	f.refresh(t, 2)
	require.Equal(t, model.StateStopped, f.store.session(t, session.ID).State)
	require.Zero(t, f.store.failures)
	require.Equal(t, []string{"scan", "scan"}, f.panes.calls)
}

func TestFirstStateLineOfAnyInstanceClearsTheFailures(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(firstInstance, startedState(1, firstSession))
	f.refresh(t, 2)
	f.store.failures = pausedFailures()

	f.logs.append(firstInstance, model.PromptSubmittedEvent{EventHeader: headerWithState(model.StateWorking, 3, firstSession)})
	f.logs.append(secondInstance, model.SessionEndedEvent{EventHeader: header(3, "unknown")})
	f.refresh(t, 4)
	require.Equal(t, pausedFailures(), f.store.failures, "a later line and a line without a state")

	f.startSession(t, clearedSession, orphanInstance)
	f.panes.ticketOf[orphanInstance] = model.NoTicket
	f.logs.append(orphanInstance, startedState(5, clearedSession))
	f.refresh(t, 6)
	require.Zero(t, f.store.failures)
	f.store.writes = nil
	f.refresh(t, 7)
	require.Empty(t, f.store.writes)
}

func TestGoodStartAndAFailureInOneRefreshLeaveOneFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t, secondInstance)
	f.store.failures = pausedFailures()
	f.startPending(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.panes.dead[firstInstance] = true
	f.logs.append(secondInstance, startedState(1, secondSession))
	f.refresh(t, 2)
	require.Equal(t, model.StartFailures{Count: 1, LastSessionID: firstSession, RetryAt: at(2).Add(time.Hour)}, f.store.failures)
}

func TestTwoRefreshesCountOneFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startPending(t, firstSession, firstInstance)
	f.panes.dead[firstInstance] = true
	f.refresh(t, 2)
	first := f.store.failures
	f.refresh(t, 3)
	require.Equal(t, first, f.store.failures)
	require.Equal(t, at(2), f.store.session(t, firstSession).StartFailedAt)
}

func TestFailedRefreshCountsNoFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startPending(t, firstSession, firstInstance)
	f.panes.dead[firstInstance] = true
	f.store.commitErr = errInjected
	require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(2)), errInjected)
	require.Zero(t, f.store.failures)
	require.True(t, f.store.session(t, firstSession).IsLive())
	f.store.commitErr = nil
	f.refresh(t, 3)
	require.Equal(t, 1, f.store.failures.Count)
	require.Equal(t, model.StatePending, f.store.session(t, firstSession).State)
}
