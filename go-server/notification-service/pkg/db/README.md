# db

PostgreSQL connection and schema.

- `Connect(ctx, url, PoolConfig)` — pooled connection verified with a ping.
- `Migrate` — idempotent statements. `MigrateLocked` runs them in one transaction under `pg_advisory_xact_lock`, so replicas starting together migrate one at a time and a failure rolls back. It also waits while an index build runs, because a schema statement queued behind a build blocks writes.
- `BuildIndexes` — makes the indexes of the large tables with `CREATE INDEX CONCURRENTLY`, outside the transaction, under the same lock. It removes and builds again an invalid index. `MigrateAll` runs both.

**Add an index on `events`, `event_trail` or `delivery_jobs` to `largeTableIndexes` (`indexes.go`), not to `Migrate`.** The index must not be unique, and no query may need it to be correct. The older indexes stay in `Migrate`; a deployed database has them already.

Do not keep a transaction open while you wait for the lock. `CREATE INDEX CONCURRENTLY` waits for the end of each transaction that runs a statement when it takes its snapshots, and the waiting transaction waits for the lock that the build holds. `acquireLock` tries the lock in a transaction of its own and ends it when the lock is not free.

Do not give a parameter to a query in the transaction that holds the lock. The driver then keeps a snapshot open, and the concurrent build waits for it for ever.

See also `dbtest` (`pkg/db/dbtest`): opens a migrated database for integration tests.

`dbtest.OpenBinary` is an isolated database with `binary_parameters=yes` on the connection. Each store that writes `JSONB` runs its contract on it also (finding MS5).

`dbtest.OpenIsolated` creates and drops a database for a test that must know every row (the role needs `CREATEDB`).

**Tenancy rule:** `tenant_id = 'default'` is the console workspace. Every console query on a table with `tenant_id` filters on it; `tenant_isolation_integration_test.go` inserts tenant rows with plain SQL and checks that no store shows, claims or changes them. Add a new store method to that test.

**40a-4b:** `events.title` and `events.body` (`TEXT NOT NULL DEFAULT ''`, owned by `pkg/event`) are the last two statements. `tenant_isolation_integration_test.go` also covers `delivery.Store.ClaimTenant`: it leases only tenant jobs, while `Claim` keeps its `tenant_id = 'default'` filter.

**40b-1:** two statements add `feedback.snooze_duration` and `feedback.task_id` (`TEXT NOT NULL DEFAULT ''`, owned by `pkg/feedback`). `largeTableIndexes` holds the index `events_tenant_task_idx` on `events (tenant_id, recipient_id, (payload->>'taskId'), created_at DESC)` for the feedback attribution lookup (owned by `pkg/event`). `tenant_isolation_integration_test.go` writes a feedback row through `AddTenant` and checks the console store still lists only its own.

**40b-2:** `tenant_callbacks (tenant_id PRIMARY KEY, url, updated_at)` (owned by `pkg/callbacks`) is the last statement; one callback URL per tenant. The signing secret is a setting, not a column. Callback jobs live in `delivery_jobs` under tenant ids, so the existing tenant filters keep them out of the console.

**40b-3:** `action_tokens_used (token_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, used_at TIMESTAMPTZ NOT NULL DEFAULT NOW())` (owned by `pkg/actions`) is the last statement: one row per used action link, the SHA-256 of the token, never the token. The only lookup is the primary key; it is not a console table. The mark, the callback job and the feedback signal are written in one transaction.

**40c-2:** the last three statements (owned by `pkg/learning`) add `learning_adjustments.origin` (`TEXT NOT NULL DEFAULT 'learned' CHECK (origin IN ('learned','app'))`) and `claimed_evidence` (`JSONB NOT NULL DEFAULT '{}'`), and the partial index `learning_adjustments_tenant_idx ON (tenant_id, status, updated_at DESC) WHERE tenant_id <> 'default'`. App suggestions are rows with a tenant other than `default` and origin `app`; who decided is in the existing `resolved_by`, so there is no `decided_by` column. Ids start with `ta-` and `scope_key` with `t` and the record separator `\x1e`, so the console's unfiltered upserts never meet them; the Java service takes the defaults and reads only `default`. `ListActiveApp` is a deliberate cross-tenant read, like the retention purge: it only builds the in-memory snapshot.

**43b:** the index `events_tenant_created_id_idx ON events (tenant_id, created_at DESC, id COLLATE "C" DESC)` (owned by `pkg/event`) is in `largeTableIndexes`.

**43d:** `largeTableIndexes` holds the indexes `events_merged_into_idx` (partial, `merged_into IS NOT NULL`), `events_repository_idx` on `events (tenant_id, repository, created_at DESC)` and `event_trail_at_idx` on `event_trail (at DESC)`.

**50b:** `agents (tenant_id, name, ...)` (owned by `pkg/agents`) is the statement before `schedule_leases`. `largeTableIndexes` holds `events_agent_idx` on `events (tenant_id, agent_name, created_at DESC) WHERE agent_name IS NOT NULL` (read by `pkg/event`).

**48d:** `schedule_leases (name TEXT PRIMARY KEY, holder, lease_until, last_run_at, updated_at)` (owned by `pkg/schedule`) is the last statement: one row for each scheduled job, shared by both services. It has no tenant column.

**49a lock time:** `lock_time_integration_test.go` measures how long a write waits during the index builds. It is off without `MIGRATION_LOCK_ROWS`. The results are in `docs/milestones/milestone-49.md`.

**46a query plan audit:** `audit_integration_test.go` has the build tags `integration` and `audit`. It seeds a database of its own with `testdata/audit_seed.sql` (200,000 events). Then it logs `EXPLAIN (ANALYZE, BUFFERS)` for the SQL that the repository methods send. It asserts nothing about the plans. CI compiles it with `go vet` and does not run it. Run it by hand with `go test -tags "integration audit" ./pkg/db -run TestAuditQueryPlans -v`. `testdata/audit_java_explain.sql` has the Java statements for `psql`. The results are in `docs/milestones/milestone-46.md`.
