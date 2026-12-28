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
	last := exec.statements[len(exec.statements)-8-tenantLearningStatements-reservationStatements-eventPageStatements-inboxStatements-reportStatements-registryStatements]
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
	n := len(exec.statements) - 4 - tenantLearningStatements - reservationStatements - eventPageStatements - inboxStatements - reportStatements - registryStatements // the three 40b-1 statements and the 40b-2 table follow, then the 40b-3 table and the 40c-2 statements
	want := []string{
		"ALTER TABLE events ADD COLUMN IF NOT EXISTS title TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE events ADD COLUMN IF NOT EXISTS body TEXT NOT NULL DEFAULT ''",
	}
	for i, w := range want {
		if got := exec.statements[n-3+i]; got != w {
			t.Errorf("statement %d from the end = %q, want %q", 3-i, got, w)
		}
	}
	if !strings.Contains(exec.statements[n-4], "tenant_preferences (") {
		t.Error("the new columns must come right after the tenant_preferences table")
	}
}

// TestMigrateAppendsTenantFeedbackStatementsLast guards milestone 40b-1: the last statements are
// the two additive feedback columns and the attribution index, all idempotent.
func TestMigrateAppendsTenantFeedbackStatementsLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	n := len(exec.statements) - 1 - tenantLearningStatements - reservationStatements - eventPageStatements - inboxStatements - reportStatements - registryStatements // the 40b-2 and 40b-3 tables and the 40c-2 statements follow
	want := []string{
		"ALTER TABLE feedback ADD COLUMN IF NOT EXISTS snooze_duration TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE feedback ADD COLUMN IF NOT EXISTS task_id TEXT NOT NULL DEFAULT ''",
		"CREATE INDEX IF NOT EXISTS events_tenant_task_idx ON events (tenant_id, recipient_id, (payload->>'taskId'), created_at DESC) WHERE recipient_id IS NOT NULL",
	}
	for i, w := range want {
		if got := exec.statements[n-4+i]; got != w {
			t.Errorf("statement %d from the end = %q, want %q", 4-i, got, w)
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
	last := exec.statements[len(exec.statements)-2-tenantLearningStatements-reservationStatements-eventPageStatements-inboxStatements-reportStatements-registryStatements]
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

// eventPageStatements is how many statements milestone 43b appended after those.
const eventPageStatements = 1

// inboxStatements is how many statements milestone 43d appended after those.
const inboxStatements = 3

// reportStatements is how many statements milestone 43c appended after those.
const reportStatements = 3

// registryStatements is how many statements milestone 50b appended after those.
const registryStatements = 2

// TestMigrateAppendsActionTokensUsedLast guards milestone 40b-3: action_tokens_used is the last
// statement before the 40c-2 ones, keyed by the token's hash, additive and idempotent, and holds no token column.
func TestMigrateAppendsActionTokensUsedLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	last := exec.statements[len(exec.statements)-1-tenantLearningStatements-reservationStatements-eventPageStatements-inboxStatements-reportStatements-registryStatements]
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
	n := len(exec.statements) - reservationStatements - eventPageStatements - inboxStatements - reportStatements - registryStatements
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
	if got := exec.statements[len(exec.statements)-1-eventPageStatements-inboxStatements-reportStatements-registryStatements]; got != want {
		t.Errorf("last statement = %q, want %q", got, want)
	}
	if strings.Contains(strings.Join(exec.statements, "\n"), "CHECK (decision_status") {
		t.Error("decision_status must stay unconstrained")
	}
}

// TestMigrateAppendsEventPageIndexLast guards milestone 43b: one idempotent index in the keyset
// order of the console's event pages, with ids compared byte-wise.
func TestMigrateAppendsEventPageIndexLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	const want = `CREATE INDEX IF NOT EXISTS events_tenant_created_id_idx ON events (tenant_id, created_at DESC, id COLLATE "C" DESC)`
	if got := exec.statements[len(exec.statements)-1-inboxStatements-reportStatements-registryStatements]; got != want {
		t.Errorf("last statement = %q, want %q", got, want)
	}
}

// TestMigrateAppendsInboxIndexesBeforeTheReportIndexes guards milestone 43d: three idempotent
// indexes for the inbox in SQL come just before the milestone 43c indexes.
func TestMigrateAppendsInboxIndexesBeforeTheReportIndexes(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	end := len(exec.statements) - reportStatements - registryStatements
	got := exec.statements[end-inboxStatements : end]
	want := []string{
		"CREATE INDEX IF NOT EXISTS events_merged_into_idx ON events (merged_into) WHERE merged_into IS NOT NULL",
		"CREATE INDEX IF NOT EXISTS events_repository_idx ON events (tenant_id, repository, created_at DESC)",
		"CREATE INDEX IF NOT EXISTS event_trail_at_idx ON event_trail (at DESC)",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("statement %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestMigrateAppendsReportIndexesLast guards milestone 43c: three idempotent indexes for traces,
// digests and integrations. The held index is partial and leaves out critical and merged events.
func TestMigrateAppendsReportIndexesLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	want := []string{
		"CREATE INDEX IF NOT EXISTS events_trace_steps_idx ON events (tenant_id, trace_id, created_at) WHERE trace_id IS NOT NULL",
		"CREATE INDEX IF NOT EXISTS events_held_idx ON events (tenant_id, created_at) WHERE decision_status IN ('digest','delayed','budget_exceeded') AND merged_into IS NULL AND attention_class <> 'critical'",
		"CREATE INDEX IF NOT EXISTS events_source_idx ON events (tenant_id, source, created_at DESC)",
	}
	end := len(exec.statements) - registryStatements
	got := exec.statements[end-reportStatements : end]
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("statement %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestMigrateAppendsAgentRegistryLast guards milestone 50b: the agents table, keyed by tenant and
// name, and the partial index for the agent activity are the last statements.
func TestMigrateAppendsAgentRegistryLast(t *testing.T) {
	exec := &recordingExecer{}
	if err := Migrate(context.Background(), exec); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := exec.statements[len(exec.statements)-registryStatements:]
	for _, want := range []string{"CREATE TABLE IF NOT EXISTS agents (", "PRIMARY KEY (tenant_id, name)", "CHECK (status IN ('active','retired'))"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the agents statement lacks %q:\n%s", want, got[0])
		}
	}
	const index = "CREATE INDEX IF NOT EXISTS events_agent_idx ON events (tenant_id, agent_name, created_at DESC) WHERE agent_name IS NOT NULL"
	if got[1] != index {
		t.Errorf("last statement = %q, want %q", got[1], index)
	}
}
