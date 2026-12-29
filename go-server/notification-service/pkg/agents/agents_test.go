package agents

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

var clock = time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

type fakeActivity struct {
	list  []event.AgentActivity
	since time.Time
	err   error
}

func (f *fakeActivity) AgentActivity(_ context.Context, _, name string, since time.Time) ([]event.AgentActivity, error) {
	f.since = since
	var out []event.AgentActivity
	for _, a := range f.list {
		if name == "" || a.Name == name {
			out = append(out, a)
		}
	}
	return out, f.err
}

func newService(activity *fakeActivity) *Service {
	return NewService(NewMemoryStore(), activity, func() time.Time { return clock })
}

func TestListMergesRegisteredAndDiscovered(t *testing.T) {
	ctx := context.Background()
	activity := &fakeActivity{list: []event.AgentActivity{
		{Name: "both", LastSeenAt: clock, Steps: 3, Failures: 1, WorstClass: "critical"},
		{Name: "seen", LastSeenAt: clock.Add(-48 * time.Hour)},
	}}
	s := newService(activity)
	for _, name := range []string{"both", "quiet"} {
		if _, created, err := s.Register(ctx, "default", name, Changes{Team: text("ops")}, "a"); err != nil || !created {
			t.Fatalf("register %s: %v, %v", name, created, err)
		}
	}
	list, err := s.List(ctx, "default")
	if err != nil || len(list) != 3 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	both, quiet, seen := list[0], list[1], list[2]
	if !both.Registered || both.Team != "ops" || both.Status != StatusActive || both.Steps24h != 3 || both.Failures24h != 1 || both.WorstClass24h != "critical" || !both.LastSeenAt.Equal(clock) {
		t.Errorf("both = %+v", both)
	}
	if !quiet.Registered || quiet.LastSeenAt != nil || quiet.Steps24h != 0 || quiet.WorstClass24h != "" {
		t.Errorf("registered without events = %+v", quiet)
	}
	if seen.Registered || seen.Status != "" || seen.LastSeenAt == nil || seen.Team != "" {
		t.Errorf("discovered = %+v", seen)
	}
	if !activity.since.Equal(clock.Add(-24 * time.Hour)) {
		t.Errorf("window starts at %v", activity.since)
	}
}

func TestGetAndDelete(t *testing.T) {
	ctx := context.Background()
	s := newService(&fakeActivity{list: []event.AgentActivity{{Name: "seen", LastSeenAt: clock}}})
	if d, err := s.Get(ctx, "default", "seen"); err != nil || d.Registered {
		t.Fatalf("discovered = %+v, %v", d, err)
	}
	for _, name := range []string{"nobody", "", "a\x00b", "\xff"} {
		if _, err := s.Get(ctx, "default", name); !errors.Is(err, ErrNotFound) {
			t.Errorf("get %q: %v", name, err)
		}
		if err := s.Delete(ctx, "default", name); !errors.Is(err, ErrNotFound) {
			t.Errorf("delete %q: %v", name, err)
		}
	}
	if _, _, err := s.Register(ctx, "default", "seen", Changes{Description: text("what it does")}, "a"); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Get(ctx, "default", "seen"); err != nil || !d.Registered || d.Description != "what it does" {
		t.Fatalf("registered = %+v, %v", d, err)
	}
	if err := s.Delete(ctx, "default", "seen"); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Get(ctx, "default", "seen"); err != nil || d.Registered {
		t.Fatalf("after delete the agent is still discovered: %+v, %v", d, err)
	}
}

func TestRegisterValidation(t *testing.T) {
	long := strings.Repeat("é", 101)
	for _, tc := range []struct {
		name, agent, field string
		changes            Changes
	}{
		{"display name", "a", "displayName", Changes{DisplayName: &long}},
		{"owner", "a", "owner", Changes{Owner: &long}},
		{"team", "a", "team", Changes{Team: &long}},
		{"description", "a", "description", Changes{Description: text(strings.Repeat("x", 501))}},
		{"status", "a", "status", Changes{Status: text("paused")}},
		{"empty status", "a", "status", Changes{Status: text("")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := newService(&fakeActivity{}).Register(context.Background(), "default", tc.agent, tc.changes, "a")
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), ": "+tc.field+" must") {
				t.Fatalf("err = %v, want ErrInvalid naming %s", err, tc.field)
			}
		})
	}
}

func TestRegisterAllowsOnlyTheNamePattern(t *testing.T) {
	for _, name := range []string{"a", "7", "research-agent", "Bot_2.v1", "a..b", strings.Repeat("a", 100)} {
		if _, _, err := newService(&fakeActivity{}).Register(context.Background(), "default", name, Changes{}, "a"); err != nil {
			t.Errorf("%q is refused: %v", name, err)
		}
	}
	for _, name := range []string{
		"", ".", "..", ".hidden", "-a", "_a", "a/b", "/", "a\\b", "a b", " a", "a:b", "a%2F", "é",
		"a\x00", "a\x00b", "a\n", "a\tb", "a\x7f", "\xff", strings.Repeat("a", 101),
	} {
		s := newService(&fakeActivity{})
		_, _, err := s.Register(context.Background(), "default", name, Changes{}, "a")
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), ": name must") {
			t.Errorf("%q: err = %v, want ErrInvalid naming name", name, err)
		}
		if list, _ := s.List(context.Background(), "default"); len(list) != 0 {
			t.Errorf("%q was stored", name)
		}
	}
}

func TestRegisterAcceptsTheLimitsAndRemovesNUL(t *testing.T) {
	d, _, err := newService(&fakeActivity{}).Register(context.Background(), "default", "a",
		Changes{Owner: text("s\x00am"), Team: text(strings.Repeat("é", 100)), Description: text(strings.Repeat("x", 500))}, "a")
	if err != nil || d.Owner != "sam" {
		t.Fatalf("detail = %+v, %v", d, err)
	}
}

func TestReadFailuresAreReported(t *testing.T) {
	boom := errors.New("boom")
	s := newService(&fakeActivity{err: boom})
	if _, err := s.List(context.Background(), "default"); !errors.Is(err, boom) {
		t.Errorf("list: %v", err)
	}
	if _, err := s.Get(context.Background(), "default", "a"); !errors.Is(err, boom) {
		t.Errorf("get: %v", err)
	}
}
