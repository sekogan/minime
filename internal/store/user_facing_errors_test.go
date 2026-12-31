package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func storedErrors(t *testing.T, store *Store) []model.UserFacingError {
	t.Helper()
	stored, err := store.UserFacingErrors(context.Background())
	require.NoError(t, err)
	return stored
}

func TestStoreKeepsTheUserFacingErrorsInTheOrderOfTheirLastPut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	store := newStore(t, dir)
	first := model.NewUserFacingError("gone", "gone too", "same text", "two\nlines", "{\"a\":\x00\x1b\xff", startTime)
	second := model.NewUserFacingError("other", "", "same text", "", "", startTime.Add(-time.Hour))
	third := model.NewUserFacingError("gone", "", "another text", "", "", startTime)
	requireEveryFieldSet(t, first)
	for _, userFacingError := range []model.UserFacingError{first, second, third} {
		require.NoError(t, store.PutUserFacingError(ctx, userFacingError))
	}
	require.Equal(t, []model.UserFacingError{first, second, third}, storedErrors(t, newStore(t, dir)))

	first.Count, first.LastAt = 2, startTime.Add(-2*time.Hour)
	require.NoError(t, store.PutUserFacingError(ctx, first))
	require.Equal(t, []model.UserFacingError{second, third, first}, storedErrors(t, store))
	require.NoError(t, store.RemoveUserFacingError(ctx, first.InstanceID, first.Text))
	require.ErrorIs(t, store.RemoveUserFacingError(ctx, first.InstanceID, first.Text), model.ErrNotFound)
	require.Equal(t, []model.UserFacingError{second, third}, storedErrors(t, store))
}

func TestUserFacingErrorIsAPartOfTheUpdate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newStore(t, t.TempDir())
	require.ErrorIs(t, store.Update(ctx, func() error {
		require.NoError(t, store.PutUserFacingError(ctx, model.NewUserFacingError("i", "", "text", "", "", startTime)))
		return errChange
	}), errChange)
	require.Empty(t, storedErrors(t, store))
}

func TestStoreRejectsAnInvalidUserFacingError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := newStore(t, t.TempDir())
	invalid := model.NewUserFacingError("i", "", "", "", "", startTime)
	require.ErrorIs(t, store.PutUserFacingError(ctx, invalid), model.ErrInvalidUserFacingError)
	require.NoError(t, store.PutUserFacingError(ctx, model.NewUserFacingError("i", "", "text", "", "", startTime)))
	executeRaw(t, store, "UPDATE user_facing_errors SET text = ' '")
	_, err := store.UserFacingErrors(ctx)
	require.ErrorIs(t, err, model.ErrInvalidUserFacingError)
}
