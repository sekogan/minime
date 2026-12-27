// Package watch runs the refresh and starts the pending sessions.
package watch

import (
	"context"
	"fmt"
	"time"
)

// Watcher watches one data source and brings the model up to date. It
// starts no session.
type Watcher interface {
	Name() string
	Watch(ctx context.Context, now time.Time) error
}

// Run runs the refresher and then the starter. A failed refresher stops the
// starter.
func Run(ctx context.Context, refresher Watcher, starter *Starter, now func() time.Time) error {
	err := refresher.Watch(ctx, now())
	if err != nil {
		return fmt.Errorf("watcher %q: %w", refresher.Name(), err)
	}
	return starter.Start(ctx, now())
}
