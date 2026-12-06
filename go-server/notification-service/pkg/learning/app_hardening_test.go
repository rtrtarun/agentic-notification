package learning

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

func TestSuggestionsPerTenantAreCapped(t *testing.T) {
	r := newAppRig(defaultRules()...)
	ctx := context.Background()
	submit := func(tenantID string, n int) (AppSuggestion, error) {
		in := r.in()
		in.TenantID, in.EventType = tenantID, fmt.Sprintf("task.kind%d", n)
		return r.svc.Submit(ctx, in)
	}
	var first AppSuggestion
	for i := 0; i < MaxOpenSuggestionsPerTenant; i++ {
		s, err := submit("acme", i)
		if err != nil {
			t.Fatalf("submit %d: %v", i, err)
		}
		if i == 0 {
			first = s
		}
	}
	_, err := submit("acme", MaxOpenSuggestionsPerTenant)
	if !errors.Is(err, ErrSuggestionConflict) || !strings.Contains(err.Error(), fmt.Sprint(MaxOpenSuggestionsPerTenant)) {
		t.Fatalf("over the cap = %v, want a conflict naming the limit", err)
	}
	// An identical repeat is idempotent and does not count twice.
	again, err := submit("acme", 0)
	if err != nil || again.ID != first.ID {
		t.Fatalf("identical repeat at the cap = %+v %v", again, err)
	}
	if list, _ := r.svc.List(ctx, "acme", ""); len(list) != MaxOpenSuggestionsPerTenant {
		t.Fatalf("rows = %d, want %d", len(list), MaxOpenSuggestionsPerTenant)
	}
	// Another tenant is unaffected.
	if _, err := submit("globex", 0); err != nil {
		t.Fatalf("another tenant: %v", err)
	}
	// Rejecting frees a slot; re-proposing the rejected one then takes it back and the cap holds again.
	r.decide(t, "acme", first.ID, DecisionReject)
	if _, err := submit("acme", MaxOpenSuggestionsPerTenant); err != nil {
		t.Fatalf("after a rejection: %v", err)
	}
	other := r.in()
	other.EventType = "task.kind0"
	other.Delta = -7
	if _, err := r.svc.Submit(ctx, other); !errors.Is(err, ErrSuggestionConflict) {
		t.Fatalf("re-proposing a rejected one over the cap = %v, want a conflict", err)
	}
}

func TestSuggestionsPerTenantAreCappedAtTheListBound(t *testing.T) {
	r := newAppRig(defaultRules()...)
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < MaxSuggestionsPerTenant; i++ {
		et := fmt.Sprintf("old.kind%d", i)
		a := Adjustment{ID: TenantAdjustmentID("acme", "taskify", et), TenantID: "acme", Source: "taskify", EventType: et, Delta: 5, Status: AdjustmentRejected, CreatedAt: base, UpdatedAt: base}
		if err := r.adj.SaveTenant(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	_, err := r.svc.Submit(ctx, r.in())
	if !errors.Is(err, ErrSuggestionConflict) || !strings.Contains(err.Error(), fmt.Sprint(MaxSuggestionsPerTenant)) {
		t.Fatalf("a new pattern over the total cap = %v", err)
	}
	// Re-proposing one of the rejected ones adds no row, so it is allowed.
	in := r.in()
	in.EventType = "old.kind0"
	if _, err := r.svc.Submit(ctx, in); err != nil {
		t.Fatalf("re-proposing a stored pattern: %v", err)
	}
}

// failingActiveApp is a repository whose cross-tenant read fails.
type failingActiveApp struct{ TenantAdjustmentRepository }

func (failingActiveApp) ListActiveApp(context.Context) ([]Adjustment, error) {
	return nil, errors.New("app store down")
}

func TestAppAdjustmentReadFailureDoesNotDropWorkspaceAdjustments(t *testing.T) {
	r := newAppRig(defaultRules()...)
	var logs bytes.Buffer
	r.tuner.WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	ctx := context.Background()
	if err := r.tuner.RefreshSnapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if c := r.score(t, "", "task.assigned"); c.Score != 50 {
		t.Fatalf("before: %+v", c)
	}
	console := Adjustment{ID: AdjustmentID("taskify", "task.assigned", ""), Source: "taskify", EventType: "task.assigned", Delta: -20, Status: AdjustmentActive, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err := r.adj.Save(ctx, console); err != nil {
		t.Fatal(err)
	}
	r.tuner.WithApp(failingActiveApp{r.adj}, r.tr)
	if err := r.tuner.RefreshSnapshot(ctx); err != nil {
		t.Fatalf("an app read failure must not fail the refresh: %v", err)
	}
	if c := r.score(t, "", "task.assigned"); c.Score != 30 {
		t.Fatalf("the workspace adjustment must still replace the snapshot: %+v", c)
	}
	out := logs.String()
	if !strings.Contains(out, "level=WARN") || strings.Contains(out, "acme") {
		t.Fatalf("want a warning without tenant ids, got %q", out)
	}
}

func TestARefreshLogsHowManyApprovedAdjustmentsItDropped(t *testing.T) {
	r := newAppRig(defaultRules()...)
	var logs bytes.Buffer
	r.tuner.WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	s := r.submit(t, r.in())
	r.decide(t, "acme", s.ID, DecisionApprove)
	if strings.Contains(logs.String(), "dropped") {
		t.Fatalf("nothing was dropped yet: %q", logs.String())
	}
	r.tr.byTenant["acme"] = []policy.TenantRule{{ID: "t", TenantID: "acme", Name: "all", AttentionClass: event.AttentionCritical, MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.assigned"}}}}}
	if err := r.tuner.RefreshSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	out := logs.String()
	if !strings.Contains(out, "dropped=1") || strings.Contains(out, "acme") || strings.Contains(out, s.ID) {
		t.Fatalf("want one count-only warning, got %q", out)
	}
}

func TestADecisionFromAStaleReadIsRefused(t *testing.T) {
	r := newAppRig(defaultRules()...)
	ctx := context.Background()
	s := r.submit(t, r.in())
	// The row changes between the service's read and its write, as on another replica.
	stale := r.svc
	stale.repo = staleRead{TenantAdjustmentRepository: r.adj, onSave: func() {
		a, _ := r.adj.GetTenant(ctx, "acme", s.ID)
		a.Status = AdjustmentRejected
		_ = r.adj.SaveTenant(ctx, a)
	}}
	if _, err := stale.Decide(ctx, "acme", s.ID, DecisionApprove, "Asha"); !errors.Is(err, ErrWrongState) {
		t.Fatalf("approve over a concurrent reject = %v, want ErrWrongState", err)
	}
	if got, _ := r.adj.GetTenant(ctx, "acme", s.ID); got.Status != AdjustmentRejected || got.Version != 0 {
		t.Fatalf("the losing write changed the row: %+v", got)
	}
}

// staleRead runs a hook just before the first conditional save.
type staleRead struct {
	TenantAdjustmentRepository
	onSave func()
}

func (s staleRead) SaveTenantIf(ctx context.Context, a Adjustment, prev string) error {
	s.onSave()
	return s.TenantAdjustmentRepository.SaveTenantIf(ctx, a, prev)
}
