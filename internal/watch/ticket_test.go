package watch

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/match"
	"github.com/sekogan/minime/internal/model"
)

const (
	firstTicket  = model.TicketID("PROJ-1234")
	secondTicket = model.TicketID("PROJ-5678")
)

type fakeFetcher struct {
	candidates []Candidate
	since      []time.Time
	err        error
	notCurrent map[model.TicketID]bool
	currentErr map[model.TicketID]error
}

func (f *fakeFetcher) UpdatedSince(_ context.Context, since time.Time) ([]Candidate, error) {
	f.since = append(f.since, since)
	return f.candidates, f.err
}

func (f *fakeFetcher) IsCurrent(_ context.Context, id model.TicketID) (bool, error) {
	return !f.notCurrent[id], f.currentErr[id]
}

type fakeDirectories struct{}

func (fakeDirectories) Resolve(path string) (string, error) {
	if strings.Contains(path, "missing") {
		return "", errInjected
	}
	return "/resolved" + path, nil
}

const rejectedPrompt = "rejected"

func newFakeSession(ticket model.Ticket, workDir, prompt string, now time.Time) (model.Session, error) {
	if prompt == rejectedPrompt {
		return model.Session{}, errInjected
	}
	return model.NewPendingSession(model.SessionID("session of "+ticket.ID), workDir, ticket.ID, "", prompt, "", now)
}

type ticketFixture struct {
	store   *fakeStore
	fetcher *fakeFetcher
	watcher *TicketWatcher
}

func newTicketFixture(t *testing.T, action string, params map[string]string) ticketFixture {
	t.Helper()
	matcher, err := match.New(
		match.Schema{Fields: []string{"ticket", "parent"}, Actions: TicketActions},
		[]match.Rule{{Action: action, Params: params}},
	)
	require.NoError(t, err)
	f := ticketFixture{store: newFakeStore(), fetcher: &fakeFetcher{notCurrent: map[model.TicketID]bool{}}}
	f.watcher = NewTicketWatcher(TicketWatcherParts{
		Store:       f.store,
		Fetcher:     f.fetcher,
		Matcher:     matcher,
		Directories: fakeDirectories{},
		NewSession:  newFakeSession,
	})
	return f
}

func newStartFixture(t *testing.T) ticketFixture {
	t.Helper()
	return newTicketFixture(t, "start", map[string]string{"directory": "/src/{ticket}", "prompt": "do {ticket}"})
}

func candidate(id model.TicketID) Candidate {
	return Candidate{Ticket: model.Ticket{ID: id, Title: "Fix timeout"}, Fields: match.Subject{"ticket": string(id)}}
}

// addPending stores the ticket with a pending session.
func (f ticketFixture) addPending(id model.SessionID, ticketID model.TicketID, minute int) {
	f.store.tickets[ticketID] = model.Ticket{ID: ticketID}
	f.store.sessions[id] = pendingSession(id, ticketID, minute)
}

func (f ticketFixture) ticketIDs() []model.TicketID {
	return slices.Sorted(maps.Keys(f.store.tickets))
}

func TestActionDecidesWhatIsAdded(t *testing.T) {
	t.Parallel()
	for action, want := range map[string]struct{ tickets, sessions int }{
		"start": {tickets: 1, sessions: 1},
		"add":   {tickets: 1},
		"skip":  {},
	} {
		var params map[string]string
		if action == "start" {
			params = map[string]string{"directory": "/src"}
		}
		f := newTicketFixture(t, action, params)
		f.fetcher.candidates = []Candidate{candidate(firstTicket)}
		require.NoError(t, f.watcher.Watch(context.Background(), at(1)), action)
		require.Len(t, f.store.tickets, want.tickets, action)
		require.Len(t, f.store.sessions, want.sessions, action)
		require.Equal(t, at(1), f.store.syncedAt["jira"], action)
	}
}

func TestTicketThatMatchesNoRuleIsSkipped(t *testing.T) {
	t.Parallel()
	f := newTicketFixture(t, "add", nil)
	matcher, err := match.New(
		match.Schema{Fields: []string{"ticket"}, Actions: TicketActions},
		[]match.Rule{{When: []match.Condition{{Field: "ticket", Pattern: string(secondTicket)}}, Action: "add"}},
	)
	require.NoError(t, err)
	f.watcher.parts.Matcher = matcher
	f.fetcher.candidates = []Candidate{candidate(firstTicket), candidate(secondTicket)}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.Equal(t, []model.TicketID{secondTicket}, f.ticketIDs())
	require.Empty(t, f.store.sessions)
	require.Equal(t, at(1), f.store.syncedAt["jira"])
}

func TestPendingSessionHoldsTheRenderedDirectoryAndPrompt(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.fetcher.candidates = []Candidate{candidate(firstTicket)}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	session := f.store.sessions["session of PROJ-1234"]
	require.Equal(t, model.StatePending, session.State)
	require.Equal(t, firstTicket, session.TicketID)
	require.Equal(t, "/resolved/src/PROJ-1234", session.WorkDir)
	require.Equal(t, "do PROJ-1234", session.InitialPrompt)
	require.Equal(t, at(1), session.StateSince)
}

func TestPromptOfARuleMayEndInASemicolon(t *testing.T) {
	t.Parallel()
	f := newTicketFixture(t, "start", map[string]string{"directory": "/src", "prompt": "do {ticket};"})
	f.fetcher.candidates = []Candidate{candidate(firstTicket)}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.Equal(t, "do PROJ-1234;", f.store.sessions["session of PROJ-1234"].InitialPrompt)
}

func TestTicketThatAnotherProcessAddsInBetweenGetsNoSession(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.fetcher.candidates = []Candidate{candidate(firstTicket)}
	other := model.Ticket{ID: firstTicket, Title: "added by hand"}
	f.store.beforeUpdate = func() { f.store.tickets[firstTicket] = other }
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.Equal(t, other, f.store.tickets[firstTicket])
	require.Empty(t, f.store.sessions)
}

func TestCreatedOrDoneCandidateIsNotAdded(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	created, done := candidate(firstTicket), candidate(secondTicket)
	created.CreatedByUser, done.Done = true, true
	f.fetcher.candidates = []Candidate{created, done}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.Empty(t, f.store.tickets)
	require.Empty(t, f.store.sessions)
}

func TestStoredCandidateIsOnlyUpdated(t *testing.T) {
	t.Parallel()
	f := newTicketFixture(t, "start", map[string]string{"directory": "/{unknown}"})
	f.store.tickets[firstTicket] = model.Ticket{ID: firstTicket, Title: "old"}
	live := model.Session{ID: "live", TicketID: firstTicket, State: model.StateReady, InstanceID: "k3f9"}
	f.store.sessions[live.ID] = live
	done := candidate(firstTicket)
	done.Done, done.CreatedByUser = true, true
	f.fetcher.candidates = []Candidate{done}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.Equal(t, "Fix timeout", f.store.tickets[firstTicket].Title)
	require.Equal(t, map[model.SessionID]model.Session{live.ID: live}, f.store.sessions)
}

func TestForgottenSessionDoesNotComeBack(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.fetcher.candidates = []Candidate{candidate(firstTicket)}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	clear(f.store.sessions)
	require.NoError(t, f.watcher.Watch(context.Background(), at(2)))
	require.Empty(t, f.store.sessions)
}

func TestSyncStartsBeforeTheLastSuccessfulSync(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	f.fetcher.err = errInjected
	require.ErrorIs(t, f.watcher.Watch(context.Background(), at(2)), errInjected)
	f.fetcher.err = nil
	require.NoError(t, f.watcher.Watch(context.Background(), at(3)))
	require.Equal(t, []time.Time{
		at(1).Add(-24 * time.Hour),
		at(1).Add(-30 * time.Minute),
		at(1).Add(-30 * time.Minute),
	}, f.fetcher.since)
	require.Equal(t, at(3), f.store.syncedAt["jira"])
}

func TestFailedStoreKeepsTheTimeOfTheLastSync(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.store.addErr[firstTicket] = errInjected
	f.fetcher.candidates = []Candidate{candidate(firstTicket), candidate(secondTicket)}
	require.ErrorIs(t, f.watcher.Watch(context.Background(), at(1)), errInjected)
	require.Empty(t, f.store.syncedAt)
	require.Equal(t, []model.TicketID{secondTicket}, f.ticketIDs())
}

func TestFailureOfTheRulesAddsOnlyTheTicketAndIsReportedOnce(t *testing.T) {
	t.Parallel()
	for name, params := range map[string]map[string]string{
		"unknown placeholder": {"directory": "/src/{unknown}"},
		"absent field":        {"directory": "/src", "prompt": "{parent}"},
		"relative directory":  {"directory": "src"},
		"missing directory":   {"directory": "/missing"},
		"rejected session":    {"directory": "/src", "prompt": rejectedPrompt},
	} {
		f := newTicketFixture(t, "start", params)
		f.fetcher.candidates = []Candidate{candidate(firstTicket), candidate(secondTicket)}
		err := f.watcher.Watch(context.Background(), at(1))
		require.ErrorContains(t, err, string(firstTicket), name)
		require.ErrorContains(t, err, string(secondTicket), name)
		require.Equal(t, []model.TicketID{firstTicket, secondTicket}, f.ticketIDs(), name)
		require.Empty(t, f.store.sessions, name)
		require.Equal(t, at(1), f.store.syncedAt["jira"], name)
		require.NoError(t, f.watcher.Watch(context.Background(), at(2)), name)
	}
}

func TestPendingSessionOfAnOutdatedTicketIsRemoved(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.addPending("outdated", firstTicket, 0)
	f.addPending("current", secondTicket, 0)
	f.store.sessions["free"] = pendingSession("free", model.NoTicket, 0)
	f.fetcher.notCurrent = map[model.TicketID]bool{firstTicket: true, model.NoTicket: true}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.ElementsMatch(t, []model.SessionID{"current", "free"}, slices.Collect(maps.Keys(f.store.sessions)))
	require.Equal(t, []model.TicketID{secondTicket}, f.ticketIDs())
}

func TestReturnedTicketGetsANewPendingSession(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.fetcher.candidates = []Candidate{candidate(firstTicket)}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))

	f.fetcher.candidates = nil
	f.fetcher.notCurrent[firstTicket] = true
	require.NoError(t, f.watcher.Watch(context.Background(), at(2)))
	require.Empty(t, f.store.sessions)
	require.Empty(t, f.store.tickets)

	f.fetcher.candidates = []Candidate{candidate(firstTicket)}
	f.fetcher.notCurrent[firstTicket] = false
	require.NoError(t, f.watcher.Watch(context.Background(), at(3)))
	require.Len(t, f.store.sessions, 1)
	require.Equal(t, []model.TicketID{firstTicket}, f.ticketIDs())
}

func TestOutdatedTicketWithAnotherSessionStays(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.addPending("outdated", firstTicket, 0)
	stopped := model.Session{ID: "stopped", TicketID: firstTicket, State: model.StateStopped}
	f.store.sessions[stopped.ID] = stopped
	f.fetcher.notCurrent[firstTicket] = true
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.Equal(t, map[model.SessionID]model.Session{stopped.ID: stopped}, f.store.sessions)
	require.Equal(t, []model.TicketID{firstTicket}, f.ticketIDs())
}

func TestTicketWithoutAPendingSessionIsNeverRemoved(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.store.tickets[firstTicket] = model.Ticket{ID: firstTicket}
	f.store.tickets[secondTicket] = model.Ticket{ID: secondTicket}
	stopped := model.Session{ID: "stopped", TicketID: secondTicket, State: model.StateStopped}
	f.store.sessions[stopped.ID] = stopped
	f.fetcher.notCurrent = map[model.TicketID]bool{firstTicket: true, secondTicket: true}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.Equal(t, []model.TicketID{firstTicket, secondTicket}, f.ticketIDs())
	require.Contains(t, f.store.sessions, stopped.ID)
}

func TestFailedCheckKeepsOnlyItsPendingSession(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.addPending("unknown", firstTicket, 0)
	f.addPending("outdated", secondTicket, 1)
	f.fetcher.currentErr = map[model.TicketID]error{firstTicket: errInjected}
	f.fetcher.notCurrent[secondTicket] = true
	f.fetcher.candidates = []Candidate{candidate("PROJ-9")}
	require.ErrorIs(t, f.watcher.Watch(context.Background(), at(2)), errInjected)
	require.Contains(t, f.store.sessions, model.SessionID("unknown"))
	require.NotContains(t, f.store.sessions, model.SessionID("outdated"))
	require.Equal(t, []model.TicketID{firstTicket, "PROJ-9"}, f.ticketIDs())
	require.Equal(t, at(2), f.store.syncedAt["jira"])
}

func TestFailedRemovalOfASessionKeepsTheTimeOfTheLastSync(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.addPending("outdated", firstTicket, 0)
	f.fetcher.notCurrent[firstTicket] = true
	f.store.removeErr = errInjected
	require.ErrorIs(t, f.watcher.Watch(context.Background(), at(1)), errInjected)
	require.Empty(t, f.store.syncedAt)
}

func TestSessionThatStartedInBetweenStays(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t)
	f.addPending("pending", firstTicket, 0)
	session := f.store.sessions["pending"]
	f.fetcher.notCurrent[firstTicket] = true
	f.store.beforeUpdate = func() {
		_, err := session.StartPending("k3f9", at(1))
		require.NoError(t, err)
		f.store.sessions[session.ID] = session
	}
	require.NoError(t, f.watcher.Watch(context.Background(), at(1)))
	require.Equal(t, session, f.store.sessions[session.ID])
	require.True(t, session.IsLive())
}
