# Milestone 50: hosted product

Plan: [milestone-50-plan.md](milestone-50-plan.md). The owner approved the plan on 2026-12-05. The owner decisions are at the end of that file.

Each phase has its own pull request against `master`. Each phase stops for review.

| Phase | Scope | Services | Status |
|---|---|---|---|
| 50a | Event replay | Go, console | not started |
| 50b | Agent registry | Go, console | built, awaiting review |
| 50c | Hosted tenancy foundation | Go; Java refusal | not started |
| 50d | Workspace console, reads | Go | not started |
| 50e | Channels and secrets for each workspace | Go | not started |
| 50f | Workspace console, writes | Go | not started |
| 50g | Organisation lifecycle, usage metering, soft plan limits | Go | not started |
| 50h | Billing provider | Go | not started |

## Phase 50b: agent registry

### What was built

- **Package `pkg/agents`.** It has the service, the `Store` interface, a memory store, a PostgreSQL store and one store contract.
- **Discovered agents.** `event.AgentReader` reads them from `events.agent_name` with one statement. The statement reads one tenant.
- **Routes.** `GET /api/agents`, `GET /api/agents/{name}`, `PATCH /api/agents/{name}` and `DELETE /api/agents/{name}`. See the [API reference](../api-reference.md).
- **Console.** The Traces screen has an `Agents` tab. An admin registers, changes and removes agents. A member reads them.
- **Only descriptive (owner decision D2).** The pipeline does not read the registry. A test sends a `critical` step of an unregistered agent and of a retired agent. The service sends each one immediately.

### Database changes

The Go migration makes these changes. Each one is additive. The Java service does not change.

- New table `agents`, with the primary key `(tenant_id, name)`.
- New index `events_agent_idx` on `events (tenant_id, agent_name, created_at DESC)` for rows with an agent name. It is in `largeTableIndexes`, so the service builds it with `CREATE INDEX CONCURRENTLY` and writes continue (milestone 49a). See the [runbook](../runbook.md#deploying).

### Owner decisions for the pull request (2026-12-28)

| # | Decision | Result |
|---|---|---|
| I1 | No summary table now, if the list query aggregates in SQL with `GROUP BY` and `events_agent_idx`, and does not load all event rows into the service. | No summary table. See [I1: the list query](#i1-the-list-query). |
| I2 | The registry becomes an MCP tool in a later phase. | Not in this phase. No phase has the work yet. A new tool changes `tools/list`, thus contract file 17 and Java change with it. |
| I3 | A registration name matches a strict allow-list. | `^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`. `PATCH` refuses other names with `400`. `.`, `..`, slashes and control characters are thus refused. The mux does not redirect `.` or `..`. |
| I4 | The choices for the fields and the list are accepted. Change `PUT` to `PATCH` if nothing else calls the route. | The route is `PATCH`. Its only caller is the console code of this phase, and no release has it. `PATCH` also registers a new agent (`201`). `PUT` answers `405`. The plan gives `PUT`. |

### I1: the list query

The query already aggregated in SQL, so it did not change. It is one statement with two `GROUP BY agent_name` parts. The service receives one row for each agent, not one row for each event.

`EXPLAIN ANALYZE` on PostgreSQL 16 (2026-12-28, a temporary container on a test machine):

| Data | Last time of each agent | Counts of the last 24 hours | Time |
|---|---|---|---|
| 200,000 events, 80 percent of them agent events of the workspace | Parallel sequential scan. With `enable_seqscan = off`: index-only scan of `events_agent_idx`, with no heap read | `events_created_at_idx` | about 0.4 s |
| 1,000,000 events, 2 percent of them agent events | Index-only scan of `events_agent_idx`, with no heap read | `events_created_at_idx` | about 0.09 s |
| One agent (`GET /api/agents/{name}`), first data | `events_agent_idx` | `events_agent_idx` | about 0.03 s |

The planner selects the scan. It uses the index for the last time when agent events are a small part of the table. The time still increases with the number of stored agent events.

### Choices that the plan did not give

- A `PATCH` changes only the fields that are in the body. An empty text clears a field.
- A description has a maximum of 500 characters. The other text fields have a maximum of 100.
- `GET /api/agents/{name}`, the `PATCH` answer and the console form also have `description`. The list does not have it.
- The list is in the byte order of the names. It has no pages.
- `failures24h` uses the same event types as the traces (`.failed`, `.failure`, `.error`, `_failed`).

### Known limits

- The service reads the last time of each agent from all stored events. The time for this read increases with the number of events.
- The registry is not in the MCP tools. A new tool changes `tools/list`, which contract file 17 fixes for Java.
- A discovered agent with a name outside the allow-list cannot be registered (I3). It stays in the list. The console shows the `400` message when an admin saves it.
- A browser removes `.` and `..` from a path. Thus the console cannot open a discovered agent with one of these names.
- The console uses the workspace tenant `default` only.

### Tests

- Unit: validation, the merge of registered and discovered agents, the routes, the roles and CSRF.
- Contract: [37-agents.json](../contract/37-agents.json), Go only.
- Integration (CI): the store contract, the activity contract and two tenant isolation tests with rows from plain SQL.
- Console: the client, demo mode and one screen test.
