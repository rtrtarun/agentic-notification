//go:build integration

package learning

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresRepositoryContract runs the same checks as the memory repository against a real database.
func TestPostgresRepositoryContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "learning_suggestions")
	repositoryContract(t, NewPostgresRepository(conn))
}

// TestPostgresAdjustmentsContract runs the adjustment checks against a real database.
func TestPostgresAdjustmentsContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "learning_adjustments")
	adjustmentContract(t, NewPostgresAdjustments(conn))
}

// TestPostgresRunsContract runs the run-log checks, including the one-running-run index, against a real database.
func TestPostgresRunsContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "learning_runs")
	runContract(t, NewPostgresRuns(conn))
}

// TestPostgresTenantAdjustmentsContract runs the app-row checks against a database of its own:
// ListActiveApp reads every tenant, so it must not see rows other packages' tests leave behind.
func TestPostgresTenantAdjustmentsContract(t *testing.T) {
	tenantAdjustmentContract(t, NewPostgresAdjustments(dbtest.OpenIsolated(t)))
}

// TestPostgresConcurrentDecisionsOnOneSuggestionHaveOneWinner has an approve and a retire race from
// the same stale read of a pending suggestion: the conditional update lets exactly one through and
// the version moves once.
func TestPostgresConcurrentDecisionsOnOneSuggestionHaveOneWinner(t *testing.T) {
	ctx := context.Background()
	repo := NewPostgresAdjustments(dbtest.OpenIsolated(t))
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for round := 0; round < 20; round++ {
		eventType := fmt.Sprintf("task.race%d", round)
		id := TenantAdjustmentID("acme", "taskify", eventType)
		pending := Adjustment{ID: id, TenantID: "acme", Source: "taskify", EventType: eventType, Delta: -5, Status: AdjustmentProposed, CreatedAt: base, UpdatedAt: base}
		if err := repo.SaveTenantIf(ctx, pending, ""); err != nil {
			t.Fatal(err)
		}
		before, err := repo.MaxVersionTenant(ctx, "acme")
		if err != nil {
			t.Fatal(err)
		}
		approve, retire := pending, pending
		approve.Status, approve.Version, approve.ResolvedBy = AdjustmentActive, before+1, "approver"
		retire.Status, retire.Version, retire.ResolvedBy = AdjustmentRetired, before+1, "retirer"

		errs := make(chan error, 2)
		start := make(chan struct{})
		for _, a := range []Adjustment{approve, retire} {
			go func(a Adjustment) {
				<-start
				errs <- repo.SaveTenantIf(ctx, a, AdjustmentProposed)
			}(a)
		}
		close(start)
		var won, lost int
		for i := 0; i < 2; i++ {
			switch err := <-errs; {
			case err == nil:
				won++
			case errors.Is(err, ErrWrongState):
				lost++
			default:
				t.Fatalf("unexpected error: %v", err)
			}
		}
		if won != 1 || lost != 1 {
			t.Fatalf("round %d: won=%d lost=%d, want exactly one winner", round, won, lost)
		}
		got, err := repo.GetTenant(ctx, "acme", id)
		if err != nil || got.Version != before+1 || (got.ResolvedBy != "approver" && got.ResolvedBy != "retirer") {
			t.Fatalf("round %d: row = %+v %v", round, got, err)
		}
		if v, _ := repo.MaxVersionTenant(ctx, "acme"); v != before+1 {
			t.Fatalf("round %d: version = %d, want %d (bumped once)", round, v, before+1)
		}
	}
}

// The contracts of the JSONB stores also run with binary_parameters=yes.
func TestPostgresRepositoryBinaryParameters(t *testing.T) {
	repositoryContract(t, NewPostgresRepository(dbtest.OpenBinary(t)))
}

func TestPostgresAdjustmentsBinaryParameters(t *testing.T) {
	adjustmentContract(t, NewPostgresAdjustments(dbtest.OpenBinary(t)))
}

func TestPostgresTenantAdjustmentsBinaryParameters(t *testing.T) {
	tenantAdjustmentContract(t, NewPostgresAdjustments(dbtest.OpenBinary(t)))
}
