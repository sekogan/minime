package picker

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

// fakeStore keeps everything in memory. It checks the first values of a
// test and the values after each write.
type fakeStore struct {
	tickets      map[model.TicketID]model.Ticket
	instances    map[model.InstanceID]model.Instance
	sessions     map[model.SessionID]model.Session
	tails        map[model.SessionID][]model.TranscriptMessage
	writes       int
	version      int64
	isUpdating   bool
	tailErr      error
	bucket       model.StartBucket
	failures     model.StartFailures
	limitsErr    error
	beforeUpdate func()
}

// newFakeStore returns a store with an instance for each live session. The
// first session of an instance is in the foreground.
func newFakeStore(t *testing.T, tickets []model.Ticket, sessions []model.Session) *fakeStore {
	t.Helper()
	s := &fakeStore{
		tickets:   map[model.TicketID]model.Ticket{},
		instances: map[model.InstanceID]model.Instance{},
		sessions:  map[model.SessionID]model.Session{},
		tails:     map[model.SessionID][]model.TranscriptMessage{},
	}
	for _, ticket := range tickets {
		s.tickets[ticket.ID] = ticket
	}
	for _, session := range sessions {
		s.sessions[session.ID] = session
		if _, ok := s.instances[session.InstanceID]; !ok && session.IsLive() {
			s.instances[session.InstanceID] = model.Instance{ID: session.InstanceID, ForegroundSessionID: session.ID}
		}
	}
	require.NoError(t, s.check())
	return s
}

func (s *fakeStore) check() error {
	for _, ticket := range s.tickets {
		if err := ticket.Validate(); err != nil {
			return err
		}
	}
	for _, instance := range s.instances {
		if err := instance.Validate(); err != nil {
			return err
		}
	}
	for id, session := range s.sessions {
		if err := session.Validate(); err != nil {
			return err
		}
		if _, ok := s.tickets[session.TicketID]; !ok && !session.IsFree() {
			return fmt.Errorf("ticket of session %q: %w", id, model.ErrNotFound)
		}
	}
	return nil
}

func (s *fakeStore) save(session model.Session, instance model.Instance) {
	s.sessions[session.ID] = session
	s.instances[instance.ID] = instance
}

func (s *fakeStore) allTickets() []model.Ticket {
	var tickets []model.Ticket
	for _, id := range slices.Sorted(maps.Keys(s.tickets)) {
		tickets = append(tickets, s.tickets[id])
	}
	return tickets
}

func (s *fakeStore) allSessions() []model.Session {
	return s.sessionsWhere(func(model.Session) bool { return true })
}

func (s *fakeStore) linkedSessions(id model.TicketID) []model.Session {
	return s.sessionsWhere(func(session model.Session) bool { return session.TicketID == id })
}

func (s *fakeStore) sessionsWhere(isWanted func(model.Session) bool) []model.Session {
	var sessions []model.Session
	for _, id := range slices.Sorted(maps.Keys(s.sessions)) {
		if isWanted(s.sessions[id]) {
			sessions = append(sessions, s.sessions[id])
		}
	}
	return sessions
}

func (s *fakeStore) foreground(id model.InstanceID) (model.Session, bool) {
	session, ok := s.sessions[s.instances[id].ForegroundSessionID]
	return session, ok
}

func (s *fakeStore) Update(_ context.Context, change func() error) error {
	if s.beforeUpdate != nil {
		s.beforeUpdate()
	}
	before := *s
	s.tickets, s.sessions = maps.Clone(s.tickets), maps.Clone(s.sessions)
	s.isUpdating = true
	err := change()
	s.isUpdating = false
	if err != nil {
		*s = before
	}
	return err
}

func (s *fakeStore) SessionSummaries(context.Context) ([]model.SessionSummary, error) {
	var summaries []model.SessionSummary
	for _, session := range s.allSessions() {
		summaries = append(summaries, model.SessionSummary{Session: session, TicketPriority: s.tickets[session.TicketID].Priority, TicketCreatedAt: s.tickets[session.TicketID].CreatedAt})
	}
	return summaries, nil
}

func (s *fakeStore) StartBucket(context.Context) (model.StartBucket, error) {
	return s.bucket, s.limitsErr
}

func (s *fakeStore) StartFailures(context.Context) (model.StartFailures, error) {
	return s.failures, s.limitsErr
}

func (s *fakeStore) SessionByID(_ context.Context, id model.SessionID) (model.Session, error) {
	return lookUp(s.sessions, id)
}

func (s *fakeStore) ForegroundSession(_ context.Context, id model.InstanceID) (model.Session, error) {
	return lookUp(s.sessions, s.instances[id].ForegroundSessionID)
}

func (s *fakeStore) Instances(context.Context) ([]model.Instance, error) {
	return slices.Collect(maps.Values(s.instances)), nil
}

func (s *fakeStore) TicketSummaries(context.Context) ([]model.TicketSummary, error) {
	var summaries []model.TicketSummary
	for _, ticket := range s.allTickets() {
		summary := model.TicketSummary{Ticket: ticket}
		for _, session := range s.linkedSessions(ticket.ID) {
			summary.SessionCount++
			if session.StateSince.After(summary.LastActivity) {
				summary.LastActivity = session.StateSince
			}
		}
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

func (s *fakeStore) TicketByID(_ context.Context, id model.TicketID) (model.Ticket, error) {
	return lookUp(s.tickets, id)
}

func (s *fakeStore) TicketWithSessions(_ context.Context, id model.TicketID) (model.Ticket, []model.Session, error) {
	ticket, err := lookUp(s.tickets, id)
	return ticket, s.linkedSessions(id), err
}

func (s *fakeStore) WorkDirs(context.Context) ([]model.WorkDirUse, error) {
	var uses []model.WorkDirUse
	for _, session := range s.allSessions() {
		uses = append(uses, model.WorkDirUse{WorkDir: session.WorkDir, TicketID: session.TicketID, LastActivity: session.StateSince})
	}
	return uses, nil
}

func (s *fakeStore) TranscriptTail(_ context.Context, id model.SessionID) ([]model.TranscriptMessage, error) {
	return s.tails[id], s.tailErr
}

func (s *fakeStore) UpdateSession(_ context.Context, session model.Session) error {
	_, err := lookUp(s.sessions, session.ID)
	if err != nil {
		return err
	}
	s.writes++
	s.sessions[session.ID] = session
	return s.check()
}

func (s *fakeStore) RemoveSession(_ context.Context, id model.SessionID) error {
	_, err := lookUp(s.sessions, id)
	if err != nil {
		return err
	}
	s.writes++
	delete(s.sessions, id)
	return nil
}

func (s *fakeStore) UpdateTicketActivity(_ context.Context, ticket model.Ticket) error {
	stored, err := lookUp(s.tickets, ticket.ID)
	if err != nil {
		return err
	}
	s.writes++
	stored.ActivityAt, stored.ExpiredAt = ticket.ActivityAt, ticket.ExpiredAt
	s.tickets[ticket.ID] = stored
	return nil
}

func (s *fakeStore) RemoveTicket(_ context.Context, id model.TicketID) error {
	_, err := lookUp(s.tickets, id)
	if err != nil {
		return err
	}
	if len(s.linkedSessions(id)) > 0 {
		return fmt.Errorf("ticket %q: %w", id, model.ErrInUse)
	}
	s.writes++
	delete(s.tickets, id)
	return nil
}

func lookUp[ID ~string, Value any](values map[ID]Value, id ID) (Value, error) {
	value, ok := values[id]
	if !ok {
		return value, fmt.Errorf("%q: %w", id, model.ErrNotFound)
	}
	return value, nil
}

func (s *fakeStore) Version(context.Context) (int64, error) {
	return s.version, nil
}
