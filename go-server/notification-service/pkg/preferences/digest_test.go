package preferences

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func withDigest(d DigestSchedule, tz string) Preferences {
	p := Default()
	p.Digest = d
	p.QuietHours.Timezone = tz
	return p
}

func TestNormaliseDigestRejectsBadFieldsAndNamesThem(t *testing.T) {
	cases := map[string]DigestSchedule{
		"digest.every":    {Every: "monthly", At: "09:00", Channels: []string{"email"}},
		"digest.at":       {Every: "daily", At: "9am", Channels: []string{"email"}},
		"digest.weekday":  {Every: "weekly", At: "09:00", Weekday: "funday", Channels: []string{"email"}},
		"digest.channels": {Every: "daily", At: "09:00", Channels: []string{"sms"}},
	}
	for field, d := range cases {
		_, err := Normalise(withDigest(d, "UTC"))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), field) {
			t.Errorf("%s: err = %v", field, err)
		}
	}
	if _, err := Normalise(withDigest(DigestSchedule{Every: "daily", At: "09:00"}, "UTC")); err == nil || !strings.Contains(err.Error(), "digest.channels") {
		t.Errorf("an active schedule with no channel: err = %v", err)
	}
}

func TestNormaliseDigestTidiesAndDefaults(t *testing.T) {
	got, err := Normalise(withDigest(DigestSchedule{Every: " Weekly ", At: "09:30", Weekday: "MON", Channels: []string{"Email", "email", "slack"}}, "UTC"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Digest.Every != DigestWeekly || got.Digest.Weekday != "mon" || len(got.Digest.Channels) != 2 {
		t.Fatalf("digest = %+v", got.Digest)
	}
	off, err := Normalise(Preferences{QuietHours: QuietHours{Start: "22:00", End: "07:00"}})
	if err != nil {
		t.Fatal(err)
	}
	if off.Digest.Active() || off.Digest.At != "09:00" || len(off.Digest.Channels) != 1 {
		t.Fatalf("a body with no digest must mean off: %+v", off.Digest)
	}
	if _, ok := off.NextDue(time.Now()); ok {
		t.Fatal("an off schedule has no due time")
	}
}

func TestNextDueDailyAcrossSummerTimeChange(t *testing.T) {
	p := withDigest(DigestSchedule{Every: DigestDaily, At: "09:00", Channels: []string{"email"}}, "Europe/London")
	// 2027-03-28 is the day the clocks go forward in London (01:00 GMT becomes 02:00 BST).
	got, ok := p.NextDue(time.Date(2027, 3, 27, 10, 0, 0, 0, time.UTC))
	if !ok || !got.Equal(time.Date(2027, 3, 28, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("day of the change: %v %v", got, ok)
	}
	got, _ = p.NextDue(got)
	if !got.Equal(time.Date(2027, 3, 29, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("after the change the digest stays at 09:00 local (08:00 UTC): %v", got)
	}
	// And back: 2027-10-31 clocks go back.
	got, _ = p.NextDue(time.Date(2027, 10, 30, 9, 0, 0, 0, time.UTC))
	if !got.Equal(time.Date(2027, 10, 31, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("clocks go back: %v", got)
	}
}

func TestNextDueTimeThatDoesNotExistMovesForward(t *testing.T) {
	p := withDigest(DigestSchedule{Every: DigestDaily, At: "01:30", Channels: []string{"email"}}, "Europe/London")
	got, ok := p.NextDue(time.Date(2027, 3, 27, 12, 0, 0, 0, time.UTC))
	if !ok || got.Before(time.Date(2027, 3, 28, 1, 0, 0, 0, time.UTC)) || got.After(time.Date(2027, 3, 28, 1, 30, 0, 0, time.UTC)) {
		t.Fatalf("01:30 does not exist on 2027-03-28 in London; the digest must still be due that day: %v", got)
	}
}

func TestNextDueWeekdaysSkipsTheWeekend(t *testing.T) {
	p := withDigest(DigestSchedule{Every: DigestWeekdays, At: "09:00", Channels: []string{"email"}}, "UTC")
	// 2027-01-01 is a Friday.
	got, _ := p.NextDue(time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC))
	if !got.Equal(time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("after Friday 09:00 the next weekday digest is Monday: %v", got)
	}
}

func TestNextDueWeeklyUsesTheChosenDay(t *testing.T) {
	p := withDigest(DigestSchedule{Every: DigestWeekly, At: "08:15", Weekday: "wed", Channels: []string{"slack"}}, "America/New_York")
	got, ok := p.NextDue(time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)) // a Saturday
	if !ok || got.Weekday() != time.Wednesday || !got.Equal(time.Date(2027, 1, 6, 13, 15, 0, 0, time.UTC)) {
		t.Fatalf("got %v %v", got, ok)
	}
	again, _ := p.NextDue(got)
	if !again.Equal(got.AddDate(0, 0, 7)) {
		t.Fatalf("weekly repeats after seven days: %v", again)
	}
}

func TestNextDueInsideQuietHoursMovesToTheEndOfTheWindow(t *testing.T) {
	p := withDigest(DigestSchedule{Every: DigestDaily, At: "23:00", Channels: []string{"email"}}, "UTC")
	p.QuietHours.Enabled = true // 22:00 to 07:00
	got, _ := p.NextDue(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
	if !got.Equal(time.Date(2027, 1, 3, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("a digest due at 23:00 must wait until 07:00: %v", got)
	}
	next, _ := p.NextDue(got)
	if !next.Equal(time.Date(2027, 1, 4, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("the next one is the next day, not the same window: %v", next)
	}
}

func TestWorkspaceUpdateIgnoresADigestSchedule(t *testing.T) {
	s, err := NewService(context.Background(), NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	in := Default()
	in.Digest = DigestSchedule{Every: DigestDaily, At: "09:00", Channels: []string{"email"}}
	out, err := s.Update(context.Background(), in)
	if err != nil || out.Digest.Active() {
		t.Fatalf("the workspace has no digest schedule: %+v %v", out.Digest, err)
	}
}
