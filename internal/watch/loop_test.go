package watch

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type recordedPass struct {
	after  time.Duration
	isFull bool
}

func runLoop(t *testing.T, duration time.Duration, write func(changes chan struct{})) []recordedPass {
	t.Helper()
	var passes []recordedPass
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), duration)
		defer cancel()
		changes := make(chan struct{}, 1)
		started := time.Now()
		go write(changes)
		Loop(ctx, changes, time.After, func(_ context.Context, isFull bool) {
			passes = append(passes, recordedPass{after: time.Since(started), isFull: isFull})
		})
	})
	return passes
}

func TestLoopRunsAFullPassAtItsStartAndAfterEachInterval(t *testing.T) {
	t.Parallel()
	passes := runLoop(t, 2*FullPassInterval+time.Second, func(chan struct{}) {})
	require.Equal(t, []recordedPass{{0, true}, {FullPassInterval, true}, {2 * FullPassInterval, true}}, passes)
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
	require.Equal(t, []recordedPass{{0, true}, {first, false}, {first + PassPause, false}, {first + 2*PassPause, false}, {first + 3*PassPause, false}}, passes)
}
