package model

import "time"

const removalGracePeriod = 24 * time.Hour

// RetentionPeriods holds the age after which a session and a ticket can be
// removed. Both are positive.
type RetentionPeriods struct {
	Sessions time.Duration
	Tickets  time.Duration
}

// RetentionAction tells what the caller of CheckRetention must do with the
// object.
type RetentionAction int

const (
	RetentionActionNone RetentionAction = iota
	// RetentionActionUpdate means that the grace period changed.
	RetentionActionUpdate
	RetentionActionRemove
)

// CheckRetention starts or ends the grace period of the session. It returns what
// must happen to the stored session. Only a stopped session that is not parked
// can be old. It is old if its state is older than the period. An old session
// must be removed after a grace period of 24 hours. A grace period that starts
// after now starts again at now.
func (s *Session) CheckRetention(period time.Duration, now time.Time) RetentionAction {
	isOld := s.State == StateStopped && !s.IsParked() && now.Sub(s.StateSince) > period
	return checkGracePeriod(&s.ExpiredAt, isOld, now)
}

// CheckRetention starts or ends the grace period of the ticket. It returns what
// must happen to the stored ticket. A ticket with a session is never old. Any
// other ticket is old if its ActivityAt is known and older than the period. The
// rules of the grace period are those of Session.CheckRetention.
func (t *Ticket) CheckRetention(sessionCount int, period time.Duration, now time.Time) RetentionAction {
	isOld := sessionCount == 0 && !t.ActivityAt.IsZero() && now.Sub(t.ActivityAt) > period
	return checkGracePeriod(&t.ExpiredAt, isOld, now)
}

func checkGracePeriod(expiredAt *time.Time, isOld bool, now time.Time) RetentionAction {
	switch {
	case !isOld && expiredAt.IsZero():
		return RetentionActionNone
	case !isOld:
		*expiredAt = time.Time{}
		return RetentionActionUpdate
	case expiredAt.IsZero() || expiredAt.After(now):
		*expiredAt = now
		return RetentionActionUpdate
	case now.Sub(*expiredAt) >= removalGracePeriod:
		return RetentionActionRemove
	}
	return RetentionActionNone
}
