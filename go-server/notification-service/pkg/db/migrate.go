package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "github.com/lib/pq"
)

// PoolConfig sizes the connection pool. Zero values keep the database/sql defaults.
type PoolConfig struct {
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

// Connect opens a pooled connection and verifies it with a ping bounded by ctx.
func Connect(ctx context.Context, databaseURL string, pool PoolConfig) (*sql.DB, error) {
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if pool.MaxOpenConns > 0 {
		db.SetMaxOpenConns(pool.MaxOpenConns)
	}
	if pool.MaxIdleConns > 0 {
		db.SetMaxIdleConns(pool.MaxIdleConns)
	}
	if pool.ConnMaxLifetime > 0 {
		db.SetConnMaxLifetime(pool.ConnMaxLifetime)
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return db, nil
}

// migrationLockID is an arbitrary application-wide key for the migration advisory lock.
const migrationLockID = "727274"

// Beginner starts a transaction; *sql.DB satisfies it.
type Beginner interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// MigrateLocked runs Migrate in one transaction holding a Postgres advisory lock,
// so replicas starting together migrate one at a time and a failure rolls back
// instead of leaving a half-applied schema (Postgres DDL is transactional).
//
// It also waits until no index build runs in this database. A schema statement queued behind
// a concurrent index build would block every new write to that table. The wait polls, and no
// transaction stays open between two polls: a transaction that waits for the lock would be waited
// for by the index build, which holds the lock (see acquireLock).
// The advisory lock is transaction scoped, so a transaction-mode connection pooler allows it.
func MigrateLocked(ctx context.Context, db Beginner) error {
	tx, err := acquireLock(ctx, db, tryMigrationLockNoBuild, "begin migration")
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	if err := Migrate(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	return nil
}

// Execer runs a statement; *sql.DB satisfies it.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Migrate creates the schema. Every statement is idempotent.
func Migrate(ctx context.Context, db Execer) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS events (
			id                     TEXT PRIMARY KEY,
			source                 TEXT NOT NULL,
			event_type             TEXT NOT NULL,
			repository             TEXT,
			attention_class        TEXT NOT NULL DEFAULT 'standard',
			decision_status        TEXT,
			decision_reason        TEXT,
			decision_model_version TEXT,
			decision_confidence    DOUBLE PRECISION,
			decision_matched_rule  TEXT,
			payload                JSONB NOT NULL DEFAULT '{}',
			created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS dedup_key TEXT`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS thread_id TEXT`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS merged_into TEXT`,
		// Asynchronous attention work (milestone 29): done for events decided at ingest, pending for those the worker must decide.
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS attention_state TEXT NOT NULL DEFAULT 'done'`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS attention_lease_until TIMESTAMPTZ`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS attention_attempts INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX IF NOT EXISTS events_attention_work_idx ON events (created_at) WHERE attention_state IN ('pending','processing')`,
		`CREATE INDEX IF NOT EXISTS events_delayed_idx ON events (created_at) WHERE decision_status = 'delayed'`,
		// Agent traces (milestone 31): one run of an agent is a trace; each step may name its parent.
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS trace_id TEXT`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS parent_event_id TEXT`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS agent_name TEXT`,
		`CREATE INDEX IF NOT EXISTS events_trace_id_idx ON events (trace_id) WHERE trace_id IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS events_thread_id_idx ON events (thread_id)`,
		`CREATE INDEX IF NOT EXISTS events_created_at_idx ON events (created_at)`,
		`CREATE INDEX IF NOT EXISTS events_dedup_key_idx ON events (dedup_key)`,
		// Inbox state: what a person did with an event. Rows go with the event when retention purges it.
		`CREATE TABLE IF NOT EXISTS notification_state (
			event_id          TEXT PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
			read_at           TIMESTAMPTZ,
			archived_at       TIMESTAMPTZ,
			deleted_at        TIMESTAMPTZ,
			acknowledged_at   TIMESTAMPTZ,
			resolved_at       TIMESTAMPTZ,
			snoozed_until     TIMESTAMPTZ,
			priority_override TEXT,
			updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS event_trail (
			id       BIGSERIAL PRIMARY KEY,
			event_id TEXT NOT NULL REFERENCES events(id) ON DELETE CASCADE,
			step     TEXT NOT NULL,
			detail   TEXT NOT NULL DEFAULT '',
			at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS event_trail_event_id_idx ON event_trail (event_id, at)`,
		// One row of workspace preferences (quiet hours, muted sources). See pkg/preferences.
		`CREATE TABLE IF NOT EXISTS preferences (
			id         INT PRIMARY KEY CHECK (id = 1),
			body       JSONB NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		// Editable policy rules, kept in evaluation order. See pkg/rules.
		// Per-person preferences, keyed by user ID; a person with no row uses the workspace row above.
		`CREATE TABLE IF NOT EXISTS user_preferences (
			user_id    TEXT PRIMARY KEY,
			body       JSONB NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS policy_rules (
			position INT  NOT NULL,
			id       TEXT PRIMARY KEY,
			body     JSONB NOT NULL
		)`,
		// Queued and logged deliveries. Targets are never stored: they come from configuration
		// when a job is sent. UNIQUE (event_id, channel) makes enqueueing idempotent. See pkg/delivery.
		`CREATE TABLE IF NOT EXISTS delivery_jobs (
			id              TEXT PRIMARY KEY,
			event_id        TEXT NOT NULL,
			channel         TEXT NOT NULL,
			class           TEXT NOT NULL DEFAULT '',
			title           TEXT NOT NULL,
			message         TEXT NOT NULL DEFAULT '',
			grp             TEXT NOT NULL DEFAULT '',
			status          TEXT NOT NULL,
			attempts        INT  NOT NULL DEFAULT 0,
			next_attempt_at TIMESTAMPTZ NOT NULL,
			lease_until     TIMESTAMPTZ,
			last_error      TEXT NOT NULL DEFAULT '',
			direct          BOOLEAN NOT NULL DEFAULT FALSE,
			created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE (event_id, channel)
		)`,
		`CREATE INDEX IF NOT EXISTS delivery_jobs_due_idx ON delivery_jobs (status, next_attempt_at)`,
		`CREATE INDEX IF NOT EXISTS delivery_jobs_created_idx ON delivery_jobs (created_at DESC)`,
		// Accounts, sign-in sessions and the security audit trail. See pkg/auth.
		// Sessions hold the SHA-256 of the cookie token, never the token.
		`CREATE TABLE IF NOT EXISTS users (
			id            TEXT PRIMARY KEY,
			email         TEXT NOT NULL UNIQUE,
			name          TEXT NOT NULL DEFAULT '',
			role          TEXT NOT NULL CHECK (role IN ('admin','member')),
			password_hash TEXT NOT NULL DEFAULT '',
			disabled      BOOLEAN NOT NULL DEFAULT FALSE,
			created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		// Sign-up approval: older rows become active.
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'active'`,
		`CREATE TABLE IF NOT EXISTS user_identities (
			issuer  TEXT NOT NULL,
			subject TEXT NOT NULL,
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			PRIMARY KEY (issuer, subject)
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			hash       TEXT PRIMARY KEY,
			user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			csrf       TEXT NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS sessions_user_idx ON sessions (user_id)`,
		// Account email links (milestone 47a). See pkg/auth. Current rows are verified. Rows that Java
		// adds without the column are also verified. The table holds only the SHA-256 of a token.
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified BOOLEAN NOT NULL DEFAULT TRUE`,
		`CREATE TABLE IF NOT EXISTS auth_tokens (
			token_hash TEXT PRIMARY KEY,
			user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			purpose    TEXT NOT NULL CHECK (purpose IN ('verify_email','reset_password','invite')),
			expires_at TIMESTAMPTZ NOT NULL,
			used_at    TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS auth_tokens_user_idx ON auth_tokens (user_id, purpose, created_at DESC)`,
		// What people said about notifications, and the always/never choices that came from it.
		// See pkg/feedback and pkg/overrides.
		`CREATE TABLE IF NOT EXISTS feedback (
			id          TEXT PRIMARY KEY,
			event_id    TEXT NOT NULL,
			user_id     TEXT NOT NULL DEFAULT '',
			action      TEXT NOT NULL,
			scope       TEXT NOT NULL DEFAULT '',
			reason      TEXT NOT NULL DEFAULT '',
			override_id TEXT NOT NULL DEFAULT '',
			source      TEXT NOT NULL DEFAULT '',
			event_type  TEXT NOT NULL DEFAULT '',
			repository  TEXT NOT NULL DEFAULT '',
			created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS feedback_event_idx ON feedback (event_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS feedback_created_idx ON feedback (created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS overrides (
			id         TEXT PRIMARY KEY,
			scope_key  TEXT NOT NULL UNIQUE,
			source     TEXT NOT NULL DEFAULT '',
			event_type TEXT NOT NULL DEFAULT '',
			repository TEXT NOT NULL DEFAULT '',
			mode       TEXT NOT NULL CHECK (mode IN ('always','never')),
			created_by TEXT NOT NULL DEFAULT '',
			note       TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		// Digests written by Attention Intelligence. See pkg/attention.
		`CREATE TABLE IF NOT EXISTS digests (
			id         TEXT PRIMARY KEY,
			window_end TIMESTAMPTZ NOT NULL,
			body       JSONB NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS digests_created_idx ON digests (created_at DESC)`,
		// Suggestions made by the learning engine from stored feedback. See pkg/learning.
		`CREATE TABLE IF NOT EXISTS learning_suggestions (
			id         TEXT PRIMARY KEY,
			status     TEXT NOT NULL CHECK (status IN ('pending','applied','dismissed')),
			body       JSONB NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS learning_suggestions_status_idx ON learning_suggestions (status, updated_at DESC)`,
		// Score adjustments proposed by offline tuning and approved by an admin, and the log of tuning runs. See pkg/learning.
		`CREATE TABLE IF NOT EXISTS learning_adjustments (
			id          TEXT PRIMARY KEY,
			scope_key   TEXT NOT NULL UNIQUE,
			source      TEXT NOT NULL,
			event_type  TEXT NOT NULL,
			repository  TEXT NOT NULL DEFAULT '',
			delta       INTEGER NOT NULL,
			status      TEXT NOT NULL CHECK (status IN ('proposed','active','rejected','retired')),
			evidence    JSONB NOT NULL DEFAULT '{}',
			impact      JSONB NOT NULL DEFAULT '{}',
			version     INTEGER NOT NULL DEFAULT 0,
			created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			resolved_by TEXT NOT NULL DEFAULT '',
			resolved_at TIMESTAMPTZ
		)`,
		`CREATE INDEX IF NOT EXISTS learning_adjustments_status_idx ON learning_adjustments (status, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS learning_runs (
			id             TEXT PRIMARY KEY,
			status         TEXT NOT NULL CHECK (status IN ('running','done','failed')),
			started_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			finished_at    TIMESTAMPTZ,
			feedback_read  INTEGER NOT NULL DEFAULT 0,
			events_read    INTEGER NOT NULL DEFAULT 0,
			proposals_made INTEGER NOT NULL DEFAULT 0,
			error          TEXT NOT NULL DEFAULT ''
		)`,
		// At most one run may be running at a time, across every service sharing the database.
		`CREATE UNIQUE INDEX IF NOT EXISTS learning_runs_one_running ON learning_runs (status) WHERE status = 'running'`,
		`CREATE INDEX IF NOT EXISTS learning_runs_started_idx ON learning_runs (started_at DESC)`,
		`CREATE TABLE IF NOT EXISTS audit_log (
			id     BIGSERIAL PRIMARY KEY,
			at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			actor  TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL,
			target TEXT NOT NULL DEFAULT '',
			ip     TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT ''
		)`,
		// Tenants (milestone 40a): an app integration's data lives beside the console workspace,
		// which is tenant 'default'. Only columns with defaults, new indexes and new tables are
		// added here: no existing key or ON CONFLICT target changes, so the Java service, which
		// does not name these columns, keeps working and writes tenant 'default'.
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default'`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS recipient_id TEXT`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS idempotency_key TEXT`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS in_app BOOLEAN NOT NULL DEFAULT FALSE`,
		`CREATE INDEX IF NOT EXISTS events_tenant_idx ON events (tenant_id, created_at DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS events_tenant_idempotency_idx ON events (tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS events_in_app_feed_idx ON events (tenant_id, recipient_id, created_at DESC, id DESC) WHERE in_app`,
		`ALTER TABLE overrides ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default'`,
		`ALTER TABLE feedback ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default'`,
		`ALTER TABLE digests ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default'`,
		`ALTER TABLE learning_suggestions ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default'`,
		`ALTER TABLE learning_adjustments ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default'`,
		`ALTER TABLE delivery_jobs ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default'`,
		`ALTER TABLE delivery_jobs ADD COLUMN IF NOT EXISTS recipient_id TEXT`,
		`CREATE INDEX IF NOT EXISTS feedback_tenant_idx ON feedback (tenant_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS delivery_jobs_tenant_idx ON delivery_jobs (tenant_id, status, next_attempt_at)`,
		// Serves CountSent (the daily SMS cap, pkg/delivery): jobs are never purged, so without it every capped send scans every sent row.
		`CREATE INDEX IF NOT EXISTS delivery_jobs_sent_idx ON delivery_jobs (channel, updated_at) WHERE status = 'sent'`,
		// How to reach a person, per tenant. Addresses are read at send time, never copied into jobs.
		`CREATE TABLE IF NOT EXISTS contacts (
			tenant_id     TEXT NOT NULL,
			user_id       TEXT NOT NULL,
			email         TEXT NOT NULL DEFAULT '',
			slack_user_id TEXT NOT NULL DEFAULT '',
			phone         TEXT NOT NULL DEFAULT '',
			updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (tenant_id, user_id)
		)`,
		// Rules an app integration registers, per tenant (milestone 40a-2). They are kept apart
		// from policy_rules because both services replace that whole table on a console edit.
		`CREATE TABLE IF NOT EXISTS tenant_rules (
			tenant_id  TEXT NOT NULL,
			id         TEXT NOT NULL,
			seq        BIGSERIAL,
			name       TEXT NOT NULL,
			body       JSONB NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (tenant_id, id),
			UNIQUE (tenant_id, name)
		)`,
		// One person's quiet hours and muted event types, per tenant (milestone 40a-4a), owned
		// by pkg/preferences. Workspace preferences never apply to tenant events. user_id ''
		// is reserved for a later tenant-wide row.
		`CREATE TABLE IF NOT EXISTS tenant_preferences (
			tenant_id         TEXT NOT NULL,
			user_id           TEXT NOT NULL DEFAULT '',
			quiet_start       TEXT NOT NULL DEFAULT '',
			quiet_end         TEXT NOT NULL DEFAULT '',
			quiet_timezone    TEXT NOT NULL DEFAULT '',
			muted_event_types JSONB NOT NULL DEFAULT '[]',
			updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (tenant_id, user_id),
			CHECK ((quiet_start = '') = (quiet_end = '') AND (quiet_start = '') = (quiet_timezone = '')),
			CHECK (jsonb_typeof(muted_event_types) = 'array')
		)`,
		// The text of a tenant event (milestone 40a-4b), owned by pkg/event. Workspace events keep
		// theirs in payload; the Java service does not name these columns.
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS title TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS body TEXT NOT NULL DEFAULT ''`,
		// What one app integration user did with a notification (milestone 40b-1), owned by
		// pkg/feedback: the snooze length and the task the signal was about. The rows reuse
		// tenant_id, user_id and action; the Java service does not name these columns.
		`ALTER TABLE feedback ADD COLUMN IF NOT EXISTS snooze_duration TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE feedback ADD COLUMN IF NOT EXISTS task_id TEXT NOT NULL DEFAULT ''`,

		// One callback URL per tenant (milestone 40b-2), owned by pkg/callbacks. The signing
		// secret is a deployment setting, never stored here.
		`CREATE TABLE IF NOT EXISTS tenant_callbacks (
			tenant_id  TEXT PRIMARY KEY,
			url        TEXT NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,

		// Action tokens that were used (milestone 40b-3), owned by pkg/actions. One row per click:
		// the SHA-256 of the token, never the token. The only lookup is the primary key.
		`CREATE TABLE IF NOT EXISTS action_tokens_used (
			token_hash TEXT PRIMARY KEY,
			tenant_id  TEXT NOT NULL,
			used_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,

		// Score adjustments an app suggested (milestone 40c-2), owned by pkg/learning. They are rows of
		// learning_adjustments with a tenant_id other than 'default' and origin 'app'; the app's own
		// account of its evidence is kept apart from the console's counted evidence column, and the
		// admin who decided is in the existing resolved_by. The Java service does not name these columns;
		// its inserts take the defaults, and its reads filter tenant_id = 'default'.
		`ALTER TABLE learning_adjustments ADD COLUMN IF NOT EXISTS origin TEXT NOT NULL DEFAULT 'learned' CHECK (origin IN ('learned','app'))`,
		`ALTER TABLE learning_adjustments ADD COLUMN IF NOT EXISTS claimed_evidence JSONB NOT NULL DEFAULT '{}'`,
		`CREATE INDEX IF NOT EXISTS learning_adjustments_tenant_idx ON learning_adjustments (tenant_id, status, updated_at DESC) WHERE tenant_id <> 'default'`,

		// The lease of a critical event that is being sent (decision_status 'sending', milestone
		// 45a), written by pkg/event for pkg/pipeline. NULL for every other row. decision_status has
		// no CHECK constraint, so the new value needs none; the Java service does not name the column.
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS reserved_until TIMESTAMPTZ`,

		// Registered agents per tenant (milestone 50b), owned by pkg/agents. The list is only
		// descriptive: ingestion does not read it. The Java service does not name this table.
		`CREATE TABLE IF NOT EXISTS agents (
			tenant_id    TEXT NOT NULL DEFAULT 'default',
			name         TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			owner        TEXT NOT NULL DEFAULT '',
			team         TEXT NOT NULL DEFAULT '',
			description  TEXT NOT NULL DEFAULT '',
			status       TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','retired')),
			created_by   TEXT NOT NULL DEFAULT '',
			created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (tenant_id, name)
		)`,

		// One run in each interval for all replicas of the two services (milestone 48d). See pkg/schedule.
		`CREATE TABLE IF NOT EXISTS schedule_leases (
			name        TEXT PRIMARY KEY,
			holder      TEXT NOT NULL DEFAULT '',
			lease_until TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			last_run_at TIMESTAMPTZ NOT NULL DEFAULT 'epoch',
			updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,

		// Hosted workspaces (milestone 50, MVP path), owned by pkg/orgs. An organisation is the access
		// boundary. Each hosted organisation has one console tenant, with an internal id that starts
		// with "~". The tenant_id columns of the workspace rows hold that id. The deployment's own
		// workspace ('default') has no rows here. The Java service does not name these tables.
		`CREATE TABLE IF NOT EXISTS orgs (
			id         TEXT PRIMARY KEY,
			name       TEXT NOT NULL DEFAULT '',
			status     TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended','deleted')),
			plan       TEXT NOT NULL DEFAULT 'free',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS tenants (
			id          TEXT PRIMARY KEY,
			org_id      TEXT NOT NULL REFERENCES orgs(id),
			external_id TEXT NOT NULL,
			kind        TEXT NOT NULL CHECK (kind IN ('console','app')),
			created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			UNIQUE (org_id, external_id)
		)`,
		// Organisation API keys: only the SHA-256 of a key is kept. The lookup is the unique hash.
		`CREATE TABLE IF NOT EXISTS api_keys (
			id           TEXT PRIMARY KEY,
			org_id       TEXT NOT NULL REFERENCES orgs(id),
			name         TEXT NOT NULL DEFAULT '',
			prefix       TEXT NOT NULL,
			key_hash     TEXT NOT NULL UNIQUE,
			tenant_id    TEXT NOT NULL DEFAULT '',
			created_by   TEXT NOT NULL DEFAULT '',
			created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			last_used_at TIMESTAMPTZ,
			revoked_at   TIMESTAMPTZ
		)`,
		`CREATE INDEX IF NOT EXISTS api_keys_org_idx ON api_keys (org_id, created_at DESC)`,
		// People of hosted organisations (milestone 50, MVP path step 3). One organisation for each
		// person. No foreign key to users: the membership is saved before the account, so that a
		// failed sign-up never leaves an account of the deployment's own workspace.
		`CREATE TABLE IF NOT EXISTS memberships (
			user_id    TEXT PRIMARY KEY,
			org_id     TEXT NOT NULL REFERENCES orgs(id),
			role       TEXT NOT NULL CHECK (role IN ('owner')),
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS memberships_org_idx ON memberships (org_id)`,

		// Personal digest schedule (milestone 47e): one row per person with a schedule. See pkg/attention.
		// The Java service does not name this table.
		`CREATE TABLE IF NOT EXISTS digest_schedules (
			tenant_id      TEXT NOT NULL DEFAULT 'default',
			user_id        TEXT NOT NULL,
			next_due_at    TIMESTAMPTZ NOT NULL,
			lease_until    TIMESTAMPTZ,
			last_digest_at TIMESTAMPTZ,
			attempts       INT NOT NULL DEFAULT 0,
			updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (tenant_id, user_id)
		)`,
		`CREATE INDEX IF NOT EXISTS digest_schedules_due_idx ON digest_schedules (next_due_at)`,
		`CREATE INDEX IF NOT EXISTS digests_person_idx ON digests (tenant_id, (body->>'userId'), created_at DESC)`,
	}
	for _, stmt := range statements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate schema: %w", err)
		}
	}
	return nil
}
