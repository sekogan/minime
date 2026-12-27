package store

import (
	"context"

	"github.com/sekogan/minime/internal/model"
)

const (
	selectStartBucket     = `SELECT coalesce(starts_full_at, 0), coalesce(starts_per_hour, 0) FROM limits`
	updateStartBucket     = `UPDATE limits SET starts_full_at = nullif(?, 0), starts_per_hour = nullif(?, 0)`
	selectRequestRefusals = `SELECT refusal_count, coalesce(last_refusal_at, 0), coalesce(last_refusal_creator_id, '') FROM limits`
	updateRequestRefusals = `UPDATE limits SET refusal_count = ?, last_refusal_at = nullif(?, 0), last_refusal_creator_id = nullif(?, '')`
)

// StartBucket returns the token bucket of the automatic starts.
func (s *Store) StartBucket(ctx context.Context) (model.StartBucket, error) {
	var fullAt int64
	var perHour int
	err := s.conn.QueryRowContext(ctx, selectStartBucket).Scan(&fullAt, &perHour)
	if err != nil {
		return model.StartBucket{}, s.withPath(err)
	}
	bucket := model.StartBucket{FullAt: optionalTimeFromMillis(fullAt), PerHour: perHour}
	err = bucket.Validate()
	if err != nil {
		return model.StartBucket{}, s.withPath(err)
	}
	return bucket, nil
}

// UpdateStartBucket replaces the token bucket of the automatic starts.
func (s *Store) UpdateStartBucket(ctx context.Context, bucket model.StartBucket) error {
	err := bucket.Validate()
	if err != nil {
		return err
	}
	_, err = s.write(ctx, updateStartBucket, optionalMillisFromTime(bucket.FullAt), bucket.PerHour)
	return err
}

// RequestRefusals returns the refusals of session requests.
func (s *Store) RequestRefusals(ctx context.Context) (model.RequestRefusals, error) {
	var count int
	var lastAt int64
	var lastCreatorID string
	err := s.conn.QueryRowContext(ctx, selectRequestRefusals).Scan(&count, &lastAt, &lastCreatorID)
	if err != nil {
		return model.RequestRefusals{}, s.withPath(err)
	}
	refusals := model.RequestRefusals{Count: count, LastAt: optionalTimeFromMillis(lastAt), LastCreatorID: model.SessionID(lastCreatorID)}
	err = refusals.Validate()
	if err != nil {
		return model.RequestRefusals{}, s.withPath(err)
	}
	return refusals, nil
}

// UpdateRequestRefusals replaces the refusals of session requests.
func (s *Store) UpdateRequestRefusals(ctx context.Context, refusals model.RequestRefusals) error {
	err := refusals.Validate()
	if err != nil {
		return err
	}
	_, err = s.write(ctx, updateRequestRefusals, refusals.Count, optionalMillisFromTime(refusals.LastAt), string(refusals.LastCreatorID))
	return err
}
