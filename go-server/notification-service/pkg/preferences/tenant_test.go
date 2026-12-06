package preferences

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

func quiet(start, end, zone string) *TenantQuietHours {
	return &TenantQuietHours{Start: start, End: end, Timezone: zone}
}

func TestNormaliseTenantAccepts(t *testing.T) {
	cases := map[string]TenantPreferences{
		"nothing":               {},
		"same-day window":       {QuietHours: quiet("13:00", "15:00", "UTC")},
		"across midnight":       {QuietHours: quiet("22:00", "07:00", "Asia/Kolkata")},
		"edge times":            {QuietHours: quiet("00:00", "23:59", "America/New_York")},
		"exact and wildcard":    {MutedEventTypes: []string{"task.assigned", "task.*", "*"}},
		"case differs only":     {MutedEventTypes: []string{"Task.Assigned", "task.assigned"}},
		"hundred characters":    {MutedEventTypes: []string{strings.Repeat("a", maxTenantMuteLength)}},
		"hundred multibyte":     {MutedEventTypes: []string{strings.Repeat("é", maxTenantMuteLength)}},
		"fifty mutes":           {MutedEventTypes: distinct(maxTenantMutes)},
		"empty list is nothing": {MutedEventTypes: []string{}},
	}
	for name, in := range cases {
		out, err := NormaliseTenant(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if out.MutedEventTypes == nil {
			t.Errorf("%s: MutedEventTypes must never be nil", name)
		}
	}
}

func TestNormaliseTenantRefusesAndNamesTheFirstBadField(t *testing.T) {
	const secret = "sekret-value"
	cases := []struct {
		name  string
		in    TenantPreferences
		field string
	}{
		{"no start", TenantPreferences{QuietHours: quiet("", "07:00", "UTC")}, "quietHours.start"},
		{"single-digit hour", TenantPreferences{QuietHours: quiet("7:00", "08:00", "UTC")}, "quietHours.start"},
		{"hour 24", TenantPreferences{QuietHours: quiet("24:00", "08:00", "UTC")}, "quietHours.start"},
		{"padded start", TenantPreferences{QuietHours: quiet(" 22:00", "07:00", "UTC")}, "quietHours.start"},
		{"seconds", TenantPreferences{QuietHours: quiet("22:00:00", "07:00", "UTC")}, "quietHours.start"},
		{"bad end", TenantPreferences{QuietHours: quiet("22:00", "07:60", "UTC")}, "quietHours.end"},
		{"same times", TenantPreferences{QuietHours: quiet("22:00", "22:00", "UTC")}, "quietHours.end"},
		{"no zone", TenantPreferences{QuietHours: quiet("22:00", "07:00", "")}, "quietHours.timezone"},
		{"local zone", TenantPreferences{QuietHours: quiet("22:00", "07:00", "Local")}, "quietHours.timezone"},
		{"unknown zone", TenantPreferences{QuietHours: quiet("22:00", "07:00", "Mars/"+secret)}, "quietHours.timezone"},
		{"padded zone", TenantPreferences{QuietHours: quiet("22:00", "07:00", " UTC")}, "quietHours.timezone"},
		{"quiet hours before mutes", TenantPreferences{QuietHours: quiet("x", "07:00", "UTC"), MutedEventTypes: []string{""}}, "quietHours.start"},
		{"empty mute", TenantPreferences{MutedEventTypes: []string{""}}, "mutedEventTypes"},
		{"too long", TenantPreferences{MutedEventTypes: []string{strings.Repeat("a", maxTenantMuteLength+1)}}, "mutedEventTypes"},
		{"control char", TenantPreferences{MutedEventTypes: []string{"task\n" + secret}}, "mutedEventTypes"},
		{"tab", TenantPreferences{MutedEventTypes: []string{"task\t"}}, "mutedEventTypes"},
		{"bad pattern", TenantPreferences{MutedEventTypes: []string{"task.[" + secret}}, "mutedEventTypes"},
		{"invalid utf-8", TenantPreferences{MutedEventTypes: []string{"task\xff"}}, "mutedEventTypes"},
		{"repeat", TenantPreferences{MutedEventTypes: []string{secret, secret}}, "mutedEventTypes"},
		{"too many", TenantPreferences{MutedEventTypes: distinct(maxTenantMutes + 1)}, "mutedEventTypes"},
	}
	for _, tc := range cases {
		_, err := NormaliseTenant(tc.in)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Field != tc.field {
			t.Errorf("%s: got %v, want a %s error", tc.name, err, tc.field)
			continue
		}
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: a validation error must wrap ErrInvalid", tc.name)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the refused value was echoed: %v", tc.name, err)
		}
	}
}

func TestNormaliseTenantCopiesItsInput(t *testing.T) {
	in := TenantPreferences{QuietHours: quiet("22:00", "07:00", "UTC"), MutedEventTypes: []string{"a"}}
	out, err := NormaliseTenant(in)
	if err != nil {
		t.Fatal(err)
	}
	in.QuietHours.Start, in.MutedEventTypes[0] = "01:00", "b"
	if out.QuietHours.Start != "22:00" || out.MutedEventTypes[0] != "a" {
		t.Fatalf("the result must not share memory with its input: %+v", out)
	}
}

func distinct(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "type." + strings.Repeat("x", i+1)
	}
	return out
}

func evt(class, eventType string) event.Event {
	return event.Event{ID: "e1", Source: "taskify", EventType: eventType, AttentionClass: class}
}

func TestTenantDecideMutes(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	p := TenantPreferences{MutedEventTypes: []string{"comment.added", "task.*"}}
	cases := []struct {
		e     event.Event
		muted bool
	}{
		{evt(event.AttentionStandard, "comment.added"), true},
		{evt(event.AttentionStandard, "task.assigned"), true},
		{evt(event.AttentionBackground, "task.updated"), true},
		{evt(event.AttentionStandard, "Task.assigned"), false}, // case-sensitive
		{evt(event.AttentionStandard, "comment.added.extra"), false},
		{evt(event.AttentionStandard, "mention"), false},
		{evt(event.AttentionStandard, ""), false},
	}
	for _, tc := range cases {
		adj, ok := p.Decide(tc.e, now)
		if ok != tc.muted {
			t.Errorf("%s/%s: adjusted=%v, want %v", tc.e.AttentionClass, tc.e.EventType, ok, tc.muted)
			continue
		}
		if ok && (adj.Status != event.DecisionDigest || adj.AttentionClass != event.AttentionBackground ||
			adj.Reason != "muted in this person's preferences" || !adj.Until.IsZero()) {
			t.Errorf("%s: adjustment = %+v", tc.e.EventType, adj)
		}
	}
}

func TestTenantDecideQuietHours(t *testing.T) {
	kolkata := quiet("22:00", "07:00", "Asia/Kolkata")     // UTC+05:30
	newYork := quiet("22:00", "07:00", "America/New_York") // UTC-05:00 in December
	sameDay := quiet("13:00", "15:00", "UTC")
	cases := []struct {
		name  string
		q     *TenantQuietHours
		now   time.Time
		until time.Time // zero = outside
	}{
		{"kolkata evening", kolkata, utc(2026, 12, 5, 17, 0), utc(2026, 12, 6, 1, 30)},
		{"kolkata early morning", kolkata, utc(2026, 12, 5, 1, 0), utc(2026, 12, 5, 1, 30)},
		{"kolkata after the end", kolkata, utc(2026, 12, 5, 2, 0), time.Time{}},
		{"kolkata midday", kolkata, utc(2026, 12, 5, 8, 0), time.Time{}},
		{"new york late evening", newYork, utc(2026, 12, 6, 4, 0), utc(2026, 12, 6, 12, 0)},
		{"new york before midnight local", newYork, utc(2026, 12, 6, 3, 0), utc(2026, 12, 6, 12, 0)},
		{"new york afternoon", newYork, utc(2026, 12, 5, 20, 0), time.Time{}},
		{"same day inside", sameDay, utc(2026, 12, 5, 14, 0), utc(2026, 12, 5, 15, 0)},
		{"same day at the end", sameDay, utc(2026, 12, 5, 15, 0), time.Time{}},
		{"same day at the start", sameDay, utc(2026, 12, 5, 13, 0), utc(2026, 12, 5, 15, 0)},
	}
	for _, tc := range cases {
		p := TenantPreferences{QuietHours: tc.q}
		adj, ok := p.Decide(evt(event.AttentionStandard, "task.assigned"), tc.now)
		if tc.until.IsZero() {
			if ok {
				t.Errorf("%s: adjusted outside quiet hours: %+v", tc.name, adj)
			}
			continue
		}
		if !ok || adj.Status != event.DecisionDelayed || adj.AttentionClass != event.AttentionStandard || !adj.Until.Equal(tc.until) {
			t.Errorf("%s: adjustment = %+v ok=%v, want delayed until %v", tc.name, adj, ok, tc.until)
		}
		if !strings.HasPrefix(adj.Reason, "quiet hours until ") || !strings.Contains(adj.Reason, tc.q.Timezone) {
			t.Errorf("%s: reason = %q", tc.name, adj.Reason)
		}
	}
}

func utc(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, time.UTC)
}

func TestTenantDecideNeverDelaysBackground(t *testing.T) {
	p := TenantPreferences{QuietHours: quiet("00:00", "23:59", "UTC")}
	if adj, ok := p.Decide(evt(event.AttentionBackground, "task.updated"), utc(2026, 12, 5, 12, 0)); ok {
		t.Fatalf("background must not be delayed by quiet hours: %+v", adj)
	}
}

// TestTenantDecideNeverAdjustsCritical pins the invariant: whatever a person set, a
// critical event is not muted, delayed or downgraded.
func TestTenantDecideNeverAdjustsCritical(t *testing.T) {
	p := TenantPreferences{QuietHours: quiet("00:00", "23:59", "UTC"), MutedEventTypes: []string{"*"}}
	now := utc(2026, 12, 5, 12, 0)
	if adj, ok := p.Decide(evt(event.AttentionStandard, "p1_incident"), now); !ok || adj.Status != event.DecisionDigest {
		t.Fatalf("the preferences must hold a standard event back, got %+v %v", adj, ok)
	}
	if adj, ok := p.Decide(evt(event.AttentionCritical, "p1_incident"), now); ok || adj != (Adjustment{}) {
		t.Fatalf("a critical event was adjusted: %+v", adj)
	}

	// Through the service too, and without reading the store: a failing store cannot hold
	// a critical event back.
	failing := &failingTenantStore{err: errors.New("database down")}
	svc := NewTenantService(failing).WithClock(func() time.Time { return now })
	adj, ok, err := svc.DecideFor(context.Background(), "t1", "u1", evt(event.AttentionCritical, "p1_incident"))
	if err != nil || ok || adj != (Adjustment{}) || failing.calls != 0 {
		t.Fatalf("critical DecideFor = %+v %v %v, store calls %d", adj, ok, err, failing.calls)
	}
}

func TestDecideForUsesTheStoredRowAndTheClock(t *testing.T) {
	ctx := context.Background()
	evening := utc(2026, 12, 5, 23, 0)
	svc := NewTenantService(NewMemoryTenantStore()).WithClock(func() time.Time { return evening })
	if _, err := svc.Replace(ctx, "t1", "u1", TenantPreferences{QuietHours: quiet("22:00", "07:00", "UTC")}); err != nil {
		t.Fatal(err)
	}
	adj, ok, err := svc.DecideFor(ctx, "t1", "u1", evt(event.AttentionStandard, "task.assigned"))
	if err != nil || !ok || !adj.Until.Equal(utc(2026, 12, 6, 7, 0)) {
		t.Fatalf("DecideFor = %+v %v %v", adj, ok, err)
	}
	// Another person of the tenant, and the same person of another tenant, have none.
	for _, who := range [][2]string{{"t1", "u2"}, {"t2", "u1"}} {
		if adj, ok, err := svc.DecideFor(ctx, who[0], who[1], evt(event.AttentionStandard, "task.assigned")); err != nil || ok {
			t.Fatalf("%v: DecideFor = %+v %v %v", who, adj, ok, err)
		}
	}
	svc.WithClock(func() time.Time { return utc(2026, 12, 5, 12, 0) })
	if _, ok, _ := svc.DecideFor(ctx, "t1", "u1", evt(event.AttentionStandard, "task.assigned")); ok {
		t.Fatal("outside quiet hours nothing changes")
	}
}

func TestDecideForWrapsStoreErrors(t *testing.T) {
	boom := errors.New("database down")
	svc := NewTenantService(&failingTenantStore{err: boom})
	if _, _, err := svc.DecideFor(context.Background(), "t1", "u1", evt(event.AttentionStandard, "x")); !errors.Is(err, boom) {
		t.Fatalf("DecideFor = %v", err)
	}
}

func TestTenantServiceRefusesDefaultTenantAndBadIDs(t *testing.T) {
	ctx := context.Background()
	s := NewTenantService(NewMemoryTenantStore())
	p := TenantPreferences{MutedEventTypes: []string{"x"}}
	for _, tn := range []string{"default", "Default", "DEFAULT", "", "bad tenant"} {
		if _, err := s.Replace(ctx, tn, "u1", p); !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("Replace tenant %q = %v", tn, err)
		}
		if _, err := s.Get(ctx, tn, "u1"); !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("Get tenant %q = %v", tn, err)
		}
		if err := s.Delete(ctx, tn, "u1"); !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("Delete tenant %q = %v", tn, err)
		}
	}
	if _, err := s.Replace(ctx, "t1", "a/b", p); !errors.Is(err, tenant.ErrInvalid) {
		t.Errorf("bad user id = %v", err)
	}
}

func TestTenantServiceBadFieldSavesNothingAndStoreErrorsAreWrapped(t *testing.T) {
	ctx := context.Background()
	s := NewTenantService(NewMemoryTenantStore())
	bad := TenantPreferences{QuietHours: quiet("22:00", "07:00", "UTC"), MutedEventTypes: []string{""}}
	if _, err := s.Replace(ctx, "t1", "u1", bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Replace = %v", err)
	}
	if _, err := s.Get(ctx, "t1", "u1"); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("nothing may be half-saved, Get = %v", err)
	}

	boom := errors.New("database down")
	f := NewTenantService(&failingTenantStore{err: boom})
	if _, err := f.Replace(ctx, "t1", "u1", TenantPreferences{MutedEventTypes: []string{"x"}}); !errors.Is(err, boom) {
		t.Errorf("Replace = %v", err)
	}
	if _, err := f.Replace(ctx, "t1", "u1", TenantPreferences{}); !errors.Is(err, boom) {
		t.Errorf("empty Replace = %v", err)
	}
	if _, err := f.Get(ctx, "t1", "u1"); !errors.Is(err, boom) || errors.Is(err, ErrTenantNotFound) {
		t.Errorf("Get = %v", err)
	}
	if err := f.Delete(ctx, "t1", "u1"); !errors.Is(err, boom) {
		t.Errorf("Delete = %v", err)
	}
}

func TestMemoryTenantStoreHonoursCancelledContextAndCopies(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := NewMemoryTenantStore()
	if err := m.Put(ctx, "t1", "u1", TenantPreferences{}); !errors.Is(err, context.Canceled) {
		t.Errorf("put: %v", err)
	}
	if _, err := m.Get(ctx, "t1", "u1"); !errors.Is(err, context.Canceled) {
		t.Errorf("get: %v", err)
	}
	if err := m.Delete(ctx, "t1", "u1"); !errors.Is(err, context.Canceled) {
		t.Errorf("delete: %v", err)
	}

	bg := context.Background()
	in := TenantPreferences{QuietHours: quiet("22:00", "07:00", "UTC"), MutedEventTypes: []string{"a"}}
	if err := m.Put(bg, "t1", "u1", in); err != nil {
		t.Fatal(err)
	}
	in.QuietHours.Start, in.MutedEventTypes[0] = "01:00", "b"
	got, _ := m.Get(bg, "t1", "u1")
	got.MutedEventTypes[0] = "c"
	again, _ := m.Get(bg, "t1", "u1")
	if again.QuietHours.Start != "22:00" || again.MutedEventTypes[0] != "a" {
		t.Fatalf("the store must not share memory with callers: %+v", again)
	}
}

func TestValidationErrorText(t *testing.T) {
	err := &ValidationError{Field: "mutedEventTypes", Message: "must not repeat an entry"}
	if err.Error() != "mutedEventTypes: must not repeat an entry" {
		t.Fatalf("Error() = %q", err.Error())
	}
}

// failingTenantStore fails every call and counts them.
type failingTenantStore struct {
	err   error
	calls int
}

func (f *failingTenantStore) Put(context.Context, string, string, TenantPreferences) error {
	f.calls++
	return f.err
}

func (f *failingTenantStore) Get(context.Context, string, string) (TenantPreferences, error) {
	f.calls++
	return TenantPreferences{}, f.err
}

func (f *failingTenantStore) Delete(context.Context, string, string) error {
	f.calls++
	return f.err
}
