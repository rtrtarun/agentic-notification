package inbox

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pagination"
)

// eventSaver is the part of an event store the fixtures write through.
type eventSaver interface {
	Save(ctx context.Context, e event.Event) error
}

// fixture is one empty store with the two places its rows come from.
type fixture struct {
	events eventSaver
	state  Repository
	store  Store
}

func (f fixture) save(t testing.TB, events ...event.Event) {
	t.Helper()
	for _, e := range events {
		if err := f.events.Save(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
}

func (f fixture) set(t testing.TB, states ...State) {
	t.Helper()
	for _, s := range states {
		if err := f.state.Save(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
}

func (f fixture) page(t testing.TB, q Query) Page {
	t.Helper()
	p, err := f.store.Page(context.Background(), q)
	if err != nil {
		t.Fatalf("Page(%+v): %v", q, err)
	}
	return p
}

// seedContract stores one event of every kind the inbox treats differently. The
// minutes after t0 give the newest-first order.
func seedContract(t *testing.T, f fixture) {
	t.Helper()
	crit := ev("crit", event.AttentionCritical, event.DecisionSent, 1)
	crit.ThreadID = "t1"
	high := ev("high", event.AttentionStandard, event.DecisionSent, 2)
	high.ThreadID = "t1"
	high.Repository = "acme/api"
	high.Source = "GitLab"
	norm := ev("norm", event.AttentionStandard, event.DecisionQueued, 3)
	norm.DedupKey = "k1"
	norm.DecisionState.MatchedRule = `100%_done\rule`
	low := ev("low", event.AttentionBackground, event.DecisionBudgetExceeded, 4)
	low.Repository = ""
	low.DedupKey = "k1"
	repeat := ev("repeat", event.AttentionBackground, event.DecisionMerged, 5)
	repeat.MergedInto = "norm"
	bare := ev("bare", event.AttentionStandard, "", 6)
	bare.DecisionState = nil
	arch := ev("arch", event.AttentionStandard, event.DecisionSent, 7)
	gone := ev("gone", event.AttentionStandard, event.DecisionSent, 8)
	// Tenant rows share everything with the workspace's, so any missing filter shows them.
	theirs := ev("theirs", event.AttentionCritical, event.DecisionSent, 9)
	theirs.TenantID, theirs.ThreadID, theirs.DedupKey = "acme", "t1", "k1"
	theirRepeat := ev("theirs-repeat", event.AttentionStandard, event.DecisionMerged, 10)
	theirRepeat.TenantID, theirRepeat.MergedInto = "acme", "norm"
	f.save(t, crit, high, norm, low, repeat, bare, arch, gone, theirs, theirRepeat)

	at := t0.Add(30 * time.Minute)
	later := t0.Add(2 * time.Hour)
	f.set(t,
		// A stored override must not lower a critical event.
		State{EventID: "crit", PriorityOverride: LevelLow, UpdatedAt: at},
		State{EventID: "high", ReadAt: &at, UpdatedAt: later},
		State{EventID: "norm", SnoozedUntil: &later, UpdatedAt: at},
		State{EventID: "arch", ArchivedAt: &at, UpdatedAt: at},
		State{EventID: "gone", DeletedAt: &at, UpdatedAt: at},
	)
}

func idList(items []Item) string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return fmt.Sprint(out)
}

// storeContract holds every rule a Store must keep. newFixture returns an empty store.
func storeContract(t *testing.T, newFixture func(t *testing.T) fixture) {
	t.Helper()
	ctx := context.Background()
	now := t0.Add(time.Hour)
	yes, no := true, false

	t.Run("empty", func(t *testing.T) {
		f := newFixture(t)
		p := f.page(t, Query{Page: 4})
		if p.Items == nil || len(p.Items) != 0 || p.Total != 0 || p.Page != 4 || p.PageSize != DefaultPageSize || p.NextCursor != "" {
			t.Errorf("page = %+v", p)
		}
		if c, err := f.store.Counts(ctx, now); err != nil || c != (Counts{}) {
			t.Errorf("counts = %+v, %v", c, err)
		}
		if n, err := f.store.MarkAllRead(ctx, now); err != nil || n != 0 {
			t.Errorf("mark all = %d, %v", n, err)
		}
	})

	t.Run("sorts", func(t *testing.T) {
		f := newFixture(t)
		seedContract(t, f)
		for sortOrder, want := range map[string]string{
			"":           "[bare low norm high crit]",
			SortNewest:   "[bare low norm high crit]",
			SortOldest:   "[crit high norm low bare]",
			SortPriority: "[crit high bare norm low]",
			SortLowest:   "[low bare norm high crit]",
			SortUpdated:  "[high norm crit bare low]",
		} {
			if got := idList(f.page(t, Query{Sort: sortOrder}).Items); got != want {
				t.Errorf("sort %q = %s, want %s", sortOrder, got, want)
			}
		}
	})

	t.Run("filters", func(t *testing.T) {
		f := newFixture(t)
		seedContract(t, f)
		from, to := t0.Add(2*time.Minute), t0.Add(3*time.Minute)
		justAfter, justBefore := from.Add(time.Nanosecond), to.Add(-time.Nanosecond)
		cases := []struct {
			name string
			q    Query
			want string
		}{
			{"critical stays critical", Query{Priorities: []Level{LevelCritical}}, "[crit]"},
			{"critical is never low", Query{Priorities: []Level{LevelLow}}, "[low]"},
			{"two priorities", Query{Priorities: []Level{LevelHigh, LevelNormal}}, "[bare norm high]"},
			{"held", Query{Outcomes: []Outcome{OutcomeHeld}}, "[norm]"},
			{"suppressed or recorded", Query{Outcomes: []Outcome{OutcomeSuppressed, OutcomeRecorded}}, "[bare low]"},
			{"merged asks for the repeats", Query{Outcomes: []Outcome{OutcomeMerged}}, "[repeat]"},
			{"read", Query{Read: &yes}, "[high]"},
			{"unread includes snoozed", Query{Read: &no}, "[bare low norm crit]"},
			{"archived", Query{Archived: true}, "[arch]"},
			{"source ignores case", Query{Source: "gitlab"}, "[high]"},
			{"repository ignores case", Query{Repository: "ACME/API"}, "[high]"},
			{"from and to are inclusive", Query{From: &from, To: &to}, "[norm high]"},
			{"bounds finer than the store", Query{From: &justAfter, To: &justBefore}, "[]"},
			{"every term", Query{Text: "PULL request gitlab"}, "[high]"},
			{"text reads the level and outcome", Query{Text: "critical delivered"}, "[crit]"},
			{"text reads the reason", Query{Text: "because norm"}, "[norm]"},
			{"wildcards are literal", Query{Text: `0%_done\r`}, "[norm]"},
			{"percent matches only itself", Query{Text: "%"}, "[norm]"},
			{"unmatched", Query{Text: "nonsense"}, "[]"},
			{"text no row can hold", Query{Text: "a\x00b"}, "[]"},
			{"source no row can hold", Query{Source: "\xff"}, "[]"},
		}
		for _, c := range cases {
			p := f.page(t, c.q)
			if got := idList(p.Items); got != c.want || p.Total != len(p.Items) {
				t.Errorf("%s: %s (total %d), want %s", c.name, got, p.Total, c.want)
			}
		}
	})

	t.Run("items and counts", func(t *testing.T) {
		f := newFixture(t)
		seedContract(t, f)
		p := f.page(t, Query{})
		norm, crit := p.Items[2], p.Items[4]
		if norm.RepeatCount != 1 || norm.SnoozedUntil == nil || norm.Outcome != OutcomeHeld {
			t.Errorf("norm = %+v", norm)
		}
		if crit.Priority != LevelCritical || crit.PriorityOverride != LevelLow || crit.DecisionState.Reason != "because crit" {
			t.Errorf("crit = %+v", crit)
		}
		got, err := f.store.Counts(ctx, now)
		if err != nil {
			t.Fatal(err)
		}
		want := Counts{All: 5, Unread: 3, Critical: 1, High: 1, Normal: 2, Low: 1, Held: 1, Delivered: 2, Suppressed: 1, Archived: 1}
		if got != want {
			t.Errorf("counts = %+v, want %+v", got, want)
		}
		// The snooze has passed, so the event is unread again.
		if got, _ = f.store.Counts(ctx, t0.Add(3*time.Hour)); got.Unread != 4 {
			t.Errorf("unread after the snooze = %d, want 4", got.Unread)
		}
	})

	t.Run("numbered pages", func(t *testing.T) {
		f := newFixture(t)
		seedContract(t, f)
		p := f.page(t, Query{PageSize: 2, Page: 2})
		if idList(p.Items) != "[norm high]" || p.Total != 5 || p.Page != 2 || p.NextCursor == "" {
			t.Errorf("page 2 = %+v", p)
		}
		p = f.page(t, Query{PageSize: 2, Page: 1_000_000})
		if idList(p.Items) != "[crit]" || p.Page != 3 || p.NextCursor != "" {
			t.Errorf("a page past the end = %+v", p)
		}
		if p = f.page(t, Query{PageSize: 1000}); p.PageSize != MaxPageSize {
			t.Errorf("page size = %d, want %d", p.PageSize, MaxPageSize)
		}
		if p = f.page(t, Query{PageSize: 2, Sort: SortOldest}); p.NextCursor != "" {
			t.Errorf("only newest-first has a cursor: %+v", p)
		}
	})

	t.Run("cursor", func(t *testing.T) {
		f := newFixture(t)
		// Equal times are ordered by the bytes of the id: "a" comes after "B".
		for _, id := range []string{"B", "a", "c", "_", "-"} {
			f.save(t, ev(id, event.AttentionStandard, event.DecisionSent, 1))
		}
		q := Query{PageSize: 2}
		var seen []string
		for i := 0; i < 5; i++ {
			p := f.page(t, q)
			for _, it := range p.Items {
				seen = append(seen, it.ID)
			}
			if i > 0 && (p.Page != 1 || p.Total != 5-2*i) {
				t.Errorf("cursor page %d = %+v", i, p)
			}
			if p.NextCursor == "" {
				break
			}
			q.Cursor = p.NextCursor
		}
		if fmt.Sprint(seen) != "[c a _ B -]" {
			t.Errorf("seen = %v", seen)
		}
		// Hand-made cursors: a fraction of a microsecond, and a U+0000 in the id.
		at := t0.Add(time.Minute)
		for name, c := range map[string]pagination.Cursor{
			"finer time": {At: at.Add(time.Nanosecond), ID: "a"},
			"nul id":     {At: at, ID: "a\x00z"},
		} {
			want := map[string]string{"finer time": "[c a _ B -]", "nul id": "[a _ B -]"}[name]
			if got := idList(f.page(t, Query{Cursor: pagination.Encode(c)}).Items); got != want {
				t.Errorf("%s = %s, want %s", name, got, want)
			}
		}
		for _, bad := range []Query{{Cursor: "!!"}, {Cursor: q.Cursor, Sort: SortOldest}} {
			if _, err := f.store.Page(ctx, bad); !errors.Is(err, ErrInvalid) {
				t.Errorf("Page(%+v) = %v, want ErrInvalid", bad, err)
			}
		}
	})

	t.Run("find and get", func(t *testing.T) {
		f := newFixture(t)
		seedContract(t, f)
		rec, err := f.store.Find(ctx, "high")
		if err != nil || rec.State.ReadAt == nil || rec.State.EventID != "high" || rec.Event.AttentionClass != event.AttentionStandard {
			t.Errorf("Find = %+v, %v", rec, err)
		}
		for _, id := range []string{"missing", "theirs", "gone", "a\x00b"} {
			if _, err := f.store.Find(ctx, id); !errors.Is(err, ErrNotFound) {
				t.Errorf("Find(%q) = %v, want ErrNotFound", id, err)
			}
			if _, err := f.store.Get(ctx, id); !errors.Is(err, ErrNotFound) {
				t.Errorf("Get(%q) = %v, want ErrNotFound", id, err)
			}
		}
		if err := f.state.AppendTrail(ctx, "crit", TrailEntry{Step: "acknowledge", At: now}); err != nil {
			t.Fatal(err)
		}
		// crit shares a thread with high, and its repository with norm, repeat, bare and arch.
		d, err := f.store.Get(ctx, "crit")
		if err != nil {
			t.Fatal(err)
		}
		if got := idList(d.Related); got != "[arch bare repeat norm high]" {
			t.Errorf("related = %s", got)
		}
		if len(d.Trail) != 6 || d.Trail[5].Step != "acknowledge" || d.Item.ID != "crit" {
			t.Errorf("detail = %+v", d)
		}
		// low has no repository: only its dedup key relates it.
		if d, err = f.store.Get(ctx, "low"); err != nil || idList(d.Related) != "[norm]" || d.Related[0].RepeatCount != 1 {
			t.Errorf("related to low = %+v, %v", d.Related, err)
		}
		alone := ev("alone", event.AttentionStandard, event.DecisionSent, 20)
		alone.Repository = ""
		f.save(t, alone)
		if d, err = f.store.Get(ctx, "alone"); err != nil || d.Related == nil || len(d.Related) != 0 {
			t.Errorf("related to an event that shares nothing = %#v, %v", d.Related, err)
		}
	})

	t.Run("related is capped at the newest", func(t *testing.T) {
		f := newFixture(t)
		for i := 0; i < 25; i++ {
			e := ev(fmt.Sprintf("e%02d", i), event.AttentionStandard, event.DecisionSent, i)
			e.ThreadID, e.DedupKey = "t", "k"
			f.save(t, e)
		}
		d, err := f.store.Get(ctx, "e24")
		if err != nil || idList(d.Related) != "[e23 e22 e21 e20 e19 e18 e17 e16 e15 e14]" {
			t.Errorf("related = %s, %v", idList(d.Related), err)
		}
	})

	t.Run("mark all read", func(t *testing.T) {
		f := newFixture(t)
		seedContract(t, f)
		// crit, norm (snoozed), low, repeat and bare are unread and not archived.
		n, err := f.store.MarkAllRead(ctx, now)
		if err != nil || n != 5 {
			t.Fatalf("changed = %d, %v, want 5", n, err)
		}
		rec, err := f.store.Find(ctx, "crit")
		if err != nil || rec.State.ReadAt == nil || !rec.State.ReadAt.Equal(now) || !rec.State.UpdatedAt.Equal(now) || rec.State.PriorityOverride != LevelLow {
			t.Errorf("crit state = %+v, %v", rec.State, err)
		}
		if rec, _ = f.store.Find(ctx, "high"); !rec.State.UpdatedAt.Equal(t0.Add(2 * time.Hour)) {
			t.Errorf("a read event changed: %+v", rec.State)
		}
		if p := f.page(t, Query{Archived: true}); p.Items[0].Read {
			t.Error("an archived event must stay unread")
		}
		if n, err = f.store.MarkAllRead(ctx, now); err != nil || n != 0 {
			t.Errorf("second run = %d, %v", n, err)
		}
	})

	t.Run("events older than the newest thousand", func(t *testing.T) {
		f := newFixture(t)
		const total = event.DefaultListLimit + 5
		for i := 0; i < total; i++ {
			f.save(t, ev(fmt.Sprintf("e%04d", i), event.AttentionStandard, event.DecisionSent, i))
		}
		p := f.page(t, Query{PageSize: 5, Page: 1000})
		if p.Total != total || idList(p.Items) != "[e0004 e0003 e0002 e0001 e0000]" {
			t.Errorf("page = total %d, %s", p.Total, idList(p.Items))
		}
		if c, err := f.store.Counts(ctx, now); err != nil || c.All != total {
			t.Errorf("counts = %+v, %v", c, err)
		}
		if _, err := f.store.Get(ctx, "e0000"); err != nil {
			t.Errorf("Get the oldest: %v", err)
		}
		if n, err := f.store.MarkAllRead(ctx, now); err != nil || n != total {
			t.Errorf("mark all = %d, %v", n, err)
		}
	})
}

func memoryFixture(*testing.T) fixture {
	events, state := event.NewInMemoryRepository(), NewMemoryRepository()
	return fixture{events: events, state: state, store: NewMemoryStore(events, state)}
}

func TestMemoryStoreContract(t *testing.T) { storeContract(t, memoryFixture) }

// failingStore fails every lookup after the first.
type failingStore struct {
	Store
	finds int
}

var errLookup = errors.New("lookup failed")

func (s *failingStore) Find(ctx context.Context, id string) (Record, error) {
	s.finds++
	if s.finds > 1 {
		return Record{}, errLookup
	}
	return s.Store.Find(ctx, id)
}

func TestBulkChangesNothingWhenALookupFails(t *testing.T) {
	f := memoryFixture(t)
	f.save(t, ev("a", event.AttentionStandard, event.DecisionSent, 1), ev("b", event.AttentionStandard, event.DecisionSent, 2))
	s := NewService(nil, f.state, &failingStore{Store: f.store})
	if _, err := s.Bulk(context.Background(), []string{"a", "b"}, Action{Type: ActionArchive}); !errors.Is(err, errLookup) {
		t.Fatalf("err = %v", err)
	}
	states, err := f.state.All(context.Background())
	if err != nil || len(states) != 0 {
		t.Fatalf("states = %v, %v", states, err)
	}
}
