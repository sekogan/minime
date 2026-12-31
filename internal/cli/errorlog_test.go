package cli

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
)

func TestErrorLogWorksOnTheDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	modelStore, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	defer func() { require.NoError(t, modelStore.Close()) }()
	log := errorlog.New(modelStore, noStatusLine{})
	now := time.Now()
	failed := func(text string) model.UserFacingError {
		return model.NewUserFacingError("k3f9", "", text, "", "", now)
	}
	require.NoError(t, log.Record(ctx, []model.UserFacingError{failed("seen"), failed("repeated")}, now))
	listed, err := log.List(ctx, now)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	require.NoError(t, modelStore.Update(ctx, func() error {
		return log.RecordInUpdate(ctx, []model.UserFacingError{failed("repeated")}, now)
	}))
	require.NoError(t, log.Dismiss(ctx, listed, now))
	left, err := log.List(ctx, now)
	require.NoError(t, err)
	require.Len(t, left, 1)
	require.Equal(t, "repeated", left[0].Text)
	require.Equal(t, 2, left[0].Count)
}
