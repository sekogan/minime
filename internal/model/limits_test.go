package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRefusalsNeedATimeAndACreator(t *testing.T) {
	t.Parallel()
	valid := RequestRefusals{Count: 1, LastAt: time.Unix(1, 0), LastCreatorID: "creator"}
	require.NoError(t, valid.Validate())
	require.NoError(t, RequestRefusals{}.Validate())
	for _, change := range []func(*RequestRefusals){
		func(r *RequestRefusals) { r.Count = -1 },
		func(r *RequestRefusals) { r.LastAt = time.Time{} },
		func(r *RequestRefusals) { r.LastCreatorID = "" },
	} {
		invalid := valid
		change(&invalid)
		require.ErrorIs(t, invalid.Validate(), ErrInvalidRefusals)
	}
}
