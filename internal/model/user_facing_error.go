package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The longest texts of a user-facing error, in bytes.
const (
	maxErrorTextBytes    = 512
	maxErrorCauseBytes   = 1 << 10
	maxErrorRawDataBytes = 4 << 10
)

const (
	maxErrorsPerInstance = 20
	maxErrors            = 100
	errorPeriod          = 24 * time.Hour
	cutMark              = "…"
)

// ErrInvalidUserFacingError is the error for a user-facing error with a bad
// field.
var ErrInvalidUserFacingError = errors.New("invalid user-facing error")

// UserFacingError is an error of a session that the user must see. It stands for
// all equal errors. Two errors are equal if they have the same instance and the
// same text.
//
// These functions create or change user-facing errors:
//   - NewUserFacingError returns an error that happened once.
//   - AddUserFacingErrors adds new errors to the stored ones.
//   - DismissUserFacingErrors removes the errors that the user has seen.
type UserFacingError struct {
	// InstanceID names the instance whose log holds the line. It can be gone
	// from the model.
	InstanceID InstanceID
	// SessionID names the session that caused the error. It is empty if the
	// session is not known or does not belong to the instance. The session can
	// be gone from the model.
	SessionID SessionID
	// Text says what failed. Like Cause and RawData it can hold control
	// characters.
	Text string
	// Cause is the exact cause. It can be empty and can have several lines.
	Cause string
	// RawData is the line of the log. It is empty for an empty line.
	RawData string
	// Count tells how often the error happened.
	Count int
	// LastAt is the time of the last occurrence. SessionID, Cause and RawData
	// belong to this occurrence.
	LastAt time.Time
}

// NewUserFacingError returns an error that happened once at the time. It replaces
// invalid UTF-8 in the text, the cause and the raw data. It cuts what is too
// long. A cut text ends with "…". The text must not be blank, and the other
// fields must be valid.
func NewUserFacingError(instanceID InstanceID, sessionID SessionID, text, cause, rawData string, at time.Time) UserFacingError {
	return UserFacingError{
		InstanceID: instanceID,
		SessionID:  sessionID,
		Text:       cutText(validUTF8(text), maxErrorTextBytes),
		Cause:      cutText(validUTF8(cause), maxErrorCauseBytes),
		RawData:    cutText(validUTF8(rawData), maxErrorRawDataBytes),
		Count:      1,
		LastAt:     at,
	}
}

// Validate accepts only an error as NewUserFacingError returns it, with any
// positive count. Any other one is an error that wraps ErrInvalidUserFacingError.
func (e UserFacingError) Validate() error {
	switch {
	case e.InstanceID == "":
		return fmt.Errorf("%w: no instance", ErrInvalidUserFacingError)
	case isBlank(e.Text):
		return fmt.Errorf("%w: no text", ErrInvalidUserFacingError)
	case e.Count < 1:
		return fmt.Errorf("%w: count %d", ErrInvalidUserFacingError, e.Count)
	case e.LastAt.IsZero():
		return fmt.Errorf("%w: no time", ErrInvalidUserFacingError)
	}
	for _, field := range []struct {
		name, value string
		maxBytes    int
	}{
		{"text", e.Text, maxErrorTextBytes},
		{"cause", e.Cause, maxErrorCauseBytes},
		{"raw data", e.RawData, maxErrorRawDataBytes},
	} {
		if len(field.value) > field.maxBytes {
			return fmt.Errorf("%w: the %s has %d bytes, at most %d are allowed", ErrInvalidUserFacingError, field.name, len(field.value), field.maxBytes)
		}
		if !utf8.ValidString(field.value) {
			return fmt.Errorf("%w: the %s is not valid UTF-8", ErrInvalidUserFacingError, field.name)
		}
	}
	return nil
}

// IsRecent reports whether the last occurrence is less than 24 hours away from
// now. A clock that went back can put it after now.
func (e UserFacingError) IsRecent(now time.Time) bool {
	return now.Sub(e.LastAt).Abs() < errorPeriod
}

type userFacingErrorKey struct {
	instanceID InstanceID
	text       string
}

func (e UserFacingError) key() userFacingErrorKey {
	return userFacingErrorKey{instanceID: e.InstanceID, text: e.Text}
}

// RecentUserFacingErrors returns the errors that are recent at now. It keeps
// their order.
func RecentUserFacingErrors(userFacingErrors []UserFacingError, now time.Time) []UserFacingError {
	var recent []UserFacingError
	for _, userFacingError := range userFacingErrors {
		if userFacingError.IsRecent(now) {
			recent = append(recent, userFacingError)
		}
	}
	return recent
}

// AddUserFacingErrors returns the errors to keep after the added ones happened.
// Both lists and the result are in the order of the last occurrence, oldest
// first. This order decides which error is older, not the time. So a clock that
// went back does no harm.
//
// Equal errors become one with the sum of the counts. The last of them gives the
// other fields. A stored error that is not recent at now does not count. At most
// 20 errors of one instance and 100 in total stay. The oldest ones go first.
func AddUserFacingErrors(stored, added []UserFacingError, now time.Time) []UserFacingError {
	all := slices.Concat(RecentUserFacingErrors(stored, now), added)
	counts := map[userFacingErrorKey]int{}
	for _, userFacingError := range all {
		counts[userFacingError.key()] += userFacingError.Count
	}
	countByInstance := map[InstanceID]int{}
	isSeen := map[userFacingErrorKey]bool{}
	var kept []UserFacingError
	for _, userFacingError := range slices.Backward(all) {
		key := userFacingError.key()
		if isSeen[key] || countByInstance[key.instanceID] == maxErrorsPerInstance {
			continue
		}
		if len(kept) == maxErrors {
			break
		}
		isSeen[key] = true
		countByInstance[key.instanceID]++
		userFacingError.Count = counts[key]
		kept = append(kept, userFacingError)
	}
	slices.Reverse(kept)
	return kept
}

// DismissUserFacingErrors returns the stored errors without the listed ones and
// without those that are not recent at now. A listed error stays if it happened
// again since the caller read it.
func DismissUserFacingErrors(stored, listed []UserFacingError, now time.Time) []UserFacingError {
	listedByKey := map[userFacingErrorKey]UserFacingError{}
	for _, userFacingError := range listed {
		listedByKey[userFacingError.key()] = userFacingError
	}
	return slices.DeleteFunc(RecentUserFacingErrors(stored, now), func(userFacingError UserFacingError) bool {
		seen, ok := listedByKey[userFacingError.key()]
		return ok && seen.Count == userFacingError.Count && seen.LastAt.Equal(userFacingError.LastAt)
	})
}

func validUTF8(text string) string {
	return strings.ToValidUTF8(text, string(utf8.RuneError))
}

// cutText cuts a valid UTF-8 text to maxBytes on a rune boundary.
func cutText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	end := maxBytes - len(cutMark)
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + cutMark
}
