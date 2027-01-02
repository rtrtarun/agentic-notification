//go:build integration && audit

package db_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/inbox"
	"github.com/agentpulse/notification-service/pkg/insights"
	"github.com/agentpulse/notification-service/pkg/learning"
	"github.com/agentpulse/notification-service/pkg/overrides"
	"github.com/agentpulse/notification-service/pkg/rules"
)

const auditSeedFile = "testdata/audit_seed.sql"

// explainer is the database handle that the audit gives to a repository. For each statement it
// logs the plan of exactly the SQL and arguments the repository sends, then runs the statement.
// Everything runs in one transaction that the caller rolls back.
type explainer struct {
	t  *testing.T
	tx *sql.Tx
}

func (e explainer) explain(ctx context.Context, query string, args []any) {
	e.t.Helper()
	var plan []string
	// Twice: the first run warms the cache, the second one is reported.
	for range [2]struct{}{} {
		if _, err := e.tx.ExecContext(ctx, `SAVEPOINT audit`); err != nil {
			e.t.Fatalf("savepoint: %v", err)
		}
		rows, err := e.tx.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+query, args...)
		if err != nil {
			e.t.Fatalf("explain %s: %v", query, err)
		}
		plan = plan[:0]
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				e.t.Fatalf("read plan: %v", err)
			}
			plan = append(plan, line)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			e.t.Fatalf("read plan: %v", err)
		}
		if _, err := e.tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT audit`); err != nil {
			e.t.Fatalf("roll back savepoint: %v", err)
		}
	}
	e.t.Logf("%s\n%s", strings.Join(strings.Fields(query), " "), strings.Join(plan, "\n"))
}

// QueryContext logs the plan of query, then runs it.
func (e explainer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	e.explain(ctx, query, args)
	return e.tx.QueryContext(ctx, query, args...)
}

// QueryRowContext logs the plan of query, then runs it.
func (e explainer) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	e.explain(ctx, query, args)
	return e.tx.QueryRowContext(ctx, query, args...)
}

// ExecContext logs the plan of query, then runs it.
func (e explainer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	e.explain(ctx, query, args)
	return e.tx.ExecContext(ctx, query, args...)
}

// BeginTx satisfies rules.DB. No audited method starts a transaction.
func (e explainer) BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error) {
	return nil, errors.New("the audit does not nest transactions")
}

// TestAuditQueryPlans seeds a database of its own and logs the plan of the read, claim and purge
// statements of the repositories. It asserts nothing about the plans: milestone-46.md records the
// conclusions. Run it by hand:
//
//	go test -tags "integration audit" ./pkg/db -run TestAuditQueryPlans -v
func TestAuditQueryPlans(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	seed, err := os.ReadFile(auditSeedFile)
	if err != nil {
		t.Fatalf("read the seed: %v", err)
	}
	if _, err := conn.ExecContext(ctx, string(seed)); err != nil {
		t.Fatalf("seed: %v", err)
	}

	now := time.Now()
	month := now.Add(-30 * 24 * time.Hour)
	cases := []struct {
		name string
		run  func(e explainer) error
	}{
		{"event.Page", func(e explainer) error {
			_, _, err := event.NewPostgresRepository(e).Page(ctx, event.PageQuery{Limit: event.DefaultListLimit})
			return err
		}},
		{"event.ListDelayed", func(e explainer) error { _, err := event.NewPostgresRepository(e).ListDelayed(ctx, 50); return err }},
		{"event.ClaimPending", func(e explainer) error {
			_, err := event.NewPostgresRepository(e).ClaimPending(ctx, now, time.Minute, 50)
			return err
		}},
		{"event.ListFeed", func(e explainer) error {
			_, err := event.NewPostgresRepository(e).ListFeed(ctx, "acme", "u8", nil, 21)
			return err
		}},
		{"event.GetForRecipient", func(e explainer) error {
			_, _, err := event.NewPostgresRepository(e).GetForRecipient(ctx, "acme", "u8", "e8")
			return err
		}},
		{"event.LatestForTask", func(e explainer) error {
			_, _, err := event.NewPostgresRepository(e).LatestForTask(ctx, "acme", "u8", "t8")
			return err
		}},
		{"event.Exists", func(e explainer) error { _, err := event.NewPostgresRepository(e).Exists(ctx, "e8"); return err }},
		{"event.DeleteOlderThan (one hour of expired events)", func(e explainer) error {
			_, err := event.NewPostgresRepository(e).DeleteOlderThan(ctx, month.Add(time.Hour))
			return err
		}},
		{"inbox.Page", func(e explainer) error {
			_, err := inbox.NewPostgresStore(e).Page(ctx, inbox.Query{})
			return err
		}},
		{"inbox.Counts", func(e explainer) error { _, err := inbox.NewPostgresStore(e).Counts(ctx, now); return err }},
		{"inbox.Get", func(e explainer) error { _, err := inbox.NewPostgresStore(e).Get(ctx, "e3"); return err }},
		{"inbox.MarkAllRead", func(e explainer) error { _, err := inbox.NewPostgresStore(e).MarkAllRead(ctx, now); return err }},
		{"inbox.All", func(e explainer) error { _, err := inbox.NewPostgresRepository(e).All(ctx); return err }},
		{"inbox.Trail", func(e explainer) error { _, err := inbox.NewPostgresRepository(e).Trail(ctx, "e3"); return err }},
		{"inbox.RecentTrail", func(e explainer) error { _, err := inbox.NewPostgresRepository(e).RecentTrail(ctx, 50); return err }},
		{"delivery.Claim", func(e explainer) error {
			_, err := delivery.NewPostgresStore(e).Claim(ctx, now, time.Minute, 20)
			return err
		}},
		{"delivery.ClaimTenant", func(e explainer) error {
			_, err := delivery.NewPostgresStore(e).ClaimTenant(ctx, now, time.Minute, 20)
			return err
		}},
		{"delivery.List", func(e explainer) error { _, err := delivery.NewPostgresStore(e).List(ctx, 100); return err }},
		{"delivery.Counts", func(e explainer) error { _, err := delivery.NewPostgresStore(e).Counts(ctx); return err }},
		{"delivery.Depth", func(e explainer) error { _, err := delivery.NewPostgresStore(e).Depth(ctx); return err }},
		{"delivery.CountSent", func(e explainer) error {
			_, err := delivery.NewPostgresStore(e).CountSent(ctx, "sms", now.Truncate(24*time.Hour))
			return err
		}},
		{"feedback.List (learning read)", func(e explainer) error {
			_, err := feedback.NewPostgresStore(e).List(ctx, feedback.Filter{Since: month, Limit: 5000})
			return err
		}},
		{"feedback.List (one event)", func(e explainer) error {
			_, err := feedback.NewPostgresStore(e).List(ctx, feedback.Filter{EventID: "e11", UserID: "u11", Limit: 50})
			return err
		}},
		{"feedback.ListTenant", func(e explainer) error {
			_, err := feedback.NewPostgresStore(e).ListTenant(ctx, "acme", feedback.Filter{Since: month})
			return err
		}},
		{"feedback.CountTenantSignals", func(e explainer) error {
			_, err := feedback.NewPostgresStore(e).CountTenantSignals(ctx, "acme", month)
			return err
		}},
		{"insights.FeedbackGroups", func(e explainer) error {
			_, err := insights.NewPostgresTenantFeedbackStore(e).FeedbackGroups(ctx, "acme", month, 1001)
			return err
		}},
		{"attention.List", func(e explainer) error { _, err := attention.NewPostgresDigestStore(e).List(ctx, 100); return err }},
		{"attention.ListFor", func(e explainer) error {
			_, err := attention.NewPostgresDigestStore(e).ListFor(ctx, "u2", 1)
			return err
		}},
		{"learning.List", func(e explainer) error { _, err := learning.NewPostgresRepository(e).List(ctx, ""); return err }},
		{"learning.Adjustments.List", func(e explainer) error { _, err := learning.NewPostgresAdjustments(e).List(ctx, ""); return err }},
		{"learning.Adjustments.MaxVersion", func(e explainer) error { _, err := learning.NewPostgresAdjustments(e).MaxVersion(ctx); return err }},
		{"learning.Adjustments.ListActiveApp", func(e explainer) error { _, err := learning.NewPostgresAdjustments(e).ListActiveApp(ctx); return err }},
		{"learning.Runs.List", func(e explainer) error { _, err := learning.NewPostgresRuns(e).List(ctx, 20); return err }},
		{"auth.ListUsers", func(e explainer) error { _, err := auth.NewPostgresStore(e).ListUsers(ctx); return err }},
		{"auth.CountActiveAdmins", func(e explainer) error { _, err := auth.NewPostgresStore(e).CountActiveAdmins(ctx); return err }},
		{"auth.SessionByHash", func(e explainer) error { _, err := auth.NewPostgresStore(e).SessionByHash(ctx, "h4000"); return err }},
		{"auth.DeleteExpiredSessions", func(e explainer) error { return auth.NewPostgresStore(e).DeleteExpiredSessions(ctx, now) }},
		{"auth.ListAudit", func(e explainer) error { _, err := auth.NewPostgresStore(e).ListAudit(ctx, 100); return err }},
		{"overrides.Load", func(e explainer) error { _, err := overrides.NewPostgresStore(e).Load(ctx); return err }},
		{"rules.List", func(e explainer) error { _, err := rules.NewPostgresStore(e).List(ctx); return err }},
		{"rules.Tenant.List", func(e explainer) error { _, err := rules.NewPostgresTenantStore(e).List(ctx, "acme"); return err }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin: %v", err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := c.run(explainer{t: t, tx: tx}); err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
		})
	}
}
