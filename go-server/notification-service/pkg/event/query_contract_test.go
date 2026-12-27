package event

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/pagination"
)

var queryBase = time.Date(2026, 4, 1, 9, 0, 0, 123456000, time.UTC)

func queryEvent(id, trace string, at time.Time) Event {
	return Event{
		ID: id, Source: "github", EventType: "push", Repository: "o/r", AttentionClass: AttentionStandard,
		TraceID: trace, ParentEventID: "p", AgentName: "bot", ThreadID: "th", CreatedAt: at,
		DecisionState: &DecisionState{Status: DecisionQueued, Reason: "rule", MatchedRule: "r1"},
		Payload:       map[string]any{"n": float64(1)},
	}
}

// queryContract holds what every repository must do for Get, GetMany and Page (milestone 43b).
// It runs on the memory repository always and on an empty PostgreSQL database in the integration
// test.
func queryContract(t *testing.T, r Repository) {
	t.Helper()
	ctx := context.Background()

	t.Run("an empty store has no page", func(t *testing.T) {
		got, more, err := r.Page(ctx, PageQuery{Limit: 10})
		if err != nil || len(got) != 0 || more {
			t.Fatalf("Page = %v, %v, %v", got, more, err)
		}
	})

	tie := queryBase
	theirs := tenantEvent("q-theirs", DecisionQueued, false)
	theirs.CreatedAt, theirs.TraceID = tie, "run-1"
	for _, e := range []Event{
		queryEvent("q-b", "run-1", tie),
		queryEvent("q-old", "run-1", tie.Add(-time.Microsecond)),
		queryEvent("q_a", "", tie),
		queryEvent("q-new", "run-2", tie.Add(time.Microsecond)),
		queryEvent("q-B", "run-1", tie),
		queryEvent("q-a", "", tie),
		theirs,
	} {
		if err := r.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}
	// Newest first; at one time the higher bytes come first: '_' (0x5f) is over '-' (0x2d), and
	// among the "q-" ids 'b' (0x62) is over 'a' (0x61) is over 'B' (0x42). A language collation
	// orders these differently.
	want := []string{"q-new", "q_a", "q-b", "q-a", "q-B", "q-old"}

	t.Run("Get returns the whole stored event", func(t *testing.T) {
		got, err := r.Get(ctx, "q-b")
		if err != nil {
			t.Fatal(err)
		}
		if got.ID != "q-b" || got.TraceID != "run-1" || got.ParentEventID != "p" || got.AgentName != "bot" ||
			got.ThreadID != "th" || got.Repository != "o/r" || !got.CreatedAt.Equal(tie) ||
			got.DecisionState == nil || got.DecisionState.MatchedRule != "r1" || got.Payload["n"] != float64(1) {
			t.Fatalf("Get = %+v", got)
		}
	})
	t.Run("Get does not find a missing or a tenant event", func(t *testing.T) {
		for _, id := range []string{"nope", "", "q-theirs", "Q-B", "q-b\x00", "q-\xff"} {
			if _, err := r.Get(ctx, id); !errors.Is(err, ErrNotFound) {
				t.Errorf("Get(%q) = %v, want ErrNotFound", id, err)
			}
		}
	})
	t.Run("GetMany returns each found console event once", func(t *testing.T) {
		got, err := r.GetMany(ctx, []string{"q-old", "nope", "q-theirs", "q-a", "q-old", "", "q\x00", "q-\xff"})
		if err != nil || len(got) != 2 || idsOf(got) != "q-a,q-old" {
			t.Fatalf("GetMany = %q (%d), %v", idsOf(got), len(got), err)
		}
		if got, err := r.GetMany(ctx, nil); err != nil || len(got) != 0 {
			t.Fatalf("GetMany(nil) = %v, %v", got, err)
		}
	})
	t.Run("GetMany reads more ids than one statement takes", func(t *testing.T) {
		ids := []string{"q-new"}
		for i := 0; i < 2100; i++ {
			ids = append(ids, fmt.Sprintf("m-%04d", i))
		}
		ids = append(ids, "q_a", "q-old", "q-new")
		got, err := r.GetMany(ctx, ids)
		if err != nil || len(got) != 3 || idsOf(got) != "q-new,q-old,q_a" {
			t.Fatalf("GetMany = %q (%d), %v", idsOf(got), len(got), err)
		}
	})
	t.Run("Page is newest first, ties by the bytes of the id", func(t *testing.T) {
		got, more, err := r.Page(ctx, PageQuery{Limit: 10})
		if err != nil || more || !slices.Equal(orderOf(got), want) {
			t.Fatalf("Page = %v, %v, %v; want %v", orderOf(got), more, err, want)
		}
	})
	t.Run("cursors neither skip nor repeat a row", func(t *testing.T) {
		for limit := 1; limit <= len(want)+1; limit++ {
			var walked []string
			var before *pagination.Cursor
			for pages := 0; ; pages++ {
				got, more, err := r.Page(ctx, PageQuery{Before: before, Limit: limit})
				if err != nil || pages > len(want) {
					t.Fatalf("limit %d: page %d, %v", limit, pages, err)
				}
				walked = append(walked, orderOf(got)...)
				if !more {
					break
				}
				last := got[len(got)-1]
				// Through the wire format, as a client would send it.
				c, err := pagination.Decode(pagination.Encode(pagination.Cursor{At: last.CreatedAt, ID: last.ID}))
				if err != nil {
					t.Fatal(err)
				}
				before = &c
			}
			if !slices.Equal(walked, want) {
				t.Fatalf("limit %d walked %v, want %v", limit, walked, want)
			}
		}
	})
	t.Run("a hand-made cursor selects what Cursor.Before selects", func(t *testing.T) {
		for name, c := range map[string]pagination.Cursor{
			"between two microseconds": {At: tie.Add(500 * time.Nanosecond), ID: "q-a"},
			"just before the tie":      {At: tie.Add(-500 * time.Nanosecond), ID: "zzz"},
			"an id with U+0000":        {At: tie, ID: "q-b\x00"},
			"an id below every id":     {At: tie, ID: "\x00"},
			"an unknown id":            {At: tie, ID: "q-a0"},
			"the future":               {At: tie.Add(time.Hour), ID: "a"},
		} {
			all, _, err := r.Page(ctx, PageQuery{Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			var expected []string
			for _, e := range all {
				if c.Before(e.CreatedAt, e.ID) {
					expected = append(expected, e.ID)
				}
			}
			got, _, err := r.Page(ctx, PageQuery{Before: &c, Limit: 10})
			if err != nil || strings.Join(orderOf(got), ",") != strings.Join(expected, ",") {
				t.Errorf("%s: %v, %v; want %v", name, orderOf(got), err, expected)
			}
		}
	})
	t.Run("the trace filter keeps one run of the console", func(t *testing.T) {
		got, more, err := r.Page(ctx, PageQuery{TraceID: "run-1", Limit: 2})
		if err != nil || !more || !slices.Equal(orderOf(got), []string{"q-b", "q-B"}) {
			t.Fatalf("Page = %v, %v, %v", orderOf(got), more, err)
		}
		got, more, err = r.Page(ctx, PageQuery{TraceID: "run-1", Before: &pagination.Cursor{At: tie, ID: "q-B"}, Limit: 2})
		if err != nil || more || !slices.Equal(orderOf(got), []string{"q-old"}) {
			t.Fatalf("second page = %v, %v, %v", orderOf(got), more, err)
		}
		for _, trace := range []string{"none", "run-1\x00", "\xff"} {
			if got, more, err := r.Page(ctx, PageQuery{TraceID: trace, Limit: 10}); err != nil || more || len(got) != 0 {
				t.Errorf("trace %q = %v, %v, %v", trace, orderOf(got), more, err)
			}
		}
	})
	t.Run("limits", func(t *testing.T) {
		for _, limit := range []int{0, -1} {
			if got, more, err := r.Page(ctx, PageQuery{Limit: limit}); err != nil || more || len(got) != 0 {
				t.Errorf("limit %d = %v, %v, %v", limit, orderOf(got), more, err)
			}
		}
		got, more, err := r.Page(ctx, PageQuery{Limit: len(want)})
		if err != nil || more || len(got) != len(want) {
			t.Errorf("an exact page = %d, %v, %v", len(got), more, err)
		}
	})
	t.Run("a cancelled context fails", func(t *testing.T) {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := r.Get(cancelled, "q-a"); !errors.Is(err, context.Canceled) {
			t.Errorf("Get = %v", err)
		}
		if _, err := r.GetMany(cancelled, []string{"q-a"}); !errors.Is(err, context.Canceled) {
			t.Errorf("GetMany = %v", err)
		}
		if _, _, err := r.Page(cancelled, PageQuery{Limit: 1}); !errors.Is(err, context.Canceled) {
			t.Errorf("Page = %v", err)
		}
	})
}

// orderOf is the ids of events in the order given.
func orderOf(events []Event) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.ID)
	}
	return out
}

func TestInMemoryQueryContract(t *testing.T) {
	queryContract(t, NewInMemoryRepository())
}

func TestPageIsCappedAtTheListLimit(t *testing.T) {
	ctx := context.Background()
	r := NewInMemoryRepository()
	for i := 0; i <= DefaultListLimit; i++ {
		if err := r.Save(ctx, Event{ID: fmt.Sprintf("e%04d", i), CreatedAt: queryBase.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	got, more, err := r.Page(ctx, PageQuery{Limit: DefaultListLimit + 10})
	if err != nil || !more || len(got) != DefaultListLimit {
		t.Fatalf("Page = %d, %v, %v", len(got), more, err)
	}
	// The event List no longer shows is still reachable by id.
	if _, err := r.Get(ctx, "e0000"); err != nil {
		t.Fatalf("Get the oldest: %v", err)
	}
}
