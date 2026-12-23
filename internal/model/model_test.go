package model

import (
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

func newEmptyModel(t *testing.T) *Model {
	t.Helper()
	m, err := New(nil, nil, nil)
	require.NoError(t, err)
	return m
}

func newModelWithLiveSession(t *testing.T, ticketID TicketID) *Model {
	t.Helper()
	m := newEmptyModel(t)
	if ticketID != NoTicket {
		require.NoError(t, m.AddTicket(Ticket{ID: ticketID, Title: "title of " + string(ticketID), Type: "Bug"}))
	}
	require.NoError(t, m.StartSession(sessionA, workDirA, ticketID, "", instanceA, at(0)))
	requireInvariants(t, m)
	return m
}

func requireSession(t *testing.T, m *Model, id SessionID) Session {
	t.Helper()
	session, found := m.Session(id)
	require.True(t, found, "session %q", id)
	return session
}

func requireInstance(t *testing.T, m *Model, id InstanceID) Instance {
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

func apply(t *testing.T, m *Model, instanceID InstanceID, event SessionEvent) {
	t.Helper()
	require.NoError(t, m.Apply(instanceID, event))
	requireInvariants(t, m)
}

func requireInvariants(t *testing.T, m *Model) {
	t.Helper()
	for _, session := range m.Sessions() {
		require.Equal(t, session.State == StateStopped, !session.IsLive(),
			"session %q is %s with instance %q", session.ID, session.State, session.InstanceID)
		if !session.IsFree() {
			_, found := m.Ticket(session.TicketID)
			require.True(t, found, "session %q has unknown ticket %q", session.ID, session.TicketID)
		}
	}
	_, err := New(m.Tickets(), m.Instances(), m.Sessions())
	require.NoError(t, err)
}

func TestNewRejectsAnInconsistentModel(t *testing.T) {
	t.Parallel()
	live := Session{ID: sessionA, WorkDir: workDirA, State: StateReady, InstanceID: instanceA}
	cases := map[string]struct {
		tickets  []Ticket
		sessions []Session
		want     error
	}{
		"duplicate ticket":     {tickets: []Ticket{{ID: ticketA}, {ID: ticketA}}, want: ErrAlreadyExists},
		"ticket without ID":    {tickets: []Ticket{{Title: "x"}}, want: ErrMissingInput},
		"duplicate session":    {sessions: []Session{live, live}, want: ErrAlreadyExists},
		"session without ID":   {sessions: []Session{{State: StateStopped}}, want: ErrMissingInput},
		"unknown ticket":       {sessions: []Session{{ID: sessionA, TicketID: ticketA, State: StateStopped}}, want: ErrNotFound},
		"stopped and live":     {sessions: []Session{{ID: sessionA, State: StateStopped, InstanceID: instanceA}}, want: ErrInvalidSession},
		"ready without window": {sessions: []Session{{ID: sessionA, State: StateReady}}, want: ErrInvalidSession},
		"unknown state":        {sessions: []Session{{ID: sessionA, State: "sleeping"}}, want: ErrInvalidSession},
		"dialog while ready": {
			sessions: []Session{{ID: sessionA, State: StateReady, StateBeforeDialog: StateWorking, InstanceID: instanceA}},
			want:     ErrInvalidSession,
		},
		"asking before dialog": {
			sessions: []Session{{ID: sessionA, State: StateAsking, StateBeforeDialog: StateAsking, InstanceID: instanceA}},
			want:     ErrInvalidSession,
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := New(testCase.tickets, []Instance{{ID: instanceA}}, testCase.sessions)
			require.ErrorIs(t, err, testCase.want)
		})
	}
}

func TestStartSessionStoresTheName(t *testing.T) {
	t.Parallel()
	m := newEmptyModel(t)
	require.NoError(t, m.StartSession(sessionA, workDirA, NoTicket, "given", instanceA, at(0)))
	require.Equal(t, "given", requireSession(t, m, sessionA).Name)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(0)))
	require.Empty(t, requireSession(t, m, sessionB).Name)
}

func TestLookupReturnsACopy(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	session := requireSession(t, m, sessionA)
	session.State = StateAsking
	sessions := m.Sessions()
	sessions[0].State = StateAsking
	require.Equal(t, StateReady, requireSession(t, m, sessionA).State)
}

func TestLookupsSplitSessionsByTicketAndInstance(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
	m.StopSessionsNotIn([]InstanceID{instanceA}, at(2))
	requireInvariants(t, m)

	require.Equal(t, []SessionID{sessionA}, sessionIDs(m.SessionsByTicket(ticketA)))
	require.Equal(t, []SessionID{sessionB}, sessionIDs(m.FreeSessions()))
	require.Equal(t, []SessionID{sessionA}, sessionIDs(m.LiveSessions()))
	require.Empty(t, m.SessionsByTicket(NoTicket))
	session, found := m.ForegroundSession(instanceA)
	require.True(t, found)
	require.Equal(t, sessionA, session.ID)
	_, found = m.ForegroundSession(instanceB)
	require.False(t, found)
	require.True(t, requireSession(t, m, sessionB).IsFree())
	require.False(t, requireSession(t, m, sessionA).IsFree())
}

func sessionIDs(sessions []Session) []SessionID {
	ids := make([]SessionID, 0, len(sessions))
	for _, session := range sessions {
		ids = append(ids, session.ID)
	}
	return ids
}

func TestPromptOfClaudeCodeIsNeverTheDisplayName(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionA, 1), PromptHead: "<task-notification> done"})
	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionA, 2), PromptHead: `<agent-message from="x"> hi`})
	require.Empty(t, requireSession(t, m, sessionA).DisplayName())
	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionA, 3), PromptHead: "typed prompt"})
	require.Equal(t, "typed prompt", requireSession(t, m, sessionA).DisplayName())
}

func TestDisplayNameIsTheNameOrElseTheFirstPrompt(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionA, 1), PromptHead: "first prompt"})
	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionA, 2), PromptHead: "second prompt"})
	require.Equal(t, "first prompt", requireSession(t, m, sessionA).DisplayName())

	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionA, 3), SessionName: "named"})
	require.Equal(t, "named", requireSession(t, m, sessionA).DisplayName())

	apply(t, m, instanceA, WorkStartedEvent{EventHeader: header(sessionA, 4)})
	require.Equal(t, "named", requireSession(t, m, sessionA).DisplayName())
}

func TestAddTicketReplacesTheStoredTicket(t *testing.T) {
	t.Parallel()
	m := newEmptyModel(t)
	require.NoError(t, m.AddTicket(Ticket{ID: ticketA, Title: "first", Type: "Bug"}))
	second := Ticket{ID: ticketA, Title: "second", Type: "Task", Kind: TicketKindTask, Priority: PriorityMinor}
	require.NoError(t, m.AddTicket(second))
	ticket, found := m.Ticket(ticketA)
	require.True(t, found)
	require.Equal(t, second, ticket)
	require.ErrorIs(t, m.AddTicket(Ticket{Title: "no ID"}), ErrMissingInput)
}

func TestUpdateTicketReplacesTheJiraData(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	fresh := Ticket{ID: ticketA, Title: "fresh", Type: "Task", Kind: TicketKindTask, Priority: PriorityBlocker}
	require.NoError(t, m.UpdateTicket(fresh))
	ticket, found := m.Ticket(ticketA)
	require.True(t, found)
	require.Equal(t, fresh, ticket)
	require.Equal(t, ticketA, requireSession(t, m, sessionA).TicketID)
	requireInvariants(t, m)
}

func TestUpdateTicketRejectsAnUnknownTicket(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	require.ErrorIs(t, m.UpdateTicket(Ticket{ID: ticketB, Title: "fresh"}), ErrNotFound)
	_, found := m.Ticket(ticketB)
	require.False(t, found)
	require.ErrorIs(t, m.UpdateTicket(Ticket{Title: "no ID"}), ErrMissingInput)
}

func TestUpdateTicketRejectsAnUnknownPriority(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	before, _ := m.Ticket(ticketA)
	require.ErrorIs(t, m.UpdateTicket(Ticket{ID: ticketA, Title: "fresh", Priority: "urgent"}), ErrUnknownPriority)
	after, _ := m.Ticket(ticketA)
	require.Equal(t, before, after)
}

func TestRemoveTicketRemovesOnlyATicketWithoutSessions(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	m.StopSessionsNotIn(nil, at(1))
	require.NoError(t, m.AddTicket(Ticket{ID: ticketB, Title: "unused", Type: "Task"}))

	require.ErrorIs(t, m.RemoveTicket(ticketA), ErrInUse, "a stopped session still holds its ticket")
	require.NoError(t, m.RemoveTicket(ticketB))
	requireInvariants(t, m)
	_, found := m.Ticket(ticketB)
	require.False(t, found)
	_, found = m.Ticket(ticketA)
	require.True(t, found)

	require.ErrorIs(t, m.RemoveTicket(ticketB), ErrNotFound)
	require.ErrorIs(t, m.RemoveTicket(NoTicket), ErrMissingInput)
}

func TestStartSessionRejectsMissingOrConflictingInput(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.ErrorIs(t, m.StartSession("", workDirA, NoTicket, "", instanceB, at(1)), ErrMissingInput)
	require.ErrorIs(t, m.StartSession(sessionB, "", NoTicket, "", instanceB, at(1)), ErrMissingInput)
	require.ErrorIs(t, m.StartSession(sessionB, workDirA, NoTicket, "", "", at(1)), ErrMissingInput)
	require.ErrorIs(t, m.StartSession(sessionB, workDirA, ticketB, "", instanceB, at(1)), ErrNotFound)
	require.ErrorIs(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceA, at(1)), ErrAlreadyExists)
	require.ErrorIs(t, m.StartSession(sessionA, workDirA, NoTicket, "", instanceB, at(1)), ErrAlreadyExists)
	requireInvariants(t, m)
	require.Len(t, m.Sessions(), 1)
}

func TestResumeNeverGivesASessionASecondInstance(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.ResumeSession(sessionA, instanceB, at(1)))
	require.Equal(t, instanceA, requireSession(t, m, sessionA).InstanceID)
	_, found := m.ForegroundSession(instanceB)
	require.False(t, found)
	require.ErrorIs(t, m.ResumeSession(sessionB, instanceB, at(1)), ErrNotFound)
}

func TestResumeOfAStoppedSessionGivesItANewInstance(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, ticketA)
	require.NoError(t, m.AdvanceLog(instanceA, 100))
	m.StopSessionsNotIn(nil, at(1))
	require.NoError(t, m.ResumeSession(sessionA, instanceB, at(2)))
	requireInvariants(t, m)
	session := requireSession(t, m, sessionA)
	require.Equal(t, instanceB, session.InstanceID)
	require.Equal(t, ticketA, session.TicketID)
	require.Zero(t, requireInstance(t, m, instanceB).LogOffset)
	require.NotEqual(t, StateStopped, session.State)
}

func TestMarkSeenRejectsAnUnknownSession(t *testing.T) {
	t.Parallel()
	m := newEmptyModel(t)
	require.ErrorIs(t, m.MarkSeen(sessionA, at(0)), ErrNotFound)
}

func TestAdvanceLogMovesTheOffsetOfTheInstance(t *testing.T) {
	t.Parallel()
	m := newModelWithLiveSession(t, NoTicket)
	require.NoError(t, m.AdvanceLog(instanceA, 42))
	require.NoError(t, m.AdvanceLog(instanceB, 7))
	require.Equal(t, LogOffset(42), requireInstance(t, m, instanceA).LogOffset)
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
		session := Session{ID: sessionA, WorkDir: workDirA, State: StateReady, InstanceID: instanceA, Priority: priority}
		m, err := New(nil, instancesOf(session), []Session{session})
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

func TestNewRejectsASessionWithAnUnknownPriority(t *testing.T) {
	t.Parallel()
	session := Session{ID: sessionA, WorkDir: workDirA, State: StateReady, InstanceID: instanceA, Priority: "urgent"}
	_, err := New(nil, instancesOf(session), []Session{session})
	require.ErrorIs(t, err, ErrInvalidSession)
}

func TestTicketPriorityBeatsTheSessionPriority(t *testing.T) {
	t.Parallel()
	ticket := Ticket{ID: ticketA, Title: "fix it", Type: "Bug", Priority: PriorityBlocker}
	session := Session{ID: sessionA, TicketID: ticketA, WorkDir: workDirA, State: StateReady, InstanceID: instanceA, Priority: PriorityMinor}
	m, err := New([]Ticket{ticket}, instancesOf(session), []Session{session})
	require.NoError(t, err)
	require.Equal(t, PriorityBlocker, m.EffectivePriority(requireSession(t, m, sessionA)))
}

func TestTicketWithoutPriorityLeavesTheSessionPriority(t *testing.T) {
	t.Parallel()
	ticket := Ticket{ID: ticketA, Title: "fix it", Type: "Bug"}
	for _, priority := range Priorities {
		session := Session{ID: sessionA, TicketID: ticketA, WorkDir: workDirA, State: StateReady, InstanceID: instanceA, Priority: priority}
		m, err := New([]Ticket{ticket}, instancesOf(session), []Session{session})
		require.NoError(t, err)
		require.Equal(t, priority, m.EffectivePriority(requireSession(t, m, sessionA)))
	}
	m := newModelWithLiveSession(t, ticketA)
	require.Equal(t, DefaultPriority, m.EffectivePriority(requireSession(t, m, sessionA)))
}

func TestUnknownTicketKindIsRejectedAndAnEmptyOneIsNot(t *testing.T) {
	t.Parallel()
	for _, kind := range append([]TicketKind{""}, TicketKinds...) {
		ticket := Ticket{ID: ticketA, Kind: kind}
		m, err := New([]Ticket{ticket}, nil, nil)
		require.NoError(t, err)
		require.NoError(t, m.AddTicket(ticket))
		require.NoError(t, m.UpdateTicket(ticket))
	}

	unknown := Ticket{ID: ticketA, Title: "fresh", Kind: "chore"}
	_, err := New([]Ticket{unknown}, nil, nil)
	require.ErrorIs(t, err, ErrUnknownTicketKind)
	m := newModelWithLiveSession(t, ticketA)
	before := m.Tickets()
	require.ErrorIs(t, m.UpdateTicket(unknown), ErrUnknownTicketKind)
	unknown.ID = ticketB
	require.ErrorIs(t, m.AddTicket(unknown), ErrUnknownTicketKind)
	require.Equal(t, before, m.Tickets())
}

func TestNewRejectsATicketWithAnUnknownPriority(t *testing.T) {
	t.Parallel()
	_, err := New([]Ticket{{ID: ticketA, Title: "fix it", Type: "Bug", Priority: "urgent"}}, nil, nil)
	require.ErrorIs(t, err, ErrUnknownPriority)
}

func TestAddTicketRejectsAnUnknownPriority(t *testing.T) {
	t.Parallel()
	m := newEmptyModel(t)
	require.ErrorIs(t, m.AddTicket(Ticket{ID: ticketA, Title: "fix it", Type: "Bug", Priority: "urgent"}), ErrUnknownPriority)
	_, found := m.Ticket(ticketA)
	require.False(t, found)
}

func TestAttentionCountsAskingAlwaysAndReadyOnlyWhenUnread(t *testing.T) {
	t.Parallel()
	read := func(id SessionID, state SessionState) Session {
		return Session{ID: id, State: state, StateSince: at(1), LastSeenAt: at(2), InstanceID: InstanceID("instance-" + id)}
	}
	unread := func(id SessionID, state SessionState) Session {
		return Session{ID: id, State: state, StateSince: at(2), LastSeenAt: at(1), InstanceID: InstanceID("instance-" + id)}
	}
	cases := map[string]struct {
		session Session
		want    AttentionCounts
	}{
		"unread asking":  {session: unread("s", StateAsking), want: AttentionCounts{Asking: 1}},
		"read asking":    {session: read("s", StateAsking), want: AttentionCounts{Asking: 1}},
		"unread ready":   {session: unread("s", StateReady), want: AttentionCounts{UnreadReady: 1}},
		"read ready":     {session: read("s", StateReady)},
		"unread working": {session: unread("s", StateWorking)},
		"unread waiting": {session: unread("s", StateWaiting)},
		"stopped":        {session: Session{ID: "s", State: StateStopped, StateSince: at(2), LastSeenAt: at(1)}},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, err := New(nil, instancesOf(testCase.session), []Session{testCase.session})
			require.NoError(t, err)
			require.Equal(t, testCase.want, m.AttentionCounts())
		})
	}
}

func TestAttentionCountsAddUpOverSessions(t *testing.T) {
	t.Parallel()
	var sessions []Session
	for i, state := range []SessionState{StateAsking, StateAsking, StateReady, StateReady, StateReady} {
		id := SessionID(string(rune('a' + i)))
		sessions = append(sessions, Session{ID: id, State: state, StateSince: at(2), LastSeenAt: at(1), InstanceID: InstanceID(id)})
	}
	m, err := New(nil, instancesOf(sessions...), sessions)
	require.NoError(t, err)
	require.Equal(t, AttentionCounts{Asking: 2, UnreadReady: 3}, m.AttentionCounts())
}

func TestAttentionCountsLeaveOutTheSessionsOfExcludedInstances(t *testing.T) {
	t.Parallel()
	unread := func(id SessionID, state SessionState) Session {
		return Session{ID: id, State: state, StateSince: at(2), LastSeenAt: at(1), InstanceID: InstanceID("instance-" + id)}
	}
	sessions := []Session{
		unread("asking", StateAsking),
		unread("other-asking", StateAsking),
		unread("ready", StateReady),
		unread("other-ready", StateReady),
	}
	m, err := New(nil, instancesOf(sessions...), sessions)
	require.NoError(t, err)
	all := m.AttentionCounts()
	require.Equal(t, AttentionCounts{Asking: 1, UnreadReady: 2}, m.AttentionCounts("instance-asking"))
	require.Equal(t, AttentionCounts{Asking: 2, UnreadReady: 1}, m.AttentionCounts("instance-ready"))
	require.Equal(t, AttentionCounts{Asking: 1, UnreadReady: 1}, m.AttentionCounts("instance-asking", "instance-ready"))
	require.Equal(t, all, m.AttentionCounts("instance-unknown"))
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
		"ready with an open dialog":   {func(s *Session) { s.StateBeforeDialog = StateWorking }, ErrInvalidSession},
		"asking before the dialog":    {func(s *Session) { s.State, s.StateBeforeDialog = StateAsking, StateAsking }, ErrInvalidSession},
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

func TestValidateRejectsAnInvalidInstance(t *testing.T) {
	t.Parallel()
	require.NoError(t, Instance{ID: instanceA}.Validate())
	require.ErrorIs(t, Instance{}.Validate(), ErrMissingInput)
	require.ErrorIs(t, Instance{ID: instanceA, LogOffset: -1}.Validate(), ErrInvalidInstance)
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
