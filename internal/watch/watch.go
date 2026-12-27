// Package watch keeps the model up to date and starts the pending sessions
// without the user.
package watch

import (
	"context"
	"fmt"
	"time"
)

// Refresher brings the model up to date. It starts no session.
type Refresher interface {
	Refresh(ctx context.Context, now time.Time) error
}

// Run runs the refresher and then the starter. A failed refresher stops the
// starter.
func Run(ctx context.Context, refresher Refresher, starter *Starter, now func() time.Time) error {
	err := refresher.Refresh(ctx, now())
	if err != nil {
		return fmt.Errorf("refresh: %w", err)
	}
	return starter.Start(ctx, now())
}
