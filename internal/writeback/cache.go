// Package writeback collects the changes of stored objects in memory. It
// writes them to the store at the end of one transaction.
package writeback

import (
	"context"
	"errors"
	"fmt"

	"github.com/sekogan/minime/internal/model"
)

var errChangedID = errors.New("the change replaced the ID")

// Funcs are the functions for one type of objects. All but ID are methods
// of the store.
type Funcs[ID comparable, Object any] struct {
	// ID returns the ID of the object.
	ID func(Object) ID
	// Load returns an error that wraps model.ErrNotFound for an unknown ID.
	Load   func(context.Context, ID) (Object, error)
	Add    func(context.Context, Object) error
	Update func(context.Context, Object) error
	Remove func(context.Context, ID) error
}

// Cache is a write-back cache for the objects of one type. A read returns
// the present value in memory. A change stays in memory until Flush writes
// it. So an object that changes many times is written once. Unlike other
// caches it never drops a value.
//
// A Cache lives inside one Update of the store. The lock of the Update
// keeps the loaded objects equal to the stored ones. Nothing else may write
// objects of this type during that time.
//
// Object must be a struct without slices, maps or pointers to data that
// can change. Get, Select and Set then copy it. So a caller cannot change
// an object inside the cache by accident.
type Cache[ID comparable, Object any] struct {
	funcs   Funcs[ID, Object]
	entries map[ID]entry[Object]
}

type entry[Object any] struct {
	object Object
	// isStored tells that the store is known to have the object, maybe with
	// an older value.
	isStored bool
	// isChanged and isRemoved tell what Flush has to do.
	isChanged bool
	isRemoved bool
}

// New returns an empty cache over the functions.
func New[ID comparable, Object any](funcs Funcs[ID, Object]) *Cache[ID, Object] {
	return &Cache[ID, Object]{funcs: funcs, entries: map[ID]entry[Object]{}}
}

// Get returns the present value of the object. It loads the object if it
// is not in memory. A removed or unknown object is an error that wraps
// model.ErrNotFound.
func (c *Cache[ID, Object]) Get(ctx context.Context, id ID) (Object, error) {
	found, ok := c.entries[id]
	if found.isRemoved {
		var none Object
		return none, fmt.Errorf("%T %v: %w", none, id, model.ErrNotFound)
	}
	if ok {
		return found.object, nil
	}
	object, err := c.funcs.Load(ctx, id)
	if err != nil {
		return object, err
	}
	c.SetLoaded(object)
	return object, nil
}

// Select returns the objects in memory that match, in no fixed order. It
// loads nothing.
func (c *Cache[ID, Object]) Select(match func(Object) bool) []Object {
	var objects []Object
	for _, found := range c.entries {
		if !found.isRemoved && match(found.object) {
			objects = append(objects, found.object)
		}
	}
	return objects
}

// SetLoaded keeps an object that the caller loaded with another function
// of the store. It is not a change.
func (c *Cache[ID, Object]) SetLoaded(object Object) {
	c.entries[c.funcs.ID(object)] = entry[Object]{object: object, isStored: true}
}

// Set replaces the object or adds a new one. It also brings a removed
// object back.
func (c *Cache[ID, Object]) Set(object Object) {
	id := c.funcs.ID(object)
	c.entries[id] = entry[Object]{object: object, isStored: c.entries[id].isStored, isChanged: true}
}

// Update changes a copy of the object and sets it. An error of change is
// returned, and the object stays as it was. So does a change of the ID. An
// unknown object is an error as in Get.
func (c *Cache[ID, Object]) Update(ctx context.Context, id ID, change func(*Object) error) error {
	object, err := c.Get(ctx, id)
	if err != nil {
		return err
	}
	err = change(&object)
	if err != nil {
		return err
	}
	if c.funcs.ID(object) != id {
		return fmt.Errorf("%T %v: %w", object, id, errChangedID)
	}
	c.Set(object)
	return nil
}

// Remove removes the object. An unknown object is no error.
func (c *Cache[ID, Object]) Remove(id ID) {
	c.entries[id] = entry[Object]{isStored: c.entries[id].isStored, isRemoved: true}
}

// Flush writes each changed object once, in no fixed order. It updates or
// removes a stored object and adds a new one. It looks up an object that
// was never loaded. It does not write an object that was added and removed
// again.
//
// Flush does not commit. It stops at the first error. Some objects are then
// written and others are not. The caller must undo the Update of the store
// and must not use the cache again.
func (c *Cache[ID, Object]) Flush(ctx context.Context) error {
	for id, pending := range c.entries {
		if !pending.isChanged && !pending.isRemoved {
			continue
		}
		err := c.flush(ctx, id, pending)
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *Cache[ID, Object]) flush(ctx context.Context, id ID, pending entry[Object]) error {
	if !pending.isStored {
		_, err := c.funcs.Load(ctx, id)
		if err != nil && !errors.Is(err, model.ErrNotFound) {
			return err
		}
		pending.isStored = err == nil
	}
	var err error
	switch {
	case pending.isRemoved && pending.isStored:
		err = c.funcs.Remove(ctx, id)
	case pending.isRemoved:
	case pending.isStored:
		err = c.funcs.Update(ctx, pending.object)
	default:
		err = c.funcs.Add(ctx, pending.object)
	}
	if err != nil {
		return err
	}
	if pending.isRemoved {
		delete(c.entries, id)
		return nil
	}
	c.SetLoaded(pending.object)
	return nil
}
