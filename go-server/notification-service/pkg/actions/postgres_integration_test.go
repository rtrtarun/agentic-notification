//go:build integration

package actions

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

func postgresEnv(t *testing.T, conn *sql.DB) contractEnv {
	t.Helper()
	ctx := context.Background()
	fb := feedback.NewPostgresStore(conn)
	return contractEnv{
		store: NewPostgresStore(conn),
		// A row that already owns the job's primary key makes the enqueue's INSERT fail.
		breakEnqueue: func(j delivery.Job) {
			if _, err := conn.ExecContext(ctx, `INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at, tenant_id)
				VALUES ($1, 'conflict-owner', 'callback', 'x', 'dead', NOW(), 'acme')`, j.ID); err != nil {
				t.Fatal(err)
			}
		},
		heal: func() {
			if _, err := conn.ExecContext(ctx, `DELETE FROM delivery_jobs WHERE event_id = 'conflict-owner'`); err != nil {
				t.Fatal(err)
			}
		},
		jobs: func(id string) int {
			var n int
			if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM delivery_jobs WHERE event_id = $1`, id).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		},
		signals: func(tenantID string) []feedback.EventFeedback {
			rows, err := fb.ListTenant(ctx, tenantID, feedback.Filter{})
			if err != nil {
				t.Fatal(err)
			}
			return rows
		},
	}
}

// TestPostgresStoreContract runs the contract against a real database. It owns a database
// because the contract counts every row of delivery_jobs and feedback it wrote, and other
// packages' tests clear those tables.
func TestPostgresStoreContract(t *testing.T) {
	storeContract(t, postgresEnv(t, dbtest.OpenIsolated(t)))
}

// TestPostgresRedeemWritesTheMarkTheJobAndTheSignalTogether reads the three rows back: the token
// is stored as its hash with its tenant, the job is a tenant callback job the console never
// sees, and the signal is a tenant row.
func TestPostgresRedeemWritesTheMarkTheJobAndTheSignalTogether(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	s := NewPostgresStore(conn)
	use := Use{TokenHash: "hash-rows", TenantID: "acme"}
	if ok, err := s.Redeem(ctx, use, contractJob("cb-rows"), contractSignal("fa-rows")); err != nil || !ok {
		t.Fatalf("Redeem = %v, %v", ok, err)
	}
	var tenantID string
	if err := conn.QueryRowContext(ctx, `SELECT tenant_id FROM action_tokens_used WHERE token_hash = 'hash-rows'`).Scan(&tenantID); err != nil || tenantID != "acme" {
		t.Fatalf("mark row = %q, %v", tenantID, err)
	}
	queue := delivery.NewPostgresStore(conn)
	if claimed, _ := queue.Claim(ctx, contractNow.Add(time.Hour), time.Minute, 10); len(claimed) != 0 {
		t.Fatalf("the console claim returned a callback job: %+v", claimed)
	}
	jobs, err := queue.ClaimTenant(ctx, contractNow.Add(time.Hour), time.Minute, 10)
	if err != nil || len(jobs) != 1 || jobs[0].EventID != "cb-rows" || jobs[0].Channel != delivery.ChannelCallback {
		t.Fatalf("tenant claim = %+v, %v", jobs, err)
	}
	if console, _ := feedback.NewPostgresStore(conn).List(ctx, feedback.Filter{}); len(console) != 0 {
		t.Fatalf("the console feedback list shows a tenant signal: %+v", console)
	}
}

// TestPostgresRedeemRollsBackWhenEnqueueFails makes the callback enqueue inside the redeem
// transaction fail (a row already owns the job's primary key) and checks that neither the used
// mark nor the signal survives, and that the same token redeems once the conflict is gone.
func TestPostgresRedeemRollsBackWhenEnqueueFails(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	env := postgresEnv(t, conn)
	s := env.store
	use := Use{TokenHash: "hash-enqueue-fails", TenantID: "acme"}
	job := contractJob("cb-enqueue-fails")
	env.breakEnqueue(job)

	if ok, err := s.Redeem(ctx, use, job, contractSignal("fa-enqueue-fails")); err == nil || ok {
		t.Fatalf("Redeem with a failing enqueue = %v, %v, want an error", ok, err)
	}
	var marks, signals int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM action_tokens_used WHERE token_hash = $1`, use.TokenHash).Scan(&marks); err != nil || marks != 0 {
		t.Fatalf("action_tokens_used rows = %d, %v, want 0", marks, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM feedback WHERE id = 'fa-enqueue-fails'`).Scan(&signals); err != nil || signals != 0 {
		t.Fatalf("feedback rows = %d, %v, want 0", signals, err)
	}
	if env.jobs("cb-enqueue-fails") != 0 {
		t.Fatal("a callback job survived the rollback")
	}

	env.heal()
	if ok, err := s.Redeem(ctx, use, job, contractSignal("fa-enqueue-fails")); err != nil || !ok {
		t.Fatalf("Redeem after the conflict was removed = %v, %v, want true", ok, err)
	}
	if used, err := s.Used(ctx, "acme", use.TokenHash); err != nil || !used {
		t.Fatalf("Used after the retry = %v, %v", used, err)
	}
}
