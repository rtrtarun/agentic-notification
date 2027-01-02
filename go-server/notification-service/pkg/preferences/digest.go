package preferences

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Values of DigestSchedule.Every.
const (
	// DigestOff means that the person has no digest schedule.
	DigestOff = "off"
	// DigestDaily sends a digest each day.
	DigestDaily = "daily"
	// DigestWeekdays sends a digest from Monday to Friday.
	DigestWeekdays = "weekdays"
	// DigestWeekly sends a digest on one day of the week.
	DigestWeekly = "weekly"
)

// Channel names of a digest. They are the same as the delivery channels.
const (
	DigestChannelEmail = "email"
	DigestChannelSlack = "slack"
)

const (
	// defaultDigestAt is the time of a digest when the person sets none.
	defaultDigestAt = "09:00"
	// maxScanDays is the number of days that NextDue looks ahead. A weekly schedule needs seven.
	maxScanDays = 8
)

// weekdays maps the names in the API to the time package. The names are in the order of the week.
var weekdays = map[string]time.Weekday{
	"mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday, "thu": time.Thursday,
	"fri": time.Friday, "sat": time.Saturday, "sun": time.Sunday,
}

// DigestSchedule is when a person gets their own digest, and where. It is in the zone of the
// quiet hours of the same preferences. It never applies to a critical event: a digest holds no
// critical event.
type DigestSchedule struct {
	// Every is "off", "daily", "weekdays" or "weekly".
	Every string `json:"every"`
	// At is a 24-hour "HH:MM" clock time.
	At string `json:"at"`
	// Weekday is "mon" to "sun". It is required for "weekly" and is empty for the others.
	Weekday string `json:"weekday,omitempty"`
	// Channels are "email" and "slack".
	Channels []string `json:"channels"`
}

// DefaultDigestSchedule is the schedule before a person sets one: off.
func DefaultDigestSchedule() DigestSchedule {
	return DigestSchedule{Every: DigestOff, At: defaultDigestAt, Channels: []string{DigestChannelEmail}}
}

// Active reports whether the schedule produces digests.
func (d DigestSchedule) Active() bool { return d.Every != "" && d.Every != DigestOff }

// normaliseDigest validates and tidies a schedule. The error names the field.
func normaliseDigest(d DigestSchedule) (DigestSchedule, error) {
	d.Every = strings.ToLower(strings.TrimSpace(d.Every))
	d.At = strings.TrimSpace(d.At)
	d.Weekday = strings.ToLower(strings.TrimSpace(d.Weekday))
	switch d.Every {
	case "", DigestOff:
		// A schedule that is off keeps no weekday, and a missing time or channel list takes the default.
		d.Every, d.Weekday = DigestOff, ""
		if d.At == "" {
			d.At = defaultDigestAt
		}
		if _, err := time.Parse(clockLayout, d.At); err != nil {
			return DigestSchedule{}, fmt.Errorf("%w: digest.at must be a time like 09:00", ErrInvalid)
		}
	case DigestDaily, DigestWeekdays, DigestWeekly:
		if _, err := time.Parse(clockLayout, d.At); err != nil {
			return DigestSchedule{}, fmt.Errorf("%w: digest.at must be a time like 09:00", ErrInvalid)
		}
		if d.Every == DigestWeekly {
			if _, ok := weekdays[d.Weekday]; !ok {
				return DigestSchedule{}, fmt.Errorf("%w: digest.weekday must be mon, tue, wed, thu, fri, sat or sun", ErrInvalid)
			}
		} else {
			d.Weekday = ""
		}
	default:
		return DigestSchedule{}, fmt.Errorf("%w: digest.every must be off, daily, weekdays or weekly", ErrInvalid)
	}
	channels := []string{}
	for _, c := range d.Channels {
		c = strings.ToLower(strings.TrimSpace(c))
		if c != DigestChannelEmail && c != DigestChannelSlack {
			return DigestSchedule{}, fmt.Errorf("%w: digest.channels can hold email and slack only", ErrInvalid)
		}
		if !slices.Contains(channels, c) {
			channels = append(channels, c)
		}
	}
	if len(channels) == 0 {
		if d.Active() {
			return DigestSchedule{}, fmt.Errorf("%w: digest.channels needs at least one channel", ErrInvalid)
		}
		channels = []string{DigestChannelEmail}
	}
	d.Channels = channels
	return d, nil
}

// onDay reports whether the schedule sends a digest on a day of the week.
func (d DigestSchedule) onDay(day time.Weekday) bool {
	switch d.Every {
	case DigestDaily:
		return true
	case DigestWeekdays:
		return day != time.Saturday && day != time.Sunday
	case DigestWeekly:
		return weekdays[d.Weekday] == day
	}
	return false
}

// NextDue returns the first time after `after` at which a digest is due, or false when the
// schedule is off. The time is the local time At in the zone of the quiet hours, so it follows
// a change of summer time. A local time that does not exist on a day (the clock jumps over it)
// moves forward with the clock. When the time is inside the quiet hours, the digest is due at
// the end of the quiet window.
func (p Preferences) NextDue(after time.Time) (time.Time, bool) {
	d := p.Digest
	if !d.Active() {
		return time.Time{}, false
	}
	loc, err := time.LoadLocation(p.QuietHours.Timezone)
	if err != nil {
		loc = time.UTC
	}
	at, err := time.Parse(clockLayout, d.At)
	if err != nil {
		return time.Time{}, false
	}
	local := after.In(loc)
	for offset := 0; offset <= maxScanDays; offset++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+offset, 12, 0, 0, 0, loc)
		if !d.onDay(day.Weekday()) {
			continue
		}
		due := time.Date(day.Year(), day.Month(), day.Day(), at.Hour(), at.Minute(), 0, 0, loc)
		if !due.After(after) {
			continue
		}
		if inside, until := p.QuietHours.Window(due); inside {
			due = until
		}
		return due.UTC(), true
	}
	return time.Time{}, false
}
