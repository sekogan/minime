package model

import (
	"errors"
	"fmt"
	"time"
)

// ErrInvalidRefusals is the error for refusals with a bad field.
var ErrInvalidRefusals = errors.New("invalid refusals of session requests")

// StartBucket is a token bucket for the automatic starts. Each of them takes
// one token. The tokens come back over time. The zero value is a full bucket.
type StartBucket struct {
	// FullAt is the time when the bucket is full again.
	FullAt time.Time
	// PerHour is the number of tokens per hour that FullAt belongs to. A new
	// rate needs another FullAt for the same number of tokens.
	PerHour int
}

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

func (r RequestRefusals) Validate() error {
	if r.Count < 0 {
		return fmt.Errorf("%w: count %d", ErrInvalidRefusals, r.Count)
	}
	if r.Count > 0 && (r.LastAt.IsZero() || r.LastCreatorID == "") {
		return fmt.Errorf("%w: %d without a time or a creator", ErrInvalidRefusals, r.Count)
	}
	return nil
}
