package track

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	testKey         = "PROJ-1234 fix"
	requestedPrompt = "fix it"
	testMaxPending  = 6
	testShare       = 3
)

type fakeDirectories struct{}

func (fakeDirectories) ResolveAllowed(path string) (string, error) {
	switch {
	case strings.Contains(path, "secret"):
		return "", fmt.Errorf("%w: %q", ErrDirectoryNotAllowed, path)
	case strings.Contains(path, "missing"):
		return "", &MissingDirectoryError{Dir: path, Err: errInjected}
	case strings.Contains(path, "locked"):
		return "", &fs.PathError{Op: "stat", Path: path, Err: errInjected}
	}
	return "/resolved" + path, nil
}

func sessionIDFromKey(key string) model.SessionID {
	return model.SessionID("session of " + key)
}

// newRequestedSession puts the number of the sessions of the ticket into the
// name.
func newRequestedSession(event model.SessionRequestedEvent, dir string, ticket model.Ticket, ticketSessions []model.Session) (model.Session, error) {
	name := fmt.Sprintf("%s %d", ticket.Title, len(ticketSessions)+1)
	return model.NewPendingSession(sessionIDFromKey(event.Request.Key), dir, ticket.ID, name, event.Request.InitialPrompt, event.SessionID, event.Time)
}

func fakeRequests() SessionRequests {
	return SessionRequests{Directories: fakeDirectories{}, MaxPending: testMaxPending, SessionIDFromKey: sessionIDFromKey, NewSession: newRequestedSession}
}

func request(minute int, key string, ticketID model.TicketID) model.SessionRequestedEvent {
	return model.SessionRequestedEvent{
		EventHeader: header(minute, firstSession),
		Request:     model.SessionRequest{Key: key, WorkDir: workDir, InitialPrompt: requestedPrompt, TicketID: ticketID},
	}
}

func newRequestFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	return f
}

func (f fixture) refresh(t *testing.T, minute int) {
	t.Helper()
	require.NoError(t, f.tracker.Refresh(context.Background(), at(minute)))
}

func TestRequestAddsAPendingSession(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.logs.append(firstInstance, request(1, testKey, model.NoTicket))
	f.refresh(t, 9)
	require.Equal(t, model.Session{
		ID: sessionIDFromKey(testKey), WorkDir: "/resolved" + workDir, Name: " 1", PromptHead: requestedPrompt, InitialPrompt: requestedPrompt,
		State: model.StatePending, StateSince: at(1), CreatorSessionID: firstSession, CreatedAt: at(1),
	}, f.store.session(t, sessionIDFromKey(testKey)))
	f.requireErrors(t)
	require.Equal(t, model.LogOffset(1), f.store.instance(t, firstInstance).LogOffset)
}

func TestFirstRequestWithAKeyWinsWithoutAnError(t *testing.T) {
	t.Parallel()
	other := request(2, testKey, "PROJ-404")
	other.Request.WorkDir, other.Request.InitialPrompt = "/secret", "something else"
	fromClearedSession := request(4, testKey, model.NoTicket)
	fromClearedSession.SessionID = clearedSession
	f := newRequestFixture(t)
	f.logs.append(firstInstance, request(1, testKey, model.NoTicket), request(1, testKey, model.NoTicket), other)
	f.refresh(t, 2)
	added := f.store.session(t, sessionIDFromKey(testKey))
	require.Equal(t, requestedPrompt, added.InitialPrompt)

	f.logs.append(firstInstance,
		other,
		model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 3, clearedSession), Source: model.StartSourceClear},
		fromClearedSession,
	)
	f.refresh(t, 5)
	require.Equal(t, added, f.store.session(t, sessionIDFromKey(testKey)))
	require.Len(t, f.store.sessions, 3)
	f.requireErrors(t)
}

func TestRequestAddsADeletedSessionAgain(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.logs.append(firstInstance, request(1, testKey, model.NoTicket))
	f.refresh(t, 2)
	delete(f.store.sessions, sessionIDFromKey(testKey))
	f.logs.append(firstInstance, request(3, testKey, model.NoTicket))
	f.refresh(t, 4)
	require.Equal(t, at(3), f.store.session(t, sessionIDFromKey(testKey)).CreatedAt)
}

func TestRequestAfterTheDeletionOfItsSessionInTheSameRefreshAddsItAgain(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	requested := sessionIDFromKey(testKey)
	f.store.put(t, model.Instance{ID: "a1b2", ForegroundSessionID: requested}, newSession(requested, "a1b2"))
	f.store.tails[requested] = []model.TranscriptMessage{{Role: model.MessageRoleUser, Text: "old"}}
	f.panes.ticketOf["a1b2"] = model.NoTicket
	f.logs.append("a1b2", model.SessionEndedEvent{EventHeader: header(1, requested), HasNoTranscript: true})
	f.logs.append(firstInstance, request(2, testKey, model.NoTicket))
	f.refresh(t, 3)
	require.Equal(t, model.StatePending, f.store.session(t, requested).State)
	require.Empty(t, f.store.tails[requested])
}

func TestRejectedRequestIsRecordedOnceAndLaterLinesApply(t *testing.T) {
	t.Parallel()
	change := func(change func(*model.SessionRequestedEvent)) model.SessionRequestedEvent {
		event := request(1, "bad", model.NoTicket)
		change(&event)
		return event
	}
	for name, test := range map[string]struct {
		event model.SessionRequestedEvent
		want  string
	}{
		"no prompt":         {change(func(e *model.SessionRequestedEvent) { e.Request.InitialPrompt = "" }), "Cannot add a session: the prompt is missing"},
		"relative path":     {change(func(e *model.SessionRequestedEvent) { e.Request.WorkDir = "work" }), "Cannot add a session in work: the directory is not a full path"},
		"future":            {change(func(e *model.SessionRequestedEvent) { e.Time = at(1000) }), "Cannot add a session: the time of the request is wrong"},
		"unknown creator":   {change(func(e *model.SessionRequestedEvent) { e.SessionID = clearedSession }), "Cannot add a session: the request names a session of another window"},
		"foreign creator":   {change(func(e *model.SessionRequestedEvent) { e.SessionID = secondSession }), "Cannot add a session: the request names a session of another window"},
		"directory":         {change(func(e *model.SessionRequestedEvent) { e.Request.WorkDir = "/secret" }), "Cannot add a session in /secret: the directory is not allowed"},
		"unknown ticket":    {change(func(e *model.SessionRequestedEvent) { e.Request.TicketID = "PROJ-404" }), "Cannot add a session: ticket PROJ-404 is unknown"},
		"directory, ticket": {change(func(e *model.SessionRequestedEvent) { e.Request.WorkDir, e.Request.TicketID = "/secret", "PROJ-404" }), "Cannot add a session in /secret: the directory is not allowed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRequestFixture(t)
			f.panes.ticketOf[secondInstance] = model.NoTicket
			f.startSession(t, secondSession, secondInstance)
			f.logs.append(firstInstance, test.event, request(2, testKey, model.NoTicket))
			f.refresh(t, 3)
			f.refresh(t, 4)
			f.requireErrors(t, test.want)
			require.Equal(t, firstInstance, f.store.userFacingErrors[0].InstanceID)
			require.Len(t, f.store.sessions, 3)
			require.Contains(t, f.store.sessions, sessionIDFromKey(testKey))
		})
	}
}

func TestRequestTakesATicketOfTheStoreOrOfTheSameRefresh(t *testing.T) {
	t.Parallel()
	for _, isStored := range []bool{true, false} {
		f := newRequestFixture(t)
		ticket := completeTicket("Fix timeout", 0)
		if isStored {
			f.store.tickets[ticket.ID] = ticket
		} else {
			f.logs.append(firstInstance, model.TicketSyncedEvent{EventHeader: header(1, firstSession), Ticket: ticket})
		}
		f.logs.append(firstInstance, request(2, testKey, testTicketID))
		f.refresh(t, 3)
		added := f.store.session(t, sessionIDFromKey(testKey))
		require.Equal(t, testTicketID, added.TicketID)
		require.Equal(t, "Fix timeout 1", added.Name)
		f.requireErrors(t)
		require.True(t, f.store.session(t, firstSession).IsFree())
	}
}

func TestRequestedSessionGetsItsNameFromThePresentSessionsOfTheTicket(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.store.tickets[testTicketID] = completeTicket("Fix timeout", 0)
	stopped, live := newSession("stopped", ""), newSession(firstSession, firstInstance)
	stopped.TicketID, live.TicketID = testTicketID, testTicketID
	f.store.sessions["stopped"], f.store.sessions[firstSession] = stopped, live
	f.logs.append(firstInstance,
		request(1, "first", testTicketID),
		request(2, "second", testTicketID),
		model.TicketUnlinkedEvent{EventHeader: header(3, firstSession)},
		request(4, "third", testTicketID),
	)
	f.refresh(t, 5)
	require.Equal(t, "Fix timeout 3", f.store.session(t, sessionIDFromKey("first")).Name)
	require.Equal(t, "Fix timeout 4", f.store.session(t, sessionIDFromKey("second")).Name)
	require.Equal(t, "Fix timeout 4", f.store.session(t, sessionIDFromKey("third")).Name, "the unlinked session does not count")
	require.Equal(t, stopped, f.store.session(t, "stopped"))
	require.NotContains(t, f.store.writes, "session stopped", "a look at a session writes nothing")
}

func TestFailedStoreUndoesARequest(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(*fakeStore){
		"session read": func(s *fakeStore) { s.sessionErr = errInjected },
		"ticket read":  func(s *fakeStore) { s.ticketErr = errInjected },
		"write":        func(s *fakeStore) { s.writeErr = errInjected },
		"commit":       func(s *fakeStore) { s.commitErr = errInjected },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRequestFixture(t)
			f.store.tickets[testTicketID] = completeTicket("Fix timeout", 0)
			f.logs.append(firstInstance, request(1, testKey, testTicketID))
			before := maps.Clone(f.store.sessions)
			fail(f.store)
			require.ErrorIs(t, f.tracker.Refresh(context.Background(), at(2)), errInjected)
			require.Equal(t, before, f.store.sessions)
			require.Zero(t, f.store.instance(t, firstInstance).LogOffset)
			f.requireErrors(t)

			f.store.sessionErr, f.store.ticketErr, f.store.writeErr, f.store.commitErr = nil, nil, nil, nil
			f.refresh(t, 3)
			require.Contains(t, f.store.sessions, sessionIDFromKey(testKey))
		})
	}
}

func TestRequestOfAWindowThatIsGoneStillCounts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance, request(1, testKey, model.NoTicket))
	f.refresh(t, 2)
	require.Equal(t, model.StateStopped, f.store.session(t, firstSession).State)
	require.Equal(t, model.StatePending, f.store.session(t, sessionIDFromKey(testKey)).State)
}
