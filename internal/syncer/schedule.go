package syncer

import (
	"log"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
)

// quietHours evaluates a daily [start, end) window in a configured IANA
// timezone. The window may wrap past midnight. Boundaries are compared at
// nanosecond resolution by TimeOfDay; config parsing only supplies minutes,
// while tests can inject a short sub-second window.
type quietHours struct {
	start time.Duration // duration since local midnight
	end   time.Duration // duration since local midnight
	loc   *time.Location
}

func newQuietHours(cfg *config.QuietHoursConfig) *quietHours {
	if cfg == nil {
		return nil
	}
	start, end, loc, err := cfg.Parse()
	if err != nil {
		// Config validation rejects bad windows; a syncer built directly in
		// code with an invalid value should ignore the schedule rather than
		// refuse to run or panic on every poll.
		log.Printf("warning: ignoring invalid quiet_hours: %v", err)
		return nil
	}
	return &quietHours{start: start, end: end, loc: loc}
}

// timeOfDay returns t's local wall-clock time since midnight as a duration.
func timeOfDay(t time.Time) time.Duration {
	return time.Duration(t.Hour())*time.Hour +
		time.Duration(t.Minute())*time.Minute +
		time.Duration(t.Second())*time.Second +
		time.Duration(t.Nanosecond())
}

// localTimeOn returns the instant on t's local calendar date at the given
// duration since midnight, in loc. time.Date resolves wall-clock times,
// including DST transitions.
func localTimeOn(t time.Time, tod time.Duration, loc *time.Location) time.Time {
	hour := int(tod / time.Hour)
	tod -= time.Duration(hour) * time.Hour
	minute := int(tod / time.Minute)
	tod -= time.Duration(minute) * time.Minute
	second := int(tod / time.Second)
	nano := int(tod - time.Duration(second)*time.Second)
	return time.Date(t.Year(), t.Month(), t.Day(), hour, minute, second, nano, loc)
}

// InQuietHours reports whether now falls in the half-open [start, end) window
// in the configured timezone. A nil schedule is never quiet.
func (q *quietHours) InQuietHours(now time.Time) bool {
	if q == nil || q.start == q.end {
		return false
	}
	tod := timeOfDay(now.In(q.loc))
	if q.start < q.end {
		return tod >= q.start && tod < q.end
	}
	// The window wraps past midnight.
	return tod >= q.start || tod < q.end
}

// UntilQuietEnd returns how long until the current quiet window ends, or zero
// when now is not in quiet hours. For an overnight window the end is on the
// next local day when now is after start.
func (q *quietHours) UntilQuietEnd(now time.Time) time.Duration {
	if !q.InQuietHours(now) {
		return 0
	}
	t := now.In(q.loc)
	end := localTimeOn(t, q.end, q.loc)
	if !end.After(t) {
		end = end.AddDate(0, 0, 1)
	}
	return end.Sub(t)
}
