package event

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// reportContract holds what every repository must do for RecentTraceIDs, TraceSteps, Held and
// SourceSummary (milestone 43c). It needs an empty store. It runs on the memory repository always
// and on PostgreSQL in the integration test.
func reportContract(t *testing.T, r Repository) {
	t.Helper()
	ctx := context.Background()
	base := queryBase

	t.Run("an empty store has nothing", func(t *testing.T) {
		ids, err1 := r.RecentTraceIDs(ctx, 10)
		steps, err2 := r.TraceSteps(ctx, []string{"run"})
		held, err3 := r.Held(ctx, time.Time{}, base.Add(time.Hour), 10)
		sum, err4 := r.SourceSummary(ctx, "github", 8)
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			t.Fatal(err)
		}
		if len(ids)+len(steps)+len(held)+len(sum.Top) != 0 || sum.Total != 0 || sum.LastAt != nil || sum.LastType != "" {
			t.Fatalf("got %v, %v, %v, %+v", ids, steps, held, sum)
		}
	})

	make1 := func(id, source, typ, trace, status, class, mergedInto string, at time.Time) Event {
		return Event{
			ID: id, Source: source, EventType: typ, TraceID: trace, AttentionClass: class, MergedInto: mergedInto,
			CreatedAt: at, DecisionState: &DecisionState{Status: status}, Payload: map[string]any{},
		}
	}
	const std, crit = AttentionStandard, AttentionCritical
	theirs := tenantEvent("r-theirs", DecisionDigest, false)
	theirs.CreatedAt, theirs.TraceID, theirs.Source = base.Add(time.Hour), "t-a", "github"
	for _, e := range []Event{
		// Runs: "t-old" has its first step long before the rest; "t-B", "t-a" and "t_a" tie.
		make1("r-1", "github", "push", "t-old", DecisionQueued, std, "", base.Add(-48*time.Hour)),
		make1("r-2", "github", "push", "t-old", DecisionQueued, std, "", base.Add(2*time.Second)),
		make1("r-3", "github", "push", "t_a", DecisionQueued, std, "", base),
		make1("r-4", "github", "a", "t-a", DecisionQueued, std, "", base),
		make1("r-5", "github", "B", "t-B", DecisionQueued, std, "", base),
		make1("r-b", "github", "B", "t-a", DecisionDigest, std, "", base.Add(-time.Second)),
		make1("r-B", "github", "a", "t-a", DecisionDelayed, std, "", base.Add(-time.Second)),
		make1("h-budget", "gitlab", "x", "", DecisionBudgetExceeded, AttentionBackground, "", base.Add(time.Second)),
		make1("h-crit", "gitlab", "x", "", DecisionDigest, crit, "", base.Add(time.Second)),
		make1("h-merged", "gitlab", "x", "", DecisionDigest, std, "r-1", base.Add(time.Second)),
		make1("h-sent", "gitlab", "x", "", DecisionSent, std, "", base.Add(time.Second)),
		theirs,
	} {
		if err := r.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}

	t.Run("runs are newest first, ties by the bytes of the run id", func(t *testing.T) {
		got, err := r.RecentTraceIDs(ctx, 10)
		if want := []string{"t-old", "t-B", "t-a", "t_a"}; err != nil || !slices.Equal(got, want) {
			t.Fatalf("RecentTraceIDs = %v, %v; want %v", got, err, want)
		}
		if got, err := r.RecentTraceIDs(ctx, 2); err != nil || !slices.Equal(got, []string{"t-old", "t-B"}) {
			t.Fatalf("limit 2 = %v, %v", got, err)
		}
		for _, limit := range []int{0, -1} {
			if got, err := r.RecentTraceIDs(ctx, limit); err != nil || len(got) != 0 {
				t.Errorf("limit %d = %v, %v", limit, got, err)
			}
		}
	})
	t.Run("steps are every console event of the runs, oldest first", func(t *testing.T) {
		got, err := r.TraceSteps(ctx, []string{"t-a", "t-old", "t-a", "none", "", "t\x00", "\xff"})
		if want := []string{"r-1", "r-B", "r-b", "r-4", "r-2"}; err != nil || !slices.Equal(orderOf(got), want) {
			t.Fatalf("TraceSteps = %v, %v; want %v", orderOf(got), err, want)
		}
		for _, ids := range [][]string{nil, {""}, {"none"}, {"t-a\x00"}} {
			if got, err := r.TraceSteps(ctx, ids); err != nil || len(got) != 0 {
				t.Errorf("TraceSteps(%q) = %v, %v", ids, orderOf(got), err)
			}
		}
	})
	t.Run("held events are never critical or merged", func(t *testing.T) {
		got, err := r.Held(ctx, time.Time{}, base.Add(2*time.Hour), 100)
		if want := []string{"r-B", "r-b", "h-budget"}; err != nil || !slices.Equal(orderOf(got), want) {
			t.Fatalf("Held = %v, %v; want %v", orderOf(got), err, want)
		}
	})
	t.Run("the held window excludes its start and includes its end", func(t *testing.T) {
		for name, c := range map[string]struct {
			from, to time.Time
			limit    int
			want     []string
		}{
			"after the start":      {base.Add(-time.Second), base.Add(time.Second), 10, []string{"h-budget"}},
			"up to the end":        {time.Time{}, base.Add(-time.Second), 10, []string{"r-B", "r-b"}},
			"a finer end":          {time.Time{}, base.Add(time.Second - 100*time.Nanosecond), 10, []string{"r-B", "r-b"}},
			"a finer start":        {base.Add(-time.Second + 100*time.Nanosecond), base.Add(time.Second), 10, []string{"h-budget"}},
			"the oldest first":     {time.Time{}, base.Add(time.Hour), 1, []string{"r-B"}},
			"nothing for limit 0":  {time.Time{}, base.Add(time.Hour), 0, nil},
			"an empty window":      {base, base, 10, nil},
			"nothing for negative": {time.Time{}, base.Add(time.Hour), -1, nil},
		} {
			got, err := r.Held(ctx, c.from, c.to, c.limit)
			if err != nil || strings.Join(orderOf(got), ",") != strings.Join(c.want, ",") {
				t.Errorf("%s: %v, %v; want %v", name, orderOf(got), err, c.want)
			}
		}
	})
	t.Run("a source summary counts every console event of the source", func(t *testing.T) {
		got, err := r.SourceSummary(ctx, "github", 8)
		if err != nil {
			t.Fatal(err)
		}
		// "B" (0x42) is before "a" (0x61) in byte order; a language collation says otherwise.
		want := []TypeCount{{"push", 3}, {"B", 2}, {"a", 2}}
		if got.Total != 7 || !slices.Equal(got.Top, want) || got.LastType != "push" || got.LastAt == nil || !got.LastAt.Equal(base.Add(2*time.Second)) {
			t.Fatalf("SourceSummary = %+v", got)
		}
		if got, err := r.SourceSummary(ctx, "github", 1); err != nil || got.Total != 7 || !slices.Equal(got.Top, want[:1]) {
			t.Errorf("top 1 = %+v, %v", got, err)
		}
		if got, err := r.SourceSummary(ctx, "github", 0); err != nil || got.Total != 7 || len(got.Top) != 0 {
			t.Errorf("top 0 = %+v, %v", got, err)
		}
		for _, source := range []string{"none", "", "github\x00"} {
			if got, err := r.SourceSummary(ctx, source, 8); err != nil || got.Total != 0 || got.LastAt != nil {
				t.Errorf("source %q = %+v, %v", source, got, err)
			}
		}
	})
	t.Run("of equal newest times the lowest id gives the last type", func(t *testing.T) {
		for _, e := range []Event{
			make1("tie-b", "ties", "second", "", DecisionSent, std, "", base),
			make1("tie-B", "ties", "first", "", DecisionSent, std, "", base),
		} {
			if err := r.Save(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := r.SourceSummary(ctx, "ties", 8); err != nil || got.LastType != "first" {
			t.Fatalf("SourceSummary = %+v, %v", got, err)
		}
	})
	t.Run("a cancelled context fails", func(t *testing.T) {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err1 := r.RecentTraceIDs(cancelled, 1)
		_, err2 := r.TraceSteps(cancelled, []string{"t-a"})
		_, err3 := r.Held(cancelled, time.Time{}, base, 1)
		_, err4 := r.SourceSummary(cancelled, "github", 1)
		for i, err := range []error{err1, err2, err3, err4} {
			if !errors.Is(err, context.Canceled) {
				t.Errorf("method %d = %v", i, err)
			}
		}
	})
}

func TestInMemoryReportContract(t *testing.T) {
	reportContract(t, NewInMemoryRepository())
}
