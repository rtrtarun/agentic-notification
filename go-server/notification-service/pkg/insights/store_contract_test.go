package insights_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/inbox"
	"github.com/agentpulse/notification-service/pkg/insights"
)

// eventSaver is the part of an event store the fixtures write through.
type eventSaver interface {
	Save(ctx context.Context, e event.Event) error
}

// fixture is one empty store with the two places its rows come from.
type fixture struct {
	events eventSaver
	state  inbox.Repository
	store  insights.Store
}

// storeNow is the end of every range in the contract, on a whole hour so the buckets are easy to count.
var storeNow = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return storeNow.Add(-d) }

func sent(id string, class string, source, repo, kind string, at time.Time) event.Event {
	return event.Event{
		ID: id, Source: source, EventType: kind, Repository: repo, AttentionClass: class,
		CreatedAt: at, Payload: map[string]any{},
		DecisionState: &event.DecisionState{Status: event.DecisionSent, Reason: "rule"},
	}
}

func withStatus(e event.Event, status string) event.Event {
	e.DecisionState = &event.DecisionState{Status: status, Reason: "rule"}
	return e
}

// seedStore stores one event of every kind that analytics treat differently, and returns the
// events and states so a reference store can read the same data.
func seedStore(t *testing.T, f fixture) ([]event.Event, []inbox.State) {
	t.Helper()
	readAt := func(e event.Event, after time.Duration) *time.Time { r := e.CreatedAt.Add(after); return &r }
	crit1 := sent("crit-open", event.AttentionCritical, "github", "acme/api", "security_advisory", ago(30*time.Minute))
	crit2 := sent("crit-acked", event.AttentionCritical, "github", "acme/api", "security_advisory", ago(2*time.Hour))
	crit3 := sent("crit-resolved", event.AttentionCritical, "pagerduty", "", "incident", ago(26*time.Hour))
	high1 := sent("high-1", event.AttentionStandard, "gitlab", "acme/web", "pull_request", ago(3*time.Hour))
	high2 := sent("high-2", event.AttentionStandard, "gitlab", "acme/web", "pull_request", ago(3*time.Hour+10*time.Minute))
	held := withStatus(sent("held", event.AttentionStandard, "github", "", "pull_request", ago(5*time.Hour)), event.DecisionQueued)
	digest := withStatus(sent("digest", event.AttentionBackground, "slack", "", "star", ago(6*time.Hour)), event.DecisionDigest)
	budget := withStatus(sent("budget", event.AttentionBackground, "slack", "", "star", ago(7*time.Hour)), event.DecisionBudgetExceeded)
	repeat := withStatus(sent("repeat", event.AttentionBackground, "github", "acme/api", "security_advisory", ago(8*time.Hour)), event.DecisionMerged)
	repeat.MergedInto = "crit-open"
	bare := sent("bare", event.AttentionStandard, "github", "acme/api", "push", ago(9*time.Hour))
	bare.DecisionState = nil
	older := sent("older", event.AttentionStandard, "github", "acme/api", "push", ago(10*24*time.Hour))
	oldest := sent("oldest", event.AttentionStandard, "github", "acme/api", "push", ago(29*24*time.Hour))
	outside := sent("outside", event.AttentionStandard, "github", "acme/api", "push", ago(31*24*time.Hour))
	atStart := sent("at-start", event.AttentionStandard, "github", "acme/api", "push", ago(24*time.Hour))
	atEnd := sent("at-end", event.AttentionStandard, "github", "acme/api", "push", storeNow)
	future := sent("future", event.AttentionStandard, "github", "acme/api", "push", storeNow.Add(time.Minute))
	archived := sent("archived", event.AttentionStandard, "gitlab", "acme/web", "push", ago(4*time.Hour))
	deleted := sent("deleted", event.AttentionCritical, "github", "acme/api", "push", ago(4*time.Hour))
	early := sent("read-early", event.AttentionStandard, "github", "acme/api", "push", ago(11*time.Hour))
	// A tenant's rows share every value with the workspace's, so a missing filter counts them.
	theirs := sent("theirs", event.AttentionCritical, "github", "acme/api", "security_advisory", ago(time.Hour))
	theirs.TenantID = "acme"
	events := []event.Event{crit1, crit2, crit3, high1, high2, held, digest, budget, repeat, bare, older, oldest,
		outside, atStart, atEnd, future, archived, deleted, early, theirs}
	for _, e := range events {
		if err := f.events.Save(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	ackAt, resolvedAt := ago(time.Hour), ago(25*time.Hour)
	before := early.CreatedAt.Add(-time.Minute)
	states := []inbox.State{
		// A stored override must not lower a critical event.
		{EventID: "crit-open", PriorityOverride: inbox.LevelLow, UpdatedAt: ago(time.Minute)},
		{EventID: "crit-acked", AcknowledgedAt: &ackAt, ReadAt: readAt(crit2, 90*time.Second), UpdatedAt: ackAt},
		{EventID: "crit-resolved", ResolvedAt: &resolvedAt, UpdatedAt: resolvedAt},
		{EventID: "high-1", ReadAt: readAt(high1, 10*time.Second), UpdatedAt: ackAt},
		{EventID: "high-2", ReadAt: readAt(high2, 31*time.Second), UpdatedAt: ackAt},
		{EventID: "held", PriorityOverride: inbox.LevelHigh, ReadAt: readAt(held, 3*time.Hour+500*time.Millisecond), UpdatedAt: ackAt},
		{EventID: "digest", ReadAt: readAt(digest, 59*time.Second), UpdatedAt: ackAt},
		{EventID: "archived", ArchivedAt: &ackAt, UpdatedAt: ackAt},
		{EventID: "deleted", DeletedAt: &ackAt, UpdatedAt: ackAt},
		{EventID: "read-early", ReadAt: &before, UpdatedAt: ackAt},
	}
	for _, s := range states {
		if err := f.state.Save(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	return events, states
}

// reference is the answer that Analyze gives over the same data held in memory.
func reference(t *testing.T, events []event.Event, states []inbox.State, now time.Time, r insights.Range) insights.Analytics {
	t.Helper()
	repo := event.NewInMemoryRepository()
	state := inbox.NewMemoryRepository()
	for _, e := range events {
		if err := repo.Save(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range states {
		if err := state.Save(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	items, err := inbox.NewMemoryStore(repo, state).Items(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return insights.Analyze(items, now, r)
}

// storeContract holds every rule that an insights.Store must keep. newFixture returns an empty store.
func storeContract(t *testing.T, newFixture func(t *testing.T) fixture) {
	ctx := context.Background()
	f := newFixture(t)
	events, states := seedStore(t, f)

	t.Run("matches Analyze over every range and clock", func(t *testing.T) {
		// The second clock has a fraction of a microsecond, which moves the bucket edges.
		for _, now := range []time.Time{storeNow, storeNow.Add(500 * time.Nanosecond)} {
			for _, r := range []insights.Range{insights.Range24h, insights.Range7d, insights.Range30d} {
				got, err := f.store.Analytics(ctx, r, now)
				if err != nil {
					t.Fatalf("%s: %v", r, err)
				}
				if want := reference(t, events, states, now, r); !reflect.DeepEqual(got, want) {
					t.Errorf("%s at %s:\n got  %+v\n want %+v", r, now.Format(time.RFC3339Nano), got, want)
				}
			}
		}
	})

	t.Run("counts by hand over 24 hours", func(t *testing.T) {
		got, err := f.store.Analytics(ctx, insights.Range24h, storeNow)
		if err != nil {
			t.Fatal(err)
		}
		// In range: crit-open, crit-acked, high-1, high-2, held, digest, budget, repeat, bare,
		// at-start, at-end, archived, read-early. Not in range: crit-resolved, older, oldest,
		// outside, future (later than now). Not counted: deleted, theirs.
		// Levels: critical 2 (crit-open, crit-acked); high 7 (high-1, high-2, held by override,
		// at-start, at-end, archived, read-early); normal 1 (bare); low 3 (digest, budget, repeat).
		// Outcomes: delivered 8; held 2 (held, digest); suppressed 1; merged 1; recorded 1 (bare).
		// Unread 7: every row in range without a read time.
		want := insights.Totals{Events: 13, Critical: 2, High: 7, Normal: 1, Low: 3,
			Delivered: 8, Held: 2, Suppressed: 1, Merged: 1, Recorded: 1, Unread: 7}
		if got.Totals != want {
			t.Errorf("totals = %+v, want %+v", got.Totals, want)
		}
		if got.Attention.OpenCritical != 1 || got.Attention.Acknowledged != 1 || got.Attention.Resolved != 0 {
			t.Errorf("attention = %+v", got.Attention)
		}
		// Reads in range, at or after arrival: crit-acked 90s, high-1 10s, high-2 31s, held
		// 10800s, digest 59s. Sorted: 10, 31, 59, 90, 10800. The median is the third, 59.
		if got.Attention.ReadCount != 5 || got.Attention.MedianReadSeconds == nil || *got.Attention.MedianReadSeconds != 59 {
			t.Errorf("read count = %d, median = %v", got.Attention.ReadCount, got.Attention.MedianReadSeconds)
		}
		if got.Series[0].High != 1 || got.Series[23].High != 1 {
			t.Errorf("first and last bucket = %+v, %+v; an event at the start or the end of the range counts", got.Series[0], got.Series[23])
		}
		if got.TopSources[0].Name != "github" || got.TopRepositories[0].Name != "acme/api" {
			t.Errorf("top lists = %+v %+v", got.TopSources, got.TopRepositories)
		}
	})

	t.Run("a critical event keeps its class", func(t *testing.T) {
		// crit-open has an override to low. It is critical in the totals, in the series and in
		// the open count, and the recent list shows it as critical.
		got, err := f.store.Analytics(ctx, insights.Range24h, storeNow)
		if err != nil {
			t.Fatal(err)
		}
		if got.Totals.Critical != 2 || got.Attention.OpenCritical != 1 {
			t.Errorf("critical = %d, open = %d", got.Totals.Critical, got.Attention.OpenCritical)
		}
		recent, err := f.store.ByIDs(ctx, []string{"crit-open"})
		if err != nil || len(recent) != 1 || recent[0].Priority != inbox.LevelCritical {
			t.Errorf("crit-open = %+v, %v", recent, err)
		}
		newest, err := f.store.Recent(ctx, 3)
		if err != nil || len(newest) != 3 || newest[2].ID != "crit-open" || newest[2].Priority != inbox.LevelCritical {
			t.Errorf("recent = %+v, %v; crit-open must stay critical", newest, err)
		}
	})

	t.Run("an invalid range is refused", func(t *testing.T) {
		if _, err := f.store.Analytics(ctx, "1y", storeNow); err == nil {
			t.Error("range 1y accepted")
		}
	})

	t.Run("recent lists the newest first", func(t *testing.T) {
		got, err := f.store.Recent(ctx, 4)
		if err != nil {
			t.Fatal(err)
		}
		// future (+1m), at-end (now), crit-open (-30m), crit-acked (-2h); deleted and theirs never appear.
		var ids []string
		for _, it := range got {
			ids = append(ids, it.ID)
		}
		if !reflect.DeepEqual(ids, []string{"future", "at-end", "crit-open", "crit-acked"}) {
			t.Errorf("recent = %v", ids)
		}
		all, err := f.store.Recent(ctx, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range all {
			if it.ID == "deleted" || it.ID == "theirs" {
				t.Errorf("recent shows %s", it.ID)
			}
		}
		// Archived and merged rows are in the list, as in the inbox reads of analytics.
		seen := map[string]bool{}
		for _, it := range all {
			seen[it.ID] = true
		}
		if !seen["archived"] || !seen["repeat"] {
			t.Errorf("archived or merged row missing: %v", seen)
		}
		if none, err := f.store.Recent(ctx, 0); err != nil || len(none) != 0 {
			t.Errorf("limit 0 = %v, %v", none, err)
		}
	})

	t.Run("by ids reads old rows and leaves hidden rows out", func(t *testing.T) {
		got, err := f.store.ByIDs(ctx, []string{"outside", "deleted", "theirs", "missing", "high-1", "bad\x00id"})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, it := range got {
			ids = append(ids, it.ID)
		}
		if !reflect.DeepEqual(ids, []string{"high-1", "outside"}) {
			t.Errorf("by ids = %v", ids)
		}
		if none, err := f.store.ByIDs(ctx, nil); err != nil || len(none) != 0 {
			t.Errorf("no ids = %v, %v", none, err)
		}
	})

	t.Run("ties in a top list break by the bytes of the name, and the list keeps five", func(t *testing.T) {
		tie := newFixture(t)
		// Seven sources with two events each, and one with three. Uppercase sorts before lowercase.
		names := []string{"zeta", "Beta", "alpha", "gamma", "Alpha", "beta", "delta"}
		for i, name := range names {
			for j := 0; j < 2; j++ {
				id := fmt.Sprintf("tie-%d-%d", i, j)
				if err := tie.events.Save(ctx, sent(id, event.AttentionStandard, name, "", "push", ago(time.Duration(i+j+1)*time.Minute))); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tie.events.Save(ctx, sent("tie-top", event.AttentionStandard, "zeta", "", "push", ago(time.Minute))); err != nil {
			t.Fatal(err)
		}
		got, err := tie.store.Analytics(ctx, insights.Range24h, storeNow)
		if err != nil {
			t.Fatal(err)
		}
		want := []insights.Ranked{{Name: "zeta", Count: 3}, {Name: "Alpha", Count: 2}, {Name: "Beta", Count: 2},
			{Name: "alpha", Count: 2}, {Name: "beta", Count: 2}}
		if !reflect.DeepEqual(got.TopSources, want) {
			t.Errorf("top sources = %+v, want %+v", got.TopSources, want)
		}
	})

	t.Run("an event at the end of the range is in the last bucket", func(t *testing.T) {
		edge := newFixture(t)
		for _, e := range []event.Event{
			sent("edge-end", event.AttentionCritical, "github", "", "push", storeNow),
			sent("edge-after", event.AttentionCritical, "github", "", "push", storeNow.Add(time.Microsecond)),
			sent("edge-start", event.AttentionStandard, "github", "", "push", ago(24*time.Hour)),
			sent("edge-before", event.AttentionStandard, "github", "", "push", ago(24*time.Hour+time.Microsecond)),
		} {
			if err := edge.events.Save(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
		got, err := edge.store.Analytics(ctx, insights.Range24h, storeNow)
		if err != nil {
			t.Fatal(err)
		}
		if got.Totals.Events != 2 || got.Series[23].Critical != 1 || got.Series[0].High != 1 {
			t.Errorf("totals = %+v, first = %+v, last = %+v", got.Totals, got.Series[0], got.Series[23])
		}
	})

	t.Run("an empty workspace gives zeroes and empty lists", func(t *testing.T) {
		empty := newFixture(t)
		got, err := empty.store.Analytics(ctx, insights.Range7d, storeNow)
		if err != nil {
			t.Fatal(err)
		}
		want := insights.Analyze(nil, storeNow, insights.Range7d)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("empty = %+v, want %+v", got, want)
		}
	})
}

func memoryFixture(t *testing.T) fixture {
	t.Helper()
	repo := event.NewInMemoryRepository()
	state := inbox.NewMemoryRepository()
	return fixture{events: repo, state: state, store: insights.NewMemoryStore(inbox.NewMemoryStore(repo, state))}
}

func TestMemoryStoreContract(t *testing.T) { storeContract(t, memoryFixture) }
