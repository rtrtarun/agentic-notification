# Milestone 43: inbox and read path

Plan: [milestone-43-plan.md](milestone-43-plan.md) (approved 2026-12-05). Phases 43a to 43h, one PR each.

This record describes phases 43b and 43c. It does not record the status of the other phases.

| Phase | Scope | Status |
|---|---|---|
| 43b | Go, finding F10, part 1: event by id, by ids and keyset page | built, awaiting review |
| 43c | Go, finding F10, part 2: traces, digests, integrations | built, awaiting review |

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
- When more than 500 events are held, a digest ends at the time of event 500. Other held events with exactly that time do not go into a digest. This behaviour is older than this phase.

**Not done.** `-race` did not run, because the machine has no cgo. CI runs it.

## Review checklist (43c)
- [ ] No reader in this phase uses `List`.
- [ ] A digest does not include a `critical` event.
- [ ] The migration and the isolation cases pass in CI.
- [ ] The growth of the traces list and the source summary times is acceptable.
