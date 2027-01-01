package track

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var errBrokenReference = errors.New("broken reference")

// fakeStore keeps everything in memory. It checks the first values of a
// test and the values after each write. It checks the references as the
// store does. In an Update that is after the last write.
type fakeStore struct {
	tickets   map[model.TicketID]model.Ticket
	instances map[model.InstanceID]model.Instance
	sessions  map[model.SessionID]model.Session
	tails     map[model.SessionID][]model.TranscriptMessage
	failures  model.StartFailures
	// userFacingErrors holds what fakeErrorLog recorded. batches counts its calls
	// with errors.
	userFacingErrors []model.UserFacingError
	batches          int
	updates          int
	// pendingReads counts the calls of PendingByCreator. readSessionIDs holds
	// the ID of each call of SessionByID.
	pendingReads   int
	readSessionIDs []model.SessionID
	// writes names the object of each write.
	writes []string
	// sessionErr fails each read of one session. ticketErr fails each read of
	// one ticket. writeErr fails each write. commitErr fails the end of an
	// Update.
	sessionErr  error
	ticketErr   error
	writeErr    error
	commitErr   error
	isUpdating  bool
	afterUpdate func()
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		tickets:   map[model.TicketID]model.Ticket{},
		instances: map[model.InstanceID]model.Instance{},
		sessions:  map[model.SessionID]model.Session{},
		tails:     map[model.SessionID][]model.TranscriptMessage{},
	}
}

// newSession returns a valid session. It is ready in the instance. Without
// an instance it is stopped.
func newSession(id model.SessionID, instanceID model.InstanceID) model.Session {
	session := model.Session{ID: id, WorkDir: workDir, State: model.StateReady, StateSince: at(0), LastSeenAt: at(0), InstanceID: instanceID}
	if instanceID == "" {
		session.State = model.StateStopped
	}
	return session
}

// put stores an instance and its sessions before a test starts.
func (s *fakeStore) put(t *testing.T, instance model.Instance, sessions ...model.Session) {
	t.Helper()
	s.instances[instance.ID] = instance
	for _, session := range sessions {
		s.sessions[session.ID] = session
	}
	require.NoError(t, s.checkReferences())
	require.NoError(t, s.checkValues())
}

func (s *fakeStore) Update(_ context.Context, change func() error) error {
	s.updates++
	before := *s
	s.tickets, s.instances = maps.Clone(s.tickets), maps.Clone(s.instances)
	s.sessions, s.tails = maps.Clone(s.sessions), maps.Clone(s.tails)
	s.isUpdating = true
	err := change()
	s.isUpdating = false
	if err == nil {
		err = cmp.Or(s.commitErr, s.checkReferences())
	}
	if err != nil {
		*s = before
	}
	if s.afterUpdate != nil {
		afterUpdate := s.afterUpdate
		s.afterUpdate = nil
		afterUpdate()
	}
	return err
}

func (s *fakeStore) wrote(kind string, id any) error {
	s.writes = append(s.writes, fmt.Sprintf("%s %v", kind, id))
	err := cmp.Or(s.writeErr, s.checkValues())
	if err != nil || s.isUpdating {
		return err
	}
	return s.checkReferences()
}

func (s *fakeStore) Instances(context.Context) ([]model.Instance, error) {
	var instances []model.Instance
	for _, id := range slices.Sorted(maps.Keys(s.instances)) {
		instances = append(instances, s.instances[id])
	}
	return instances, nil
}

func (s *fakeStore) LiveSessions(context.Context) ([]model.Session, error) {
	var live []model.Session
	for _, id := range slices.Sorted(maps.Keys(s.sessions)) {
		if s.sessions[id].IsLive() {
			live = append(live, s.sessions[id])
		}
	}
	return live, nil
}

func (s *fakeStore) PendingByCreator(context.Context) (map[model.SessionID]int, error) {
	s.pendingReads++
	counts := map[model.SessionID]int{}
	for _, session := range s.sessions {
		if session.State == model.StatePending {
			counts[session.CreatorSessionID]++
		}
	}
	return counts, nil
}

func (s *fakeStore) StartFailures(context.Context) (model.StartFailures, error) {
	return s.failures, nil
}

func (s *fakeStore) UpdateStartFailures(_ context.Context, failures model.StartFailures) error {
	s.failures = failures
	return s.wrote("failures", failures.Count)
}

func (s *fakeStore) TicketByID(_ context.Context, id model.TicketID) (model.Ticket, error) {
	if s.ticketErr != nil {
		return model.Ticket{}, s.ticketErr
	}
	return lookUp(s.tickets, id)
}

func (s *fakeStore) TicketWithSessions(ctx context.Context, id model.TicketID) (model.Ticket, []model.Session, error) {
	ticket, err := s.TicketByID(ctx, id)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	var linked []model.Session
	for _, sessionID := range slices.Sorted(maps.Keys(s.sessions)) {
		if s.sessions[sessionID].TicketID == id {
			linked = append(linked, s.sessions[sessionID])
		}
	}
	return ticket, linked, nil
}

func (s *fakeStore) ForegroundSession(_ context.Context, id model.InstanceID) (model.Session, error) {
	return lookUp(s.sessions, s.instances[id].ForegroundSessionID)
}

func (s *fakeStore) SessionByID(_ context.Context, id model.SessionID) (model.Session, error) {
	s.readSessionIDs = append(s.readSessionIDs, id)
	if s.sessionErr != nil {
		return model.Session{}, s.sessionErr
	}
	return lookUp(s.sessions, id)
}

func (s *fakeStore) InstanceByID(_ context.Context, id model.InstanceID) (model.Instance, error) {
	return lookUp(s.instances, id)
}

func (s *fakeStore) AddInstance(_ context.Context, instance model.Instance) error {
	if _, ok := s.instances[instance.ID]; ok {
		return model.ErrAlreadyExists
	}
	s.instances[instance.ID] = instance
	return s.wrote("instance", instance.ID)
}

func (s *fakeStore) UpdateInstance(_ context.Context, instance model.Instance) error {
	_, err := lookUp(s.instances, instance.ID)
	s.instances[instance.ID] = instance
	return cmp.Or(err, s.wrote("instance", instance.ID))
}

func (s *fakeStore) RemoveInstance(_ context.Context, id model.InstanceID) error {
	_, err := lookUp(s.instances, id)
	delete(s.instances, id)
	return cmp.Or(err, s.wrote("instance", id))
}

func (s *fakeStore) AddSession(_ context.Context, session model.Session) error {
	if _, ok := s.sessions[session.ID]; ok {
		return model.ErrAlreadyExists
	}
	s.sessions[session.ID] = session
	return s.wrote("session", session.ID)
}

func (s *fakeStore) UpdateSession(_ context.Context, session model.Session) error {
	_, err := lookUp(s.sessions, session.ID)
	s.sessions[session.ID] = session
	return cmp.Or(err, s.wrote("session", session.ID))
}

func (s *fakeStore) RemoveSession(_ context.Context, id model.SessionID) error {
	_, err := lookUp(s.sessions, id)
	delete(s.sessions, id)
	delete(s.tails, id)
	return cmp.Or(err, s.wrote("session", id))
}

func (s *fakeStore) UpdateTranscriptTail(_ context.Context, id model.SessionID, tail []model.TranscriptMessage) error {
	_, err := lookUp(s.sessions, id)
	s.tails[id] = tail
	return cmp.Or(err, s.wrote("tail", id))
}

func (s *fakeStore) AddTicket(_ context.Context, ticket model.Ticket) error {
	if _, ok := s.tickets[ticket.ID]; ok {
		return model.ErrAlreadyExists
	}
	s.tickets[ticket.ID] = ticket
	return s.wrote("ticket", ticket.ID)
}

func (s *fakeStore) RemoveTicket(_ context.Context, id model.TicketID) error {
	_, err := lookUp(s.tickets, id)
	if err != nil {
		return err
	}
	delete(s.tickets, id)
	return s.wrote("ticket", id)
}

func (s *fakeStore) UpdateTicket(_ context.Context, ticket model.Ticket) error {
	stored, err := lookUp(s.tickets, ticket.ID)
	s.tickets[ticket.ID] = stored.Update(ticket)
	return cmp.Or(err, s.wrote("ticket", ticket.ID))
}

func (s *fakeStore) UpdateTicketActivity(_ context.Context, ticket model.Ticket) error {
	stored, err := lookUp(s.tickets, ticket.ID)
	stored.ActivityAt, stored.ExpiredAt = ticket.ActivityAt, ticket.ExpiredAt
	s.tickets[ticket.ID] = stored
	return cmp.Or(err, s.wrote("activity", ticket.ID))
}

func (s *fakeStore) checkValues() error {
	for _, ticket := range s.tickets {
		if err := ticket.Validate(); err != nil {
			return err
		}
	}
	for _, session := range s.sessions {
		if err := session.Validate(); err != nil {
			return err
		}
	}
	for _, instance := range s.instances {
		if err := instance.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (s *fakeStore) checkReferences() error {
	for id, session := range s.sessions {
		if _, ok := s.tickets[session.TicketID]; !ok && !session.IsFree() {
			return fmt.Errorf("session %q: %w: ticket %q", id, errBrokenReference, session.TicketID)
		}
		if _, ok := s.instances[session.InstanceID]; !ok && session.IsLive() {
			return fmt.Errorf("session %q: %w: instance %q", id, errBrokenReference, session.InstanceID)
		}
	}
	for id, instance := range s.instances {
		foregroundID := instance.ForegroundSessionID
		if foregroundID != "" && s.sessions[foregroundID].InstanceID != id {
			return fmt.Errorf("instance %q: %w: foreground session %q", id, errBrokenReference, foregroundID)
		}
	}
	return nil
}

func lookUp[ID comparable, Value any](values map[ID]Value, id ID) (Value, error) {
	value, ok := values[id]
	if !ok {
		return value, fmt.Errorf("%v: %w", id, model.ErrNotFound)
	}
	return value, nil
}

func (s *fakeStore) session(t *testing.T, id model.SessionID) model.Session {
	t.Helper()
	require.Contains(t, s.sessions, id)
	return s.sessions[id]
}

func (s *fakeStore) instance(t *testing.T, id model.InstanceID) model.Instance {
	t.Helper()
	require.Contains(t, s.instances, id)
	return s.instances[id]
}
