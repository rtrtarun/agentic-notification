//go:build integration

package db_test

import (
	"context"
	"database/sql"
	"errors"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/inbox"
	"github.com/agentpulse/notification-service/pkg/learning"
	"github.com/agentpulse/notification-service/pkg/overrides"
)

// seed puts one row of the console workspace and one of an app tenant in every table that
// carries tenant_id, with plain SQL, as no code writes tenant rows through these stores.
// Rows of the console workspace do not name the column, as the Java service's inserts do not.
func seed(t *testing.T, conn *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO events (id, source, event_type, attention_class, decision_status, attention_state)
		 VALUES ('mine-pending','github','push','standard','queued','pending'), ('mine-delayed','github','push','standard','delayed','done')`,
		`INSERT INTO events (id, source, event_type, attention_class, decision_status, attention_state, tenant_id)
		 VALUES ('theirs-pending','taskify','task.created','standard','queued','pending','acme'), ('theirs-delayed','taskify','task.created','standard','delayed','done','acme')`,

		`INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at)
		 VALUES ('mine-due','mine-pending','slack','t','pending',NOW() - interval '1 minute'), ('mine-dead','mine-delayed','slack','t','dead',NOW())`,
		`INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at, tenant_id)
		 VALUES ('theirs-due','theirs-pending','email','t','pending',NOW() - interval '1 hour','acme'), ('theirs-dead','theirs-delayed','email','t','dead',NOW(),'acme')`,
		`INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at, lease_until, tenant_id)
		 VALUES ('theirs-lease','theirs-pending','slack','t','sending',NOW(),NOW() - interval '1 hour','acme')`,

		`INSERT INTO notification_state (event_id) VALUES ('mine-pending'), ('theirs-pending')`,
		`INSERT INTO event_trail (event_id, step, at) VALUES ('mine-pending','read',NOW() - interval '1 hour'), ('theirs-pending','read',NOW())`,

		`INSERT INTO digests (id, window_end, body) VALUES ('mine-digest',NOW(),'{"id":"mine-digest"}'), ('mine-personal',NOW(),'{"id":"mine-personal","userId":"u1"}')`,
		`INSERT INTO digests (id, window_end, body, tenant_id) VALUES
		 ('theirs-digest',NOW(),'{"id":"theirs-digest"}','acme'), ('theirs-personal',NOW(),'{"id":"theirs-personal","userId":"u1"}','acme')`,

		`INSERT INTO feedback (id, event_id, user_id, action) VALUES ('mine-fb','shared-event','u1','dismissed')`,
		`INSERT INTO feedback (id, event_id, user_id, action, tenant_id) VALUES ('theirs-fb','shared-event','u1','dismissed','acme')`,

		`INSERT INTO overrides (id, scope_key, source, mode) VALUES ('mine-ov','mine-scope','github','never')`,
		`INSERT INTO overrides (id, scope_key, source, mode, tenant_id) VALUES ('theirs-ov','t:acme|scope','taskify','never','acme')`,

		`INSERT INTO learning_suggestions (id, status, body) VALUES ('mine-sg','pending','{"id":"mine-sg","status":"pending"}')`,
		`INSERT INTO learning_suggestions (id, status, body, tenant_id) VALUES ('theirs-sg','pending','{"id":"theirs-sg","status":"pending"}','acme')`,

		`INSERT INTO learning_adjustments (id, scope_key, source, event_type, delta, status, version) VALUES ('mine-adj','mine-scope','github','push',-5,'active',2)`,
		`INSERT INTO learning_adjustments (id, scope_key, source, event_type, delta, status, version, tenant_id, origin)
		 VALUES ('theirs-adj','t:acme|scope','taskify','task.created',-5,'active',99,'acme','app')`,
	} {
		if _, err := conn.ExecContext(context.Background(), stmt); err != nil {
			t.Fatalf("seed: %v\n%s", err, stmt)
		}
	}
}

// only fails unless the ids read are exactly the console workspace's rows.
func only(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	seen := map[string]bool{}
	for _, id := range got {
		seen[id] = true
	}
	ok := len(got) == len(want)
	for _, id := range want {
		ok = ok && seen[id]
	}
	if !ok {
		t.Errorf("%s = %v, want exactly %v", what, got, want)
	}
}

func ids[T any](list []T, id func(T) string) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, id(item))
	}
	return out
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// count is how many rows still match, to show a refused write changed nothing.
func count(t *testing.T, conn *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := conn.QueryRowContext(context.Background(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The console workspace's stores never show, claim or change an app tenant's rows.
func TestConsoleStoresNeverSeeTenantRows(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	seed(t, conn)
	ctx := context.Background()
	now := time.Now()

	t.Run("events", func(t *testing.T) {
		repo := event.NewPostgresRepository(conn)
		id := func(e event.Event) string { return e.ID }
		only(t, "List", ids(must[[]event.Event](t)(eventtest.All(ctx, repo)), id), "mine-pending", "mine-delayed")
		only(t, "ListDelayed", ids(must[[]event.Event](t)(repo.ListDelayed(ctx, 10)), id), "mine-delayed")
		only(t, "ClaimPending", ids(must[[]event.Event](t)(repo.ClaimPending(ctx, now, time.Minute, 10)), id), "mine-pending")
		if _, err := repo.Get(ctx, "theirs-pending"); !errors.Is(err, event.ErrNotFound) {
			t.Errorf("Get of a tenant event = %v, want ErrNotFound", err)
		}
		only(t, "GetMany", ids(must[[]event.Event](t)(repo.GetMany(ctx, []string{"mine-pending", "theirs-pending", "theirs-delayed"})), id), "mine-pending")
		// One run id shared by both workspaces shows only the console's event of it.
		if _, err := conn.ExecContext(ctx, `UPDATE events SET trace_id = 'shared-run' WHERE id IN ('mine-pending', 'theirs-pending')`); err != nil {
			t.Fatal(err)
		}
		for trace, want := range map[string][]string{"": {"mine-pending", "mine-delayed"}, "shared-run": {"mine-pending"}} {
			page, _, err := repo.Page(ctx, event.PageQuery{TraceID: trace, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			only(t, "Page "+trace, ids(page, id), want...)
		}
		if n := count(t, conn, `SELECT count(*) FROM events WHERE tenant_id = 'acme' AND attention_state = 'pending' AND attention_attempts = 0`); n != 1 {
			t.Errorf("the worker touched a tenant event: %d untouched", n)
		}
		// Traces, digests and integrations (milestone 43c) read the console's events only.
		only(t, "RecentTraceIDs", must[[]string](t)(repo.RecentTraceIDs(ctx, 10)), "shared-run")
		only(t, "TraceSteps", ids(must[[]event.Event](t)(repo.TraceSteps(ctx, []string{"shared-run"})), id), "mine-pending")
		only(t, "Held", ids(must[[]event.Event](t)(repo.Held(ctx, event.HeldCursor{}, now.Add(time.Hour), 10)), id), "mine-delayed")
		if got := must[event.SourceSummary](t)(repo.SourceSummary(ctx, "taskify", 8)); got.Total != 0 || got.LastAt != nil {
			t.Errorf("SourceSummary of a tenant's source = %+v", got)
		}
		if got := must[event.SourceSummary](t)(repo.SourceSummary(ctx, "github", 8)); got.Total != 2 {
			t.Errorf("SourceSummary = %+v", got)
		}
		// Ids are unique across tenants, so the duplicate check is deliberately global.
		if found := must[bool](t)(repo.Exists(ctx, "theirs-pending")); !found {
			t.Error("Exists must see every tenant's ids")
		}
	})

	t.Run("delivery", func(t *testing.T) {
		store := delivery.NewPostgresStore(conn)
		id := func(j delivery.Job) string { return j.ID }
		only(t, "List", ids(must[[]delivery.Job](t)(store.List(ctx, 10)), id), "mine-due", "mine-dead")
		counts := must[map[delivery.Status]int](t)(store.Counts(ctx))
		if counts[delivery.StatusPending] != 1 || counts[delivery.StatusDead] != 1 || counts[delivery.StatusSending] != 0 {
			t.Errorf("Counts = %v", counts)
		}
		if err := store.Requeue(ctx, "theirs-dead", now); !errors.Is(err, delivery.ErrNotFound) {
			t.Errorf("Requeue of a tenant job = %v, want ErrNotFound", err)
		}
		if err := store.Requeue(ctx, "theirs-due", now); !errors.Is(err, delivery.ErrNotFound) {
			t.Errorf("Requeue of a pending tenant job = %v, want ErrNotFound", err)
		}
		// A due job and an expired lease of a tenant are both left alone.
		only(t, "Claim", ids(must[[]delivery.Job](t)(store.Claim(ctx, now, time.Minute, 10)), id), "mine-due")
		if n := count(t, conn, `SELECT count(*) FROM delivery_jobs WHERE tenant_id = 'acme' AND attempts = 0`); n != 3 {
			t.Errorf("tenant jobs were changed: %d untouched, want 3", n)
		}

		// ClaimTenant is the one way to lease them: a due job and an expired lease of the tenant,
		// never the workspace's own (already leased above, and filtered by tenant besides).
		only(t, "ClaimTenant", ids(must[[]delivery.Job](t)(store.ClaimTenant(ctx, now, time.Minute, 10)), id), "theirs-due", "theirs-lease")
		if n := count(t, conn, `SELECT count(*) FROM delivery_jobs WHERE tenant_id = 'default' AND attempts = 1`); n != 1 {
			t.Errorf("ClaimTenant touched a workspace job: %d leased, want only mine-due", n)
		}
		if n := count(t, conn, `SELECT count(*) FROM delivery_jobs WHERE id = 'theirs-dead' AND status = 'dead' AND attempts = 0`); n != 1 {
			t.Error("ClaimTenant must leave a dead tenant job alone")
		}
		if got := must[[]delivery.Job](t)(store.ClaimTenant(ctx, now, time.Minute, 10)); len(got) != 0 {
			t.Errorf("a leased tenant job was claimed twice: %v", ids(got, id))
		}
	})

	t.Run("inbox", func(t *testing.T) {
		repo := inbox.NewPostgresRepository(conn)
		states := must[map[string]inbox.State](t)(repo.All(ctx))
		if _, ok := states["mine-pending"]; !ok || len(states) != 1 {
			t.Errorf("All = %v", states)
		}
		if s := must[inbox.State](t)(repo.Get(ctx, "theirs-pending")); !s.UpdatedAt.IsZero() {
			t.Errorf("Get read a tenant's state: %+v", s)
		}
		if trail := must[[]inbox.TrailEntry](t)(repo.Trail(ctx, "theirs-pending")); len(trail) != 0 {
			t.Errorf("Trail = %v", trail)
		}
		if trail := must[[]inbox.TrailEntry](t)(repo.Trail(ctx, "mine-pending")); len(trail) != 1 {
			t.Errorf("own Trail = %v", trail)
		}
		// The tenant's row is newer, so a limit of one must still return the workspace's.
		only(t, "RecentTrail", ids(must[[]inbox.TrailRow](t)(repo.RecentTrail(ctx, 1)), func(r inbox.TrailRow) string { return r.EventID }), "mine-pending")
	})

	t.Run("inbox queries", func(t *testing.T) {
		store := inbox.NewPostgresStore(conn)
		id := func(i inbox.Item) string { return i.ID }
		page := must[inbox.Page](t)(store.Page(ctx, inbox.Query{}))
		only(t, "Page", ids(page.Items, id), "mine-pending", "mine-delayed")
		if page.Total != 2 {
			t.Errorf("Total = %d, want 2", page.Total)
		}
		if c := must[inbox.Counts](t)(store.Counts(ctx, now)); c.All != 2 {
			t.Errorf("Counts = %+v", c)
		}
		if _, err := store.Find(ctx, "theirs-pending"); !errors.Is(err, inbox.ErrNotFound) {
			t.Errorf("Find = %v, want ErrNotFound", err)
		}
		if _, err := store.Get(ctx, "theirs-pending"); !errors.Is(err, inbox.ErrNotFound) {
			t.Errorf("Get = %v, want ErrNotFound", err)
		}
		detail := must[inbox.Detail](t)(store.Get(ctx, "mine-pending"))
		only(t, "related", ids(detail.Related, id))

		// A console action on a tenant's event id answers not found and writes nothing.
		service := inbox.NewService(nil, inbox.NewPostgresRepository(conn), store)
		before := count(t, conn, `SELECT COUNT(*) FROM notification_state WHERE event_id LIKE 'theirs-%'`)
		if err := service.Apply(ctx, "theirs-delayed", inbox.Action{Type: inbox.ActionRead}); !errors.Is(err, inbox.ErrNotFound) {
			t.Errorf("Apply = %v, want ErrNotFound", err)
		}
		if res := must[[]inbox.BulkResult](t)(service.Bulk(ctx, []string{"theirs-delayed"}, inbox.Action{Type: inbox.ActionArchive})); res[0].OK {
			t.Errorf("Bulk = %+v", res)
		}
		if n := must[int](t)(store.MarkAllRead(ctx, now)); n != 2 {
			t.Errorf("MarkAllRead = %d, want 2", n)
		}
		if after := count(t, conn, `SELECT COUNT(*) FROM notification_state WHERE event_id LIKE 'theirs-%'`); after != before {
			t.Errorf("tenant state rows = %d, want %d", after, before)
		}
		if n := count(t, conn, `SELECT COUNT(*) FROM notification_state WHERE event_id LIKE 'theirs-%' AND read_at IS NOT NULL`); n != 0 {
			t.Errorf("%d tenant rows were marked read", n)
		}
	})

	t.Run("digests", func(t *testing.T) {
		store := attention.NewPostgresDigestStore(conn)
		id := func(d attention.Digest) string { return d.ID }
		only(t, "List", ids(must[[]attention.Digest](t)(store.List(ctx, 10)), id), "mine-digest")
		only(t, "ListFor", ids(must[[]attention.Digest](t)(store.ListFor(ctx, "u1", 10)), id), "mine-personal")
		if _, err := store.Get(ctx, "theirs-digest"); !errors.Is(err, attention.ErrDigestNotFound) {
			t.Errorf("Get = %v, want ErrDigestNotFound", err)
		}
	})

	t.Run("feedback", func(t *testing.T) {
		store := feedback.NewPostgresStore(conn)
		// A row written through the 40b-1 path (POST /v1/feedback) is invisible to the console reads too.
		if _, err := store.AddTenant(ctx, "acme", feedback.EventFeedback{ID: "theirs-fb-v1", EventID: "shared-event", UserID: "u1", Action: feedback.SignalSnoozed, SnoozeDuration: "2h", TaskID: "T-1"}); err != nil {
			t.Fatal(err)
		}
		for name, filter := range map[string]feedback.Filter{"all": {}, "by event and person": {EventID: "shared-event", UserID: "u1"}} {
			only(t, name, ids(must[[]feedback.EventFeedback](t)(store.List(ctx, filter)), func(f feedback.EventFeedback) string { return f.ID }), "mine-fb")
		}
	})

	t.Run("overrides", func(t *testing.T) {
		store := overrides.NewPostgresStore(conn)
		only(t, "Load", ids(must[[]overrides.Override](t)(store.Load(ctx)), func(o overrides.Override) string { return o.ID }), "mine-ov")
		if err := store.Delete(ctx, "theirs-ov"); !errors.Is(err, overrides.ErrNotFound) {
			t.Errorf("Delete = %v, want ErrNotFound", err)
		}
		if n := count(t, conn, `SELECT count(*) FROM overrides WHERE id = 'theirs-ov'`); n != 1 {
			t.Error("the tenant's override was deleted")
		}
	})

	t.Run("learning suggestions", func(t *testing.T) {
		repo := learning.NewPostgresRepository(conn)
		id := func(s learning.Suggestion) string { return s.ID }
		for _, status := range []string{"", learning.StatusPending} {
			only(t, "List "+status, ids(must[[]learning.Suggestion](t)(repo.List(ctx, status)), id), "mine-sg")
		}
		if _, err := repo.Get(ctx, "theirs-sg"); !errors.Is(err, learning.ErrNotFound) {
			t.Errorf("Get = %v, want ErrNotFound", err)
		}
	})

	t.Run("learning adjustments", func(t *testing.T) {
		repo := learning.NewPostgresAdjustments(conn)
		id := func(a learning.Adjustment) string { return a.ID }
		for _, status := range []string{"", learning.AdjustmentActive} {
			only(t, "List "+status, ids(must[[]learning.Adjustment](t)(repo.List(ctx, status)), id), "mine-adj")
		}
		if _, err := repo.Get(ctx, "theirs-adj"); !errors.Is(err, learning.ErrAdjustmentNotFound) {
			t.Errorf("Get = %v, want ErrAdjustmentNotFound", err)
		}
		if v := must[int](t)(repo.MaxVersion(ctx)); v != 2 {
			t.Errorf("MaxVersion = %d, want the workspace's 2", v)
		}

		// An app row written through the store (milestone 40c-2) is as invisible to the console reads,
		// and the tenant reads never return the console's rows.
		appID := learning.TenantAdjustmentID("acme", "github", "push")
		if err := repo.SaveTenant(ctx, learning.Adjustment{ID: appID, TenantID: "acme", Source: "github", EventType: "push", Delta: 7,
			Status: learning.AdjustmentActive, Version: 120, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
			t.Fatalf("SaveTenant: %v", err)
		}
		only(t, "List after an app row", ids(must[[]learning.Adjustment](t)(repo.List(ctx, "")), id), "mine-adj")
		if _, err := repo.Get(ctx, appID); !errors.Is(err, learning.ErrAdjustmentNotFound) {
			t.Errorf("Get(app row) = %v, want ErrAdjustmentNotFound", err)
		}
		if v := must[int](t)(repo.MaxVersion(ctx)); v != 2 {
			t.Errorf("MaxVersion = %d after an app row of version 120, want the workspace's 2", v)
		}
		only(t, "ListTenant acme", ids(must[[]learning.Adjustment](t)(repo.ListTenant(ctx, "acme", "")), id), "theirs-adj", appID)
		for _, tenantID := range []string{"default", "globex"} {
			if got := must[[]learning.Adjustment](t)(repo.ListTenant(ctx, tenantID, "")); len(got) != 0 {
				t.Errorf("ListTenant(%s) = %+v", tenantID, got)
			}
		}
		for _, c := range [][2]string{{"default", "mine-adj"}, {"acme", "mine-adj"}, {"globex", appID}} {
			if _, err := repo.GetTenant(ctx, c[0], c[1]); !errors.Is(err, learning.ErrAdjustmentNotFound) {
				t.Errorf("GetTenant(%s, %s) = %v, want ErrAdjustmentNotFound", c[0], c[1], err)
			}
		}
		if v := must[int](t)(repo.MaxVersionTenant(ctx, "acme")); v != 120 {
			t.Errorf("MaxVersionTenant(acme) = %d, want 120", v)
		}
		if v := must[int](t)(repo.MaxVersionTenant(ctx, "default")); v != 0 {
			t.Errorf("MaxVersionTenant(default) = %d, want 0", v)
		}
		active := must[[]learning.Adjustment](t)(repo.ListActiveApp(ctx))
		seen := map[string]bool{}
		for _, a := range active {
			if a.TenantID == "" || a.TenantID == "default" || a.Origin != learning.OriginApp {
				t.Errorf("ListActiveApp returned %+v", a)
			}
			seen[a.ID] = true
		}
		if !seen["theirs-adj"] || !seen[appID] || seen["mine-adj"] {
			t.Errorf("ListActiveApp = %v", seen)
		}
	})
}
