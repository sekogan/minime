// Package watch runs the watchers and starts the pending sessions.
package watch

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Watcher watches one data source and brings the model up to date. It
// starts no session.
type Watcher interface {
	Name() string
	Watch(ctx context.Context, now time.Time) error
}

// Run calls the refresher, then the other watchers and then the starter.
// A failed watcher does not stop the others. A failed refresher stops the
// starter. A nil starter starts nothing. Run returns all errors.
func Run(ctx context.Context, refresher Watcher, watchers []Watcher, starter *Starter, now func() time.Time) error {
	refreshErr := watch(ctx, refresher, now())
	errs := []error{refreshErr}
	for _, watcher := range watchers {
		errs = append(errs, watch(ctx, watcher, now()))
	}
	if refreshErr == nil && starter != nil {
		errs = append(errs, starter.Start(ctx, now()))
	}
	return errors.Join(errs...)
}

func watch(ctx context.Context, watcher Watcher, now time.Time) error {
	err := watcher.Watch(ctx, now)
	if err != nil {
		return fmt.Errorf("watcher %q: %w", watcher.Name(), err)
	}
	return nil
}
