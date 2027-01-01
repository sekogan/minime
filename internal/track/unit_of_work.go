package track

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/writeback"
)

// unitOfWork holds what one Refresh reads and changes. It holds all
// instances and all live sessions from the start. So the sessions of an
// instance are always in memory. It loads the other sessions and the tickets
// when somebody asks for them.
type unitOfWork struct {
	store           Store
	tickets         *writeback.Cache[model.TicketID, model.Ticket]
	sessions        *writeback.Cache[model.SessionID, model.Session]
	instances       *writeback.Cache[model.InstanceID, model.Instance]
	transcriptTails map[model.SessionID][]model.TranscriptMessage
	// startFailures is nil until a start fails or an instance reports its first
	// state.
	startFailures       *model.StartFailures
	hasNewStartFailures bool
	// pendingTotal and pendingByCreator count the present waiting sessions.
	// Without areStoredPendingCounted they hold only the changes of this
	// refresh. The store keeps the counts from before this refresh until flush.
	// They can be added at any time before. One read of them is enough for all
	// requests of a refresh.
	pendingTotal            int
	pendingByCreator        map[model.SessionID]int
	areStoredPendingCounted bool
	// goToRequests holds the last valid request of each instance.
	goToRequests map[model.InstanceID]goToRequest
}

func newUnitOfWork(ctx context.Context, store Store) (*unitOfWork, error) {
	work := &unitOfWork{
		store: store,
		tickets: writeback.New(writeback.Funcs[model.TicketID, model.Ticket]{
			ID:   func(ticket model.Ticket) model.TicketID { return ticket.ID },
			Load: store.TicketByID, Add: store.AddTicket, Update: store.UpdateTicket, Remove: store.DeleteTicket,
		}),
		sessions: writeback.New(writeback.Funcs[model.SessionID, model.Session]{
			ID:   func(session model.Session) model.SessionID { return session.ID },
			Load: store.SessionByID, Add: store.AddSession, Update: store.UpdateSession, Remove: store.DeleteSession,
		}),
		instances: writeback.New(writeback.Funcs[model.InstanceID, model.Instance]{
			ID:   func(instance model.Instance) model.InstanceID { return instance.ID },
			Load: store.InstanceByID, Add: store.AddInstance, Update: store.UpdateInstance, Remove: store.RemoveInstance,
		}),
		transcriptTails:  map[model.SessionID][]model.TranscriptMessage{},
		pendingByCreator: map[model.SessionID]int{},
		goToRequests:     map[model.InstanceID]goToRequest{},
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

// sessionsByTicket returns the present sessions of the ticket, also the removed
// ones. It knows the sessions that this refresh added, linked, unlinked or
// deleted. The ticket can be new in this refresh.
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

// countPending returns the number of the present pending sessions and how many
// of them have this creator. The removed sessions do not count.
func (w *unitOfWork) countPending(ctx context.Context, creatorID model.SessionID) (total, byCreator int, err error) {
	if !w.areStoredPendingCounted {
		stored, err := w.store.PendingByCreator(ctx)
		if err != nil {
			return 0, 0, err
		}
		for id, count := range stored {
			w.addPending(id, count)
		}
		w.areStoredPendingCounted = true
	}
	return w.pendingTotal, w.pendingByCreator[creatorID], nil
}

func (w *unitOfWork) addPending(creatorID model.SessionID, count int) {
	w.pendingTotal += count
	w.pendingByCreator[creatorID] += count
}

// setSession also restores the ticket of a session that is not removed.
func (w *unitOfWork) setSession(ctx context.Context, session model.Session) error {
	err := w.releaseSession(ctx, session.ID, session.TicketID)
	if err != nil {
		return err
	}
	if session.IsWaiting() {
		w.addPending(session.CreatorSessionID, 1)
	}
	w.sessions.Set(session)
	if session.IsFree() {
		return nil
	}
	ticket, err := w.tickets.Get(ctx, session.TicketID)
	if err != nil {
		return err
	}
	if ticket.RestoreFor(session) {
		w.tickets.Set(ticket)
	}
	return nil
}

func (w *unitOfWork) deleteSession(ctx context.Context, id model.SessionID) error {
	err := w.releaseSession(ctx, id, model.NoTicket)
	if err != nil {
		return err
	}
	w.sessions.Remove(id)
	w.transcriptTails[id] = nil
	return nil
}

// releaseSession takes the present session out of the count of the pending
// sessions. It also releases the session from its ticket, unless nextTicketID
// is the same ticket. It must run before the session changes. An unknown session
// is no error.
func (w *unitOfWork) releaseSession(ctx context.Context, id model.SessionID, nextTicketID model.TicketID) error {
	session, err := w.sessions.Get(ctx, id)
	if errors.Is(err, model.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if session.IsWaiting() {
		w.addPending(session.CreatorSessionID, -1)
	}
	if session.IsFree() || session.TicketID == nextTicketID {
		return nil
	}
	return w.tickets.Update(ctx, session.TicketID, func(ticket *model.Ticket) error {
		ticket.ReleaseSession(session)
		return nil
	})
}

func (w *unitOfWork) addStartFailure(ctx context.Context, sessionID model.SessionID, now time.Time) error {
	return w.changeStartFailures(ctx, func(failures model.StartFailures) model.StartFailures {
		return failures.Add(sessionID, now)
	})
}

func (w *unitOfWork) clearStartFailures(ctx context.Context) error {
	return w.changeStartFailures(ctx, func(model.StartFailures) model.StartFailures { return model.StartFailures{} })
}

func (w *unitOfWork) changeStartFailures(ctx context.Context, change func(model.StartFailures) model.StartFailures) error {
	if w.startFailures == nil {
		stored, err := w.store.StartFailures(ctx)
		if err != nil {
			return err
		}
		w.startFailures = &stored
	}
	next := change(*w.startFailures)
	if next != *w.startFailures {
		*w.startFailures = next
		w.hasNewStartFailures = true
	}
	return nil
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
		err := w.setSession(ctx, session)
		if err != nil {
			return err
		}
	}
	for _, instance := range changes.Instances {
		w.instances.Set(instance)
	}
	maps.Copy(w.transcriptTails, changes.TranscriptTails)
	if changes.DeletedSessionID != "" {
		err := w.deleteSession(ctx, changes.DeletedSessionID)
		if err != nil {
			return err
		}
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
	if w.hasNewStartFailures {
		err := w.store.UpdateStartFailures(ctx, *w.startFailures)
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
