package watch

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func runLoop(t *testing.T, duration time.Duration, write func(changes chan struct{})) []time.Duration {
	t.Helper()
	var passes []time.Duration
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), duration)
		defer cancel()
		changes := make(chan struct{}, 1)
		started := time.Now()
		go write(changes)
		Loop(ctx, changes, time.After, func(context.Context) {
			passes = append(passes, time.Since(started))
		})
	})
	return passes
}

func TestLoopRunsAPassAtItsStartAndAfterEachInterval(t *testing.T) {
	t.Parallel()
	passes := runLoop(t, 2*PassInterval+time.Second, func(chan struct{}) {})
	require.Equal(t, []time.Duration{0, PassInterval, 2 * PassInterval}, passes)
}

func TestLoopReactsAtOnceAndGroupsTheChangesOfOneSecond(t *testing.T) {
	t.Parallel()
	passes := runLoop(t, time.Minute, func(changes chan struct{}) {
		time.Sleep(10 * time.Second)
		for range 30 {
			select {
			case changes <- struct{}{}:
			default:
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	const first = 10 * time.Second
	require.Equal(t, []time.Duration{0, first, first + PassPause, first + 2*PassPause, first + 3*PassPause}, passes)
}
