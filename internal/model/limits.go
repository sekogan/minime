package model

import (
	"errors"
	"fmt"
	"math"
	"time"
)

var (
	// ErrInvalidStartRate is the error for a rate with a bad field.
	ErrInvalidStartRate = errors.New("invalid rate of automatic starts")
	// ErrInvalidStartBucket is the error for a bucket with a bad field.
	ErrInvalidStartBucket = errors.New("invalid token bucket of automatic starts")
	// ErrInvalidRefusals is the error for refusals with a bad field.
	ErrInvalidRefusals = errors.New("invalid refusals of session requests")
)

// StartLimits are the limits of the automatic starts.
type StartLimits struct {
	// MaxInstances stops the starts while this many instances run.
	MaxInstances int
	Rate         StartRate
}

// StartRate limits the automatic starts in a period of time. In any period at
// most Burst sessions start and PerHour more for each hour of it.
type StartRate struct {
	// Burst is the most starts in quick succession.
	Burst int
	// PerHour is the number of starts that become available again each hour.
	PerHour int
}

// Validate accepts only positive fields. Any other one is an error that wraps
// ErrInvalidStartRate.
func (r StartRate) Validate() error {
	if r.Burst < 1 || r.PerHour < 1 {
		return fmt.Errorf("%w: burst %d, %d per hour", ErrInvalidStartRate, r.Burst, r.PerHour)
	}
	return nil
}

// tokenPeriod is the time in which one token comes back.
func (r StartRate) tokenPeriod() time.Duration {
	return max(time.Hour/time.Duration(r.PerHour), 1)
}

// fillPeriod is the time in which an empty bucket becomes full. A period that
// does not fit a time.Duration is cut.
func (r StartRate) fillPeriod() time.Duration {
	tokenPeriod := r.tokenPeriod()
	return tokenPeriod * min(time.Duration(r.Burst), math.MaxInt64/tokenPeriod)
}

// StartBucket is a token bucket for the automatic starts. Each of them takes
// one token. The tokens come back over time. The zero value is a full bucket.
type StartBucket struct {
	// FullAt is the time when the bucket is full again.
	FullAt time.Time
	// PerHour is the number of tokens per hour that FullAt belongs to. A new
	// rate needs another FullAt for the same number of tokens.
	PerHour int
}

// Validate accepts a time only together with a positive rate, and a rate only
// together with a time. Any other bucket is an error that wraps
// ErrInvalidStartBucket.
func (b StartBucket) Validate() error {
	if b.PerHour < 0 || b.FullAt.IsZero() != (b.PerHour == 0) {
		return fmt.Errorf("%w: full at %s, %d per hour", ErrInvalidStartBucket, b.FullAt, b.PerHour)
	}
	return nil
}

// TakeToken returns the bucket with one token less. The bucket and rate must be
// valid. A bucket of another rate keeps its number of missing tokens.
//
// Without a token the error wraps ErrSessionLimit. The caller must store the
// returned bucket also then. It is never emptier than an empty bucket of this
// rate. So a clock that went back or a new rate cannot block the starts for
// longer than an empty bucket does.
func (b StartBucket) TakeToken(rate StartRate, now time.Time) (StartBucket, error) {
	err := rate.Validate()
	if err != nil {
		return b, err
	}
	b = b.convertedTo(rate, now)
	nextAt := b.NextTokenAt(rate, now)
	if nextAt.After(now) {
		return b, fmt.Errorf("%w: no automatic start until %s", ErrSessionLimit, nextAt.Format(time.RFC3339))
	}
	b.FullAt = b.FullAt.Add(rate.tokenPeriod())
	return b, nil
}

// NextTokenAt returns the time when the bucket has a token. It is now if the
// bucket has one already. The bucket and rate must be valid.
func (b StartBucket) NextTokenAt(rate StartRate, now time.Time) time.Time {
	untilFull := b.convertedTo(rate, now).FullAt.Sub(now)
	return now.Add(max(untilFull-(rate.fillPeriod()-rate.tokenPeriod()), 0))
}

// convertedTo returns the bucket for the rate with the same number of missing
// tokens. At most all tokens of the rate are missing. A full bucket is full at
// now.
func (b StartBucket) convertedTo(rate StartRate, now time.Time) StartBucket {
	untilFull := b.FullAt.Sub(now)
	if untilFull <= 0 {
		return StartBucket{FullAt: now, PerHour: rate.PerHour}
	}
	fillPeriod := rate.fillPeriod()
	if b.PerHour != rate.PerHour {
		missingTokens := float64(untilFull) / float64(StartRate{PerHour: b.PerHour}.tokenPeriod())
		scaled := missingTokens * float64(rate.tokenPeriod())
		if scaled < float64(fillPeriod) {
			untilFull = time.Duration(scaled)
		} else {
			untilFull = fillPeriod
		}
	}
	return StartBucket{FullAt: now.Add(min(untilFull, fillPeriod)), PerHour: rate.PerHour}
}

// PendingLimit is a limit of pending sessions.
type PendingLimit struct {
	// Max is the most sessions that can wait.
	Max int
	// IsPerCreator is true if only the sessions of one creator count.
	IsPerCreator bool
}

// ReachedPendingLimit returns the limit that lets no further session of a
// creator wait. It returns false if there is none. total is the number of all
// pending sessions and byCreator the number of those of this creator. At most
// maxPending sessions can wait. One creator gets half of them, rounded up. So
// one faulty session cannot take all places if there are two or more.
func ReachedPendingLimit(total, byCreator, maxPending int) (PendingLimit, bool) {
	if total >= maxPending {
		return PendingLimit{Max: maxPending}, true
	}
	share := maxPending/2 + maxPending%2
	return PendingLimit{Max: share, IsPerCreator: true}, byCreator >= share
}

// RequestRefusedError is the error for a session request that a limit of the
// pending sessions refused. It wraps ErrInvalidEvent.
type RequestRefusedError struct {
	// Event holds the whole request, its creator and its time.
	Event SessionRequestedEvent
	// InstanceID names the instance whose log holds the request.
	InstanceID InstanceID
	Limit      PendingLimit
}

func (e *RequestRefusedError) Error() string {
	counted := "pending sessions"
	if e.Limit.IsPerCreator {
		counted += " of one creator"
	}
	return fmt.Sprintf("%v: session request with the key %q of the session %q: at most %d %s are allowed",
		ErrInvalidEvent, e.Event.Request.Key, e.Event.SessionID, e.Limit.Max, counted)
}

func (e *RequestRefusedError) Unwrap() error {
	return ErrInvalidEvent
}

// refusalPeriod is the time after which a refusal no longer matters.
const refusalPeriod = 24 * time.Hour

// RequestRefusals tells how many session requests a limit refused. The zero
// value means none.
type RequestRefusals struct {
	Count int
	// LastAt is the time of the last refusal.
	LastAt time.Time
	// LastCreatorID names the session that sent the last refused request. It
	// can be gone from the model.
	LastCreatorID SessionID
}

// Add returns the refusals with one more of now. The count starts again if the
// last refusal is not recent.
func (r RequestRefusals) Add(creatorID SessionID, now time.Time) RequestRefusals {
	if !r.IsRecent(now) {
		r.Count = 0
	}
	return RequestRefusals{Count: r.Count + 1, LastAt: now, LastCreatorID: creatorID}
}

// IsRecent reports whether the last refusal is less than 24 hours away from
// now. A clock that went back can put it after now.
func (r RequestRefusals) IsRecent(now time.Time) bool {
	return r.Count > 0 && now.Sub(r.LastAt).Abs() < refusalPeriod
}

func (r RequestRefusals) Validate() error {
	if r.Count < 0 {
		return fmt.Errorf("%w: count %d", ErrInvalidRefusals, r.Count)
	}
	if r.Count > 0 && (r.LastAt.IsZero() || r.LastCreatorID == "") {
		return fmt.Errorf("%w: %d without a time or a creator", ErrInvalidRefusals, r.Count)
	}
	return nil
}
