# Milestone 43: inbox and read path

Plan: [milestone-43-plan.md](milestone-43-plan.md) (approved 2026-12-05). Phases 43a to 43h, one PR each.

This record describes phases 43a and 43b. It does not record the status of the other phases.

| Phase | Scope | Status |
|---|---|---|
| 43a | Java event retention | built, awaiting review |
| 43b | Go, finding F10, part 1: event by id, by ids and keyset page | built, awaiting review |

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
