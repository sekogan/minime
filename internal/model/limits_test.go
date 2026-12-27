package model

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRefusalsNeedATimeAndACreator(t *testing.T) {
	t.Parallel()
	valid := RequestRefusals{Count: 1, LastAt: time.Unix(1, 0), LastCreatorID: "creator"}
	require.NoError(t, valid.Validate())
	require.NoError(t, RequestRefusals{}.Validate())
	for _, change := range []func(*RequestRefusals){
		func(r *RequestRefusals) { r.Count = -1 },
		func(r *RequestRefusals) { r.LastAt = time.Time{} },
		func(r *RequestRefusals) { r.LastCreatorID = "" },
	} {
		invalid := valid
		change(&invalid)
		require.ErrorIs(t, invalid.Validate(), ErrInvalidRefusals)
	}
}

var (
	limitsNow = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	testRate  = StartRate{Burst: 3, PerHour: 2}
)

// takeTokens takes tokens until the bucket refuses. It returns their number
// and the refused bucket.
func takeTokens(t *testing.T, bucket StartBucket, rate StartRate, now time.Time) (int, StartBucket) {
	t.Helper()
	for count := 0; ; count++ {
		require.LessOrEqual(t, count, rate.Burst)
		next, err := bucket.TakeToken(rate, now)
		if err != nil {
			require.ErrorIs(t, err, ErrSessionLimit)
			return count, next
		}
		bucket = next
	}
}

func TestBucketGivesTheBurstAndThenOneTokenPerPeriod(t *testing.T) {
	t.Parallel()
	count, bucket := takeTokens(t, StartBucket{}, testRate, limitsNow)
	require.Equal(t, testRate.Burst, count)
	require.Equal(t, limitsNow.Add(30*time.Minute), bucket.NextTokenAt(testRate, limitsNow))
	for elapsed, want := range map[time.Duration]int{
		30*time.Minute - time.Second: 0,
		30 * time.Minute:             1,
		time.Hour:                    2,
		90 * time.Minute:             3,
		1000 * time.Hour:             3,
	} {
		count, _ := takeTokens(t, bucket, testRate, limitsNow.Add(elapsed))
		require.Equal(t, want, count, elapsed)
	}
}

func TestStartsInAnyPeriodStayWithinTheBurstAndTheRate(t *testing.T) {
	t.Parallel()
	const hours = 10
	rate := StartRate{Burst: 20, PerHour: 2}
	bucket, total := StartBucket{}, 0
	for minute := range hours * 60 {
		var count int
		count, bucket = takeTokens(t, bucket, rate, limitsNow.Add(time.Duration(minute)*time.Minute))
		total += count
	}
	require.Equal(t, rate.Burst+hours*rate.PerHour-1, total, "the last token comes at the end of the period")
}

func TestRefusedBucketStaysUnlessTheClockWentBack(t *testing.T) {
	t.Parallel()
	_, bucket := takeTokens(t, StartBucket{}, testRate, limitsNow)
	next, err := bucket.TakeToken(testRate, limitsNow.Add(time.Minute))
	require.ErrorIs(t, err, ErrSessionLimit)
	require.Equal(t, bucket, next)

	for _, jump := range []time.Duration{time.Hour, 365 * 24 * time.Hour, math.MaxInt64} {
		earlier := limitsNow.Add(-jump)
		count, stored := takeTokens(t, bucket, testRate, earlier)
		require.Zero(t, count)
		require.Equal(t, earlier.Add(30*time.Minute), stored.NextTokenAt(testRate, earlier))
		count, _ = takeTokens(t, stored, testRate, earlier.Add(90*time.Minute))
		require.Equal(t, testRate.Burst, count, "the bucket is full after its fill period")
	}
}

func TestChangedRateNeverBlocksLongerThanAnEmptyBucket(t *testing.T) {
	t.Parallel()
	_, empty := takeTokens(t, StartBucket{}, StartRate{Burst: 20, PerHour: 1}, limitsNow)
	for _, rate := range []StartRate{{Burst: 1, PerHour: 1}, {Burst: 2, PerHour: 1}, {Burst: 20, PerHour: 60}} {
		count, stored := takeTokens(t, empty, rate, limitsNow)
		require.Zero(t, count, "a new rate gives no tokens at once: %v", rate)
		require.Equal(t, limitsNow.Add(rate.tokenPeriod()), stored.NextTokenAt(rate, limitsNow), "%v", rate)
	}
	count, _ := takeTokens(t, StartBucket{FullAt: limitsNow, PerHour: 2}, StartRate{Burst: 1, PerHour: 1}, limitsNow)
	require.Equal(t, 1, count, "a full bucket stays full")
}

func TestChangedRateKeepsTheNumberOfTokens(t *testing.T) {
	t.Parallel()
	const burst = 20
	for _, oldPerHour := range []int{1, 2, 7, 60} {
		bucket := StartBucket{}
		for taken := range burst + 1 {
			for _, perHour := range []int{1, 2, 4, 7, 60} {
				rate := StartRate{Burst: burst, PerHour: perHour}
				count, refused := takeTokens(t, bucket, rate, limitsNow)
				require.Equal(t, burst-taken, count, "%d taken at %d per hour, then %d per hour", taken, oldPerHour, perHour)
				require.Equal(t, limitsNow.Add(rate.tokenPeriod()), refused.NextTokenAt(rate, limitsNow))
			}
			bucket, _ = bucket.TakeToken(StartRate{Burst: burst, PerHour: oldPerHour}, limitsNow)
		}
	}
}

func TestBucketHasATimeAndARateOrNeither(t *testing.T) {
	t.Parallel()
	require.NoError(t, StartBucket{}.Validate())
	require.NoError(t, StartBucket{FullAt: limitsNow, PerHour: 1}.Validate())
	for _, bucket := range []StartBucket{{FullAt: limitsNow}, {PerHour: 1}, {FullAt: limitsNow, PerHour: -1}, {PerHour: -1}} {
		require.ErrorIs(t, bucket.Validate(), ErrInvalidStartBucket, "%v", bucket)
	}
}

func TestHugeRateDoesNotOverflow(t *testing.T) {
	t.Parallel()
	for _, rate := range []StartRate{
		{Burst: math.MaxInt, PerHour: 1},
		{Burst: 1, PerHour: math.MaxInt},
		{Burst: math.MaxInt, PerHour: math.MaxInt},
	} {
		bucket, err := StartBucket{}.TakeToken(rate, limitsNow)
		require.NoError(t, err, "%v", rate)
		require.Equal(t, limitsNow.Add(rate.tokenPeriod()), bucket.FullAt, "%v", rate)
		_, err = bucket.TakeToken(rate, bucket.FullAt)
		require.NoError(t, err, "%v", rate)
	}
	rate := StartRate{Burst: math.MaxInt, PerHour: math.MaxInt}
	for _, perHour := range []int{math.MaxInt - 1, math.MaxInt} {
		emptyBucket := StartBucket{FullAt: limitsNow.Add(math.MaxInt64), PerHour: perHour}
		require.Equal(t, limitsNow.Add(rate.tokenPeriod()), emptyBucket.NextTokenAt(rate, limitsNow), perHour)
	}
}

func TestRateNeedsPositiveNumbers(t *testing.T) {
	t.Parallel()
	require.NoError(t, StartRate{Burst: 1, PerHour: 1}.Validate())
	for _, rate := range []StartRate{{}, {Burst: 1}, {PerHour: 1}, {Burst: -1, PerHour: 1}, {Burst: 1, PerHour: -1}} {
		require.ErrorIs(t, rate.Validate(), ErrInvalidStartRate, "%v", rate)
		_, err := StartBucket{}.TakeToken(rate, limitsNow)
		require.ErrorIs(t, err, ErrInvalidStartRate, "%v", rate)
	}
}

func TestCreatorGetsHalfOfThePlacesRoundedUp(t *testing.T) {
	t.Parallel()
	for maxPending, share := range map[int]int{1: 1, 2: 1, 3: 2, 50: 25, 51: 26, math.MaxInt: math.MaxInt/2 + 1} {
		_, isReached := ReachedPendingLimit(share-1, share-1, maxPending)
		require.False(t, isReached, maxPending)
		limit, isReached := ReachedPendingLimit(min(share, maxPending-1), share, maxPending)
		require.True(t, isReached, maxPending)
		if maxPending > 1 {
			require.Equal(t, PendingLimit{Max: share, IsPerCreator: true}, limit)
		}
	}
}

func TestAllCreatorsShareThePlaces(t *testing.T) {
	t.Parallel()
	_, isReached := ReachedPendingLimit(3, 0, 4)
	require.False(t, isReached)
	limit, isReached := ReachedPendingLimit(4, 0, 4)
	require.True(t, isReached)
	require.Equal(t, PendingLimit{Max: 4}, limit)
}

func TestCountOfRefusalsStartsAgainAfterADay(t *testing.T) {
	t.Parallel()
	require.False(t, RequestRefusals{}.IsRecent(limitsNow))
	refusals := RequestRefusals{}.Add("a", limitsNow)
	require.Equal(t, RequestRefusals{Count: 1, LastAt: limitsNow, LastCreatorID: "a"}, refusals)
	later := limitsNow.Add(24*time.Hour - time.Second)
	require.True(t, refusals.IsRecent(later))
	refusals = refusals.Add("b", later)
	require.Equal(t, RequestRefusals{Count: 2, LastAt: later, LastCreatorID: "b"}, refusals)
	for _, now := range []time.Time{later.Add(24 * time.Hour), later.Add(-24 * time.Hour), later.AddDate(-1000, 0, 0)} {
		require.False(t, refusals.IsRecent(now), now)
		require.Equal(t, 1, refusals.Add("a", now).Count, now)
	}
	require.True(t, refusals.IsRecent(later.Add(-time.Hour)), "a clock that went back a little")
}
