package track

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const foreignSessionReason = ": the request names a session of another window"

func linkTo(sessionID model.SessionID, ticketID model.TicketID) model.TicketLinkedEvent {
	return model.TicketLinkedEvent{EventHeader: header(1, sessionID), TicketID: ticketID}
}

func (f fixture) onlyError(t *testing.T) model.UserFacingError {
	t.Helper()
	require.Len(t, f.store.userFacingErrors, 1)
	return f.store.userFacingErrors[0]
}

func TestErrorNamesOnlyASessionOfItsInstance(t *testing.T) {
	t.Parallel()
	unreadable := func(sessionID model.SessionID) model.SessionEvent {
		return model.UnreadableEvent{EventHeader: header(1, sessionID)}
	}
	for name, test := range map[string]struct {
		event model.SessionEvent
		want  model.SessionID
	}{
		"own session, rejected event":     {linkTo(firstSession, "PROJ-404"), firstSession},
		"own session, bad line":           {unreadable(firstSession), firstSession},
		"foreign session, rejected event": {linkTo(secondSession, "PROJ-404"), ""},
		"foreign session, bad line":       {unreadable(secondSession), ""},
		"unknown session, bad line":       {unreadable("nobody"), ""},
		"new session of an unknown start": {model.SessionStartedEvent{EventHeader: headerWithState(model.StateReady, 1, clearedSession), Source: "odd"}, ""},
	} {
		f := newFixture(t, firstInstance, secondInstance)
		f.startSession(t, firstSession, firstInstance)
		f.startSession(t, secondSession, secondInstance)
		f.logs.append(firstInstance, test.event)
		tracker := f.newTracker(failingLogs{f.logs})
		require.NoError(t, tracker.Refresh(t.Context(), at(2)))
		recorded := f.onlyError(t)
		require.Equal(t, test.want, recorded.SessionID, name)
		require.Equal(t, firstInstance, recorded.InstanceID, name)
	}
}

// failingLogs makes each line with an UnreadableEvent a bad one.
type failingLogs struct {
	*fakeLogs
}

func (l failingLogs) Lines(instanceID model.InstanceID, from model.LogOffset) ([]model.LogLine, model.LogOffset, error) {
	lines, next, err := l.fakeLogs.Lines(instanceID, from)
	for i := range lines {
		if _, ok := lines[i].Event.(model.UnreadableEvent); ok {
			lines[i].Err = errBadLine
		}
	}
	return lines, next, err
}

func TestForgedRequestSaysSoBeforeAnyOtherFault(t *testing.T) {
	t.Parallel()
	badAdd := request(1, testKey, model.NoTicket)
	badAdd.SessionID, badAdd.Request.WorkDir = secondSession, "relative"
	for action, event := range map[string]model.SessionEvent{
		"link to ticket PROJ-404": linkTo(secondSession, "PROJ-404"),
		"link to a ticket":        linkTo(secondSession, model.NoTicket),
		"unlink from the ticket":  model.TicketUnlinkedEvent{EventHeader: header(1, secondSession)},
		"set the priority":        model.PrioritySetEvent{EventHeader: header(1, secondSession), Priority: "urgent"},
		"go to a ticket":          goTo(1, secondSession, model.NoTicket),
		"add a session":           badAdd,
	} {
		f := newFixture(t, firstInstance)
		f.startSession(t, firstSession, firstInstance)
		f.logs.append(firstInstance, event)
		f.refresh(t, 2)
		f.requireErrors(t, "Cannot "+action+foreignSessionReason)
	}
}

func TestEventsOfAForeignSessionThatAreNoRequestsGiveNoError(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance)
	f.startSession(t, firstSession, firstInstance)
	f.logs.append(firstInstance,
		model.StateChangedEvent{EventHeader: headerWithState(model.StateAsking, 1, secondSession)},
		model.SessionEndedEvent{EventHeader: header(1, secondSession)},
		model.TicketSyncedEvent{EventHeader: header(1, secondSession), Ticket: completeTicket("Fix timeout", 1)},
	)
	f.refresh(t, 2)
	f.requireErrors(t)
}

func TestRequestInAWindowWithoutASessionStillChangesAStoppedSession(t *testing.T) {
	t.Parallel()
	f := newFixtureWithoutLiveSessions(t)
	stopped := newSession("stopped", "")
	f.store.sessions["stopped"] = stopped
	f.logs.append(firstInstance,
		model.PrioritySetEvent{EventHeader: header(6, "stopped"), Priority: model.PriorityMinor},
		model.PrioritySetEvent{EventHeader: header(6, "nobody"), Priority: model.PriorityMinor},
	)
	f.refresh(t, 6)
	require.Equal(t, model.PriorityMinor, f.store.session(t, "stopped").Priority)
	f.requireErrors(t, "Cannot set the priority"+foreignSessionReason)
	require.Empty(t, f.onlyError(t).SessionID)
}

func TestLongNamesDoNotCutTheReasonOff(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("я/", 3000)
	first, second := request(1, "a", model.NoTicket), request(1, "b", model.NoTicket)
	first.Request.WorkDir, second.Request.WorkDir = "/locked"+long+"a", "/locked"+long+"b"
	f := newRequestFixture(t)
	f.logs.append(firstInstance, first, second, linkTo(firstSession, model.TicketID(long)),
		model.PrioritySetEvent{EventHeader: header(1, firstSession), Priority: model.Priority(long)})
	f.refresh(t, 2)
	texts := f.errorTexts()
	require.Len(t, texts, 4)
	require.NotEqual(t, texts[0], texts[1], "the ends of the paths differ")
	for i, reason := range []string{"the directory is not accessible", "the directory is not accessible", "the ticket is unknown", "the priority is unknown"} {
		require.True(t, strings.HasSuffix(texts[i], ": "+reason), texts[i])
	}
	require.Contains(t, f.store.userFacingErrors[0].Cause, errInjected.Error())
}

func TestCauseIsSetOnlyIfTheTextHidesIt(t *testing.T) {
	t.Parallel()
	locked := request(1, "a", model.NoTicket)
	locked.Request.WorkDir = "/locked"
	missing := request(1, "b", model.NoTicket)
	missing.Request.WorkDir = "/missing"
	f := newRequestFixture(t)
	f.logs.append(firstInstance, locked, missing, linkTo(firstSession, "PROJ-404"))
	f.refresh(t, 2)
	f.requireErrors(t,
		"Cannot add a session in /locked: the directory is not accessible",
		"Cannot add a session in /missing: the directory does not exist",
		"Cannot link to ticket PROJ-404: the ticket is unknown",
	)
	require.Equal(t, "stat: injected failure", f.store.userFacingErrors[0].Cause)
	require.Empty(t, f.store.userFacingErrors[1].Cause)
	require.Empty(t, f.store.userFacingErrors[2].Cause)
}

func TestEncodingErrorsAndUnknownErrorsHaveAText(t *testing.T) {
	t.Parallel()
	event := request(1, testKey, model.NoTicket)
	event.Request.WorkDir = "/a\xff"
	text, cause := failureText(event, event.Request.Validate())
	require.Equal(t, "Cannot add a session in /a\ufffd: the directory name is not valid", text)
	require.NotEmpty(t, cause)
	event = request(1, testKey, model.NoTicket)
	event.Request.InitialPrompt = "\xff"
	text, _ = failureText(event, event.Request.Validate())
	require.Equal(t, "Cannot add a session: the prompt has characters that are not allowed", text)
	for _, other := range []model.SessionEvent{event, linkTo(firstSession, "PROJ-1"), badLine, model.StateChangedEvent{}} {
		text, cause = failureText(other, errInjected)
		require.Contains(t, text, "is not valid")
		require.Equal(t, errInjected.Error(), cause)
	}
}

func TestErrorsOfOneRefreshAreOneBatchInTheirOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t, firstInstance, secondInstance)
	f.startSession(t, firstSession, firstInstance)
	f.startSession(t, secondSession, secondInstance)
	f.logs.append(firstInstance, linkTo(firstSession, "A"), badLine, linkTo(firstSession, "B"))
	f.logs.append(secondInstance, linkTo(secondSession, "C"))
	f.refresh(t, 2)
	f.requireErrors(t,
		"Cannot link to ticket A: the ticket is unknown",
		"Cannot read a request: the data is damaged",
		"Cannot link to ticket B: the ticket is unknown",
		"Cannot link to ticket C: the ticket is unknown",
	)
	require.Equal(t, 1, f.store.batches)
	f.refresh(t, 3)
	require.Equal(t, 1, f.store.batches)
}

func TestFloodOfBadLinesKeepsFewErrorsInMemory(t *testing.T) {
	t.Parallel()
	const count = 50000
	collector := errorCollector{now: at(1)}
	rawText := []byte(strings.Repeat("x", 100))
	for i := range count {
		event := linkTo(firstSession, model.TicketID(fmt.Sprintf("PROJ-%d", i%2*i)))
		collector.addSkippedLine(firstInstance, nil, model.LogLine{Event: event, RawText: rawText}, errors.Join(model.ErrInvalidEvent, model.ErrNotFound))
		require.Less(t, len(collector.userFacingErrors), maxCollectedErrors)
	}
	total := 0
	for _, userFacingError := range model.AddUserFacingErrors(nil, collector.userFacingErrors, at(1)) {
		if userFacingError.Text == "Cannot link to ticket PROJ-0: the ticket is unknown" {
			total = userFacingError.Count
		}
	}
	require.Equal(t, count/2, total)
}

func TestRefreshRedrawsTheStatusLineOnceAfterNewErrors(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.refresh(t, 1)
	require.Empty(t, f.statusLine.redraws)

	f.statusLine.err = errInjected
	f.logs.append(firstInstance, badLine, goTo(1, firstSession, "PROJ-404"))
	f.refresh(t, 1)
	f.refresh(t, 1)
	require.Equal(t, []int{2}, f.statusLine.redraws)

	f.logs.append(firstInstance, goTo(1, firstSession, "PROJ-404"))
	f.refresh(t, 1)
	require.Equal(t, []int{2, 3}, f.statusLine.redraws)
}

func TestRefreshWithoutANewSavedErrorRedrawsNothing(t *testing.T) {
	t.Parallel()
	f := newGoToFixture(t)
	f.logs.append(firstInstance, goTo(1, firstSession, "PROJ-404"))
	f.errorLog.recordErr = errInjected
	require.ErrorIs(t, f.tracker.Refresh(t.Context(), at(1)), errInjected)
	f.logs.append(firstInstance, badLine)
	f.store.commitErr = errInjected
	require.ErrorIs(t, f.tracker.Refresh(t.Context(), at(1)), errInjected)
	require.Empty(t, f.statusLine.redraws)
}
