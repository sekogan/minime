package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	ticketA   TicketID   = "PROJ-1"
	ticketB   TicketID   = "PROJ-2"
	sessionA  SessionID  = "session-a"
	sessionB  SessionID  = "session-b"
	sessionC  SessionID  = "session-c"
	instanceA InstanceID = "instance-a"
	instanceB InstanceID = "instance-b"
	workDirA             = "/work/a"
)

var startTime = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

func at(minutes int) time.Time {
	return startTime.Add(time.Duration(minutes) * time.Minute)
}

func header(sessionID SessionID, minutes int) EventHeader {
	return EventHeader{Time: at(minutes), SessionID: sessionID}
}

// newSession returns a valid session. It is ready in the instance. Without
// an instance it is stopped.
func newSession(id SessionID, instanceID InstanceID) Session {
	session := Session{ID: id, WorkDir: workDirA, State: StateReady, StateSince: at(0), LastSeenAt: at(0), InstanceID: instanceID}
	if instanceID == "" {
		session.State = StateStopped
	}
	return session
}

func newEmptyModel(t *testing.T) *memory {
	t.Helper()
	m, err := newMemory(nil, nil, nil)
	require.NoError(t, err)
	return m
}

func newModelWithLiveSession(t *testing.T, ticketID TicketID) *memory {
	t.Helper()
	m := newEmptyModel(t)
	if ticketID != NoTicket {
		require.NoError(t, m.AddTicket(Ticket{ID: ticketID, Title: "title of " + string(ticketID), Type: "Bug"}))
	}
	require.NoError(t, m.StartSession(sessionA, workDirA, ticketID, "", instanceA, at(0)))
	requireInvariants(t, m)
	return m
}

func requireSession(t *testing.T, m *memory, id SessionID) Session {
	t.Helper()
	session, found := m.Session(id)
	require.True(t, found, "session %q", id)
	return session
}

func requireInstance(t *testing.T, m *memory, id InstanceID) Instance {
	t.Helper()
	instance, found := m.Instance(id)
	require.True(t, found, "no instance %q", id)
	return instance
}

func instancesOf(sessions ...Session) []Instance {
	var instances []Instance
	for _, session := range sessions {
		if session.IsLive() {
			instances = append(instances, Instance{ID: session.InstanceID, ForegroundSessionID: session.ID})
		}
	}
	return instances
}

func apply(t *testing.T, m *memory, instanceID InstanceID, event SessionEvent) {
	t.Helper()
	require.NoError(t, m.Apply(instanceID, event))
	requireInvariants(t, m)
}

func requireInvariants(t *testing.T, m *memory) {
	t.Helper()
	for _, session := range m.Sessions() {
		require.Equal(t, session.State == StateStopped, !session.IsLive(),
			"session %q is %s with instance %q", session.ID, session.State, session.InstanceID)
		if !session.IsFree() {
			_, found := m.Ticket(session.TicketID)
			require.True(t, found, "session %q has unknown ticket %q", session.ID, session.TicketID)
		}
	}
	require.NoError(t, m.check())
}

func TestStartSessionStoresTheName(t *testing.T) {
	t.Parallel()
	m := newEmptyModel(t)
	require.NoError(t, m.StartSession(sessionA, workDirA, NoTicket, "given", instanceA, at(0)))
	require.Equal(t, "given", requireSession(t, m, sessionA).Name)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(0)))
	require.Empty(t, requireSession(t, m, sessionB).Name)
}

func TestPromptOfClaudeCodeIsNeverTheDisplayName(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1), PromptHead: "<task-notification> done"})
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 2), PromptHead: `<agent-message from="x"> hi`})
	require.Empty(t, requireSession(t, m, sessionA).DisplayName())
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 3), PromptHead: "typed prompt"})
	require.Equal(t, "typed prompt", requireSession(t, m, sessionA).DisplayName())
}

func TestDisplayNameIsTheNameOrElseTheFirstPrompt(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 1), PromptHead: "first prompt"})
	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 2), PromptHead: "second prompt"})
	require.Equal(t, "first prompt", requireSession(t, m, sessionA).DisplayName())

	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 3), SessionName: "named"})
	require.Equal(t, "named", requireSession(t, m, sessionA).DisplayName())

	apply(t, m, instanceA, PromptSubmittedEvent{EventHeader: headerWithState(StateWorking, sessionA, 4)})
	require.Equal(t, "named", requireSession(t, m, sessionA).DisplayName())
}

func TestPrioritiesRiseFromMinorToBlocker(t *testing.T) {
	t.Parallel()
	for lower := range Priorities {
		for higher := lower + 1; higher < len(Priorities); higher++ {
			require.Negative(t, ComparePriorities(Priorities[lower], Priorities[higher]))
			require.Positive(t, ComparePriorities(Priorities[higher], Priorities[lower]))
		}
		require.Negative(t, ComparePriorities(NoPriority, Priorities[lower]))
	}
}

func TestSessionWithoutPriorityHasTheDefault(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.Equal(t, DefaultPriority, m.EffectivePriority(requireSession(t, m, sessionA)))
}

func TestFreeSessionUsesItsOwnPriority(t *testing.T) {
	t.Parallel()
	for _, priority := range Priorities {
		session := newSession(sessionA, instanceA)
		session.Priority = priority
		m, err := newMemory(nil, instancesOf(session), []Session{session})
		require.NoError(t, err)
		require.Equal(t, priority, m.EffectivePriority(requireSession(t, m, sessionA)))
	}
}

func TestPriorityValidateRejectsAnUnknownValue(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, Priority("urgent").Validate(), ErrUnknownPriority)
	for _, priority := range append([]Priority{NoPriority}, Priorities...) {
		require.NoError(t, priority.Validate())
	}
}

func TestTicketPriorityBeatsTheSessionPriority(t *testing.T) {
	t.Parallel()
	ticket := Ticket{ID: ticketA, Title: "fix it", Type: "Bug", Priority: PriorityBlocker}
	session := newSession(sessionA, instanceA)
	session.TicketID, session.Priority = ticketA, PriorityMinor
	m, err := newMemory([]Ticket{ticket}, instancesOf(session), []Session{session})
	require.NoError(t, err)
	require.Equal(t, PriorityBlocker, m.EffectivePriority(requireSession(t, m, sessionA)))
}

func TestTicketWithoutPriorityLeavesTheSessionPriority(t *testing.T) {
	t.Parallel()
	ticket := Ticket{ID: ticketA, Title: "fix it", Type: "Bug"}
	for _, priority := range Priorities {
		session := newSession(sessionA, instanceA)
		session.TicketID, session.Priority = ticketA, priority
		m, err := newMemory([]Ticket{ticket}, instancesOf(session), []Session{session})
		require.NoError(t, err)
		require.Equal(t, priority, m.EffectivePriority(requireSession(t, m, sessionA)))
	}
	m := newModelWithLiveSession(t, ticketA)
	require.Equal(t, DefaultPriority, m.EffectivePriority(requireSession(t, m, sessionA)))
}

func newUnreadSession(id SessionID, state SessionState) Session {
	session := newSession(id, InstanceID("instance-"+id))
	session.State, session.StateSince, session.LastSeenAt = state, at(2), at(1)
	return session
}

func TestAttentionCountsAskingAlwaysAndReadyOnlyWhenUnread(t *testing.T) {
	t.Parallel()
	read := func(state SessionState) Session {
		session := newUnreadSession("s", state)
		session.MarkSeen(at(3))
		return session
	}
	stopped := newSession("s", "")
	stopped.StateSince = at(1)
	cases := map[string]struct {
		session Session
		want    AttentionCounts
	}{
		"unread asking":  {session: newUnreadSession("s", StateAsking), want: AttentionCounts{Asking: 1}},
		"read asking":    {session: read(StateAsking), want: AttentionCounts{Asking: 1}},
		"unread ready":   {session: newUnreadSession("s", StateReady), want: AttentionCounts{UnreadReady: 1}},
		"read ready":     {session: read(StateReady)},
		"unread working": {session: newUnreadSession("s", StateWorking)},
		"unread waiting": {session: newUnreadSession("s", StateWaiting)},
		"stopped":        {session: stopped},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, err := newMemory(nil, instancesOf(testCase.session), []Session{testCase.session})
			require.NoError(t, err)
			require.Equal(t, testCase.want, m.AttentionCounts())
		})
	}
}

func TestAttentionCountsAddUpOverSessions(t *testing.T) {
	t.Parallel()
	var sessions []Session
	for i, state := range []SessionState{StateAsking, StateAsking, StateReady, StateReady, StateReady} {
		sessions = append(sessions, newUnreadSession(SessionID(rune('a'+i)), state))
	}
	m, err := newMemory(nil, instancesOf(sessions...), sessions)
	require.NoError(t, err)
	require.Equal(t, AttentionCounts{Asking: 2, UnreadReady: 3}, m.AttentionCounts())
}

func TestAttentionCountsLeaveOutTheSessionsOfExcludedInstances(t *testing.T) {
	t.Parallel()
	sessions := []Session{
		newUnreadSession("asking", StateAsking),
		newUnreadSession("other-asking", StateAsking),
		newUnreadSession("ready", StateReady),
		newUnreadSession("other-ready", StateReady),
	}
	m, err := newMemory(nil, instancesOf(sessions...), sessions)
	require.NoError(t, err)
	all := m.AttentionCounts()
	require.Equal(t, AttentionCounts{Asking: 1, UnreadReady: 2}, m.AttentionCounts("instance-asking"))
	require.Equal(t, AttentionCounts{Asking: 2, UnreadReady: 1}, m.AttentionCounts("instance-ready"))
	require.Equal(t, AttentionCounts{Asking: 1, UnreadReady: 1}, m.AttentionCounts("instance-asking", "instance-ready"))
	require.Equal(t, all, m.AttentionCounts("instance-unknown"))
}

func TestAttentionCountsLeaveOutTheParkedSessions(t *testing.T) {
	t.Parallel()
	parkedAsking, parkedReady := newUnreadSession("a", StateAsking), newUnreadSession("b", StateReady)
	parkedAsking.Park(at(3))
	parkedReady.Park(at(3))
	sessions := []Session{parkedAsking, parkedReady, newUnreadSession("c", StateAsking)}
	require.Equal(t, AttentionCounts{Asking: 1}, CountAttention(sessions))
	parkedAsking.Unpark()
	require.Equal(t, AttentionCounts{Asking: 1}, CountAttention([]Session{parkedAsking}))
}

func TestValidateRejectsASessionWhoseFieldsDoNotFit(t *testing.T) {
	t.Parallel()
	require.NoError(t, newSession(sessionA, instanceA).Validate())
	require.NoError(t, newSession(sessionA, "").Validate())
	for name, test := range map[string]struct {
		change func(*Session)
		want   error
	}{
		"no ID":                       {func(s *Session) { s.ID = "" }, ErrMissingInput},
		"stopped and live":            {func(s *Session) { s.State = StateStopped }, ErrInvalidSession},
		"ready without an instance":   {func(s *Session) { s.InstanceID = "" }, ErrInvalidSession},
		"unknown state":               {func(s *Session) { s.State = "sleeping" }, ErrInvalidSession},
		"live after a stop in a turn": {func(s *Session) { s.HasStoppedDuringTurn = true }, ErrInvalidSession},
		"unknown priority":            {func(s *Session) { s.Priority = "urgent" }, ErrInvalidSession},
		"unknown priority, own error": {func(s *Session) { s.Priority = "urgent" }, ErrUnknownPriority},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			session := newSession(sessionA, instanceA)
			test.change(&session)
			require.ErrorIs(t, session.Validate(), test.want)
		})
	}
}

func newPendingSession(t *testing.T, ticketID TicketID) Session {
	t.Helper()
	session, err := NewPendingSession(sessionA, workDirA, ticketID, "given", "do it", sessionB, at(1))
	require.NoError(t, err)
	return session
}

func TestValidateRejectsAPendingSessionWhoseFieldsDoNotFit(t *testing.T) {
	t.Parallel()
	require.NoError(t, newPendingSession(t, NoTicket).Validate())
	for name, change := range map[string]func(*Session){
		"with an instance":         func(s *Session) { s.InstanceID = instanceA },
		"without a work directory": func(s *Session) { s.WorkDir = "" },
		"after a stop in a turn":   func(s *Session) { s.HasStoppedDuringTurn = true },
	} {
		session := newPendingSession(t, NoTicket)
		change(&session)
		require.ErrorIs(t, session.Validate(), ErrInvalidSession, name)
	}
}

func TestPendingSessionKnowsWhoAddedItAndWhen(t *testing.T) {
	t.Parallel()
	session := newPendingSession(t, NoTicket)
	require.Equal(t, sessionB, session.CreatorSessionID)
	require.Equal(t, at(1), session.CreatedAt)
	_, err := session.StartPending(instanceA, at(2))
	require.NoError(t, err)
	session.stop(at(3))
	require.Equal(t, sessionB, session.CreatorSessionID)
	require.Equal(t, at(1), session.CreatedAt)

	session.CreatedAt = time.Time{}
	require.ErrorIs(t, session.Validate(), ErrInvalidSession)
	session.CreatorSessionID = ""
	require.NoError(t, session.Validate())
}

func TestNewPendingSessionRejectsMissingInput(t *testing.T) {
	t.Parallel()
	_, err := NewPendingSession("", workDirA, NoTicket, "", "", "", at(1))
	require.ErrorIs(t, err, ErrMissingInput)
	_, err = NewPendingSession(sessionA, "", NoTicket, "", "", "", at(1))
	require.ErrorIs(t, err, ErrMissingInput)
}

func TestPendingSessionWithoutANameShowsTheStartOfItsPrompt(t *testing.T) {
	t.Parallel()
	for prompt, want := range map[string]string{
		"":                              "",
		" \n\t\n":                       "",
		"\n  fix the build \nthen stop": "fix the build",
		strings.Repeat("ё", MaxPromptHeadRunes+5): strings.Repeat("ё", MaxPromptHeadRunes),
	} {
		session, err := NewPendingSession(sessionA, workDirA, NoTicket, "", prompt, "", at(1))
		require.NoError(t, err)
		require.Equal(t, want, session.DisplayName())
		require.Equal(t, prompt, session.InitialPrompt)
	}
	require.Equal(t, "given", newPendingSession(t, NoTicket).DisplayName())
}

func TestPendingSessionIsNotLiveAndNeedsNoAttention(t *testing.T) {
	t.Parallel()
	pending := newPendingSession(t, NoTicket)
	require.False(t, pending.IsLive())
	require.False(t, pending.IsUnread())
	require.Equal(t, AttentionCounts{}, CountAttention([]Session{pending}))
}

func TestStartedPendingSessionKeepsItsData(t *testing.T) {
	t.Parallel()
	session := newPendingSession(t, ticketA)
	_, err := session.StartPending("", at(2))
	require.ErrorIs(t, err, ErrMissingInput)
	want := session
	want.State, want.StateSince, want.LastSeenAt, want.InstanceID = StateReady, at(2), at(2), instanceA
	instance, err := session.StartPending(instanceA, at(2))
	require.NoError(t, err)
	require.Equal(t, want, session)
	require.NoError(t, session.Validate())
	require.Equal(t, Instance{ID: instanceA, ForegroundSessionID: sessionA, IsPendingStart: true}, instance)
}

func TestOnlyAPendingSessionStartsAsPendingAndItDoesNotResume(t *testing.T) {
	t.Parallel()
	for _, session := range []Session{newSession(sessionA, ""), newSession(sessionA, instanceA)} {
		before := session
		_, err := session.StartPending(instanceB, at(2))
		require.ErrorIs(t, err, ErrInvalidSession)
		require.Equal(t, before, session)
	}
	pending := newPendingSession(t, NoTicket)
	before := pending
	_, err := pending.Resume(instanceB, at(2))
	require.ErrorIs(t, err, ErrInvalidSession)
	require.Equal(t, before, pending)
}

func TestPendingSessionsStartByPriorityAndThenByAge(t *testing.T) {
	t.Parallel()
	summary := func(id SessionID, own, ticket Priority, pendingSince, ticketCreatedAt time.Time) SessionSummary {
		session := newPendingSession(t, NoTicket)
		session.ID, session.Priority, session.StateSince = id, own, pendingSince
		return SessionSummary{Session: session, TicketPriority: ticket, TicketCreatedAt: ticketCreatedAt}
	}
	pending := PendingSessions([]SessionSummary{
		summary("minor", NoPriority, PriorityMinor, at(0), at(0)),
		summary("new ticket", NoPriority, PriorityMajor, at(10), at(9)),
		summary("no ticket time", NoPriority, NoPriority, at(8), time.Time{}),
		{Session: newSession("live", instanceA), TicketPriority: PriorityBlocker},
		{Session: newSession("stopped", ""), TicketPriority: PriorityBlocker},
		summary("old ticket", NoPriority, PriorityMajor, at(20), at(7)),
		summary("own blocker", PriorityBlocker, NoPriority, at(30), time.Time{}),
		summary("ticket beats own", PriorityBlocker, PriorityCritical, at(1), at(1)),
	})
	var ids []SessionID
	for _, summary := range pending {
		ids = append(ids, summary.Session.ID)
	}
	require.Equal(t, []SessionID{"own blocker", "ticket beats own", "old ticket", "no ticket time", "new ticket", "minor"}, ids)
}

func TestValidateRejectsAnInvalidInstance(t *testing.T) {
	t.Parallel()
	require.NoError(t, Instance{ID: instanceA}.Validate())
	require.ErrorIs(t, Instance{}.Validate(), ErrMissingInput)
	require.ErrorIs(t, Instance{ID: instanceA, LogOffset: -1}.Validate(), ErrInvalidInstance)
}

func TestNewSessionRejectsMissingInput(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.ErrorIs(t, m.StartSession("", workDirA, NoTicket, "", instanceB, at(1)), ErrMissingInput)
	require.ErrorIs(t, m.StartSession(sessionB, "", NoTicket, "", instanceB, at(1)), ErrMissingInput)
	require.ErrorIs(t, m.StartSession(sessionB, workDirA, NoTicket, "", "", at(1)), ErrMissingInput)
}

func TestOnlyAStoppedSessionResumes(t *testing.T) {
	t.Parallel()
	live := newSession(sessionA, instanceA)
	_, err := live.Resume(instanceB, at(1))
	require.ErrorIs(t, err, ErrInUse)
	require.Equal(t, newSession(sessionA, instanceA), live)

	stopped := newSession(sessionA, "")
	stopped.HasStoppedDuringTurn = true
	_, err = stopped.Resume("", at(2))
	require.ErrorIs(t, err, ErrMissingInput)
	instance, err := stopped.Resume(instanceB, at(2))
	require.NoError(t, err)
	require.NoError(t, stopped.Validate())
	require.Equal(t, instanceB, stopped.InstanceID)
	require.Equal(t, at(2), stopped.LastSeenAt)
	require.Equal(t, Instance{ID: instanceB, ForegroundSessionID: sessionA}, instance)
}

func TestMarkSeenKeepsALaterTime(t *testing.T) {
	t.Parallel()
	session := newSession(sessionA, instanceA)
	session.MarkSeen(at(2))
	session.MarkSeen(at(1))
	require.Equal(t, at(2), session.LastSeenAt)
}

func TestLogOffsetNeverGoesBack(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		next LogOffset
		want LogOffset
		err  error
	}{
		"smaller": {next: 41, want: 42, err: ErrInvalidInstance},
		"equal":   {next: 42, want: 42},
		"larger":  {next: 43, want: 43},
	} {
		instance := Instance{ID: instanceA, LogOffset: 42}
		require.ErrorIs(t, instance.AdvanceLog(test.next), test.err, name)
		require.Equal(t, test.want, instance.LogOffset, name)
	}
}

func TestTicketValidateRejectsUnknownValues(t *testing.T) {
	t.Parallel()
	for _, kind := range append([]TicketKind{""}, TicketKinds...) {
		require.NoError(t, Ticket{ID: ticketA, Kind: kind}.Validate())
	}
	require.ErrorIs(t, Ticket{Title: "no ID"}.Validate(), ErrMissingInput)
	require.ErrorIs(t, Ticket{ID: ticketA, Kind: "chore"}.Validate(), ErrUnknownTicketKind)
	require.ErrorIs(t, Ticket{ID: ticketA, Priority: "urgent"}.Validate(), ErrUnknownPriority)
}

func TestTicketUpdateFollowsTheTimeOfTheTracker(t *testing.T) {
	t.Parallel()
	created, updated := at(1), at(5)
	for name, test := range map[string]struct {
		stored, next time.Time
		applies      bool
	}{
		"newer":                       {updated, updated.Add(time.Millisecond), true},
		"equal":                       {updated, updated, true},
		"older":                       {updated, updated.Add(-time.Millisecond), false},
		"known after unknown":         {time.Time{}, updated, true},
		"unknown after known":         {updated, time.Time{}, false},
		"both unknown":                {time.Time{}, time.Time{}, true},
		"older within a millisecond":  {updated.Add(999 * time.Microsecond), updated, true},
		"another zone, same moment":   {updated, updated.In(time.FixedZone("", 3600)), true},
		"another zone, older moment":  {updated, updated.Add(-time.Second).In(time.FixedZone("", 3600)), false},
		"known before 1970 is no gap": {time.Time{}, time.Unix(-1, 0), true},
	} {
		stored := Ticket{ID: ticketA, Title: "stored", Priority: PriorityMajor, CreatedAt: created, UpdatedAt: test.stored}
		next := Ticket{ID: ticketA, Title: "next", UpdatedAt: test.next}
		want := stored
		if test.applies {
			want = next
			want.CreatedAt = created
		}
		require.Equal(t, want, stored.Update(next), name)
	}
}

func TestTicketWithoutACreationTimeTakesOnlyThatFromOlderData(t *testing.T) {
	t.Parallel()
	stored := Ticket{ID: ticketA, Title: "stored", UpdatedAt: at(5)}
	older := Ticket{ID: ticketA, Title: "older", Type: "Bug", Kind: TicketKindBug, Priority: PriorityMajor, CreatedAt: at(1), UpdatedAt: at(4)}
	want := stored
	want.CreatedAt = older.CreatedAt
	require.Equal(t, want, stored.Update(older))
	older.CreatedAt = at(2)
	require.Equal(t, want, want.Update(older))
}

func TestTicketUpdateTakesAGivenCreationTime(t *testing.T) {
	t.Parallel()
	updated := Ticket{ID: ticketA, CreatedAt: at(1)}.Update(Ticket{ID: ticketA, CreatedAt: at(2)})
	require.Equal(t, at(2), updated.CreatedAt)
}

func TestOnlyThePriorityOfACompleteTicketCanBeMissing(t *testing.T) {
	t.Parallel()
	complete := Ticket{ID: ticketA, Title: "fix it", Type: "Bug", Kind: TicketKindBug, Priority: PriorityMinor, CreatedAt: at(1), UpdatedAt: at(2)}
	require.NoError(t, complete.ValidateComplete())
	for name, test := range map[string]struct {
		change func(*Ticket)
		want   error
	}{
		"no priority":      {func(ticket *Ticket) { ticket.Priority = NoPriority }, nil},
		"no ID":            {func(ticket *Ticket) { ticket.ID = "" }, ErrMissingInput},
		"blank ID":         {func(ticket *Ticket) { ticket.ID = " \t" }, ErrMissingInput},
		"no title":         {func(ticket *Ticket) { ticket.Title = "" }, ErrMissingInput},
		"blank title":      {func(ticket *Ticket) { ticket.Title = "\n" }, ErrMissingInput},
		"no type":          {func(ticket *Ticket) { ticket.Type = "" }, ErrMissingInput},
		"no kind":          {func(ticket *Ticket) { ticket.Kind = "" }, ErrMissingInput},
		"no creation time": {func(ticket *Ticket) { ticket.CreatedAt = time.Time{} }, ErrMissingInput},
		"no update time":   {func(ticket *Ticket) { ticket.UpdatedAt = time.Time{} }, ErrMissingInput},
		"unknown kind":     {func(ticket *Ticket) { ticket.Kind = "chore" }, ErrUnknownTicketKind},
		"unknown priority": {func(ticket *Ticket) { ticket.Priority = "urgent" }, ErrUnknownPriority},
	} {
		ticket := complete
		test.change(&ticket)
		require.ErrorIs(t, ticket.ValidateComplete(), test.want, name)
	}
}

func TestParseTicketIDRemovesOuterSpacesAndKeepsAnyOtherText(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]TicketID{
		"PROJ-1234":          "PROJ-1234",
		" \tPROJ-1234\r\n":   "PROJ-1234",
		"PROJ-1234\u2028":    "PROJ-1234",
		"proj-1234":          "proj-1234",
		"group/project#5":    "group/project#5",
		" a  b ":             "a  b",
		"a{b}":               "a{b}",
		"\u00a0\u0451\u3000": "\u0451",
	} {
		id, err := ParseTicketID(text)
		require.NoError(t, err, "%q", text)
		require.Equal(t, want, id, "%q", text)
	}
}

func TestParseTicketIDRefusesBlankTextAndInvisibleCharacters(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", " ", "\t\n"} {
		_, err := ParseTicketID(text)
		require.ErrorIs(t, err, ErrMissingInput, "%q", text)
	}
	for _, text := range []string{
		"PROJ-1\nPROJ-2", "a\tb", "PROJ-1\x1b[31m", "\x00", "a\x7f", "a\u0085b",
		"PROJ-1\u200b", "\ufeffPROJ-1", "PROJ\u2028-1", "PROJ\u2029-1",
	} {
		_, err := ParseTicketID(text)
		require.ErrorIs(t, err, ErrInvalidTicketID, "%q", text)
	}
}

func TestStoredTicketWithAnIDThatParseTicketIDRefusesStaysValid(t *testing.T) {
	t.Parallel()
	require.NoError(t, Ticket{ID: "a\nb"}.Validate())
}
