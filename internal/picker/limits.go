package picker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// maxCreatorNameWidth is the most characters of the name of a creator in a
// limit line. The creator can choose the name.
const maxCreatorNameWidth = 40

const (
	clockLayout         = "15:04"
	clockWithDateLayout = "2006-01-02 15:04"
)

// limitLines tells about the limits that stopped a session. It returns no line
// if no limit matters at now. The limit of the starts matters only while the
// background watcher is on. A text takes two lines, so a list with a width of
// errorWidth cuts only a long name.
func (p *Picker) limitLines(ctx context.Context, now time.Time) ([]string, error) {
	var lines []string
	refusals, err := p.store.RequestRefusals(ctx)
	if err != nil {
		return nil, err
	}
	if refusals.IsRecent(now) {
		names, err := p.list.sessionNames(ctx, nil)
		if err != nil {
			return nil, err
		}
		name, err := p.list.creatorName(ctx, refusals.LastCreatorID, names.paneTitles)
		if err != nil {
			return nil, err
		}
		lines = append(lines, refusalLines(refusals, truncate(name, maxCreatorNameWidth), now)...)
	}
	if !p.isBackgroundWatcherOn {
		return lines, nil
	}
	bucket, err := p.store.StartBucket(ctx)
	if err != nil {
		return nil, err
	}
	nextAt := bucket.NextTokenAt(p.startRate, now)
	if !nextAt.After(now) {
		return lines, nil
	}
	summaries, err := p.store.SessionSummaries(ctx)
	if err != nil {
		return nil, err
	}
	if len(model.PendingSessions(summaries)) > 0 {
		lines = append(lines, "No automatic session starts", "until "+clockTime(nextAt, now)+".")
	}
	return lines, nil
}

// creatorName returns the clean name of the session. A title in paneTitles
// replaces the name, even an empty one. If the name is empty or the session is
// removed, creatorName returns the session ID.
func (l *List) creatorName(ctx context.Context, creatorID model.SessionID, paneTitles map[model.SessionID]string) (string, error) {
	creator, err := l.store.SessionByID(ctx, creatorID)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return "", err
	}
	name := cleanLine(sessionDisplayName(creator, paneTitles))
	if name == "" {
		name = cleanLine(string(creatorID))
	}
	return name, nil
}

func refusalLines(refusals model.RequestRefusals, creatorName string, now time.Time) []string {
	lastAge := age(refusals.LastAt, now)
	if refusals.Count == 1 {
		return []string{"1 session request was refused,", fmt.Sprintf("%s ago from \"%s\".", lastAge, creatorName)}
	}
	return []string{
		fmt.Sprintf("%d session requests were refused,", refusals.Count),
		fmt.Sprintf("the last %s ago from \"%s\".", lastAge, creatorName),
	}
}

// clockTime returns the time in the time zone of now. It rounds up to a whole
// minute. The date stands before the time if it is not the date of now.
func clockTime(at, now time.Time) string {
	at = at.In(now.Location()).Add(time.Minute - time.Nanosecond).Truncate(time.Minute)
	if at.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return at.Format(clockLayout)
	}
	return at.Format(clockWithDateLayout)
}
