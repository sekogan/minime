package watch

import (
	"context"
	"maps"
	"time"

	"github.com/sekogan/minime/internal/model"
)

type fakeStore struct {
	tickets      map[model.TicketID]model.Ticket
	sessions     map[model.SessionID]model.Session
	syncedAt     map[string]time.Time
	addErr       map[model.TicketID]error
	removeErr    error
	beforeUpdate func()
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		tickets:  map[model.TicketID]model.Ticket{},
		sessions: map[model.SessionID]model.Session{},
		syncedAt: map[string]time.Time{},
		addErr:   map[model.TicketID]error{},
	}
}

func (s *fakeStore) Update(_ context.Context, change func() error) error {
	if s.beforeUpdate != nil {
		s.beforeUpdate()
		s.beforeUpdate = nil
	}
	tickets, sessions := maps.Clone(s.tickets), maps.Clone(s.sessions)
	err := change()
	if err != nil {
		s.tickets, s.sessions = tickets, sessions
	}
	return err
}

func (s *fakeStore) SessionSummaries(context.Context) ([]model.SessionSummary, error) {
	var summaries []model.SessionSummary
	for _, session := range s.sessions {
		summaries = append(summaries, model.SessionSummary{Session: session})
	}
	return summaries, nil
}

func (s *fakeStore) SessionByID(_ context.Context, id model.SessionID) (model.Session, error) {
	session, ok := s.sessions[id]
	if !ok {
		return model.Session{}, model.ErrNotFound
	}
	return session, nil
}

func (s *fakeStore) AddSession(_ context.Context, session model.Session) error {
	s.sessions[session.ID] = session
	return session.Validate()
}

func (s *fakeStore) RemoveSession(_ context.Context, id model.SessionID) error {
	if s.removeErr != nil {
		return s.removeErr
	}
	delete(s.sessions, id)
	return nil
}

func (s *fakeStore) AddTicket(_ context.Context, ticket model.Ticket) error {
	if _, ok := s.tickets[ticket.ID]; ok {
		return model.ErrAlreadyExists
	}
	if err := s.addErr[ticket.ID]; err != nil {
		return err
	}
	s.tickets[ticket.ID] = ticket
	return nil
}

func (s *fakeStore) UpdateTicket(_ context.Context, ticket model.Ticket) error {
	stored, ok := s.tickets[ticket.ID]
	if !ok {
		return model.ErrNotFound
	}
	s.tickets[ticket.ID] = stored.Update(ticket)
	return nil
}

func (s *fakeStore) TicketWithSessions(_ context.Context, id model.TicketID) (model.Ticket, []model.Session, error) {
	ticket, ok := s.tickets[id]
	if !ok {
		return model.Ticket{}, nil, model.ErrNotFound
	}
	var sessions []model.Session
	for _, session := range s.sessions {
		if session.TicketID == id {
			sessions = append(sessions, session)
		}
	}
	return ticket, sessions, nil
}

func (s *fakeStore) RemoveTicket(_ context.Context, id model.TicketID) error {
	delete(s.tickets, id)
	return nil
}

func (s *fakeStore) SyncedAt(_ context.Context, name string) (time.Time, error) {
	syncedAt, ok := s.syncedAt[name]
	if !ok {
		return time.Time{}, model.ErrNotFound
	}
	return syncedAt, nil
}

func (s *fakeStore) SetSyncedAt(_ context.Context, name string, syncedAt time.Time) error {
	s.syncedAt[name] = syncedAt
	return nil
}
