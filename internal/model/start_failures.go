package model

import (
	"errors"
	"fmt"
	"time"
)

const (
	maxStartFailures = 3
	startRetryPeriod = time.Hour
)

// ErrInvalidStartFailures is the error for start failures with a bad field.
var ErrInvalidStartFailures = errors.New("invalid failures of session starts")

// StartFailures tells how many starts of pending sessions failed in a row.
// Several failures pause the automatic starts. During the pause one session
// starts per hour as a trial. The zero value means no failure.
type StartFailures struct {
	// Count is the number of failures. Repeated failures of one session count
	// once while no other session fails in between.
	Count int
	// LastSessionID names the session of the last failure. It can be gone from
	// the model.
	LastSessionID SessionID
	// RetryAt is the earliest time of the next trial.
	RetryAt time.Time
}

// Validate accepts a session and a time only together with a failure, and a
// failure only together with both. Any other value is an error that wraps
// ErrInvalidStartFailures.
func (f StartFailures) Validate() error {
	hasFailure := f.Count > 0
	if f.Count < 0 || hasFailure != (f.LastSessionID != "") || hasFailure == f.RetryAt.IsZero() {
		return fmt.Errorf("%w: count %d, last session %q, next trial at %s", ErrInvalidStartFailures, f.Count, f.LastSessionID, f.RetryAt)
	}
	return nil
}

// Add returns the failures with one more of now. The next trial is then an
// hour away.
func (f StartFailures) Add(sessionID SessionID, now time.Time) StartFailures {
	if sessionID != f.LastSessionID {
		f.Count++
	}
	return StartFailures{Count: f.Count, LastSessionID: sessionID, RetryAt: now.Add(startRetryPeriod)}
}

// IsPaused reports whether the failures pause the automatic starts.
func (f StartFailures) IsPaused() bool {
	return f.Count >= maxStartFailures
}

// TakeTrial returns the failures after an automatic start at now. Without a
// pause nothing changes. During the pause the start is a trial, and the next one
// is an hour away. If no trial is allowed yet, the error wraps ErrSessionLimit.
//
// A clock that went back can put RetryAt much more than an hour after now. A
// trial is then allowed.
func (f StartFailures) TakeTrial(now time.Time) (StartFailures, error) {
	if !f.IsPaused() {
		return f, nil
	}
	if f.NextTrialAt(now).After(now) {
		return f, fmt.Errorf("%w: %d starts failed, no automatic start until %s", ErrSessionLimit, f.Count, f.RetryAt.Format(time.RFC3339))
	}
	f.RetryAt = now.Add(startRetryPeriod)
	return f, nil
}

// NextTrialAt returns the time when the pause allows the next trial. It is now if
// a trial is allowed already or if there is no pause.
func (f StartFailures) NextTrialAt(now time.Time) time.Time {
	if f.IsPaused() && isBeforeRetry(f.RetryAt, now) {
		return f.RetryAt
	}
	return now
}

// CheckRetry returns an error that wraps ErrSessionLimit if the start of the
// pending session failed less than an hour ago. An automatic start must then
// wait. A session in any other state has no such limit.
func (s Session) CheckRetry(now time.Time) error {
	retryAt := s.NextRetryAt(now)
	if retryAt.After(now) {
		return fmt.Errorf("%w: the last start failed, no automatic start until %s", ErrSessionLimit, retryAt.Format(time.RFC3339))
	}
	return nil
}

// NextRetryAt returns the time when CheckRetry allows an automatic start. It is
// now if CheckRetry allows one already.
func (s Session) NextRetryAt(now time.Time) time.Time {
	retryAt := s.StartFailedAt.Add(startRetryPeriod)
	if s.State == StatePending && !s.StartFailedAt.IsZero() && isBeforeRetry(retryAt, now) {
		return retryAt
	}
	return now
}

// isBeforeRetry returns false if retryAt is too far away because the clock went
// back. A small excess over startRetryPeriod is normal. Another process can
// record a failure after the caller read now.
func isBeforeRetry(retryAt, now time.Time) bool {
	untilRetry := retryAt.Sub(now)
	return untilRetry > 0 && untilRetry <= startRetryPeriod+maxClockSkew
}
