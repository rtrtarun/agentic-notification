package insights

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

func TestMemoryTenantFeedbackContract(t *testing.T) {
	events := event.NewInMemoryRepository()
	fb := feedback.NewMemoryStore()
	tenantFeedbackContract(t, events, fb, NewMemoryTenantFeedbackStore(events, fb))
}

// TestCriticalCountedDecisionsUnchanged proves the read path counts a critical notification's
// signals and leaves every class and decision as it was.
func TestCriticalCountedDecisionsUnchanged(t *testing.T) {
	ctx := context.Background()
	events := event.NewInMemoryRepository()
	fb := feedback.NewMemoryStore()
	seedFixture(t, events, fb)
	svc := NewTenantFeedback(NewMemoryTenantFeedbackStore(events, fb)).
		WithClock(func() time.Time { return fixtureSince.Add(48 * time.Hour) })

	before := decisions(t, events, fixtureTenant)
	report, err := svc.Report(ctx, fixtureTenant, fixtureSince)
	if err != nil {
		t.Fatal(err)
	}
	var critical *FeedbackGroup
	for i, g := range report.Groups {
		if g.EventType == "task.escalated" {
			critical = &report.Groups[i]
		}
	}
	if critical == nil || critical.Delivered != 1 || critical.Acted != 1 || critical.Muted != 1 {
		t.Fatalf("critical notification not counted: %+v", critical)
	}
	if after := decisions(t, events, fixtureTenant); after != before || !strings.Contains(after, "fx-9:critical/sent") {
		t.Fatalf("decisions changed: %q -> %q", before, after)
	}
}

type fakeStore struct {
	groups []FeedbackGroup
	err    error
	gotMax int
	gotAt  time.Time
}

func (f *fakeStore) FeedbackGroups(_ context.Context, _ string, since time.Time, limit int) ([]FeedbackGroup, error) {
	f.gotMax, f.gotAt = limit, since
	return f.groups, f.err
}

func TestTenantFeedbackReport(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ctx := context.Background()

	t.Run("default window is 30 days and an empty tenant has an empty list", func(t *testing.T) {
		f := &fakeStore{}
		r, err := NewTenantFeedback(f).WithClock(clock).Report(ctx, "acme", time.Time{})
		if err != nil || r.Groups == nil || len(r.Groups) != 0 || r.Truncated {
			t.Fatalf("report = %+v, %v", r, err)
		}
		if want := now.Add(-30 * 24 * time.Hour); !r.Since.Equal(want) || !f.gotAt.Equal(want) {
			t.Fatalf("since = %v, store got %v, want %v", r.Since, f.gotAt, want)
		}
		if f.gotMax != MaxFeedbackGroups+1 {
			t.Fatalf("limit = %d", f.gotMax)
		}
	})
	t.Run("since bounds", func(t *testing.T) {
		svc := NewTenantFeedback(&fakeStore{}).WithClock(clock)
		cases := map[string]struct {
			since time.Time
			ok    bool
		}{
			"now":              {now, true},
			"366 days":         {now.Add(-MaxFeedbackWindow), true},
			"over 366 days":    {now.Add(-MaxFeedbackWindow - time.Second), false},
			"in the future":    {now.Add(time.Second), false},
			"non-UTC is fine":  {now.Add(-time.Hour).In(time.FixedZone("x", 3600)), true},
			"far past":         {now.AddDate(-5, 0, 0), false},
			"yesterday":        {now.Add(-24 * time.Hour), true},
			"a bit in future2": {now.Add(24 * time.Hour), false},
		}
		for name, c := range cases {
			_, err := svc.Report(ctx, "acme", c.since)
			if c.ok != (err == nil) {
				t.Errorf("%s: err = %v", name, err)
			}
			if err != nil && !errors.Is(err, ErrInvalidFeedbackQuery) {
				t.Errorf("%s: error does not wrap ErrInvalidFeedbackQuery: %v", name, err)
			}
		}
	})
	t.Run("more than 1000 groups is truncated", func(t *testing.T) {
		groups := make([]FeedbackGroup, MaxFeedbackGroups+1)
		r, err := NewTenantFeedback(&fakeStore{groups: groups}).WithClock(clock).Report(ctx, "acme", time.Time{})
		if err != nil || !r.Truncated || len(r.Groups) != MaxFeedbackGroups {
			t.Fatalf("truncated = %v, len = %d, err = %v", r.Truncated, len(r.Groups), err)
		}
		r, err = NewTenantFeedback(&fakeStore{groups: groups[:MaxFeedbackGroups]}).WithClock(clock).Report(ctx, "acme", time.Time{})
		if err != nil || r.Truncated || len(r.Groups) != MaxFeedbackGroups {
			t.Fatalf("exactly 1000: truncated = %v, len = %d, err = %v", r.Truncated, len(r.Groups), err)
		}
	})
	t.Run("a store failure is wrapped and not a query error", func(t *testing.T) {
		boom := errors.New("boom")
		_, err := NewTenantFeedback(&fakeStore{err: boom}).WithClock(clock).Report(ctx, "acme", time.Time{})
		if !errors.Is(err, boom) || errors.Is(err, ErrInvalidFeedbackQuery) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestMemoryStoreReportsReadErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	events := event.NewInMemoryRepository()
	fb := feedback.NewMemoryStore()
	if _, err := NewMemoryTenantFeedbackStore(events, fb).FeedbackGroups(ctx, "acme", time.Time{}, 10); err == nil {
		t.Fatal("cancelled context did not fail")
	}
}

func TestKeysOfStringSliceLabels(t *testing.T) {
	keys := keysOf(event.Event{EventType: "x", Payload: map[string]any{"labels": []string{"b", "a", "b"}}})
	if len(keys) != 2 || keys[0].label != "b" || keys[1].label != "a" {
		t.Fatalf("keys = %+v", keys)
	}
}
