package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/sekogan/minime/internal/model"
)

const (
	selectUserFacingErrors = `SELECT instance_id, coalesce(session_id, ''), text, cause, raw_data, count, last_at
FROM user_facing_errors ORDER BY id`
	putUserFacingError = `INSERT OR REPLACE INTO user_facing_errors (instance_id, session_id, text, cause, raw_data, count, last_at)
VALUES (?1, nullif(?2, ''), ?3, ?4, ?5, ?6, ?7)`
	deleteUserFacingError = `DELETE FROM user_facing_errors WHERE instance_id = ? AND text = ?`
)

// UserFacingErrors returns all user-facing errors in the order of their last
// PutUserFacingError, oldest first. They can be old.
func (s *Store) UserFacingErrors(ctx context.Context) ([]model.UserFacingError, error) {
	var stored []model.UserFacingError
	err := s.readEach(ctx, selectUserFacingErrors, nil, func(result *sql.Rows) error {
		var instanceID, sessionID string
		var lastAt int64
		var userFacingError model.UserFacingError
		err := result.Scan(&instanceID, &sessionID, &userFacingError.Text, &userFacingError.Cause,
			&userFacingError.RawData, &userFacingError.Count, &lastAt)
		if err != nil {
			return err
		}
		userFacingError.InstanceID = model.InstanceID(instanceID)
		userFacingError.SessionID = model.SessionID(sessionID)
		userFacingError.LastAt = timeFromMillis(lastAt)
		stored = append(stored, userFacingError)
		return userFacingError.Validate()
	})
	return stored, err
}

// PutUserFacingError adds the error and makes it the last one. It replaces a
// stored error with the same instance and the same text.
func (s *Store) PutUserFacingError(ctx context.Context, userFacingError model.UserFacingError) error {
	err := userFacingError.Validate()
	if err != nil {
		return err
	}
	_, err = s.write(ctx, putUserFacingError, string(userFacingError.InstanceID), string(userFacingError.SessionID),
		userFacingError.Text, userFacingError.Cause, userFacingError.RawData, userFacingError.Count, userFacingError.LastAt.UnixMilli())
	return err
}

// RemoveUserFacingError removes the error of the instance with this text. An
// unknown error is an error that wraps model.ErrNotFound.
func (s *Store) RemoveUserFacingError(ctx context.Context, instanceID model.InstanceID, text string) error {
	found, err := s.write(ctx, deleteUserFacingError, string(instanceID), text)
	return requireFound(found, err, "user-facing error", fmt.Sprintf("%s: %s", instanceID, text))
}
