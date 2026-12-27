package track

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/writeback"
)

// unitOfWork holds what one Refresh reads and changes. It holds all
// instances and all live sessions from the start. So the sessions of an
// instance are always in memory. It loads stopped sessions and tickets
// when somebody asks for them.
type unitOfWork struct {
	store           Store
	tickets         *writeback.Cache[model.TicketID, model.Ticket]
	sessions        *writeback.Cache[model.SessionID, model.Session]
	instances       *writeback.Cache[model.InstanceID, model.Instance]
	transcriptTails map[model.SessionID][]model.TranscriptMessage
}

func newUnitOfWork(ctx context.Context, store Store) (*unitOfWork, error) {
	work := &unitOfWork{
		store: store,
		tickets: writeback.New(writeback.Funcs[model.TicketID, model.Ticket]{
			ID:   func(ticket model.Ticket) model.TicketID { return ticket.ID },
			Load: store.TicketByID, Add: store.AddTicket, Update: store.UpdateTicket, Remove: store.RemoveTicket,
		}),
		sessions: writeback.New(writeback.Funcs[model.SessionID, model.Session]{
			ID:   func(session model.Session) model.SessionID { return session.ID },
			Load: store.SessionByID, Add: store.AddSession, Update: store.UpdateSession, Remove: store.RemoveSession,
		}),
		instances: writeback.New(writeback.Funcs[model.InstanceID, model.Instance]{
			ID:   func(instance model.Instance) model.InstanceID { return instance.ID },
			Load: store.InstanceByID, Add: store.AddInstance, Update: store.UpdateInstance, Remove: store.RemoveInstance,
		}),
		transcriptTails: map[model.SessionID][]model.TranscriptMessage{},
	}
	instances, err := store.Instances(ctx)
	if err != nil {
		return nil, err
	}
	for _, instance := range instances {
		work.instances.SetLoaded(instance)
	}
	liveSessions, err := store.LiveSessions(ctx)
	if err != nil {
		return nil, err
	}
	for _, session := range liveSessions {
		work.sessions.SetLoaded(session)
	}
	return work, nil
}

func (w *unitOfWork) sessionsByInstance(id model.InstanceID) []model.Session {
	return w.sessions.Select(func(session model.Session) bool { return session.InstanceID == id })
}

// sessionsByTicket returns the present sessions of the ticket. It also knows
// the sessions that this refresh added, linked, unlinked or removed. The
// ticket can be new in this refresh.
func (w *unitOfWork) sessionsByTicket(ctx context.Context, id model.TicketID) ([]model.Session, error) {
	_, stored, err := w.store.TicketWithSessions(ctx, id)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return nil, err
	}
	for _, session := range stored {
		_, err = w.sessions.Get(ctx, session.ID)
		if err != nil && !errors.Is(err, model.ErrNotFound) {
			return nil, err
		}
	}
	return w.sessions.Select(func(session model.Session) bool { return session.TicketID == id }), nil
}

// sortedInstances returns the matching instances ordered by ID. Two
// instances can claim the same session. The order decides which one gets
// it.
func (w *unitOfWork) sortedInstances(match func(model.Instance) bool) []model.Instance {
	instances := w.instances.Select(match)
	slices.SortFunc(instances, func(a, b model.Instance) int { return cmp.Compare(a.ID, b.ID) })
	return instances
}

// apply keeps the changes in memory.
func (w *unitOfWork) apply(ctx context.Context, changes model.SessionChanges) error {
	if changes.Ticket != nil {
		err := w.applyTicket(ctx, *changes.Ticket)
		if err != nil {
			return err
		}
	}
	for _, session := range changes.Sessions {
		w.sessions.Set(session)
	}
	for _, instance := range changes.Instances {
		w.instances.Set(instance)
	}
	maps.Copy(w.transcriptTails, changes.TranscriptTails)
	if changes.RemovedSessionID != "" {
		w.sessions.Remove(changes.RemovedSessionID)
		w.transcriptTails[changes.RemovedSessionID] = nil
	}
	if changes.RemovedInstanceID != "" {
		w.instances.Remove(changes.RemovedInstanceID)
	}
	return nil
}

// applyTicket adds the ticket or updates it by the rule of
// model.Ticket.Update.
func (w *unitOfWork) applyTicket(ctx context.Context, next model.Ticket) error {
	current, err := w.tickets.Get(ctx, next.ID)
	if errors.Is(err, model.ErrNotFound) {
		w.tickets.Set(next)
		return nil
	}
	if err != nil {
		return err
	}
	w.tickets.Set(current.Update(next))
	return nil
}

// flush writes each changed object once. A transcript tail needs its
// session in the store. The order of the other writes does not matter.
func (w *unitOfWork) flush(ctx context.Context) error {
	for _, flush := range []func(context.Context) error{w.tickets.Flush, w.sessions.Flush, w.instances.Flush} {
		err := flush(ctx)
		if err != nil {
			return err
		}
	}
	for id, tail := range w.transcriptTails {
		_, err := w.sessions.Get(ctx, id)
		if errors.Is(err, model.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		err = w.store.UpdateTranscriptTail(ctx, id, tail)
		if err != nil {
			return err
		}
	}
	return nil
}
