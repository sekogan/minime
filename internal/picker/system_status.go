package picker

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	clockLayout         = "15:04"
	clockWithDateLayout = "2006-01-02 15:04"
)

// systemStatusLines tells when the next session starts by itself if a limit or
// a pause holds the automatic starts at now. Otherwise it returns no line. Both
// matter only to a pending session and only while the background watcher is on.
// The text about the pause replaces the one about the limit. The lines fit a
// list with a width of errorWidth.
func (p *Picker) systemStatusLines(ctx context.Context, now time.Time) ([]string, error) {
	if !p.isBackgroundWatcherOn {
		return nil, nil
	}
	bucket, err := p.store.StartBucket(ctx)
	if err != nil {
		return nil, err
	}
	failures, err := p.store.StartFailures(ctx)
	if err != nil {
		return nil, err
	}
	nextAt := bucket.NextTokenAt(p.startRate, now)
	if !nextAt.After(now) && !failures.IsPaused() {
		return nil, nil
	}
	summaries, err := p.store.SessionSummaries(ctx)
	if err != nil {
		return nil, err
	}
	pending := model.PendingSessions(summaries)
	switch {
	case len(pending) == 0:
		return nil, nil
	case failures.IsPaused():
		nextAt = slices.MaxFunc([]time.Time{nextAt, failures.NextTrialAt(now), pending[0].Session.NextRetryAt(now)}, time.Time.Compare)
		return []string{pauseLine(failures.Count, nextAt, now)}, nil
	}
	return []string{"No automatic session starts", "until " + clockTime(nextAt, now) + "."}, nil
}

// pauseLine tells when the next session starts during the pause. The line shows
// no date, so nextAt must be less than a day after now.
func pauseLine(failureCount int, nextAt, now time.Time) string {
	nextTry := "is due"
	if nextAt.After(now) {
		nextTry = "at " + wholeMinute(nextAt, now).Format(clockLayout)
	}
	return fmt.Sprintf("%d starts failed, next try %s.", failureCount, nextTry)
}

// wholeMinute rounds the time up to a whole minute. The result is in the time
// zone of now.
func wholeMinute(at, now time.Time) time.Time {
	return at.In(now.Location()).Add(time.Minute - time.Nanosecond).Truncate(time.Minute)
}

// clockTime returns the time in the time zone of now. It rounds up to a whole
// minute. The date stands before the time if it is not the date of now.
func clockTime(at, now time.Time) string {
	at = wholeMinute(at, now)
	if at.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return at.Format(clockLayout)
	}
	return at.Format(clockWithDateLayout)
}
