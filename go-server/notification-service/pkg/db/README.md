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

**48d:** `schedule_leases (name TEXT PRIMARY KEY, holder, lease_until, last_run_at, updated_at)` (owned by `pkg/schedule`) is the last statement: one row for each scheduled job, shared by both services. It has no tenant column.

**40b-3:** `action_tokens_used (token_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, used_at TIMESTAMPTZ NOT NULL DEFAULT NOW())` (owned by `pkg/actions`) is the last statement: one row per used action link, the SHA-256 of the token, never the token. The only lookup is the primary key; it is not a console table. The mark, the callback job and the feedback signal are written in one transaction.

**40c-2:** the last three statements (owned by `pkg/learning`) add `learning_adjustments.origin` (`TEXT NOT NULL DEFAULT 'learned' CHECK (origin IN ('learned','app'))`) and `claimed_evidence` (`JSONB NOT NULL DEFAULT '{}'`), and the partial index `learning_adjustments_tenant_idx ON (tenant_id, status, updated_at DESC) WHERE tenant_id <> 'default'`. App suggestions are rows with a tenant other than `default` and origin `app`; who decided is in the existing `resolved_by`, so there is no `decided_by` column. Ids start with `ta-` and `scope_key` with `t` and the record separator `\x1e`, so the console's unfiltered upserts never meet them; the Java service takes the defaults and reads only `default`. `ListActiveApp` is a deliberate cross-tenant read, like the retention purge: it only builds the in-memory snapshot.

**43b:** the last statement (owned by `pkg/event`) adds the index `events_tenant_created_id_idx ON events (tenant_id, created_at DESC, id COLLATE "C" DESC)`. The migration builds it in its transaction, so writes wait during the build. The build occurs one time.

**43d:** the last three statements (owned by `pkg/inbox`) add the indexes `events_merged_into_idx` (partial, `merged_into IS NOT NULL`), `events_repository_idx` on `events (tenant_id, repository, created_at DESC)` and `event_trail_at_idx` on `event_trail (at DESC)`.

**46a query plan audit:** `audit_integration_test.go` has the build tags `integration` and `audit`. It seeds a database of its own with `testdata/audit_seed.sql` (200,000 events). Then it logs `EXPLAIN (ANALYZE, BUFFERS)` for the SQL that the repository methods send. It asserts nothing about the plans. CI compiles it with `go vet` and does not run it. Run it by hand with `go test -tags "integration audit" ./pkg/db -run TestAuditQueryPlans -v`. `testdata/audit_java_explain.sql` has the Java statements for `psql`. The results are in `docs/milestones/milestone-46.md`.
