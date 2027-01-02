# Milestone 43 plan: inbox, retention and the read path (finding F10)

Status: **approved by the owner 2026-12-05.** Roadmap entry: "Inbox and read-path optimization" (`docs/roadmap.md` numbers it 42). Build order: 43a to 43h, one PR each against `master`, stopping after each. Go reads move first (43b to 43e), then Java follows a design already proven in Go (43f to 43h), so nothing is built twice. Contract files 31 and 32 assume milestones 41 and 42 used 23 to 26.

**Before starting.** Phase 40a-4 adds tenants to the in-memory stores. Every new memory query method here must then filter the tenant too. If 40a-4 lands after a phase here, that phase's memory methods gain the filter in 40a-4.

## What exists today
- **Go retention:** an hourly purge, `DELETE FROM events WHERE created_at < $1`, for every tenant (a deliberate exception). It cascades to `notification_state` and `event_trail`. `EVENT_RETENTION` defaults to 90 days; `0` is off.
- **Go readers:** every one reads the newest 1000 workspace events through `event.Repository.List`:
  - the inbox (list, detail, mark-all-read, bulk, items for insights)
  - `/api/analytics` and `/api/activity`
  - `/events`, `GET /api/traces` and `GET /api/traces/{id}`
  - MCP `get_recent_events` and `explain_decision`, and `GET /api/explain/{id}`
  - feedback's event lookup, the digest generator, learning suggestions and tuning runs
  - `/api/integrations`
- **Java readers:** the same, through `listRecent(1000)`: `/events`, traces, MCP, explain, feedback lookup, digests, learning, tuning.
- **Java gaps:** no inbox; retention shown by `/api/policies` but not enforced.
- **Indexes:** `events (tenant_id, created_at DESC)`, `trace_id`, `thread_id`, `created_at`, `dedup_key`; `notification_state` by event id; `event_trail (event_id, at)`.

## Guardrails (every phase)
1. **The same answers for small data.** Every existing contract file passes unchanged. An equivalence test compares the old in-memory algorithm with the new SQL over generated data.
2. **The tenant filter everywhere.** Every new query carries `tenant_id = 'default'` (agents.md §4). The isolation tests (`tenant_isolation_integration_test.go`, `PostgresTenantIsolationTest`) gain one case per new query.
3. **The critical invariant holds.**
   - Digest queries exclude critical and merged events in SQL and again in code.
   - A critical event is always `critical` whatever override is stored.
   - Learning never counts critical feedback.
   - Retention only removes stored history and never runs in a request.
4. **Flat response time.** Keyset paging on `(created_at, id)` with matching indexes. Ids compare byte-wise (`COLLATE "C"`) in ordering, keyset predicates and indexes, so memory, PostgreSQL, Go and Java agree whatever the database collation.
5. **One cursor format** (`pkg/pagination`; Java's `Cursor`). Cursors already handed out keep working. Milestone 40d's in-app feed uses the same one.

## Phases
| Phase | Service | Scope |
|---|---|---|
| 43a | Java | Event retention |
| 43b | Go | F10, part 1: event by id, by ids, keyset page (`/events`, MCP, explain, feedback, learning, tuning) |
| 43c | Go | F10, part 2: traces, digests, integrations |
| 43d | Go | F10, part 3: the inbox in SQL |
| 43e | Go | F10, part 4: analytics and activity as SQL aggregates; `List` removed; benchmarks |
| 43f | Java | F10 for every existing Java reader |
| 43g | Java | Inbox reads (`/api/notifications`, detail) and analytics on SQL (`40-inbox.json`) |
| 43h | Java | Inbox actions (`41-inbox-actions.json`) |

---

## Phase 43a: event retention in Java

### 1. Goals
Java deletes events older than `EVENT_RETENTION` (default 90 days; `0` off), once at start and then hourly, with Go's SQL. This closes the "shown but not enforced" gap.

### 2. Architecture decisions
- `Ports.EventPurger.deleteOlderThan(cutoff)` is implemented by `PostgresEventRepository` only. The memory store has none, as in Go.
- `application/Retention` runs on its own daemon `ScheduledExecutorService` with an injected clock. It logs the deleted count and keeps going after an error.
- The purge covers every tenant, a deliberate exception already listed in agents.md §4. The foreign-key cascade removes inbox state and trail. Feedback, digests and delivery jobs keep their rows, as in Go.
- Two services purging one database is safe (the `DELETE` is idempotent). The runbook mentions it.

### 3. Database changes
None (`events_created_at_idx` exists). **Java:** nothing.

### 4. APIs
None. `GET /api/policies` is unchanged and now true.

### 5. Folder changes
- **Java:** new `application/Retention.java`; changes to `application/Ports.java`, `infrastructure/PostgresEventRepository.java`, `Main.java`; tests.
- **Docs:** `java-service.md`, `implementation-sync.md`, `deployment.md`, new `milestone-43.md`, `CHANGELOG.md`.

### 6. Risks
- **A long delete on a big table.** Mitigation: the same single statement as Go; batching for both services is a question below (or milestone 46).
- **A redelivered webhook older than the retention period is processed again** (its id is gone). Same as Go; documented.
- **Purging audit history of critical events.** Same as Go; see the question.

### 7. Tests
- **Unit:** runs at start and hourly with a fake clock; `0` doesn't start it; an error is logged and the next run happens; stop.
- **Integration (Java PostgreSQL):** old rows deleted, recent kept; a tenant row deleted (deliberate); inbox state and trail cascade. A row purged by Java is gone for Go.
- **Contract:** all files unchanged.
- **Critical path:** with a purger that blocks, a critical webhook is delivered inline promptly (retention never runs on the request path).

### 8. Acceptance criteria
- [ ] Java purges as Go does, proved by the PostgreSQL tests.
- [ ] The invariant test passes; coverage at least 80 percent; docs updated.

### Open questions (43a)
1. Should critical events be kept longer than the retention period, for audit? That would be a change in both services.
2. Batch large deletes now, in both services, or in milestone 46?

---

## Phase 43b: Go F10, part 1 (lookups and keyset lists)

### 1. Goals
The callers below no longer read a 1000-event window, so events older than the newest 1000 become reachable through them:
- `/events` (with `traceId`)
- MCP `get_recent_events`
- `GET /api/explain/{id}` and MCP `explain_decision`
- feedback's event lookup
- learning suggestions and tuning runs

### 2. Architecture decisions
- `event.Repository` gains:
  - `Get(ctx, id)`, returning a new `ErrNotFound` for an unknown id or another tenant's;
  - `GetMany(ctx, ids)`, chunked at 1000 ids per `id = ANY($1)`;
  - `Page(ctx, PageQuery{TraceID, Before *pagination.Cursor, Limit})`, newest first, keyset `(created_at, id COLLATE "C") < ($1, $2)`, `LIMIT n+1` for "more".
- Learning and tuning read their bounded feedback first, then `GetMany` the referenced events.
- `List` stays for the readers moved in 43c to 43e.
- **Memory implementations** follow the same rules. One store contract runs on memory and on PostgreSQL (persistence paradigm, agents.md §5).
- **Behaviour change for large data only:** learning now counts feedback about events outside the newest 1000. That is the point of F10.

### 3. Database changes
- Go migration (owner `pkg/event`): `CREATE INDEX IF NOT EXISTS events_tenant_created_id_idx ON events (tenant_id, created_at DESC, id COLLATE "C" DESC)`.
- It is built inside the migration transaction, so writes wait during the build; it's a one-time cost at upgrade, measured on 100k rows and noted in the runbook.
- **Java:** nothing; it benefits once it uses the same queries (43f).

### 4. APIs
No shape or status changes. `/events` keeps 200; 400 `limit must be a whole number from 1 to 500`; 400 `cursor is not valid; use the nextCursor from a previous page`; 401; 405; 500. Old cursors stay valid.

### 5. Folder changes
- **Go:** `pkg/event` (`repository.go`, `postgres_repository.go`, new `query_contract_test.go`, `postgres_query_integration_test.go`, README); callers in `pkg/server` (`handlers.go`, `mcp_handlers.go`, `feedback_handlers.go`, `attention_handlers.go`), `pkg/learning`; `pkg/db/migrate.go`; `pkg/db/tenant_isolation_integration_test.go`.
- **Docs:** `milestone-43.md`, `implementation-sync.md` (F10 progress), `CHANGELOG.md`.

### 6. Risks
- **Tie order differing between memory and PostgreSQL.** Mitigation: `COLLATE "C"` plus contract cases with equal times.
- **A missed tenant filter.** Mitigation: an isolation case per method.
- **Learning results changing on large deployments.** Mitigation: documented, and nothing changes without an admin's approval (milestone 38 guardrail).

### 7. Tests
- **Unit (store contract on memory):**
  - `Get` found, missing, other tenant; `GetMany` mixed.
  - `Page` order, ties, cursor boundaries (no skipped or repeated rows), the trace filter, limits.
- **Integration (`-tags integration`):**
  - The same contract on PostgreSQL.
  - 1,500 events: the oldest reached by following `/events` cursors; explaining it works; MCP returns it under `traceId`.
  - Feedback on an event beyond 1000 is counted by learning.
  - The isolation cases.
  - `BenchmarkPage` at 1k, 10k and 100k.
- **Equivalence:** for 300 events, every `/events` page equals the old algorithm's.
- **Contract:** all files unchanged.
- **Critical path:** with events loaded by `GetMany`, critical feedback is still never learned from (existing invariant tests run against the new store).

### 8. Acceptance criteria
- [ ] Every caller above uses the new methods, and none reads `List`.
- [ ] Older events are reachable (integration test); contract files unchanged.
- [ ] Benchmark flat across sizes for `Page`.
- [ ] Coverage at least 80 percent; docs updated.

### Open questions (43b)
1. Accept that learning and tuning count all retained feedback events, not only the newest 1000?

---

## Phase 43c: Go F10, part 2 (traces, digests, integrations)

### 1. Goals
- `GET /api/traces` and `GET /api/traces/{id}` show whole runs, including steps older than the newest 1000.
- Digests see every held event since the last digest.
- `/api/integrations` counts every retained GitHub event.

### 2. Architecture decisions
- **Traces:**
  - `RecentTraceIDs(ctx, limit)` orders by `MAX(created_at) DESC, trace_id COLLATE "C" ASC`, which is `traces.Group`'s order.
  - `TraceSteps(ctx, ids)` loads those runs; the pure `traces.Group` and `traces.Find` are unchanged.
- **Digests:** `Held(ctx, from, to, limit)` returns events that are not critical, not merged, with status `digest`, `delayed` or `budget_exceeded`, and `created_at` in `(from, to]`, oldest first. The limit is `maxDigestEvents` (500). Personal digests apply their exclusion after the query.
- **Integrations:** `SourceSummary(ctx, source, topN)` returns the total, the last event, and the top event types with count descending, then name in byte order.

### 3. Database changes
Go migration, additive:
- `events_trace_steps_idx ON events (tenant_id, trace_id, created_at) WHERE trace_id IS NOT NULL`
- `events_held_idx ON events (tenant_id, created_at) WHERE decision_status IN ('digest','delayed','budget_exceeded') AND merged_into IS NULL AND attention_class <> 'critical'`
- `events_source_idx ON events (tenant_id, source, created_at DESC)`

**Java:** nothing.

### 4. APIs
No changes:
- `GET /api/traces`: 200; 400 `limit must be between 1 and 100`.
- `GET /api/traces/{id}`: 200; 404 `trace not found`; 404 `not found`.
- Digests and integrations unchanged.

### 5. Folder changes
- **Go:** `pkg/event`; `pkg/server/agent_handlers.go`, `channels_handlers.go` (integrations); `pkg/attention/digest.go`; `pkg/db/migrate.go`; tests.
- **Docs:** as 43b.

### 6. Risks
- **A very long run.** Mitigation: see the question about a step cap.
- **Personal-digest exclusion after a 500-row limit can leave fewer than 500 events in a digest.** Mitigation: documented; it only arises with more than 500 held events.

### 7. Tests
- **Unit:** store contract cases for each method; trace tie order; held filters; source summary ties.
- **Integration (`-tags integration`):** a run whose first step is older than the newest 1000 is shown whole; a digest includes a held event beyond the window; isolation cases; benchmarks.
- **Equivalence:** the old versus new trace lists and digests for small data.
- **Contract:** files 13 and 16 unchanged.
- **Critical path:** a row inserted by SQL as critical with status `digest` never appears in a digest (SQL and code both filter it out).

### 8. Acceptance criteria
- [ ] Whole runs and every held event are visible beyond the window.
- [ ] Contract unchanged; benchmarks flat.
- [ ] Coverage at least 80 percent; docs updated.

### Open questions (43c)
1. Cap the steps returned for one trace (for example 1000, with a `truncated` flag), or return all? A flag is a change to both services and the contract.

---

## Phase 43d: Go F10, part 3 (the inbox in SQL)

### 1. Goals
`/api/notifications` lists, filters, sorts, counts and pages over every retained workspace event in SQL. Detail, mark-all-read and bulk read only what they need. The answers match today's for small data.

### 2. Architecture decisions
- **A new `inbox.Store` interface,** defined in `pkg/inbox`, replacing `load()`:
  - `Page(ctx, Query, now)` is one query over `events e LEFT JOIN notification_state s`:
    - workspace events only, deleted states excluded;
    - `level` and `outcome` as `CASE` expressions identical to `LevelOf` and `OutcomeOf`, with critical first;
    - filters for priority, outcome, read, archived, source and repository (case-insensitive equality), from and to, and merged repeats left out unless asked for;
    - text: every term must appear in the lower-cased search text, with `%` and `_` escaped;
    - sorts newest, oldest, priority, lowest and updated (`GREATEST(created_at, s.updated_at)`);
    - numbered pages by `OFFSET`, as today; the cursor by keyset (newest-first only, as today);
    - `total` exact; `repeatCount` from `merged_into`.
  - `Counts(ctx, now)` is one aggregate with `FILTER` clauses.
  - `Get(ctx, id)` loads the event, state, trail, and up to 10 related events (thread, dedup key or repository, newest first).
  - `MarkAllRead(ctx, now)` is one `INSERT ... SELECT ... ON CONFLICT (event_id) DO UPDATE` over unread, unarchived workspace events, returning the count.
  - Bulk applies per id, as now.
- **Memory implementation:** today's algorithm moved behind the interface. It is the oracle for the equivalence test.
- **Text search** stays a scan with no extension (question 3).

### 3. Database changes
Go migration, additive:
- `events_merged_into_idx ON events (merged_into) WHERE merged_into IS NOT NULL`
- `events_repository_idx ON events (tenant_id, repository, created_at DESC)`
- `event_trail_at_idx ON event_trail (at DESC)`

**Java:** nothing.

### 4. APIs
No shape or status change; the console needs no change.
- **`GET /api/notifications`:**
  - 200 `{items, total, page, pageSize, nextCursor?, counts}`
  - 400 with each message:
    - `q is too long`
    - `sort must be one of newest, oldest, priority, lowest, updated`
    - `unknown priority "x"` and `unknown outcome "x"`
    - `read must be true or false` and `archived must be true or false`
    - `from must be an RFC 3339 time` and `to must be an RFC 3339 time`
    - `page must be a whole number from 1 to 1000000` and `pageSize must be a whole number from 1 to 100`
    - `invalid request: cursor paging needs the newest-first sort` and `invalid request: the cursor is not valid`
  - 401; 405 (`Allow: GET`); 500; 503 `inbox is not available`
- **Detail and actions:** unchanged (see 43g and 43h for the full list).
- **Visible difference for large data only:** `total` and `counts` cover every retained event.

### 5. Folder changes
- **Go:** `pkg/inbox` (new `store.go`, `memory_store.go`, `postgres_store.go`, `store_contract_test.go`, `postgres_store_integration_test.go`, `equivalence_integration_test.go`; `service.go` slimmed; README); `pkg/server/inbox_handlers.go` (wiring only); `pkg/db/migrate.go`; isolation test.
- **Docs:** `milestone-43.md`, `implementation-sync.md`, `pkg/inbox/README.md` (the "Window" paragraph removed), `CHANGELOG.md`.

### 6. Risks
- **SQL drifting from `LevelOf` and `OutcomeOf`.** Mitigation: a seeded equivalence test of 500 events with random states, over every filter, sort and page combination, comparing JSON answers.
- **Total, counts and text search are linear.** Mitigation: exact aggregates measured at 100k events against an agreed limit (question 1 and 43e).
- **Deep `OFFSET` pages.** Mitigation: the console's pages are shallow; cursor paging stays available.
- **A tenant event id in a console action.** Mitigation: 404 and nothing written (isolation test).

### 7. Tests
- **Unit:** the store contract on memory.
- **Integration (`-tags integration`):** the contract on PostgreSQL; the equivalence test; older events listed and counted; isolation (a tenant event's id in `PATCH` gives 404 with no state row); benchmarks for `Page` and `Counts`.
- **Contract:** all files unchanged.
- **Critical path:** a critical event with a stored `priority_override` of `low` still lists as `critical` and sorts first; the `low` filter never returns it.

### 8. Acceptance criteria
- [ ] The equivalence test passes.
- [ ] Inbox items older than the newest 1000 are listed.
- [ ] Contract unchanged; benchmarks within the agreed limit.
- [ ] Coverage at least 80 percent; docs updated.

### Open questions (43d)
1. Exact `total` and `counts` (one aggregate, linear but cheap), or capped (for example "1000+")?
2. Keep `OFFSET` for numbered pages (the console uses them), or move the console to cursor paging later?
3. Text search: a scan (recommended now), or the `pg_trgm` extension with an index? The extension is new database infrastructure and must exist on managed PostgreSQL such as Neon.

---

## Phase 43e: Go F10, part 4 (analytics and activity; `List` removed)

### 1. Goals
- `/api/analytics` is computed by SQL aggregates over the whole range.
- `/api/activity` reads the newest arrivals and actions directly.
- `event.Repository.List` and `DefaultListLimit` are removed.
- Benchmarks show flat response times.

### 2. Architecture decisions
- **A new `insights.Store`:**
  - PostgreSQL computes totals (with `FILTER`), the series (bucketed by epoch arithmetic, avoiding `date_bin`'s PostgreSQL 14 floor), the top lists (`ORDER BY count DESC, name COLLATE "C"`), and the attention summary, with the median matching Go's `median` exactly.
  - The memory implementation is today's `Analyze` over memory items.
- **Activity:** `Page` (newest N) plus `RecentTrail(N)`, merged by the pure `BuildActivity`.
- **`List` removed** once no caller remains. A compile error is the proof.
- **Benchmarks:** every F10 endpoint at 1k, 10k and 100k events on PostgreSQL 16, recorded in the milestone record.

### 3. Database changes
None beyond 43b to 43d (the aggregates use `events_tenant_created_id_idx`). **Java:** nothing.

### 4. APIs
No change:
- `GET /api/analytics`: 200; 400 `range must be 24h, 7d or 30d`; 401; 405; 500; 503.
- `GET /api/activity`: 200; 400 (both limit messages); 401; 405; 500; 503.

### 5. Folder changes
- **Go:** `pkg/insights` (`store.go`, `postgres_store.go`, contract and integration tests); `pkg/event` (`List` removed); `pkg/server` wiring.
- **Docs:** `milestone-43.md` (benchmark table), `implementation-sync.md` (F10 closed for Go), `architecture.md` (read path), `pkg/insights/README.md`, `CHANGELOG.md`.

### 6. Risks
- **Median or rounding differing from Go.** Mitigation: equivalence over seeded data, including even counts and `null`.
- **Bucket edges and time zones.** Mitigation: UTC only, with tests at bucket boundaries.

### 7. Tests
- **Unit:** the store contract on memory.
- **Integration (`-tags integration`):** PostgreSQL contract; equivalence with `Analyze`; a 30-day range beyond 1000 events; isolation; benchmarks.
- **Contract:** files unchanged (including `31-analytics.json`).
- **Critical path:** `openCritical` and the critical totals ignore overrides; read-only.

### 8. Acceptance criteria
- [ ] No Go code reads a fixed event window.
- [ ] Every F10 endpoint is benchmarked, with p95 within the agreed limits at 100k events and roughly flat from 1k (question 1).
- [ ] Contract unchanged; coverage at least 80 percent; docs updated.

### Open questions (43e)
1. Latency limits for "flat". Proposed, at 100k workspace events on CI PostgreSQL 16: p95 at most 100 ms for list and page calls, and at most 300 ms for 30-day analytics and inbox counts.

---

## Phase 43f: Java F10 for existing readers

### 1. Goals
Every Java reader stops using `listRecent(1000)`: `/events`, traces, MCP recent and explain, explain, feedback lookup, digests, learning and tuning. It uses 43b's and 43c's queries with the same SQL, ordering and tenant filter. (Java has no integrations page.)

### 2. Architecture decisions
- `Ports.EventRepository` gains `get`, `getMany`, `page`, `recentTraceIds`, `traceSteps` and `held`, in memory (with `COLLATE "C"` order, meaning plain `String.compareTo` on ASCII ids) and in PostgreSQL.
- The `Learning`, `Tuning` and `Digests` constructors take the narrow lookups instead of a `Supplier<List<Event>>`.
- `listRecent` stays only for 42c's analytics source until 43g.

### 3. Database changes
None (43b and 43c's indexes exist). **Java:** nothing.

### 4. APIs
No changes. The Java statuses equal Go's, as in contract files 06, 13, 14, 15, 16 and 17.

### 5. Folder changes
- **Java:** `application/Ports.java`, `Learning.java`, `Tuning.java`, `Digests.java`; `infrastructure/InMemoryEventRepository.java`, `PostgresEventRepository.java`; `interfaces/HttpApi.java`, `AgentApi.java`, `McpApi.java`; `Main.java`; tests including a shared-database test.
- **Docs:** `java-service.md` (the "Known behaviours" F10 line removed), `implementation-sync.md`, `CHANGELOG.md`.

### 6. Risks
- **Java and Go ordering differing on a shared database.** Mitigation: a shared-database test where Go and Java write events with equal times and both `/events` page sequences are identical.
- **Constructor churn.** Mitigation: wiring only in `Main` and `ContractTest`.

### 7. Tests
- **Unit:** the Java store contract mirrors Go's cases.
- **Integration (Java PostgreSQL):** the same with 1,500 events; isolation cases in `PostgresTenantIsolationTest`; shared-database ordering.
- **Contract:** all files pass unchanged.
- **Critical path:** existing `SacredInvariantTest` cases run with the new store (learning never counts critical; digests never include critical, including a critical row with status `digest` inserted by SQL).

### 8. Acceptance criteria
- [ ] No Java reader except the analytics source uses a fixed window.
- [ ] Older events are reachable; contract unchanged.
- [ ] Coverage at least 80 percent; docs updated.

### Open questions (43f)
None beyond the milestone-level ordering question.

---

## Phase 43g: Java inbox reads and analytics on SQL

### 1. Goals
- `GET /api/notifications` (list with filters, sorts, numbered and cursor pages, counts) and `GET /api/notifications/{id}` (detail with reconstructed trail and related events) in Java, on 43d's SQL.
- Java's analytics and activity move to 43e's SQL aggregates, and `listRecent` is removed.

### 2. Architecture decisions
- **`application/Inbox`** ports the `pkg/inbox` service read side, behind `Inbox.Store`. The memory and PostgreSQL implementations use Go's SQL text.
  - It extends 42c's read-only state reader.
  - Query parsing copies Go's quirks: `strconv.ParseBool`'s accepted words (`1`, `t`, `T`, `TRUE`, `true`, `True` and the false forms), RFC 3339 as Go's `time.Parse` accepts it, and comma lists trimmed.
- **`interfaces/InboxApi`** is the router for the paths below; it decodes, calls one method and encodes.
- **No live stream:** Java has no `/api/stream`.
- **Contract:** `40-inbox.json` is written and run against Go first. Java can't write state yet, so it uses events only.

### 3. Database changes
None. **Java:** reads `notification_state` and `event_trail` (Go-owned).

### 4. APIs
- **`GET /api/notifications`:** 200, and every 400 message listed in 43d; 401; 405 with `Allow: GET`; 500; 503 `inbox is not available`.
- **`GET /api/notifications/{id}`:**
  - 200 `{item, trail, related}`
  - 404 `notification not found` (unknown, deleted or another tenant's)
  - 405 `method not allowed` with `Allow: GET, PATCH, DELETE`
  - 401; 500
- **Any deeper unknown path:** 404 `not found`.
- **`GET /api/analytics` and `GET /api/activity`:** unchanged from 42c.

### 5. Folder changes
- **Java:** new `application/Inbox.java`, `infrastructure/InboxStores.java`, `interfaces/InboxApi.java`; changes to `application/Insights.java`, `Ports.java`, `HttpApi.java`, `Main.java`; `listRecent` removed; tests.
- **Contract:** `docs/contract/40-inbox.json`.
- **Docs:** `java-service.md`, `implementation-sync.md`, `CHANGELOG.md`.

### 6. Risks
- **Parsing quirks.** Mitigation: contract steps for each accepted and refused form.
- **The size of the port.** Mitigation: reads only; actions follow in 43h.

### 7. Tests
- **Unit:** Go's `inbox/service_test` read cases ported; query parsing table; level and outcome.
- **Integration (Java PostgreSQL):** the store contract; Go's equivalence fixtures; isolation (a tenant id gives 404); a state row written by Go shows in Java's list.
- **Contract:** `40-inbox.json` covers every list filter, sort, page and cursor case, every 400 message, detail, 404, 405 with `Allow`, and auth. It passes in both runners; all other files unchanged.
- **Critical path:** a critical event with a stored override lists as critical and first (read-only).

### 8. Acceptance criteria
- [ ] `40-inbox.json` passes in both; Java's analytics answers are unchanged (file 31) on the SQL source.
- [ ] No fixed window remains in Java.
- [ ] Coverage at least 80 percent; docs updated.

### Open questions (43g)
1. Accept that Java's inbox has no live stream? The console still isn't wired to Java (no CORS), so only same-origin use sees it.

---

## Phase 43h: Java inbox actions

### 1. Goals
Java changes inbox state exactly as Go does, with a trail entry for every action except read and unread. Reading an item records an `opened` feedback signal, as Go does.

### 2. Architecture decisions
- Ports `apply` and `bulk` (at most 100 ids, each result separate) and `markAllRead` from `pkg/inbox`. Writes go to `notification_state` (upsert on `event_id`) and `event_trail`, only after the event is found in tenant `default`.
- `PATCH` with `read: true` calls `Feedback.Service` to record `opened`.
- Snooze takes 1 minute to 30 days. A critical event can't be reprioritised, but it can be read, archived, snoozed, acknowledged or resolved; those are display choices made after delivery, never a change to delivery, as in Go.

### 3. Database changes
None. **Java:** writes `notification_state` and `event_trail`, which Go owns and already has (milestone 15). No DDL.

### 4. APIs
- **`PATCH /api/notifications/{id}`** with `{read?, archived?, priority?}`:
  - 200 detail
  - 400: `invalid request payload`; `nothing to change: send read, archived or priority`; `invalid request: critical events cannot be reprioritised`; `invalid request: priority must be high, normal or low`
  - 401; 403 `missing or invalid csrf token` (session)
  - 404 `notification not found`
  - 413 `request body too large`
  - 500
- **`DELETE /api/notifications/{id}`:** 204; 404; 401; 403; 500.
- **`POST /api/notifications/{id}/acknowledge` and `/resolve`:** 200 detail; 404; 405 with `Allow: POST`; 401; 403; 500.
- **`POST /api/notifications/{id}/snooze`** with `{minutes}` or `{until}`:
  - 200
  - 400: `send minutes or until`; `until must be an RFC 3339 time`; `invalid request: snooze must be between 1 minute and 30 days`
  - 404; 405; 413
- **`POST /api/notifications/{id}/<other>`:** 404 `not found`.
- **`POST /api/notifications/bulk-actions`** with `{ids, action, minutes?, priority?}`:
  - 200 `{results:[{id, ok, error?}]}`
  - 400: `unknown action "x"`; `invalid request: ids must hold 1 to 100 entries`; `send minutes or until`
  - 405 with `Allow: POST`; 413
- **`POST /api/notifications/mark-all-read`:** 200 `{changed}`; 405 with `Allow: POST`; 500.

### 5. Folder changes
- **Java:** `application/Inbox.java`, `infrastructure/InboxStores.java` (writes), `interfaces/InboxApi.java`, `Main.java`; tests.
- **Contract:** `docs/contract/41-inbox-actions.json`.
- **Docs:** `java-service.md` (inbox moves to "what it does"), `implementation-sync.md` (inbox and retention rows: Java yes; F10 closed), `roadmap.md` status, `milestone-43.md`, `CHANGELOG.md`.

### 6. Risks
- **Writing state for another tenant's event.** Mitigation: the lookup runs before the write; an isolation test asserts no row is written.
- **Two services writing one state row.** Mitigation: an upsert on the primary key; a shared-database test of a read in Java followed by an archive in Go.
- **Feedback double-recording on repeated reads.** Mitigation: copy Go's rule exactly, and test it.

### 7. Tests
- **Unit:** Go's action cases ported (each action, trail entries, critical reprioritise refused, snooze limits, bulk mixed results, mark-all-read count skipping read and archived).
- **Integration (Java PostgreSQL):** the store contract for writes; isolation; the shared-database round trip.
- **Contract:** `41-inbox-actions.json` covers every action, every refusal message and status, states visible in the list and counts afterwards, and analytics `unread` and `readCount` moving after reads. Written against Go first; passes in both.
- **Critical path:** `PATCH {priority:"low"}` on a critical event gives 400 and nothing is written. A bulk priority over mixed ids reports an error for the critical one only. Inbox actions never touch delivery or the pipeline.

### 8. Acceptance criteria
- [ ] Java's inbox answers and writes exactly as Go's, proved by files 31 and 41.
- [ ] Tenant rows are never read or written.
- [ ] F10 is closed in both services (`implementation-sync.md`).
- [ ] Coverage at least 80 percent; docs updated; milestone 43 record complete.

### Open questions (43h)
1. Should a person's `opened` signal from Java's inbox count for learning exactly as Go's does? Recommended: yes, for parity.

---

## Owner decisions (2026-12-05)

### Cross-cutting owner decisions (2026-12-05)
| Topic | Decision |
|---|---|
| Order against milestone 40 | Milestones 41 to 43 start only after 40a-4 to 40d-2 are complete: no contract renumbering mid-flight, no merge churn on `contract_test.go`, `migrate.go` or the in-memory tenant filters |
| Metrics scope | Whole deployment, all tenants, no tenant label. `DeliveryStore.Depth` / `depth()` is recorded in `agents.md` section 4 as a deliberate exception to the workspace tenant filter (in 42a). `tenant_id` is never a metric label |
| Prometheus and Grafana | Dashboard JSON and scrape config only, no new Compose containers before milestone 49; a test checks every query in `deploy/grafana/attention-overview.json` uses a metric documented in `docs/metrics.md` |
| Inbox `total` and `counts` | Exact, one indexed `FILTER` aggregate |
| Inbox text search | Plain `ILIKE` / `LOWER(...) LIKE` scan with `%` and `_` escaped; no `pg_trgm` |
| "Flat" latency | At 100k workspace events on CI PostgreSQL 16: at most 100 ms p95 for keyset list, page and lookup; at most 300 ms p95 for 30-day `/api/analytics` aggregates and inbox `Counts` |

Contract files are numbered after milestone 40's 19 to 27: `28-sms.json` (41a), `29-channels.json` (41d), `30-metrics.json` (42a, 42b), `31-analytics.json` (42c), `40-inbox.json` (43g), `41-inbox-actions.json` (43h). File 32 is not used.

### Owner decisions on the open questions (2026-12-05)
- **43a Q1** No longer retention for critical events now; uniform retention as in Go. Tiered audit retention belongs to milestone 46.
- **43a Q2** Batched deletes deferred to milestone 46; 43a matches Go's single-statement purge.
- **43b Q1** Learning and tuning read all feedback within `LEARNING_LOOKBACK`.
- **43c Q1** Traces return all steps, no cap and no `truncated` flag; API and contract shapes unchanged.
- **43d Q1** Exact `total` and `counts`.
- **43d Q2** `OFFSET` kept for numbered pages alongside the keyset `cursor`.
- **43d Q3** Plain scan, no `pg_trgm`.
- **43e Q1** Latency limits approved: 100 ms and 300 ms p95 at 100k events.
- **43g Q1** No `/api/stream` SSE in Java.
- **43h Q1** Java inbox `opened` feedback counts for learning, as in Go.

### Technical fixes folded in (owner, 2026-12-05)
- **43d, related events without `OR`.** `inbox.Store.Get` finds related workspace events as a `UNION` of up to three bounded index probes (`LIMIT 10` each, one per non-empty `thread_id`, `dedup_key`, `repository`, each with `tenant_id = 'default' AND id <> $1`), wrapped in `ORDER BY created_at DESC, id COLLATE "C" DESC LIMIT 10`, instead of `thread_id = $2 OR dedup_key = $3 OR repository = $4`.
- **43d, 43e, 43g, 64-bit arithmetic.** `LIMIT` and `OFFSET` are bound, and `COUNT(*)` and epoch-bucket values scanned, as `int64` in Go and `long` in Java: `page` up to 1,000,000 times `pageSize` up to 100 gives offsets up to 100,000,000.
