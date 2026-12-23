package writeback

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	storedID = model.TicketID("PROJ-1")
	newID    = model.TicketID("PROJ-2")
)

var errStore = errors.New("the store failed")

// fakeStore has the ticket storedID. It keeps no change.
type fakeStore struct {
	calls []string
	// failing is the call that returns errStore.
	failing string
}

func (s *fakeStore) call(name string, id model.TicketID, title string) error {
	s.calls = append(s.calls, fmt.Sprintf("%s %s %s", name, id, title))
	if name == s.failing {
		return errStore
	}
	return nil
}

func newTickets(store *fakeStore) *Cache[model.TicketID, model.Ticket] {
	return New(Funcs[model.TicketID, model.Ticket]{
		ID: func(ticket model.Ticket) model.TicketID { return ticket.ID },
		Load: func(_ context.Context, id model.TicketID) (model.Ticket, error) {
			err := store.call("load", id, "")
			if err == nil && id != storedID {
				err = model.ErrNotFound
			}
			return model.Ticket{ID: id, Title: "stored"}, err
		},
		Add: func(_ context.Context, ticket model.Ticket) error { return store.call("add", ticket.ID, ticket.Title) },
		Update: func(_ context.Context, ticket model.Ticket) error {
			return store.call("update", ticket.ID, ticket.Title)
		},
		Remove: func(_ context.Context, id model.TicketID) error { return store.call("remove", id, "") },
	})
}

func isAny(model.Ticket) bool { return true }

func set(tickets *Cache[model.TicketID, model.Ticket], id model.TicketID, title string) {
	tickets.Set(model.Ticket{ID: id, Title: title})
}

func TestFlushWritesEachChangedObjectOnce(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		change func(*Cache[model.TicketID, model.Ticket])
		want   []string
	}{
		"no change": {func(*Cache[model.TicketID, model.Ticket]) {}, nil},
		"changed": {func(tickets *Cache[model.TicketID, model.Ticket]) {
			set(tickets, storedID, "first")
			set(tickets, storedID, "last")
		}, []string{"update PROJ-1 last"}},
		"new": {func(tickets *Cache[model.TicketID, model.Ticket]) {
			set(tickets, newID, "first")
			set(tickets, newID, "last")
		}, []string{"add PROJ-2 last"}},
		"removed": {func(tickets *Cache[model.TicketID, model.Ticket]) {
			set(tickets, storedID, "first")
			tickets.Remove(storedID)
		}, []string{"remove PROJ-1 "}},
		"new and removed": {func(tickets *Cache[model.TicketID, model.Ticket]) {
			set(tickets, newID, "first")
			tickets.Remove(newID)
		}, nil},
		"removed and set again": {func(tickets *Cache[model.TicketID, model.Ticket]) {
			tickets.Remove(storedID)
			set(tickets, storedID, "again")
		}, []string{"update PROJ-1 again"}},
		"several": {func(tickets *Cache[model.TicketID, model.Ticket]) {
			set(tickets, newID, "new")
			set(tickets, storedID, "changed")
		}, []string{"update PROJ-1 changed", "add PROJ-2 new"}},
	} {
		for _, isLoadedFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, loaded first %v", name, isLoadedFirst), func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				store := &fakeStore{}
				tickets := newTickets(store)
				if isLoadedFirst {
					_, err := tickets.Get(ctx, storedID)
					require.NoError(t, err)
					_, err = tickets.Get(ctx, newID)
					require.ErrorIs(t, err, model.ErrNotFound)
				}
				test.change(tickets)
				require.NoError(t, tickets.Flush(ctx))
				require.NoError(t, tickets.Flush(ctx), "the second Flush has nothing to write")
				var writes []string
				for _, call := range store.calls {
					if call != "load PROJ-1 " && call != "load PROJ-2 " {
						writes = append(writes, call)
					}
				}
				require.ElementsMatch(t, test.want, writes)
			})
		}
	}
}

func TestGetReturnsThePresentValueAndLoadsOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &fakeStore{}
	tickets := newTickets(store)
	for range 2 {
		ticket, err := tickets.Get(ctx, storedID)
		require.NoError(t, err)
		require.Equal(t, "stored", ticket.Title)
		_, err = tickets.Get(ctx, newID)
		require.ErrorIs(t, err, model.ErrNotFound)
	}
	require.Equal(t, []string{"load PROJ-1 ", "load PROJ-2 ", "load PROJ-2 "}, store.calls, "a found object is loaded once")
	set(tickets, storedID, "changed")
	set(tickets, newID, "new")
	ticket, err := tickets.Get(ctx, storedID)
	require.NoError(t, err)
	require.Equal(t, "changed", ticket.Title)
	require.ElementsMatch(t, []model.Ticket{ticket, {ID: newID, Title: "new"}}, tickets.Select(isAny))
	hasNewID := func(ticket model.Ticket) bool { return ticket.ID == newID }
	require.Equal(t, []model.Ticket{{ID: newID, Title: "new"}}, tickets.Select(hasNewID))
	tickets.Remove(storedID)
	_, err = tickets.Get(ctx, storedID)
	require.ErrorIs(t, err, model.ErrNotFound)
	require.Equal(t, []model.Ticket{{ID: newID, Title: "new"}}, tickets.Select(isAny))
	require.Len(t, store.calls, 3)
}

func TestChangeOfACopyDoesNotReachTheCache(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tickets := newTickets(&fakeStore{})
	ticket, err := tickets.Get(ctx, storedID)
	require.NoError(t, err)
	ticket.Title = "changed after Get"
	tickets.Select(isAny)[0].Title = "changed after Select"
	unchanged, err := tickets.Get(ctx, storedID)
	require.NoError(t, err)
	require.Equal(t, "stored", unchanged.Title)
	tickets.Set(ticket)
	ticket.Title = "changed after Set"
	present, err := tickets.Get(ctx, storedID)
	require.NoError(t, err)
	require.Equal(t, "changed after Get", present.Title)
}

func TestLoadedObjectIsNotLoadedAgainAndNotAChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &fakeStore{}
	tickets := newTickets(store)
	tickets.SetLoaded(model.Ticket{ID: newID, Title: "loaded"})
	ticket, err := tickets.Get(ctx, newID)
	require.NoError(t, err)
	require.Equal(t, "loaded", ticket.Title)
	require.NoError(t, tickets.Flush(ctx))
	require.Empty(t, store.calls)
	set(tickets, newID, "changed")
	require.NoError(t, tickets.Flush(ctx))
	require.Equal(t, []string{"update PROJ-2 changed"}, store.calls)
}

func TestErrorOfTheStoreIsReturned(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for failing, change := range map[string]func(*Cache[model.TicketID, model.Ticket]){
		"load":   func(tickets *Cache[model.TicketID, model.Ticket]) { set(tickets, storedID, "changed") },
		"add":    func(tickets *Cache[model.TicketID, model.Ticket]) { set(tickets, newID, "new") },
		"update": func(tickets *Cache[model.TicketID, model.Ticket]) { set(tickets, storedID, "changed") },
		"remove": func(tickets *Cache[model.TicketID, model.Ticket]) { tickets.Remove(storedID) },
	} {
		t.Run(failing, func(t *testing.T) {
			t.Parallel()
			tickets := newTickets(&fakeStore{failing: failing})
			change(tickets)
			require.ErrorIs(t, tickets.Flush(ctx), errStore)
		})
	}
	_, err := newTickets(&fakeStore{failing: "load"}).Get(ctx, storedID)
	require.ErrorIs(t, err, errStore)
}

func TestUpdateChangesACopyAndMarksTheObject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &fakeStore{}
	tickets := newTickets(store)
	retitle := func(ticket *model.Ticket) error {
		ticket.Title += ", changed"
		return nil
	}
	require.NoError(t, tickets.Update(ctx, storedID, retitle))
	require.NoError(t, tickets.Update(ctx, storedID, retitle))
	require.ErrorIs(t, tickets.Update(ctx, newID, retitle), model.ErrNotFound)
	require.NoError(t, tickets.Flush(ctx))
	require.Equal(t, []string{"load PROJ-1 ", "load PROJ-2 ", "update PROJ-1 stored, changed, changed"}, store.calls)
}

func TestFailedUpdateChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, test := range map[string]struct {
		change func(*model.Ticket) error
		want   error
	}{
		"error of the change": {func(ticket *model.Ticket) error {
			ticket.Title = "changed"
			return errStore
		}, errStore},
		"new ID": {func(ticket *model.Ticket) error {
			ticket.ID = newID
			return nil
		}, errChangedID},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &fakeStore{}
			tickets := newTickets(store)
			require.ErrorIs(t, tickets.Update(ctx, storedID, test.change), test.want)
			require.Equal(t, []model.Ticket{{ID: storedID, Title: "stored"}}, tickets.Select(isAny))
			require.NoError(t, tickets.Flush(ctx))
			require.Equal(t, []string{"load PROJ-1 "}, store.calls)
		})
	}
}

func TestFlushStopsAtTheFirstError(t *testing.T) {
	t.Parallel()
	store := &fakeStore{failing: "update"}
	tickets := newTickets(store)
	for _, id := range []model.TicketID{storedID, newID} {
		tickets.SetLoaded(model.Ticket{ID: id})
		set(tickets, id, "changed")
	}
	require.ErrorIs(t, tickets.Flush(context.Background()), errStore)
	require.Len(t, store.calls, 1)
}
