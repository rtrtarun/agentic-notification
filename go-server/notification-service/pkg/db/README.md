# db

PostgreSQL connection and schema.

- `Connect(ctx, url, PoolConfig)` — pooled connection verified with a ping.
- `Migrate` — idempotent statements. `MigrateLocked` runs them in one transaction under `pg_advisory_xact_lock`, so replicas starting together migrate one at a time and a failure rolls back.

See also `dbtest` (`pkg/db/dbtest`): opens a migrated database for integration tests.

`dbtest.OpenIsolated` creates and drops a database for a test that must know every row (the role needs `CREATEDB`).

**Tenancy rule:** `tenant_id = 'default'` is the console workspace. Every console query on a table with `tenant_id` filters on it; `tenant_isolation_integration_test.go` inserts tenant rows with plain SQL and checks that no store shows, claims or changes them. Add a new store method to that test.

**40a-4b:** `events.title` and `events.body` (`TEXT NOT NULL DEFAULT ''`, owned by `pkg/event`) are the last two statements. `tenant_isolation_integration_test.go` also covers `delivery.Store.ClaimTenant`: it leases only tenant jobs, while `Claim` keeps its `tenant_id = 'default'` filter.

**40b-1:** the last three statements add `feedback.snooze_duration` and `feedback.task_id` (`TEXT NOT NULL DEFAULT ''`, owned by `pkg/feedback`) and the index `events_tenant_task_idx` on `events (tenant_id, recipient_id, (payload->>'taskId'), created_at DESC)` for the feedback attribution lookup (owned by `pkg/event`). `tenant_isolation_integration_test.go` writes a feedback row through `AddTenant` and checks the console store still lists only its own.

**40b-2:** `tenant_callbacks (tenant_id PRIMARY KEY, url, updated_at)` (owned by `pkg/callbacks`) is the last statement; one callback URL per tenant. The signing secret is a setting, not a column. Callback jobs live in `delivery_jobs` under tenant ids, so the existing tenant filters keep them out of the console.

**40b-3:** `action_tokens_used (token_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, used_at TIMESTAMPTZ NOT NULL DEFAULT NOW())` (owned by `pkg/actions`) is the last statement: one row per used action link, the SHA-256 of the token, never the token. The only lookup is the primary key; it is not a console table. The mark, the callback job and the feedback signal are written in one transaction.
