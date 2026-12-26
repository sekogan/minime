package watch

import (
	"context"
	"time"
)

// The rhythm of Loop. A pass starts at once after a change if the last one
// ended more than PassPause ago.
const (
	PassPause        = time.Second
	FullPassInterval = 5 * time.Minute
)

// Loop runs one full pass and then waits for changes. The channel changes
// must hold at most one value. Then all changes that arrive during a pass
// and the pause after it lead to one pass. A full pass runs after each
// FullPassInterval, also without a change. Loop returns when the context
// ends. after returns a channel that gets a value after the duration, as
// time.After does.
func Loop(ctx context.Context, changes <-chan struct{}, after func(time.Duration) <-chan time.Time, pass func(ctx context.Context, isFull bool)) {
	fullPassDue := after(FullPassInterval)
	pass(ctx, true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-after(PassPause):
		}
		select {
		case <-ctx.Done():
			return
		case <-changes:
			pass(ctx, false)
		case <-fullPassDue:
			fullPassDue = after(FullPassInterval)
			pass(ctx, true)
		}
	}
}
