package errorlog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

var (
	testNow         = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	errInjected     = errors.New("injected")
	errNestedUpdate = errors.New("nested update")
	errOutside      = errors.New("write outside of an update")
)

// fakeStore fails for a nested Update and for a write outside of one.
type fakeStore struct {
	stored     []model.UserFacingError
	writes     int
	isUpdating bool
	readErr    error
	writeErr   error
}

func (s *fakeStore) Update(_ context.Context, change func() error) error {
	if s.isUpdating {
		return errNestedUpdate
	}
	before := slices.Clone(s.stored)
	s.isUpdating = true
	err := change()
	s.isUpdating = false
	if err != nil {
		s.stored = before
	}
	return err
}

func (s *fakeStore) UserFacingErrors(context.Context) ([]model.UserFacingError, error) {
	return slices.Clone(s.stored), s.readErr
}

func (s *fakeStore) PutUserFacingError(_ context.Context, userFacingError model.UserFacingError) error {
	s.remove(userFacingError.InstanceID, userFacingError.Text)
	s.stored = append(s.stored, userFacingError)
	return cmp.Or(userFacingError.Validate(), s.wrote())
}

func (s *fakeStore) RemoveUserFacingError(_ context.Context, instanceID model.InstanceID, text string) error {
	if !s.remove(instanceID, text) {
		return model.ErrNotFound
	}
	return s.wrote()
}

func (s *fakeStore) remove(instanceID model.InstanceID, text string) bool {
	count := len(s.stored)
	s.stored = slices.DeleteFunc(s.stored, func(e model.UserFacingError) bool { return e.InstanceID == instanceID && e.Text == text })
	return len(s.stored) < count
}

func (s *fakeStore) wrote() error {
	s.writes++
	if !s.isUpdating {
		return errOutside
	}
	return s.writeErr
}

// fakeStatusLine records the number of stored errors at each redraw. Every
// redraw fails.
type fakeStatusLine struct {
	store   *fakeStore
	redraws []int
}

func (l *fakeStatusLine) Redraw(context.Context) error {
	if l.store.isUpdating {
		panic(errNestedUpdate)
	}
	l.redraws = append(l.redraws, len(l.store.stored))
	return errInjected
}

func failed(instanceID model.InstanceID, text string, at time.Time) model.UserFacingError {
	return model.NewUserFacingError(instanceID, "", text, "", "", at)
}

func record(t *testing.T, log *Log, now time.Time, userFacingErrors ...model.UserFacingError) {
	t.Helper()
	require.NoError(t, log.Record(context.Background(), userFacingErrors, now))
}

func list(t *testing.T, log *Log, now time.Time) []model.UserFacingError {
	t.Helper()
	listed, err := log.List(context.Background(), now)
	require.NoError(t, err)
	count, err := log.Count(context.Background(), now)
	require.NoError(t, err)
	require.Len(t, listed, count)
	return listed
}

func texts(userFacingErrors []model.UserFacingError) []string {
	var found []string
	for _, userFacingError := range userFacingErrors {
		found = append(found, userFacingError.Text)
	}
	return found
}

func TestListShowsTheNewestErrorFirst(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	log := New(store, &fakeStatusLine{store: store})
	record(t, log, testNow, failed("i", "a", testNow), failed("i", "b", testNow), failed("j", "c", testNow))
	require.Equal(t, []string{"c", "b", "a"}, texts(list(t, log, testNow)))
	later := testNow.Add(time.Minute)
	record(t, log, later, failed("i", "a", later))
	listed := list(t, log, later)
	require.Equal(t, []string{"a", "c", "b"}, texts(listed))
	require.Equal(t, 2, listed[0].Count)
	require.Equal(t, later, listed[0].LastAt)
}

func TestFloodOfErrorsCausesFewWrites(t *testing.T) {
	t.Parallel()
	const count = 50000
	for name, test := range map[string]struct {
		textOf     func(i int) string
		wantWrites int
		wantCount  int
	}{
		"equal":     {func(int) string { return "same" }, 1, count},
		"different": {func(i int) string { return fmt.Sprintf("error %d", i) }, 20, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &fakeStore{}
			log := New(store, &fakeStatusLine{store: store})
			var flood []model.UserFacingError
			for i := range count {
				flood = append(flood, failed("i", test.textOf(i), testNow))
			}
			record(t, log, testNow, flood...)
			require.Equal(t, test.wantWrites, store.writes)
			listed := list(t, log, testNow)
			require.Len(t, listed, test.wantWrites)
			require.Equal(t, test.textOf(count-1), listed[0].Text)
			require.Equal(t, test.wantCount, listed[0].Count)
		})
	}
}

func TestRecordWritesOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	log := New(store, &fakeStatusLine{store: store})
	record(t, log, testNow, failed("i", "a", testNow), failed("i", "b", testNow))
	store.writes = 0
	record(t, log, testNow)
	require.Zero(t, store.writes)
	record(t, log, testNow, failed("i", "a", testNow))
	require.Equal(t, 1, store.writes)
}

func TestRecordInUpdateIsAPartOfTheUpdateOfTheCaller(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &fakeStore{}
	log := New(store, &fakeStatusLine{store: store})
	added := []model.UserFacingError{failed("i", "a", testNow)}
	require.ErrorIs(t, store.Update(ctx, func() error {
		require.NoError(t, log.RecordInUpdate(ctx, added, testNow))
		return errInjected
	}), errInjected)
	require.Empty(t, store.stored)
	require.NoError(t, store.Update(ctx, func() error { return log.RecordInUpdate(ctx, added, testNow) }))
	require.Equal(t, added, store.stored)
}

func TestOldErrorsAreHiddenAndGoAwayWithTheNextWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, write := range map[string]func(*Log, time.Time) error{
		"record": func(log *Log, now time.Time) error {
			return log.Record(ctx, []model.UserFacingError{failed("i", "new", now)}, now)
		},
		"dismiss": func(log *Log, now time.Time) error { return log.Dismiss(ctx, nil, now) },
	} {
		store := &fakeStore{}
		log := New(store, &fakeStatusLine{store: store})
		record(t, log, testNow, failed("i", "old", testNow))
		later := testNow.Add(24 * time.Hour)
		require.Len(t, list(t, log, later.Add(-time.Second)), 1, name)
		require.Empty(t, list(t, log, later), name)
		require.Len(t, store.stored, 1, "a read removes nothing")
		require.NoError(t, write(log, later), name)
		require.NotContains(t, texts(store.stored), "old", name)
	}
}

func TestDismissRemovesOnlyWhatTheCallerListed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &fakeStore{}
	log := New(store, &fakeStatusLine{store: store})
	record(t, log, testNow, failed("i", "seen", testNow), failed("i", "repeated", testNow))
	listed := list(t, log, testNow)
	record(t, log, testNow, failed("i", "repeated", testNow), failed("j", "seen", testNow))
	require.NoError(t, log.Dismiss(ctx, listed, testNow))
	left := list(t, log, testNow)
	require.Equal(t, []string{"seen", "repeated"}, texts(left))
	require.Equal(t, model.InstanceID("j"), left[0].InstanceID)

	require.NoError(t, log.Dismiss(ctx, left, testNow))
	require.NoError(t, log.Dismiss(ctx, left, testNow), "another process dismissed them")
	require.Empty(t, store.stored)
	record(t, log, testNow, failed("i", "seen", testNow))
	require.Equal(t, 1, list(t, log, testNow)[0].Count, "a dismissed error is new again")
}

func TestOnlyASuccessfulDismissRedrawsTheStatusLine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &fakeStore{}
	statusLine := &fakeStatusLine{store: store}
	log := New(store, statusLine)
	record(t, log, testNow, failed("i", "a", testNow), failed("i", "b", testNow))
	require.Empty(t, statusLine.redraws, "the caller of Record redraws")
	listed := list(t, log, testNow)[:1]
	store.writeErr = errInjected
	require.ErrorIs(t, log.Dismiss(ctx, listed, testNow), errInjected)
	require.Empty(t, statusLine.redraws)
	store.writeErr = nil
	require.NoError(t, log.Dismiss(ctx, listed, testNow), "a failed redraw is ignored")
	require.Equal(t, []int{1}, statusLine.redraws)
	log.RedrawStatusLine(ctx)
	require.Equal(t, []int{1, 1}, statusLine.redraws)
}

func TestFailureOfTheStoreIsReturnedAndChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := &fakeStore{}
	log := New(store, &fakeStatusLine{store: store})
	record(t, log, testNow, failed("i", "a", testNow))
	before := slices.Clone(store.stored)
	store.writeErr = errInjected
	require.ErrorIs(t, log.Record(ctx, []model.UserFacingError{failed("i", "b", testNow)}, testNow), errInjected)
	require.ErrorIs(t, log.Dismiss(ctx, before, testNow), errInjected)
	require.Equal(t, before, store.stored)
	store.readErr = errInjected
	_, err := log.Count(ctx, testNow)
	require.ErrorIs(t, err, errInjected)
	require.ErrorIs(t, log.Record(ctx, before, testNow), errInjected)
}
