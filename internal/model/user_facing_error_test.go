package model

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

var errorsNow = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

func failedOnce(instanceID InstanceID, text string, at time.Time) UserFacingError {
	return NewUserFacingError(instanceID, "", text, "", "", at)
}

func failedMany(instanceID InstanceID, count int) []UserFacingError {
	var failed []UserFacingError
	for i := range count {
		failed = append(failed, failedOnce(instanceID, fmt.Sprintf("error %d", i), errorsNow))
	}
	return failed
}

func TestUserFacingErrorKeepsItsTextsButReplacesInvalidUTF8(t *testing.T) {
	t.Parallel()
	const text, cause, rawData = " a\n\x1b[31m\u200b", "first\nsecond", "{\"a\":\x00\x1b\n"
	failed := NewUserFacingError("i", "s", text, cause, rawData, errorsNow)
	require.NoError(t, failed.Validate())
	require.Equal(t, UserFacingError{InstanceID: "i", SessionID: "s", Text: text, Cause: cause, RawData: rawData, Count: 1, LastAt: errorsNow}, failed)

	broken := NewUserFacingError("i", "", "a\xffb", "a\xffb", "a\xffb", errorsNow)
	require.NoError(t, broken.Validate())
	require.Equal(t, []string{"a\ufffdb", "a\ufffdb", "a\ufffdb"}, []string{broken.Text, broken.Cause, broken.RawData})
}

func TestLongFieldsOfAUserFacingErrorAreCutOnARuneBoundary(t *testing.T) {
	t.Parallel()
	for _, char := range []string{"a", "é", "…", "😀", "\xff\xfea"} {
		for shift := range utf8.UTFMax {
			long := strings.Repeat("x", shift) + strings.Repeat(char, maxErrorRawDataBytes+1)
			failed := NewUserFacingError("i", "s", long, long, long, errorsNow)
			require.NoError(t, failed.Validate())
			for value, maxBytes := range map[string]int{failed.Text: maxErrorTextBytes, failed.Cause: maxErrorCauseBytes, failed.RawData: maxErrorRawDataBytes} {
				require.True(t, strings.HasSuffix(value, cutMark))
				require.Greater(t, len(value), maxBytes-utf8.UTFMax)
			}
		}
	}
	exact := strings.Repeat("x", maxErrorTextBytes)
	require.Equal(t, exact, failedOnce("i", exact, errorsNow).Text)
}

func TestValidateRejectsABadUserFacingError(t *testing.T) {
	t.Parallel()
	valid := failedOnce("i", "text", errorsNow)
	require.NoError(t, valid.Validate())
	for name, change := range map[string]func(*UserFacingError){
		"no instance":        func(e *UserFacingError) { e.InstanceID = "" },
		"no text":            func(e *UserFacingError) { e.Text = "" },
		"blank text":         func(e *UserFacingError) { e.Text = " \n" },
		"no count":           func(e *UserFacingError) { e.Count = 0 },
		"no time":            func(e *UserFacingError) { e.LastAt = time.Time{} },
		"long text":          func(e *UserFacingError) { e.Text = strings.Repeat("a", maxErrorTextBytes+1) },
		"long cause":         func(e *UserFacingError) { e.Cause = strings.Repeat("a", maxErrorCauseBytes+1) },
		"long raw data":      func(e *UserFacingError) { e.RawData = strings.Repeat("a", maxErrorRawDataBytes+1) },
		"broken text":        func(e *UserFacingError) { e.Text = "\xff" },
		"broken raw data":    func(e *UserFacingError) { e.RawData = "\xff" },
		"broken UTF-8 cause": func(e *UserFacingError) { e.Cause = "\xff" },
	} {
		invalid := valid
		change(&invalid)
		require.ErrorIs(t, invalid.Validate(), ErrInvalidUserFacingError, name)
	}
}

func TestEqualErrorsBecomeOneWithTheLastDetails(t *testing.T) {
	t.Parallel()
	later := errorsNow.Add(time.Minute)
	first := NewUserFacingError("i", "s1", "same", "cause 1", "raw 1", errorsNow)
	other := failedOnce("i", "other", errorsNow)
	foreign := failedOnce("j", "same", errorsNow)
	last := NewUserFacingError("i", "s2", "same", "cause 2", "raw 2", later)
	kept := AddUserFacingErrors([]UserFacingError{first, other, foreign}, []UserFacingError{first, last}, later)
	last.Count = 3
	require.Equal(t, []UserFacingError{other, foreign, last}, kept)
}

func TestErrorCountsForADayAfterItsLastOccurrence(t *testing.T) {
	t.Parallel()
	failed := failedOnce("i", "text", errorsNow)
	for _, distance := range []time.Duration{24*time.Hour - time.Second, time.Second - 24*time.Hour} {
		now := errorsNow.Add(distance)
		require.True(t, failed.IsRecent(now), distance)
		require.Equal(t, 2, AddUserFacingErrors([]UserFacingError{failed}, []UserFacingError{failedOnce("i", "text", now)}, now)[0].Count)
	}
	for _, now := range []time.Time{errorsNow.Add(24 * time.Hour), errorsNow.Add(-24 * time.Hour), errorsNow.AddDate(-1000, 0, 0)} {
		require.False(t, failed.IsRecent(now), now)
		again := failedOnce("i", "text", now)
		require.Equal(t, []UserFacingError{again}, AddUserFacingErrors([]UserFacingError{failed}, []UserFacingError{again}, now), "the count starts again")
		require.Empty(t, RecentUserFacingErrors([]UserFacingError{failed}, now))
		require.Empty(t, DismissUserFacingErrors([]UserFacingError{failed}, nil, now))
	}
}

func TestOldestErrorsOfAnInstanceGoFirst(t *testing.T) {
	t.Parallel()
	other := failedOnce("other", "text", errorsNow)
	failed := failedMany("i", maxErrorsPerInstance+5)
	kept := AddUserFacingErrors([]UserFacingError{other}, failed, errorsNow)
	require.Equal(t, append([]UserFacingError{other}, failed[5:]...), kept)

	earlier := errorsNow.Add(-time.Hour)
	repeated := failedOnce("i", failed[5].Text, earlier)
	added := failedOnce("i", "new", earlier)
	kept = AddUserFacingErrors(kept, []UserFacingError{repeated, added}, earlier)
	repeated.Count = 2
	require.Equal(t, slices.Concat([]UserFacingError{other}, failed[7:], []UserFacingError{repeated, added}), kept, "a clock that went back does not change the order")
}

func TestOldestErrorsOfAllInstancesGoFirst(t *testing.T) {
	t.Parallel()
	var failed []UserFacingError
	for i := range maxErrors/maxErrorsPerInstance + 1 {
		failed = append(failed, failedMany(InstanceID(fmt.Sprintf("i%d", i)), maxErrorsPerInstance)...)
	}
	require.Equal(t, failed[maxErrorsPerInstance:], AddUserFacingErrors(nil, failed, errorsNow))
}

func TestDismissKeepsAnErrorThatHappenedAgain(t *testing.T) {
	t.Parallel()
	listed := failedMany("i", 3)
	stored := slices.Clone(listed)
	stored[0].Count++
	stored[1].LastAt = errorsNow.Add(time.Second)
	unlisted := failedOnce("j", listed[2].Text, errorsNow)
	stored = append(stored, unlisted)
	require.Equal(t, []UserFacingError{stored[0], stored[1], unlisted}, DismissUserFacingErrors(stored, listed, errorsNow))
}
