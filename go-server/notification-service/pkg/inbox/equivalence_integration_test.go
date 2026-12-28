//go:build integration

package inbox

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
)

const equivalenceEvents = 500

func pickOne[T any](r *rand.Rand, values ...T) T { return values[r.Intn(len(values))] }

// randomData returns events with states, the same for one seed.
func randomData(seed int64) ([]event.Event, []State) {
	r := rand.New(rand.NewSource(seed)) //nolint:gosec // test data, not a secret
	var events []event.Event
	var states []State
	for i := 0; i < equivalenceEvents; i++ {
		// Few distinct times, so ties are common.
		e := event.Event{
			ID:             fmt.Sprintf("%s%03d", pickOne(r, "a", "B", "_", "z-"), i),
			Source:         pickOne(r, "github", "GitHub", "gitlab", "agent"),
			EventType:      pickOne(r, "pull_request", "push", "security_advisory", "task.done"),
			Repository:     pickOne(r, "", "acme/web", "acme/Web", "acme/api", "other/x"),
			AttentionClass: pickOne(r, event.AttentionCritical, event.AttentionStandard, event.AttentionStandard, event.AttentionBackground),
			ThreadID:       pickOne(r, "", "", "t1", "t2", fmt.Sprintf("t%d", r.Intn(60))),
			DedupKey:       pickOne(r, "", "", "k1", fmt.Sprintf("k%d", r.Intn(60))),
			TenantID:       pickOne(r, "", "", "", "", "", "default", "acme"),
			CreatedAt:      t0.Add(time.Duration(r.Intn(200)) * time.Minute),
		}
		if r.Intn(8) > 0 {
			e.DecisionState = &event.DecisionState{
				Status: pickOne(r, event.DecisionSent, event.DecisionQueued, event.DecisionDelayed, event.DecisionDigest,
					event.DecisionBudgetExceeded, event.DecisionMerged, event.DecisionSending),
				Reason:       pickOne(r, "", "Quiet Hours", "50% of budget", `path\to_it`),
				ModelVersion: pickOne(r, "", "heuristic-1"),
				MatchedRule:  pickOne(r, "", "security", "Noise"),
				Confidence:   pickOne(r, 0, 0.5, 0.875),
			}
		}
		if i > 0 && r.Intn(10) == 0 {
			e.MergedInto = events[r.Intn(len(events))].ID
		}
		events = append(events, e)

		if r.Intn(2) == 0 {
			continue
		}
		some := func(chance int) *time.Time {
			if r.Intn(chance) != 0 {
				return nil
			}
			at := t0.Add(time.Duration(r.Intn(400)) * time.Minute)
			return &at
		}
		states = append(states, State{
			EventID: e.ID, ReadAt: some(2), ArchivedAt: some(5), DeletedAt: some(12),
			AcknowledgedAt: some(6), ResolvedAt: some(6), SnoozedUntil: some(4),
			PriorityOverride: pickOne(r, "", "", LevelHigh, LevelNormal, LevelLow),
			UpdatedAt:        t0.Add(time.Duration(r.Intn(400)) * time.Minute),
		})
	}
	return events, states
}

// answer is what a caller of the service sees: the JSON, or the error text.
func answer(t *testing.T, value any, err error) string {
	t.Helper()
	if err != nil {
		return "error: " + err.Error()
	}
	out, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestPostgresStoreAnswersLikeMemory compares the SQL with the in-memory
// algorithm it replaced, over every filter, sort and page combination.
func TestPostgresStoreAnswersLikeMemory(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	memory, postgres := memoryFixture(t), postgresFixture(t, conn)
	events, states := randomData(43)
	for _, f := range []fixture{memory, postgres} {
		f.save(t, events...)
		f.set(t, states...)
	}
	clock := func() time.Time { return t0.Add(3 * time.Hour) }
	want := NewService(nil, memory.state, memory.store).WithClock(clock)
	got := NewService(nil, postgres.state, postgres.store).WithClock(clock)
	ctx := context.Background()

	queries := 0
	list := func(q Query) Page {
		t.Helper()
		queries++
		w, werr := want.List(ctx, q)
		g, gerr := got.List(ctx, q)
		if a, b := answer(t, w, werr), answer(t, g, gerr); a != b {
			t.Fatalf("List(%+v)\nmemory   %s\npostgres %s", q, a, b)
		}
		return w
	}

	yes, no := true, false
	from, to := t0.Add(40*time.Minute), t0.Add(150*time.Minute)
	filters := []Query{
		{},
		{Priorities: []Level{LevelCritical}},
		{Priorities: []Level{LevelHigh}},
		{Priorities: []Level{LevelNormal, LevelLow}},
		{Outcomes: []Outcome{OutcomeDelivered}},
		{Outcomes: []Outcome{OutcomeHeld, OutcomeSuppressed}},
		{Outcomes: []Outcome{OutcomeMerged}},
		{Outcomes: []Outcome{OutcomeRecorded}},
		{Read: &yes},
		{Read: &no},
		{Source: "github"},
		{Repository: "ACME/WEB"},
		{From: &from},
		{To: &to},
		{From: &from, To: &to},
		{Text: "pull request"},
		{Text: "critical DELIVERED web"},
		{Text: "50% budget"},
		{Text: `to_it`},
		{Text: "noise low"},
		{Text: "a0"},
		{Priorities: []Level{LevelLow}, Outcomes: []Outcome{OutcomeHeld}, Read: &no, Source: "gitlab", From: &from, To: &to},
	}
	matched := 0
	for _, filtered := range filters {
		for _, archived := range []bool{false, true} {
			q := filtered
			q.Archived = archived
			for _, order := range []string{"", SortNewest, SortOldest, SortPriority, SortLowest, SortUpdated} {
				q.Sort, q.Page, q.PageSize = order, 0, 7
				first := list(q)
				matched += first.Total
				for _, page := range []int{2, (first.Total + 6) / 7, 1000} {
					q.Page = page
					list(q)
				}
				q.Page, q.PageSize = 1, MaxPageSize
				list(q)
			}
			// Follow the cursor to the end.
			q.Sort, q.Page, q.PageSize, q.Cursor = "", 0, 9, ""
			for p := list(q); p.NextCursor != ""; p = list(q) {
				q.Cursor = p.NextCursor
			}
		}
	}
	if matched == 0 {
		t.Fatal("no query matched anything")
	}

	for _, e := range events {
		w, werr := want.Get(ctx, e.ID)
		g, gerr := got.Get(ctx, e.ID)
		if a, b := answer(t, w, werr), answer(t, g, gerr); a != b {
			t.Fatalf("Get(%q)\nmemory   %s\npostgres %s", e.ID, a, b)
		}
	}

	w, werr := want.MarkAllRead(ctx)
	g, gerr := got.MarkAllRead(ctx)
	if werr != nil || gerr != nil || w != g || w == 0 {
		t.Fatalf("MarkAllRead: memory %d, %v; postgres %d, %v", w, werr, g, gerr)
	}
	list(Query{PageSize: MaxPageSize, Sort: SortUpdated})
	t.Logf("compared %d list queries and %d details", queries, len(events))
}
