package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

type recordingExecer struct {
	statements []string
	failOn     int // 1-based statement index to fail; 0 = never
}

func (r *recordingExecer) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	r.statements = append(r.statements, query)
	if r.failOn == len(r.statements) {
		return nil, errors.New("boom")
	}
	return nil, nil
}

func TestMigrateStatementsAreIdempotent(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(exec.statements) == 0 {
		t.Fatal("expected statements")
	}
	for _, stmt := range exec.statements {
		if !strings.Contains(stmt, "IF NOT EXISTS") {
			t.Fatalf("statement is not idempotent: %s", stmt)
		}
	}
}

func TestMigrateCreatesDedupColumns(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	all := strings.Join(exec.statements, "\n")
	for _, col := range []string{"dedup_key", "thread_id", "merged_into"} {
		if !strings.Contains(all, col) {
			t.Fatalf("migration missing column %s", col)
		}
	}
}

func TestMigrateStopsOnFirstError(t *testing.T) {
	exec := &recordingExecer{failOn: 2}
	if err := Migrate(context.Background(), exec); err == nil {
		t.Fatal("expected error")
	}
	if len(exec.statements) != 2 {
		t.Fatalf("expected to stop after failing statement, ran %d", len(exec.statements))
	}
}

func TestMigrateCreatesInboxTables(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	all := strings.Join(exec.statements, "\n")
	for _, want := range []string{"notification_state", "event_trail", "ON DELETE CASCADE"} {
		if !strings.Contains(all, want) {
			t.Fatalf("migration missing %s", want)
		}
	}
}

// TestMigrateCreatesEveryStoreTableAndItsLookupIndexes guards the stores added in
// milestones 22 to 25: each table must exist, and each column used for lookup or
// ordering must be indexed (docs/rules/coding-standards.md section 5).
func TestMigrateCreatesEveryStoreTableAndItsLookupIndexes(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	all := strings.Join(exec.statements, "\n")
	for _, table := range []string{"delivery_jobs", "users", "user_identities", "sessions", "audit_log", "feedback", "overrides", "digests", "learning_suggestions", "learning_adjustments", "learning_runs", "user_preferences"} {
		if !strings.Contains(all, "CREATE TABLE IF NOT EXISTS "+table+" (") {
			t.Errorf("migration does not create table %s", table)
		}
	}
	for _, index := range []string{
		"delivery_jobs_due_idx", "delivery_jobs_created_idx", "delivery_jobs_sent_idx", "sessions_user_idx",
		"feedback_event_idx", "feedback_created_idx", "events_trace_id_idx", "digests_created_idx", "learning_suggestions_status_idx",
		"learning_adjustments_status_idx", "learning_runs_started_idx",
	} {
		if !strings.Contains(all, "CREATE INDEX IF NOT EXISTS "+index+" ") {
			t.Errorf("migration does not create index %s", index)
		}
	}
	if !strings.Contains(all, "CREATE UNIQUE INDEX IF NOT EXISTS learning_runs_one_running ON learning_runs (status) WHERE status = 'running'") {
		t.Error("migration lost the index that allows only one running learning run")
	}
	for _, unique := range []string{"scope_key  TEXT NOT NULL UNIQUE", "scope_key   TEXT NOT NULL UNIQUE"} {
		if !strings.Contains(all, unique) {
			t.Errorf("migration lost the constraint %q", unique)
		}
	}
}

// TestMigrateTwiceChangesNothing runs the whole migration twice against the recorder
// and checks the second run issues the same statements: nothing depends on state.
func TestMigrateTwiceChangesNothing(t *testing.T) {
	first, second := &recordingExecer{}, &recordingExecer{}
	if err := Migrate(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if strings.Join(first.statements, "\n") != strings.Join(second.statements, "\n") {
		t.Fatal("the migration must be a fixed list of idempotent statements")
	}
}

// TestMigrateAppendsTenantPreferencesLast guards milestone 40a-4a: the tenant_preferences
// table is appended after every earlier statement but the 40a-4b columns, the 40b-1 statements, the 40b-2 table and the 40b-3 table, keyed by tenant and person, with the
// constraints that keep quiet hours all-or-nothing and the mutes an array.
func TestMigrateAppendsTenantPreferencesLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	last := exec.statements[(len(exec.statements)-personalDigestStatements-workspaceStatements-scheduleStatements)-7-tenantLearningStatements-reservationStatements-registryStatements]
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS tenant_preferences (",
		"muted_event_types JSONB NOT NULL DEFAULT '[]'",
		"PRIMARY KEY (tenant_id, user_id)",
		"CHECK ((quiet_start = '') = (quiet_end = '') AND (quiet_start = '') = (quiet_timezone = ''))",
		"CHECK (jsonb_typeof(muted_event_types) = 'array')",
	} {
		if !strings.Contains(last, want) {
			t.Errorf("the tenant_preferences statement lacks %q:\n%s", want, last)
		}
	}
	if strings.Count(strings.Join(exec.statements, "\n"), "tenant_preferences (") != 1 {
		t.Error("tenant_preferences must be created exactly once")
	}
}

// TestMigrateAppendsEventTextColumnsLast guards milestone 40a-4b: the only additions after
// tenant_preferences are the title and body columns of events, additive with defaults, then the
// 40b-2 callbacks table.
func TestMigrateAppendsEventTextColumnsLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	n := (len(exec.statements) - personalDigestStatements - workspaceStatements - scheduleStatements) - 4 - tenantLearningStatements - reservationStatements - registryStatements // the 40b-1 columns, the 40b-2 and 40b-3 tables and the later statements follow
	want := []string{
		"ALTER TABLE events ADD COLUMN IF NOT EXISTS title TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE events ADD COLUMN IF NOT EXISTS body TEXT NOT NULL DEFAULT ''",
	}
	for i, w := range want {
		if got := exec.statements[n-2+i]; got != w {
			t.Errorf("statement %d from the end = %q, want %q", 2-i, got, w)
		}
	}
	if !strings.Contains(exec.statements[n-3], "tenant_preferences (") {
		t.Error("the new columns must come right after the tenant_preferences table")
	}
}

// TestMigrateAppendsTenantFeedbackStatementsLast guards milestone 40b-1: the two additive feedback
// columns come next, both idempotent. The attribution index is in largeTableIndexes (milestone 49a).
func TestMigrateAppendsTenantFeedbackStatementsLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	n := (len(exec.statements) - personalDigestStatements - workspaceStatements - scheduleStatements) - 2 - tenantLearningStatements - reservationStatements - registryStatements // the 40b-2 and 40b-3 tables and the later statements follow
	want := []string{
		"ALTER TABLE feedback ADD COLUMN IF NOT EXISTS snooze_duration TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE feedback ADD COLUMN IF NOT EXISTS task_id TEXT NOT NULL DEFAULT ''",
	}
	for i, w := range want {
		if got := exec.statements[n-2+i]; got != w {
			t.Errorf("statement %d from the end = %q, want %q", 2-i, got, w)
		}
	}
}

// TestMigrateAppendsTenantCallbacksSecondToLast guards milestone 40b-2: tenant_callbacks is the
// statement before action_tokens_used (milestone 40b-3), one row per tenant, additive and idempotent, and holds no secret column.
func TestMigrateAppendsTenantCallbacksSecondToLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	last := exec.statements[(len(exec.statements)-personalDigestStatements-workspaceStatements-scheduleStatements)-2-tenantLearningStatements-reservationStatements-registryStatements]
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS tenant_callbacks (",
		"tenant_id  TEXT PRIMARY KEY",
		"url        TEXT NOT NULL",
		"updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()",
	} {
		if !strings.Contains(last, want) {
			t.Errorf("the tenant_callbacks statement lacks %q:\n%s", want, last)
		}
	}
	if strings.Contains(strings.ToLower(last), "secret") {
		t.Error("the callback secret is a setting and must not have a column")
	}
	if strings.Count(strings.Join(exec.statements, "\n"), "tenant_callbacks (") != 1 {
		t.Error("tenant_callbacks must be created exactly once")
	}
}

// tenantLearningStatements is how many statements milestone 40c-2 appended after action_tokens_used.
const tenantLearningStatements = 3

// reservationStatements is how many statements milestone 45a appended after those.
const reservationStatements = 1

// registryStatements is how many statements milestone 50b appended after those.
const registryStatements = 1

// scheduleStatements is the number of statements that milestone 48d adds after those.
const scheduleStatements = 1

// personalDigestStatements is the number of statements that the personal digests (milestone 47e)
// add after the hosted workspaces.
const personalDigestStatements = 3

// workspaceStatements is the number of statements that the hosted workspaces (milestone 50, MVP
// path) add after those.
const workspaceStatements = 6

// TestMigrateAppendsActionTokensUsedLast guards milestone 40b-3: action_tokens_used is the last
// statement before the 40c-2 ones, keyed by the token's hash, additive and idempotent, and holds no token column.
func TestMigrateAppendsActionTokensUsedLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	last := exec.statements[(len(exec.statements)-personalDigestStatements-workspaceStatements-scheduleStatements)-1-tenantLearningStatements-reservationStatements-registryStatements]
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS action_tokens_used (",
		"token_hash TEXT PRIMARY KEY",
		"tenant_id  TEXT NOT NULL",
		"used_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()",
	} {
		if !strings.Contains(last, want) {
			t.Errorf("the action_tokens_used statement lacks %q:\n%s", want, last)
		}
	}
	if strings.Contains(last, "token TEXT") || strings.Count(strings.Join(exec.statements, "\n"), "action_tokens_used (") != 1 {
		t.Error("the table stores the token's hash only, and is created exactly once")
	}
}

// TestMigrateAppendsTenantLearningLast guards milestone 40c-2: two additive columns on
// learning_adjustments and a partial index for tenant rows are the last statements. The decider
// reuses resolved_by, so there is no new column for it, and the console's unique keys are untouched.
func TestMigrateAppendsTenantLearningLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	n := (len(exec.statements) - personalDigestStatements - workspaceStatements - scheduleStatements) - reservationStatements - registryStatements
	got := exec.statements[n-tenantLearningStatements : n]
	want := []string{
		"ALTER TABLE learning_adjustments ADD COLUMN IF NOT EXISTS origin TEXT NOT NULL DEFAULT 'learned' CHECK (origin IN ('learned','app'))",
		"ALTER TABLE learning_adjustments ADD COLUMN IF NOT EXISTS claimed_evidence JSONB NOT NULL DEFAULT '{}'",
		"CREATE INDEX IF NOT EXISTS learning_adjustments_tenant_idx ON learning_adjustments (tenant_id, status, updated_at DESC) WHERE tenant_id <> 'default'",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("statement %d = %q, want %q", i, got[i], want[i])
		}
	}
	if strings.Contains(strings.Join(got, " "), "decided_by") {
		t.Error("resolved_by already holds who decided; there must be no decided_by column")
	}
}

// TestMigrateAppendsReservationLeaseLast guards milestone 45a: one additive, nullable column,
// and no constraint on decision_status, which is what lets "sending" be a new value.
func TestMigrateAppendsReservationLeaseLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	const want = "ALTER TABLE events ADD COLUMN IF NOT EXISTS reserved_until TIMESTAMPTZ"
	if got := exec.statements[(len(exec.statements)-personalDigestStatements-workspaceStatements-scheduleStatements)-1-registryStatements]; got != want {
		t.Errorf("last statement = %q, want %q", got, want)
	}
	if strings.Contains(strings.Join(exec.statements, "\n"), "CHECK (decision_status") {
		t.Error("decision_status must stay unconstrained")
	}
}

// TestLargeTableIndexesAreBuiltConcurrentlyAndAreNeverUnique guards milestone 49a: the indexes
// of the large tables are not in the migration transaction, a failed one can be dropped and built
// again, and none is unique, because the service runs while an index is missing.
func TestLargeTableIndexesAreBuiltConcurrentlyAndAreNeverUnique(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	inTransaction := strings.Join(exec.statements, "\n")
	for _, index := range largeTableIndexes() {
		if !strings.HasPrefix(index.create, "CREATE INDEX CONCURRENTLY IF NOT EXISTS "+index.name+" ON ") {
			t.Errorf("index %s: create = %q", index.name, index.create)
		}
		if index.drop != "DROP INDEX CONCURRENTLY IF EXISTS "+index.name {
			t.Errorf("index %s: drop = %q", index.name, index.drop)
		}
		if strings.Contains(inTransaction, index.name) {
			t.Errorf("index %s is also built in the migration transaction", index.name)
		}
	}
}

// TestLargeTableIndexDefinitions pins the columns of each index that a query depends on for speed
// (milestones 40b-1, 43b, 43c and 43d). The held index leaves out critical and merged events.
func TestLargeTableIndexDefinitions(t *testing.T) {
	want := map[string]string{
		"events_tenant_task_idx":       "events (tenant_id, recipient_id, (payload->>'taskId'), created_at DESC) WHERE recipient_id IS NOT NULL",
		"events_tenant_created_id_idx": `events (tenant_id, created_at DESC, id COLLATE "C" DESC)`,
		"events_merged_into_idx":       "events (merged_into) WHERE merged_into IS NOT NULL",
		"events_repository_idx":        "events (tenant_id, repository, created_at DESC)",
		"event_trail_at_idx":           "event_trail (at DESC)",
		"events_trace_steps_idx":       "events (tenant_id, trace_id, created_at) WHERE trace_id IS NOT NULL",
		"events_held_idx":              "events (tenant_id, created_at) WHERE decision_status IN ('digest','delayed','budget_exceeded') AND merged_into IS NULL AND attention_class <> 'critical'",
		"events_source_idx":            "events (tenant_id, source, created_at DESC)",
		"events_agent_idx":             "events (tenant_id, agent_name, created_at DESC) WHERE agent_name IS NOT NULL",
	}
	got := largeTableIndexes()
	if len(got) != len(want) {
		t.Fatalf("got %d indexes, want %d", len(got), len(want))
	}
	for _, index := range got {
		if create := "CREATE INDEX CONCURRENTLY IF NOT EXISTS " + index.name + " ON " + want[index.name]; index.create != create {
			t.Errorf("index %s: create = %q, want %q", index.name, index.create, create)
		}
	}
}

// TestMigrateAppendsAgentRegistryLast guards milestone 50b: the agents table, keyed by tenant and
// name, is the last statement. Its index on events is in largeTableIndexes.
func TestMigrateAppendsAgentRegistryLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := exec.statements[(len(exec.statements)-personalDigestStatements-workspaceStatements-scheduleStatements)-registryStatements]
	for _, want := range []string{"CREATE TABLE IF NOT EXISTS agents (", "PRIMARY KEY (tenant_id, name)", "CHECK (status IN ('active','retired'))"} {
		if !strings.Contains(got, want) {
			t.Errorf("the agents statement lacks %q:\n%s", want, got)
		}
	}
}

// TestMigrateAppendsScheduleLeasesLast makes sure that the last statement of milestone 48d adds one
// table. The statement is safe to run again.
func TestMigrateAppendsScheduleLeasesLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	last := exec.statements[len(exec.statements)-personalDigestStatements-workspaceStatements-scheduleStatements]
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS schedule_leases (",
		"name        TEXT PRIMARY KEY",
		"holder      TEXT NOT NULL DEFAULT ''",
		"last_run_at TIMESTAMPTZ NOT NULL DEFAULT 'epoch'",
	} {
		if !strings.Contains(last, want) {
			t.Errorf("the schedule_leases statement lacks %q:\n%s", want, last)
		}
	}
}

// TestMigrateAppendsWorkspacesLast guards the hosted workspaces (milestone 50, MVP path): four
// tables and two indexes at the end. Each statement is additive.
func TestMigrateAppendsWorkspacesLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := exec.statements[len(exec.statements)-personalDigestStatements-workspaceStatements : len(exec.statements)-personalDigestStatements]
	wants := [][]string{
		{"CREATE TABLE IF NOT EXISTS orgs (", "CHECK (status IN ('active','suspended','deleted'))"},
		{"CREATE TABLE IF NOT EXISTS tenants (", "REFERENCES orgs(id)", "UNIQUE (org_id, external_id)", "CHECK (kind IN ('console','app'))"},
		{"CREATE TABLE IF NOT EXISTS api_keys (", "key_hash     TEXT NOT NULL UNIQUE", "revoked_at   TIMESTAMPTZ"},
		{"CREATE INDEX IF NOT EXISTS api_keys_org_idx ON api_keys (org_id, created_at DESC)"},
		{"CREATE TABLE IF NOT EXISTS memberships (", "user_id    TEXT PRIMARY KEY", "REFERENCES orgs(id)", "CHECK (role IN ('owner'))"},
		{"CREATE INDEX IF NOT EXISTS memberships_org_idx ON memberships (org_id)"},
	}
	for i, want := range wants {
		for _, part := range want {
			if !strings.Contains(got[i], part) {
				t.Errorf("statement %d lacks %q:\n%s", i, part, got[i])
			}
		}
		for _, bad := range []string{"DROP ", "ALTER TABLE"} {
			if strings.Contains(got[i], bad) {
				t.Errorf("statement %d is not additive:\n%s", i, got[i])
			}
		}
	}
}

// TestMigrateAppendsPersonalDigestsLast guards milestone 47e: the digest_schedules table, its due
// index and the index of a person's digests are the last statements. They are additive.
func TestMigrateAppendsPersonalDigestsLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := exec.statements[len(exec.statements)-personalDigestStatements:]
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS digest_schedules (",
		"PRIMARY KEY (tenant_id, user_id)",
	} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the digest_schedules statement lacks %q:\n%s", want, got[0])
		}
	}
	if !strings.HasPrefix(got[1], "CREATE INDEX IF NOT EXISTS digest_schedules_due_idx ON digest_schedules (next_due_at)") {
		t.Errorf("due index = %q", got[1])
	}
	if !strings.HasPrefix(got[2], "CREATE INDEX IF NOT EXISTS digests_person_idx ON digests (tenant_id, (body->>'userId'), created_at DESC)") {
		t.Errorf("person index = %q", got[2])
	}
}
