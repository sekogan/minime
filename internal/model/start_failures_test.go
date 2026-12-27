package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func addFailures(failures StartFailures, now time.Time, sessionIDs ...SessionID) StartFailures {
	for _, sessionID := range sessionIDs {
		failures = failures.Add(sessionID, now)
	}
	return failures
}

func TestThirdFailureInARowStartsThePause(t *testing.T) {
	t.Parallel()
	failures := addFailures(StartFailures{}, limitsNow, "a", "b")
	require.False(t, failures.IsPaused())
	next, err := failures.TakeTrial(limitsNow)
	require.NoError(t, err)
	require.Equal(t, failures, next, "a start without a pause is no trial")

	failures = failures.Add("c", limitsNow)
	require.True(t, failures.IsPaused())
	require.Equal(t, StartFailures{Count: 3, LastSessionID: "c", RetryAt: limitsNow.Add(time.Hour)}, failures)
	_, err = failures.TakeTrial(limitsNow)
	require.ErrorIs(t, err, ErrSessionLimit)
}

func TestRepeatedFailureOfOneSessionCountsOnce(t *testing.T) {
	t.Parallel()
	failures := addFailures(StartFailures{}, limitsNow, "a", "a", "a")
	require.Equal(t, 1, failures.Count)
	later := limitsNow.Add(time.Minute)
	require.Equal(t, later.Add(time.Hour), failures.Add("a", later).RetryAt)
	require.Equal(t, 3, addFailures(failures, limitsNow, "b", "a").Count, "another session failed in between")
}

func TestPauseAllowsOneTrialPerHour(t *testing.T) {
	t.Parallel()
	failures := addFailures(StartFailures{}, limitsNow, "a", "b", "c")
	for _, trialAt := range []time.Time{limitsNow.Add(time.Hour), limitsNow.Add(5 * time.Hour)} {
		next, err := failures.TakeTrial(trialAt)
		require.NoError(t, err)
		require.Equal(t, StartFailures{Count: 3, LastSessionID: "c", RetryAt: trialAt.Add(time.Hour)}, next)
		refused, err := next.TakeTrial(trialAt.Add(time.Hour - time.Millisecond))
		require.ErrorIs(t, err, ErrSessionLimit)
		require.Equal(t, next, refused)
		failures = next
	}
}

func TestClockThatWentBackDoesNotExtendThePause(t *testing.T) {
	t.Parallel()
	failures := addFailures(StartFailures{}, limitsNow, "a", "b", "c")
	earlier := limitsNow.Add(-time.Millisecond)
	next, err := failures.TakeTrial(earlier)
	require.NoError(t, err)
	require.Equal(t, earlier.Add(time.Hour), next.RetryAt)
}

func TestFailuresNeedASessionAndATime(t *testing.T) {
	t.Parallel()
	require.NoError(t, StartFailures{}.Validate())
	require.NoError(t, StartFailures{}.Add("a", limitsNow).Validate())
	for _, failures := range []StartFailures{
		{Count: -1},
		{Count: 1},
		{Count: 1, LastSessionID: "a"},
		{Count: 1, RetryAt: limitsNow},
		{LastSessionID: "a"},
		{RetryAt: limitsNow},
	} {
		require.ErrorIs(t, failures.Validate(), ErrInvalidStartFailures, "%v", failures)
	}
}
