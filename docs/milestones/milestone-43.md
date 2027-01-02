# Milestone 43: inbox and read path

Plan: [milestone-43-plan.md](milestone-43-plan.md) (approved 2026-12-05). Phases 43a to 43h, one PR each.

This record describes phases 43a, 43b, 43c, 43d and 43e. It does not record the status of the other phases.

| Phase | Scope | Status |
|---|---|---|
| 43a | Java event retention | merged (PR #84) |
| 43b | Go, finding F10, part 1: event by id, by ids and keyset page | merged (PR #75) |
| 43c | Go, finding F10, part 2: traces, digests, integrations | merged (PR #91) |
| 43e | Go, finding F10, part 4: analytics and activity in SQL; `List` removed | built, PR open |

## Phase 43a: what was built

**Goal.** `GET /api/policies` showed a retention period, but the Java service did not apply it. Now it does.

**Behaviour.**
- The Java service deletes events older than `EVENT_RETENTION` (default 90 days). It does this at the start, then each hour.
- `0` turns retention off. A service without `DATABASE_URL` deletes nothing.
- It logs the number of deleted events. After an error it logs the cause and tries again one hour later.

**Decisions.**
- Uniform retention for all attention classes, as in Go (43a Q1). Longer retention for `critical` events belongs to milestone 46.
- One `DELETE` statement, as in Go (43a Q2). Batched deletes belong to milestone 46.
- The purge covers all tenants. [agents.md](../../agents.md) section 4 lists this exception.
- The statement has a time limit of one hour. The Go service sets no time limit.
- The Java service now accepts a bare `0` for `EVENT_RETENTION`, as Go does. Other Java duration settings still need a unit.

**Code.** `Ports.EventPurger`, `application/Retention`, `PostgresEventRepository.deleteOlderThan`, `Config` and `Main`. `k8s/java/configmap.yaml` sets `EVENT_RETENTION` to the Go value.

**Database changes.** None. The index `events_created_at_idx` exists.

**API changes.** None.

**Risks.**
- On a shared database, a Java service deletes by its own `EVENT_RETENTION`. If Go has `0` or a longer period, set the same value in Java before the upgrade.
- A long delete on a large table holds one database connection. It does not stop new events.

**Tests.**
- `RetentionTest`: start, the one hour interval, an error, stop, and the two cases with no retention.
- `SacredInvariantTest`: a purge that never ends does not delay a `critical` event.
- `PostgresEventRepositoryTest`: old rows go, recent rows stay, a tenant row goes, inbox state and trail go with their event.
- `InfrastructureTest`: the value `0`, and no purge for the memory store.
- No contract step, because retention has no HTTP behaviour. The contract files did not change.
- Offline: 538 tests, 5 skipped, 91.8 percent of lines. With PostgreSQL 16 and Redis 7: 578 tests, none skipped, 95.4 percent of lines.

## Review checklist (43a)
- [ ] The Java purge is the Go statement.
- [ ] The two services on one database have the same `EVENT_RETENTION`.
- [ ] The invariant test and the PostgreSQL test pass in CI.

## Phase 43b: what was built

**Behaviour.** These callers no longer read the newest 1,000 events. They reach events of any age.

| Caller | Read |
|---|---|
| `GET /events` and `GET /api/events`, with `traceId` | `Page` |
| MCP `get_recent_events` | `Page` |
| `GET /api/explain/{id}` and MCP `explain_decision` | `Get` |
| The event lookup of `POST /feedback` | `Get` |
| Learning suggestions | `GetMany` |
| Tuning runs | `GetMany` for the feedback, `Page` for the impact estimate |

- Response shapes and status codes do not change. Old cursors stay valid.
- Events with the same time are ordered by the bytes of the id. The memory store and PostgreSQL give the same order in all database collations.
- **Change for large data.** Learning and tuning now count all feedback in the `LEARNING_LOOKBACK` window (owner decision 43b Q1). An admin must still approve each change.
- The impact estimate of a tuning run uses only the newest 1,000 events, as before. A proposal from old feedback only can show that it replayed no events.
- `events_read` of a run now includes the old events that the run read by id.

**Code.** `pkg/event` (`Get`, `GetMany`, `Page`, `PageQuery`, `ErrNotFound`, memory and PostgreSQL). `pkg/learning` (`EventReader` reads by id; the new `TunerEventReader` adds `Page`). `pkg/server` (`handlers.go`, `mcp_handlers.go`, `feedback_handlers.go`). The `/v1` API and the pipeline do not change.

**Tenant filter.** The three new methods read tenant `default` only. They have no exception. The isolation test has a case for each method.

**Database changes.** `CREATE INDEX IF NOT EXISTS events_tenant_created_id_idx ON events (tenant_id, created_at DESC, id COLLATE "C" DESC)` in `pkg/db/migrate.go` (owner `pkg/event`). It is additive and idempotent. The migration builds it in its transaction, so reads and writes of `events` wait until the migration commits. On a test machine, the build took 0.7 seconds for 100,000 events. [The runbook](../runbook.md#deploying) tells you how to build the index before the upgrade. Java adds nothing.

The lock comes from the `ALTER TABLE events` statements earlier in the same transaction. It occurs at each start of the service, but usually for a very short time. The advisory lock does not help, because requests do not use it. The order of the statements did not change: the index needs `tenant_id`, which an earlier statement adds to an old database.

**Tests.**
- `queryContract` on the memory store and on PostgreSQL: order, equal times, cursors, the trace filter, limits and other tenants.
- A test that the page query uses the index.
- An equivalence test: for 300 events, each `/events` page is equal to the page of the old algorithm. It runs on both stores.
- A PostgreSQL test with 1,500 events. The cursors reach the oldest event. Explanation, MCP, feedback and learning work for it.
- Learning and tuning tests for feedback about an old event. The older tests of the critical invariant now read through the memory repository.
- All contract files pass without a change.

**Benchmark.** `BenchmarkPage` reads 50 events from a cursor. On the owner's machine, one page took 3.0 ms at 1,000 events, 6.4 ms at 10,000 events and 5.6 ms at 100,000 events.

**Changes after the invariant review.**
- A suggestion now also skips a source and event type that a locked or critical rule covers, not only the matched rule. Tuning already did this.
- `Apply` refuses such a suggestion with the guardrail error.
- A critical rule without `source` and `eventType` covers all events. With such a rule, there are no suggestions.
- New tests: explanation and `never` feedback for an old critical event, learning from old critical feedback, and the covered scope.

**Follow-up.** The Java suggestions still check only the matched rule. A Java parity phase must add the scope check.

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it.

## Review checklist (43b)
- [ ] No caller in this phase reads `List`.
- [ ] Older events are reachable, and the contract files do not change.
- [ ] The migration and the isolation cases pass in CI.
- [ ] The change in learning and tuning for large data is acceptable.

## Phase 43c: what was built

**Behaviour.** These readers no longer read the newest 1,000 events. They reach events of any age.

| Reader | Read |
|---|---|
| `GET /api/traces` | `RecentTraceIDs`, then `TraceSteps` |
| `GET /api/traces/{id}` | `TraceSteps` |
| The digest generator | `Held` |
| `GET /api/integrations` | `SourceSummary` |

- Response shapes and status codes do not change.
- A run has no step limit and no `truncated` flag (owner decision 43c Q1).
- `Held` returns events with status `digest`, `delayed` or `budget_exceeded`, created in `(from, to]`. It never returns a `critical` event or a merged repeat. The generator removes them again.
- A digest holds a maximum of 500 events. The next digest holds the rest.
- A personal digest applies the choices of the person after the read. Thus it can hold fewer than 500 events. If the choices remove a full set of 500, the generator reads the next set.
- The end time of a digest window now has microsecond precision.

**Code.** `pkg/event` (`ReportReader` in `report.go` and `postgres_report.go`). `Repository` includes `ReportReader`. `pkg/attention` (`digest.go`). `pkg/integrations` (`GitHub` takes an `event.SourceSummary`). `pkg/server` (`agent_handlers.go`, `channels_handlers.go`). `traces.Group` and `traces.Find` do not change.

**Tenant filter.** The four methods read tenant `default` only. They have no exception. The isolation test has a case for each method.

**Database changes.** Three statements at the end of `pkg/db/migrate.go` (owner `pkg/event`). They are additive and idempotent.

- `CREATE INDEX IF NOT EXISTS events_trace_steps_idx ON events (tenant_id, trace_id, created_at) WHERE trace_id IS NOT NULL`
- `CREATE INDEX IF NOT EXISTS events_held_idx ON events (tenant_id, created_at) WHERE decision_status IN ('digest','delayed','budget_exceeded') AND merged_into IS NULL AND attention_class <> 'critical'`
- `CREATE INDEX IF NOT EXISTS events_source_idx ON events (tenant_id, source, created_at DESC)`

The migration builds them in its transaction. On a test machine, the three builds took about 1.8 seconds for 100,000 events. [The runbook](../runbook.md#deploying) tells you how to build them before the upgrade. Java adds nothing.

**Tests.**

- `reportContract` on the memory store and on PostgreSQL.
- An equivalence test for 300 events on both stores. It compares the new reads with the old algorithm.
- A PostgreSQL test with more than 1,500 events. A run with an old first step shows in full. A digest includes an old held event. Integrations count all events. A `critical` row with status `digest` does not show in the digest.
- A test that a `critical` event is sent and is not in the next digest.
- Digest tests for a store that returns `critical` events, and for a person who excludes a full set.
- A test of the query plans of `TraceSteps`, `Held` and the last event of a source.
- All contract files pass without a change.

**Benchmark.** `BenchmarkReports`, mean time of one read on the owner's machine:

| Events | Traces list (30 runs and their steps) | Held (501 events maximum) | Source summary |
|---|---|---|---|
| 1,000 | 13 ms | 4 ms | 5 ms |
| 10,000 | 22 ms | 7 ms | 21 ms |
| 100,000 | 76 ms | 10 ms | 72 ms |

**Difference from the plan.** The plan expects flat benchmarks. The traces list and the source summary are not flat. The traces list reads each event that has a run id to find the newest runs. The source summary counts each event of the source. Both times grow with the table.

**Known limits.**

- The traces list loads all steps of the listed runs (a maximum of 100 runs). Very long runs use much memory.
- When more than 500 events are held, a digest ends at the time of event 500. Other held events with exactly that time do not go into a digest. This behaviour is older than this phase. The fix for owner decision H5 removes this limit (see [the digest cursor](#fix-after-43c-the-digest-cursor-owner-decision-h5)).

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it.

## Review checklist (43c)
- [ ] No reader in this phase uses `List`.
- [ ] A digest does not include a `critical` event.
- [ ] The migration and the isolation cases pass in CI.
- [ ] The growth of the traces list and the source summary times is acceptable.

## Fix after 43c: the digest cursor (owner decision H5)

**Decision.** Owner decision H5: a digest window ends at a `(created_at, id)` cursor. No held event at the 500-event boundary is skipped or reported two times. The fix applies to Go and Java in one change (`fix/digest-cursor`).

**Design selection.** Two agents wrote a design each, and a judge scored them against a sealed rubric. The low-level design won with 52 points against 48. The build brief took the winner and added these parts of the other design: a `critical` and a merged event at the boundary in the store contract, more contract cases, a test of the id byte order at the cap, and the full list of `Held` callers.

**Rule (both services, all stores).**

1. The order of held events is `created_at` ascending, then the UTF-8 bytes of `id` ascending.
2. A cursor is `(At, ID)`. An event is after the cursor when `created_at > At`, or when `ID` is not empty, `created_at = At` and `id > ID`.
3. An empty `ID` means that each event at `At` is covered. Old Go rows have no `toId`, so they keep their meaning.
4. A full read (more than 500 events) ends at the cursor of the last event read, also when a person's choices removed that event.
5. A read that is not full ends at `(to, "")`. `to` is the current time, truncated to microseconds.
6. The next digest starts at the end cursor of the latest digest of the same scope (the workspace, or one person).
7. If the read, the summary or the store fails, no digest is stored. The cursor does not move.

**Code.**

- Go `pkg/event`: new type `HeldCursor`. `Held(ctx, after, to, limit)` replaces `Held(ctx, from, to, limit)`. The PostgreSQL query keeps the predicate of `events_held_idx` and adds one clause for the ids at the start time (`id COLLATE "C" > $3`).
- Go `pkg/attention`: `Digest.ToID` (JSON `toId`, left out when empty). The generator starts at `(To, ToID)` of the latest digest.
- Java `Digests`: `Digest.toId`, the helper `after`, and the sort by time and then by id bytes (`InboxItems.byteOrder`). `toMap` and `fromMap` write and read `toId` as Go does.
- The filter of `critical` and merged events does not change in either service.

**Database changes.** None. The cursor id is the optional key `toId` in `digests.body`. `window_end` stays `to`.

**Tests.**

- Go `pkg/attention`: ties at the cap (500 and 3, with a `critical` and a merged event at the boundary), a tie of 1100 events (500, 500 and 100), the cut in id byte order, a personal digest past a fully excluded tie, a failed store that does not move the cursor, and a digest without `toId`.
- Go `digestStoreContract`: the cursor id round-trips, on memory and on PostgreSQL.
- Go `reportContract`: six cursor cases inside one timestamp, on memory and on PostgreSQL. The `critical` and merged events at that time are never returned.
- Go `TestPostgresReportQueriesUseTheirIndexes`: the held query with and without a cursor id uses `events_held_idx`.
- Go `TestDigestCursorOnPostgres`: 503 tied events give digests of 500 and 3 on PostgreSQL.
- Java `DigestsTest`: the same ties, a cursor that Go stored, ids in byte order at the boundary, and the JSON shape. `PostgresDigestStoresTest`: a non-empty `toId` round-trips.

**Upgrade.** During a rolling upgrade, an old Go replica ignores `toId`. It can skip one tie group one time. The digest lease limits this to one run.

**Known limits (not in this fix).**

- An event with a `created_at` at or before the window end that commits after the read is never in a digest. The cursor does not fix this.
- The Java generator reads only the newest 1000 events (finding F10). Thus the H5 guarantee in Java applies only inside the newest 1000 events.
- Events that old digests skipped are not recovered.

## Phase 43d: what was built

**Behaviour.** `GET /api/notifications`, one notification, mark-all-read and bulk actions reach all retained events. Before, they reached the newest 1,000 events only.

- Response shapes, status codes and error texts do not change. The console needs no change.
- **Change for large data.** `total` and `counts` include all retained events.
- A single action and a bulk action read only the events that the request names. Mark-all-read is one statement.
- Without a database, the memory store also reaches all events.

**Code.** `pkg/inbox` has a new `Store` interface with `MemoryStore` and `PostgresStore`. `MemoryStore` is the old algorithm. `Service` uses the `Store`. `pkg/event` adds `InMemoryRepository.ListAll` and exports `Storable`. The keyset bound moved to `pagination.Cursor.Bound`. `pkg/server/server.go` wires the store.

**Tenant filter.** All new queries read tenant `default` only. They have no exception. The isolation test has a case for each method, and for actions on a tenant event id.

**Database changes.** Three indexes in `pkg/db/migrate.go` (owner `pkg/inbox`). They are additive and idempotent. Java adds nothing.

- `events_merged_into_idx ON events (merged_into) WHERE merged_into IS NOT NULL`
- `events_repository_idx ON events (tenant_id, repository, created_at DESC)`
- `event_trail_at_idx ON event_trail (at DESC)`

**Tests.**
- `storeContract` on the memory store and on PostgreSQL. It has 1,005 events, a tenant event, a deleted event and a critical event with a stored `low` override.
- The critical event stays `critical`, sorts first and never shows with the `low` filter.
- An equivalence test on PostgreSQL: 500 random events, 1,672 list queries and 500 details. The JSON answers of the two stores are equal.
- All contract files pass without a change.

**Latency.** Benchmarks on the owner's machine (Docker Desktop, `postgres:16-alpine`), 200 runs, p95:

| Operation | 1,000 events | 10,000 events | 100,000 events | Limit at 100,000 |
|---|---|---|---|---|
| Analytics, 30 days (one statement) | not measured | not measured | 454 ms | 300 ms |
| Activity rows (`Recent`, 200) | 4 ms | 4 ms | 4 ms | 100 ms |

**Fair comparison of three variants** (30-day range, 100,000 events, Docker `postgres:16`, one session, alternating A, B, C for 5 rounds of 30 queries; median of the 5 round p95 values):

| Variant | Median p95 | p95 of each round |
|---|---|---|
| A: five statements (first version) | 836 ms | 1072, 996, 536, 836, 390 |
| B: one statement, materialized CTE (kept) | 454 ms | 603, 523, 328, 454, 373 |
| C: one statement, narrow CTE (codes and flags) | 462 ms | 808, 462, 289, 291, 540 |

- All three gave the same `Analytics` value (`reflect.DeepEqual`), and B passes the contract against `Analyze`.
- B is kept. C is not faster than B within the noise, and it is harder to read.
- The load was not controlled. The other test containers were idle, but the machine (a laptop) had other work, and the variance between rounds is large (289 to 1,072 ms). The earlier number of 509 ms for A came from another session and is not comparable.
- **No variant is below 300 ms. B is above 400 ms in the median.** `EXPLAIN` shows a sequential scan of `events`, but the range holds the whole table, so an index cannot reduce the rows. No index was added.
- The 300 ms limit must be measured again on CI PostgreSQL 16 without other load. The 1,000 and 10,000 event rows of this table were not measured for the one-statement version.

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it.

## Review checklist (43b)
- [ ] No caller in this phase reads `List`.
- [ ] Older events are reachable, and the contract files do not change.
- [ ] The migration and the isolation cases pass in CI.
- [ ] The change in learning and tuning for large data is acceptable.

## Phase 43c: what was built

**Behaviour.** These readers no longer read the newest 1,000 events. They reach events of any age.

| Reader | Read |
|---|---|
| `GET /api/traces` | `RecentTraceIDs`, then `TraceSteps` |
| `GET /api/traces/{id}` | `TraceSteps` |
| The digest generator | `Held` |
| `GET /api/integrations` | `SourceSummary` |

- Response shapes and status codes do not change.
- A run has no step limit and no `truncated` flag (owner decision 43c Q1).
- `Held` returns events with status `digest`, `delayed` or `budget_exceeded`, created in `(from, to]`. It never returns a `critical` event or a merged repeat. The generator removes them again.
- A digest holds a maximum of 500 events. The next digest holds the rest.
- A personal digest applies the choices of the person after the read. Thus it can hold fewer than 500 events. If the choices remove a full set of 500, the generator reads the next set.
- The end time of a digest window now has microsecond precision.

**Code.** `pkg/event` (`ReportReader` in `report.go` and `postgres_report.go`). `Repository` includes `ReportReader`. `pkg/attention` (`digest.go`). `pkg/integrations` (`GitHub` takes an `event.SourceSummary`). `pkg/server` (`agent_handlers.go`, `channels_handlers.go`). `traces.Group` and `traces.Find` do not change.

**Tenant filter.** The four methods read tenant `default` only. They have no exception. The isolation test has a case for each method.

**Database changes.** Three statements at the end of `pkg/db/migrate.go` (owner `pkg/event`). They are additive and idempotent.

- `CREATE INDEX IF NOT EXISTS events_trace_steps_idx ON events (tenant_id, trace_id, created_at) WHERE trace_id IS NOT NULL`
- `CREATE INDEX IF NOT EXISTS events_held_idx ON events (tenant_id, created_at) WHERE decision_status IN ('digest','delayed','budget_exceeded') AND merged_into IS NULL AND attention_class <> 'critical'`
- `CREATE INDEX IF NOT EXISTS events_source_idx ON events (tenant_id, source, created_at DESC)`

The migration builds them in its transaction. On a test machine, the three builds took about 1.8 seconds for 100,000 events. [The runbook](../runbook.md#deploying) tells you how to build them before the upgrade. Java adds nothing.

**Tests.**

- `reportContract` on the memory store and on PostgreSQL.
- An equivalence test for 300 events on both stores. It compares the new reads with the old algorithm.
- A PostgreSQL test with more than 1,500 events. A run with an old first step shows in full. A digest includes an old held event. Integrations count all events. A `critical` row with status `digest` does not show in the digest.
- A test that a `critical` event is sent and is not in the next digest.
- Digest tests for a store that returns `critical` events, and for a person who excludes a full set.
- A test of the query plans of `TraceSteps`, `Held` and the last event of a source.
- All contract files pass without a change.

**Benchmark.** `BenchmarkReports`, mean time of one read on the owner's machine:

| Events | Traces list (30 runs and their steps) | Held (501 events maximum) | Source summary |
|---|---|---|---|
| 1,000 | 13 ms | 4 ms | 5 ms |
| 10,000 | 22 ms | 7 ms | 21 ms |
| 100,000 | 76 ms | 10 ms | 72 ms |

**Difference from the plan.** The plan expects flat benchmarks. The traces list and the source summary are not flat. The traces list reads each event that has a run id to find the newest runs. The source summary counts each event of the source. Both times grow with the table.

**Known limits.**

- The traces list loads all steps of the listed runs (a maximum of 100 runs). Very long runs use much memory.
- When more than 500 events are held, a digest ends at the time of event 500. Other held events with exactly that time do not go into a digest. This behaviour is older than this phase. The fix for owner decision H5 removes this limit (see [the digest cursor](#fix-after-43c-the-digest-cursor-owner-decision-h5)).

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it.

## Review checklist (43c)
- [ ] No reader in this phase uses `List`.
- [ ] A digest does not include a `critical` event.
- [ ] The migration and the isolation cases pass in CI.
- [ ] The growth of the traces list and the source summary times is acceptable.

## Fix after 43c: the digest cursor (owner decision H5)

**Decision.** Owner decision H5: a digest window ends at a `(created_at, id)` cursor. No held event at the 500-event boundary is skipped or reported two times. The fix applies to Go and Java in one change (`fix/digest-cursor`).

**Design selection.** Two agents wrote a design each, and a judge scored them against a sealed rubric. The low-level design won with 52 points against 48. The build brief took the winner and added these parts of the other design: a `critical` and a merged event at the boundary in the store contract, more contract cases, a test of the id byte order at the cap, and the full list of `Held` callers.

**Rule (both services, all stores).**

1. The order of held events is `created_at` ascending, then the UTF-8 bytes of `id` ascending.
2. A cursor is `(At, ID)`. An event is after the cursor when `created_at > At`, or when `ID` is not empty, `created_at = At` and `id > ID`.
3. An empty `ID` means that each event at `At` is covered. Old Go rows have no `toId`, so they keep their meaning.
4. A full read (more than 500 events) ends at the cursor of the last event read, also when a person's choices removed that event.
5. A read that is not full ends at `(to, "")`. `to` is the current time, truncated to microseconds.
6. The next digest starts at the end cursor of the latest digest of the same scope (the workspace, or one person).
7. If the read, the summary or the store fails, no digest is stored. The cursor does not move.

**Code.**

- Go `pkg/event`: new type `HeldCursor`. `Held(ctx, after, to, limit)` replaces `Held(ctx, from, to, limit)`. The PostgreSQL query keeps the predicate of `events_held_idx` and adds one clause for the ids at the start time (`id COLLATE "C" > $3`).
- Go `pkg/attention`: `Digest.ToID` (JSON `toId`, left out when empty). The generator starts at `(To, ToID)` of the latest digest.
- Java `Digests`: `Digest.toId`, the helper `after`, and the sort by time and then by id bytes (`InboxItems.byteOrder`). `toMap` and `fromMap` write and read `toId` as Go does.
- The filter of `critical` and merged events does not change in either service.

**Database changes.** None. The cursor id is the optional key `toId` in `digests.body`. `window_end` stays `to`.

**Tests.**

- Go `pkg/attention`: ties at the cap (500 and 3, with a `critical` and a merged event at the boundary), a tie of 1100 events (500, 500 and 100), the cut in id byte order, a personal digest past a fully excluded tie, a failed store that does not move the cursor, and a digest without `toId`.
- Go `digestStoreContract`: the cursor id round-trips, on memory and on PostgreSQL.
- Go `reportContract`: six cursor cases inside one timestamp, on memory and on PostgreSQL. The `critical` and merged events at that time are never returned.
- Go `TestPostgresReportQueriesUseTheirIndexes`: the held query with and without a cursor id uses `events_held_idx`.
- Go `TestDigestCursorOnPostgres`: 503 tied events give digests of 500 and 3 on PostgreSQL.
- Java `DigestsTest`: the same ties, a cursor that Go stored, ids in byte order at the boundary, and the JSON shape. `PostgresDigestStoresTest`: a non-empty `toId` round-trips.

**Upgrade.** During a rolling upgrade, an old Go replica ignores `toId`. It can skip one tie group one time. The digest lease limits this to one run.

**Known limits (not in this fix).**

- An event with a `created_at` at or before the window end that commits after the read is never in a digest. The cursor does not fix this.
- The Java generator reads only the newest 1000 events (finding F10). Thus the H5 guarantee in Java applies only inside the newest 1000 events.
- Events that old digests skipped are not recovered.

## Phase 43d: what was built

**Behaviour.** `GET /api/notifications`, one notification, mark-all-read and bulk actions reach all retained events. Before, they reached the newest 1,000 events only.

- Response shapes, status codes and error texts do not change. The console needs no change.
- **Change for large data.** `total` and `counts` include all retained events.
- A single action and a bulk action read only the events that the request names. Mark-all-read is one statement.
- Without a database, the memory store also reaches all events.

**Code.** `pkg/inbox` has a new `Store` interface with `MemoryStore` and `PostgresStore`. `MemoryStore` is the old algorithm. `Service` uses the `Store`. `pkg/event` adds `InMemoryRepository.ListAll` and exports `Storable`. The keyset bound moved to `pagination.Cursor.Bound`. `pkg/server/server.go` wires the store.

**Tenant filter.** All new queries read tenant `default` only. They have no exception. The isolation test has a case for each method, and for actions on a tenant event id.

**Database changes.** Three indexes in `pkg/db/migrate.go` (owner `pkg/inbox`). They are additive and idempotent. Java adds nothing.

- `events_merged_into_idx ON events (merged_into) WHERE merged_into IS NOT NULL`
- `events_repository_idx ON events (tenant_id, repository, created_at DESC)`
- `event_trail_at_idx ON event_trail (at DESC)`

**Tests.**
- `storeContract` on the memory store and on PostgreSQL. It has 1,005 events, a tenant event, a deleted event and a critical event with a stored `low` override.
- The critical event stays `critical`, sorts first and never shows with the `low` filter.
- An equivalence test on PostgreSQL: 500 random events, 1,672 list queries and 500 details. The JSON answers of the two stores are equal.
- All contract files pass without a change.

**Latency.** Benchmarks on the owner's machine (Docker Desktop, `postgres:16-alpine`), 200 runs, p95:

| Operation | 1,000 events | 10,000 events | 100,000 events | Limit at 100,000 |
|---|---|---|---|---|
| Analytics, 30 days | 12 ms (5 statements) | 59 ms (5 statements) | 509 ms (5 statements); 680 to 1,477 ms (one statement, 3 runs) | 300 ms |
| Analytics, 24 hours | 16 ms | 61 ms | 112 ms (5 statements) | 300 ms |
| Activity rows (`Recent`, 200) | 4 ms | 4 ms | 4 ms | 100 ms |

- p95 over 30 runs, on the owner's machine with other containers in operation.
- The 509 ms run was with five statements. The one-statement runs had heavy load from other containers (two containers used 50 to 110 percent of a core), so the two sets of numbers are not comparable. The database time of one run is 400 to 1,200 ms in `EXPLAIN (ANALYZE)` under the same load.
- **The 30-day analytics do not meet the 300 ms limit at 100,000 events.** `EXPLAIN` shows a sequential scan of `events`, but the benchmark range holds every event, so an index cannot reduce the rows. No index was added. The CTE writes to a temporary file (`work_mem`).
- Open: measure on a quiet machine or on CI PostgreSQL 16. This is an owner decision.

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it.

## Review checklist (43b)
- [ ] No caller in this phase reads `List`.
- [ ] Older events are reachable, and the contract files do not change.
- [ ] The migration and the isolation cases pass in CI.
- [ ] The change in learning and tuning for large data is acceptable.

## Phase 43c: what was built

**Behaviour.** These readers no longer read the newest 1,000 events. They reach events of any age.

| Reader | Read |
|---|---|
| `GET /api/traces` | `RecentTraceIDs`, then `TraceSteps` |
| `GET /api/traces/{id}` | `TraceSteps` |
| The digest generator | `Held` |
| `GET /api/integrations` | `SourceSummary` |

- Response shapes and status codes do not change.
- A run has no step limit and no `truncated` flag (owner decision 43c Q1).
- `Held` returns events with status `digest`, `delayed` or `budget_exceeded`, created in `(from, to]`. It never returns a `critical` event or a merged repeat. The generator removes them again.
- A digest holds a maximum of 500 events. The next digest holds the rest.
- A personal digest applies the choices of the person after the read. Thus it can hold fewer than 500 events. If the choices remove a full set of 500, the generator reads the next set.
- The end time of a digest window now has microsecond precision.

**Code.** `pkg/event` (`ReportReader` in `report.go` and `postgres_report.go`). `Repository` includes `ReportReader`. `pkg/attention` (`digest.go`). `pkg/integrations` (`GitHub` takes an `event.SourceSummary`). `pkg/server` (`agent_handlers.go`, `channels_handlers.go`). `traces.Group` and `traces.Find` do not change.

**Tenant filter.** The four methods read tenant `default` only. They have no exception. The isolation test has a case for each method.

**Database changes.** Three statements at the end of `pkg/db/migrate.go` (owner `pkg/event`). They are additive and idempotent.

- `CREATE INDEX IF NOT EXISTS events_trace_steps_idx ON events (tenant_id, trace_id, created_at) WHERE trace_id IS NOT NULL`
- `CREATE INDEX IF NOT EXISTS events_held_idx ON events (tenant_id, created_at) WHERE decision_status IN ('digest','delayed','budget_exceeded') AND merged_into IS NULL AND attention_class <> 'critical'`
- `CREATE INDEX IF NOT EXISTS events_source_idx ON events (tenant_id, source, created_at DESC)`

The migration builds them in its transaction. On a test machine, the three builds took about 1.8 seconds for 100,000 events. [The runbook](../runbook.md#deploying) tells you how to build them before the upgrade. Java adds nothing.

**Tests.**

- `reportContract` on the memory store and on PostgreSQL.
- An equivalence test for 300 events on both stores. It compares the new reads with the old algorithm.
- A PostgreSQL test with more than 1,500 events. A run with an old first step shows in full. A digest includes an old held event. Integrations count all events. A `critical` row with status `digest` does not show in the digest.
- A test that a `critical` event is sent and is not in the next digest.
- Digest tests for a store that returns `critical` events, and for a person who excludes a full set.
- A test of the query plans of `TraceSteps`, `Held` and the last event of a source.
- All contract files pass without a change.

**Benchmark.** `BenchmarkReports`, mean time of one read on the owner's machine:

| Events | Traces list (30 runs and their steps) | Held (501 events maximum) | Source summary |
|---|---|---|---|
| 1,000 | 13 ms | 4 ms | 5 ms |
| 10,000 | 22 ms | 7 ms | 21 ms |
| 100,000 | 76 ms | 10 ms | 72 ms |

**Difference from the plan.** The plan expects flat benchmarks. The traces list and the source summary are not flat. The traces list reads each event that has a run id to find the newest runs. The source summary counts each event of the source. Both times grow with the table.

**Known limits.**

- The traces list loads all steps of the listed runs (a maximum of 100 runs). Very long runs use much memory.
- When more than 500 events are held, a digest ends at the time of event 500. Other held events with exactly that time do not go into a digest. This behaviour is older than this phase. The fix for owner decision H5 removes this limit (see [the digest cursor](#fix-after-43c-the-digest-cursor-owner-decision-h5)).

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it.

## Review checklist (43c)
- [ ] No reader in this phase uses `List`.
- [ ] A digest does not include a `critical` event.
- [ ] The migration and the isolation cases pass in CI.
- [ ] The growth of the traces list and the source summary times is acceptable.

## Fix after 43c: the digest cursor (owner decision H5)

**Decision.** Owner decision H5: a digest window ends at a `(created_at, id)` cursor. No held event at the 500-event boundary is skipped or reported two times. The fix applies to Go and Java in one change (`fix/digest-cursor`).

**Design selection.** Two agents wrote a design each, and a judge scored them against a sealed rubric. The low-level design won with 52 points against 48. The build brief took the winner and added these parts of the other design: a `critical` and a merged event at the boundary in the store contract, more contract cases, a test of the id byte order at the cap, and the full list of `Held` callers.

**Rule (both services, all stores).**

1. The order of held events is `created_at` ascending, then the UTF-8 bytes of `id` ascending.
2. A cursor is `(At, ID)`. An event is after the cursor when `created_at > At`, or when `ID` is not empty, `created_at = At` and `id > ID`.
3. An empty `ID` means that each event at `At` is covered. Old Go rows have no `toId`, so they keep their meaning.
4. A full read (more than 500 events) ends at the cursor of the last event read, also when a person's choices removed that event.
5. A read that is not full ends at `(to, "")`. `to` is the current time, truncated to microseconds.
6. The next digest starts at the end cursor of the latest digest of the same scope (the workspace, or one person).
7. If the read, the summary or the store fails, no digest is stored. The cursor does not move.

**Code.**

- Go `pkg/event`: new type `HeldCursor`. `Held(ctx, after, to, limit)` replaces `Held(ctx, from, to, limit)`. The PostgreSQL query keeps the predicate of `events_held_idx` and adds one clause for the ids at the start time (`id COLLATE "C" > $3`).
- Go `pkg/attention`: `Digest.ToID` (JSON `toId`, left out when empty). The generator starts at `(To, ToID)` of the latest digest.
- Java `Digests`: `Digest.toId`, the helper `after`, and the sort by time and then by id bytes (`InboxItems.byteOrder`). `toMap` and `fromMap` write and read `toId` as Go does.
- The filter of `critical` and merged events does not change in either service.

**Database changes.** None. The cursor id is the optional key `toId` in `digests.body`. `window_end` stays `to`.

**Tests.**

- Go `pkg/attention`: ties at the cap (500 and 3, with a `critical` and a merged event at the boundary), a tie of 1100 events (500, 500 and 100), the cut in id byte order, a personal digest past a fully excluded tie, a failed store that does not move the cursor, and a digest without `toId`.
- Go `digestStoreContract`: the cursor id round-trips, on memory and on PostgreSQL.
- Go `reportContract`: six cursor cases inside one timestamp, on memory and on PostgreSQL. The `critical` and merged events at that time are never returned.
- Go `TestPostgresReportQueriesUseTheirIndexes`: the held query with and without a cursor id uses `events_held_idx`.
- Go `TestDigestCursorOnPostgres`: 503 tied events give digests of 500 and 3 on PostgreSQL.
- Java `DigestsTest`: the same ties, a cursor that Go stored, ids in byte order at the boundary, and the JSON shape. `PostgresDigestStoresTest`: a non-empty `toId` round-trips.

**Upgrade.** During a rolling upgrade, an old Go replica ignores `toId`. It can skip one tie group one time. The digest lease limits this to one run.

**Known limits (not in this fix).**

- An event with a `created_at` at or before the window end that commits after the read is never in a digest. The cursor does not fix this.
- The Java generator reads only the newest 1000 events (finding F10). Thus the H5 guarantee in Java applies only inside the newest 1000 events.
- Events that old digests skipped are not recovered.

## Phase 43d: what was built

**Behaviour.** `GET /api/notifications`, one notification, mark-all-read and bulk actions reach all retained events. Before, they reached the newest 1,000 events only.

- Response shapes, status codes and error texts do not change. The console needs no change.
- **Change for large data.** `total` and `counts` include all retained events.
- A single action and a bulk action read only the events that the request names. Mark-all-read is one statement.
- Without a database, the memory store also reaches all events.

**Code.** `pkg/inbox` has a new `Store` interface with `MemoryStore` and `PostgresStore`. `MemoryStore` is the old algorithm. `Service` uses the `Store`. `pkg/event` adds `InMemoryRepository.ListAll` and exports `Storable`. The keyset bound moved to `pagination.Cursor.Bound`. `pkg/server/server.go` wires the store.

**Tenant filter.** All new queries read tenant `default` only. They have no exception. The isolation test has a case for each method, and for actions on a tenant event id.

**Database changes.** Three indexes in `pkg/db/migrate.go` (owner `pkg/inbox`). They are additive and idempotent. Java adds nothing.

- `events_merged_into_idx ON events (merged_into) WHERE merged_into IS NOT NULL`
- `events_repository_idx ON events (tenant_id, repository, created_at DESC)`
- `event_trail_at_idx ON event_trail (at DESC)`

**Tests.**
- `storeContract` on the memory store and on PostgreSQL. It has 1,005 events, a tenant event, a deleted event and a critical event with a stored `low` override.
- The critical event stays `critical`, sorts first and never shows with the `low` filter.
- An equivalence test on PostgreSQL: 500 random events, 1,672 list queries and 500 details. The JSON answers of the two stores are equal.
- All contract files pass without a change.

**Latency.** Benchmarks on the owner's machine (Docker Desktop, `postgres:16-alpine`), 200 runs, p95:

| Operation | 1,000 events | 10,000 events | 100,000 events | Limit at 100,000 |
|---|---|---|---|---|
| `Page` (first numbered page with its total) | 60 ms | 34 ms | 46 ms | 100 ms |
| `Counts` | 7 ms | 25 ms | 99 ms | 300 ms |
| `Get` | 13 ms | 81 ms | 26 ms | 100 ms |

- All operations are within the limits when the machine has no other load.
- With other containers in operation, the p95 at 100,000 events was 182 ms to 358 ms for `Page` and 197 ms to 599 ms for `Counts`. The exact total (owner decision 43d Q1) reads each event.
- These runs are not the measurement on CI PostgreSQL 16 that the owner's limit names. Phase 43e has the benchmark acceptance.

**Differences from the plan.**
- `Store.Page` has no `now` argument, because the list does not use the time.
- `Store` also has `Find`, which the actions use.
- `Page` uses two statements, one for the total and one for the rows. A change between the two can make the total differ from the rows by that change.

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it.

## Review checklist (43d)
- [ ] The equivalence test and the isolation cases pass in CI.
- [ ] Contract files do not change.
- [ ] 43e measures the latency on CI PostgreSQL 16.

## Phase 43e: what was built

**Behaviour.** `GET /api/analytics` and `GET /api/activity` reach all retained events. Before, they read the newest 1,000 events only.

- Response shapes, status codes and error texts do not change.
- **Change for large data.** The totals, the series, the top lists and the attention summary count the whole range.
- An action on an event older than the newest arrivals now shows in the activity feed. The feed reads that event by id.

**Code.**
- `pkg/insights` has a new `Store` interface with `MemoryStore` (the old `Analyze`) and `PostgresStore`. `Service` takes a `Store` and a source of actions.
- `PostgresStore.Analytics` runs one statement. A materialized CTE reads the range once. The statement answers from it: the totals (with `FILTER`), the series (bucket by epoch arithmetic in nanoseconds), the median, and the three top lists (`ORDER BY count DESC, name COLLATE "C"`).
- The median is the value at index `count / 2` of the sorted read times, as in Go. `percentile_disc` does not match for an even count.
- `pkg/inbox` exports `VisibleFrom`, `LevelSQL` and `OutcomeSQL`, so analytics use the same tenant filter and the same level and outcome rules as the inbox. `PostgresStore` has `Recent` and `ByIDs`. `MemoryStore` has `Items`. `Service.Items` is removed.
- `event.Repository.List` is removed, in memory and in PostgreSQL. Tests use `pkg/event/eventtest.All`, which reads the pages.
- `pkg/server` wires the store in `initInsightsStore` and in the hosted workspace views (`ForTenant`).

**Tenant filter.** Every new query starts from `inbox.VisibleFrom(tenant)`. It has no exception. A test checks a hosted workspace and the console.

**Database changes.** None. The queries use existing indexes.

**Tests.**
- `storeContract` on the memory store and on PostgreSQL (`-tags integration`). The answer of PostgreSQL equals `Analyze` over the same data, for each range and for a clock with a fraction of a microsecond. A hand count checks the reference.
- A critical event with a stored `low` override stays `critical` in the totals, the open count, `Recent`, `ByIDs` and the activity feed.
- A range with 2,500 events is counted in full.
- Contract files do not change.

**Differences from the plan.**
- `DefaultListLimit` stays. It caps one `Page`, and the tuning replay sample uses it. The replay is a sample of the newest events, not a total. Feedback about older events is read by id.
- The analytics run in one statement, so the numbers come from one snapshot.

**Latency.** See the table below. The measurement is on Docker `postgres:16` on the owner's machine, not on CI.

| Operation | 1,000 events | 10,000 events | 100,000 events | Limit at 100,000 |
|---|---|---|---|---|
| Analytics, 30 days | 12 ms | 59 ms | 509 ms | 300 ms |
| Analytics, 24 hours | 16 ms | 61 ms | 112 ms | 300 ms |
| Activity rows (`Recent`, 200) | 4 ms | 4 ms | 4 ms | 100 ms |

- p95 over 30 runs, on the owner's machine with other containers in operation. The events are spread over 11.5 days, so the 30-day range reads all of them.
- **The 30-day analytics do not meet the 300 ms limit at 100,000 events.** The time grows with the range, because the five statements each read every event in the range. The activity rows are flat.
- Open: reduce the scans (for example, one statement for the totals and the series) or accept the limit on CI hardware. This is an owner decision.

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it. The Java analytics (43g) are not part of this phase.

## Review checklist (43e)
- [ ] The contract and the equivalence cases pass in CI.
- [ ] The 30-day analytics latency at 100,000 events (454 ms here, median of 5 rounds) is measured again on CI PostgreSQL 16 without other load, and accepted or reduced.
- [ ] The tuning replay sample (`DefaultListLimit`) is accepted, or the owner asks to remove it.
