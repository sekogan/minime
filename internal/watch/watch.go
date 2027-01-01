// Package watch keeps the model up to date without the user. It also starts the
// pending sessions and removes old sessions and tickets.
package watch

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Refresher brings the model up to date. It starts no session.
type Refresher interface {
	Refresh(ctx context.Context, now time.Time) error
}

// Run runs the refresher, the starter and then the cleaner. A failed refresher
// stops the other two, because the model can then be old. A failed starter does
// not stop the cleaner. Run returns the errors of both.
func Run(ctx context.Context, refresher Refresher, starter *Starter, cleaner *Cleaner, now func() time.Time) error {
	err := refresher.Refresh(ctx, now())
	if err != nil {
		return fmt.Errorf("refresh: %w", err)
	}
	startErr := starter.Start(ctx, now())
	cleanErr := cleaner.Clean(ctx, now())
	if cleanErr != nil {
		cleanErr = fmt.Errorf("remove old sessions and tickets: %w", cleanErr)
	}
	return errors.Join(startErr, cleanErr)
}
