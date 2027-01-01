package model

import "time"

const removalGracePeriod = 24 * time.Hour

// RetentionPeriods holds the age after which a session and a ticket can be
// removed. Both are positive.
type RetentionPeriods struct {
	Sessions time.Duration
	Tickets  time.Duration
}

// CheckRetention starts or ends the grace period of the session and reports
// whether the session must be removed. Only a stopped session that is not
// parked can be old. It is old if its state is older than the period. An old
// session must be removed after a grace period of 24 hours. A grace period that
// starts after now starts again at now.
func (s *Session) CheckRetention(period time.Duration, now time.Time) (mustRemove bool) {
	isOld := s.State == StateStopped && !s.IsParked() && now.Sub(s.StateSince) > period
	s.ExpiredAt, mustRemove = checkGracePeriod(s.ExpiredAt, isOld, now)
	return mustRemove
}

// CheckRetention starts or ends the grace period of the ticket and reports
// whether the ticket must be removed. A ticket with a session is never old. Any
// other ticket is old if its ActivityAt is known and older than the period. The
// rules of the grace period are those of Session.CheckRetention.
func (t *Ticket) CheckRetention(sessionCount int, period time.Duration, now time.Time) (mustRemove bool) {
	isOld := sessionCount == 0 && !t.ActivityAt.IsZero() && now.Sub(t.ActivityAt) > period
	t.ExpiredAt, mustRemove = checkGracePeriod(t.ExpiredAt, isOld, now)
	return mustRemove
}

func checkGracePeriod(expiredAt time.Time, isOld bool, now time.Time) (nextStartedAt time.Time, isOver bool) {
	if !isOld {
		return time.Time{}, false
	}
	if expiredAt.IsZero() || expiredAt.After(now) {
		return now, false
	}
	return expiredAt, now.Sub(expiredAt) >= removalGracePeriod
}
