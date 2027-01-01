package attention

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

// The tests of owner decision H5: a digest window ends at a (creation time, id) cursor, so no held
// event at the 500-event boundary is skipped or reported two times.

// tied returns n held events created at one time, with the ids that name gives.
func tied(n int, at time.Time, name func(int) string) []event.Event {
	out := make([]event.Event, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, held(name(i), "push", at, event.DecisionDigest, nil))
	}
	return out
}

func covered(d Digest) []string {
	var ids []string
	for _, g := range d.Groups {
		ids = append(ids, g.EventIDs...)
	}
	return ids
}

// runDigests generates workspace digests until there is nothing more. It fails on a digest with a
// count that is not in want, or on an event that is in two digests.
func runDigests(t *testing.T, g *Generator, want ...int) (ds []Digest, seen map[string]bool) {
	t.Helper()
	seen = map[string]bool{}
	for i := 0; ; i++ {
		d, made, err := g.Generate(ctx, "x")
		if err != nil {
			t.Fatalf("digest %d: %v", i, err)
		}
		if !made {
			break
		}
		if i >= len(want) || d.Count != want[i] {
			t.Fatalf("digest %d has %d events; want counts %v", i, d.Count, want)
		}
		for _, id := range covered(d) {
			if seen[id] {
				t.Fatalf("event %s is in two digests", id)
			}
			seen[id] = true
		}
		ds = append(ds, d)
	}
	if len(ds) != len(want) {
		t.Fatalf("made %d digests; want counts %v", len(ds), want)
	}
	return ds, seen
}

func TestDigestKeepsTiedEventsAtTheCap(t *testing.T) {
	at := t0.Add(time.Hour)
	var events []event.Event
	for i := 0; i < maxDigestEvents-2; i++ {
		events = append(events, held(fmt.Sprintf("e%03d", i), "push", t0.Add(time.Duration(i+1)*time.Millisecond), event.DecisionDigest, nil))
	}
	events = append(events, tied(5, at, func(i int) string { return "t-" + string(rune('a'+i)) })...)
	crit := held("t-crit", "security_advisory", at, event.DecisionDigest, nil)
	crit.AttentionClass = event.AttentionCritical
	merged := held("t-dup", "push", at, event.DecisionDigest, nil)
	merged.MergedInto = "t-a"
	g, _ := newGen(append(events, crit, merged), nil)

	ds, seen := runDigests(t, g, maxDigestEvents, 3)
	if len(seen) != len(events) {
		t.Fatalf("covered %d events; want %d", len(seen), len(events))
	}
	if seen["t-crit"] || seen["t-dup"] {
		t.Fatal("a critical or merged event must never be in a digest")
	}
	if ds[0].ToID != "t-b" || !ds[0].To.Equal(at) || ds[1].ToID != "" {
		t.Fatalf("cursors = (%v, %q) and %q; want (%v, t-b) and empty", ds[0].To, ds[0].ToID, ds[1].ToID, at)
	}
}

func TestDigestReadsATieLargerThanTheCap(t *testing.T) {
	events := tied(1100, t0.Add(time.Hour), func(i int) string { return fmt.Sprintf("e%04d", i) })
	g, _ := newGen(events, nil)
	if _, seen := runDigests(t, g, 500, 500, 100); len(seen) != len(events) {
		t.Fatalf("covered %d events; want %d", len(seen), len(events))
	}
}

func TestTiesAreCutInIdByteOrder(t *testing.T) {
	// "B" (0x42) is before "a" (0x61) in byte order; a language collation says otherwise.
	events := tied(maxDigestEvents+1, t0.Add(time.Hour), func(i int) string {
		if i%2 == 0 {
			return fmt.Sprintf("a%03d", i)
		}
		return fmt.Sprintf("B%03d", i)
	})
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.ID)
	}
	sort.Strings(ids)
	g, _ := newGen(events, nil)
	ds, _ := runDigests(t, g, maxDigestEvents, 1)
	if ds[0].ToID != ids[maxDigestEvents-1] || covered(ds[1])[0] != ids[maxDigestEvents] {
		t.Fatalf("first ends at %q, second has %v; want the cut at %q", ds[0].ToID, covered(ds[1]), ids[maxDigestEvents-1])
	}
}

// A person who excludes the whole first read of one tie still gets the rest of the tie.
func TestPersonalDigestReadsPastAFullyExcludedTie(t *testing.T) {
	events := tied(maxDigestEvents+3, t0.Add(time.Hour), func(i int) string { return fmt.Sprintf("e%03d", i) })
	g, _ := newGen(events, nil)
	d, made, err := g.GenerateFor(ctx, "x", "u1", func(e event.Event) bool { return e.ID < fmt.Sprintf("e%03d", maxDigestEvents) })
	if err != nil || !made || d.Count != 3 {
		t.Fatalf("digest = %d events, %v, %v; want 3", d.Count, made, err)
	}
}

// failOnce fails the first Add and then stores as the memory store does.
type failOnce struct {
	*MemoryDigestStore
	failed bool
}

func (f *failOnce) Add(ctx context.Context, d Digest) error {
	if !f.failed {
		f.failed = true
		return errors.New("db down")
	}
	return f.MemoryDigestStore.Add(ctx, d)
}

func TestAFailedStoreDoesNotMoveTheCursor(t *testing.T) {
	events := tied(maxDigestEvents+3, t0.Add(time.Hour), func(i int) string { return fmt.Sprintf("e%03d", i) })
	g, _ := newGen(events, nil)
	store := &failOnce{MemoryDigestStore: NewMemoryDigestStore()}
	g.store = store
	if _, made, err := g.Generate(ctx, "x"); err == nil || made {
		t.Fatalf("generate = %v, %v; want the store error", made, err)
	}
	if list, _ := store.List(ctx, 10); len(list) != 0 {
		t.Fatalf("a failed run must store nothing: %+v", list)
	}
	if _, seen := runDigests(t, g, maxDigestEvents, 3); len(seen) != len(events) {
		t.Fatalf("covered %d events; want %d", len(seen), len(events))
	}
}

// A digest with no cursor id (an old row, or one from the Java service) covers each event at its end.
func TestDigestWithoutToIDStartsAfterItsTime(t *testing.T) {
	at := t0.Add(time.Hour)
	g, store := newGen([]event.Event{
		held("at-end", "push", at, event.DecisionDigest, nil),
		held("after-end", "push", at.Add(time.Microsecond), event.DecisionDigest, nil),
	}, nil)
	if err := store.Add(ctx, Digest{ID: "old", To: at, CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	d, made, err := g.Generate(ctx, "x")
	if err != nil || !made || len(covered(d)) != 1 || covered(d)[0] != "after-end" {
		t.Fatalf("digest = %v, %v, %v; want only after-end", covered(d), made, err)
	}
}
