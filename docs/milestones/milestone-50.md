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
- **Routes.** `GET /api/agents`, `GET /api/agents/{name}`, `PUT /api/agents/{name}` and `DELETE /api/agents/{name}`. See the [API reference](../api-reference.md).
- **Console.** The Traces screen has an `Agents` tab. An admin registers, changes and removes agents. A member reads them.
- **Only descriptive (owner decision D2).** The pipeline does not read the registry. A test sends a `critical` step of an unregistered agent and of a retired agent. The service sends each one immediately.

### Database changes

The Go migration makes these changes. Each one is additive. The Java service does not change.

- New table `agents`, with the primary key `(tenant_id, name)`.
- New index `events_agent_idx` on `events (tenant_id, agent_name, created_at DESC)` for rows with an agent name. Writes wait while it builds. The [runbook](../runbook.md#deploying) tells you how to build it first.

### Choices that the plan did not give

- A `PUT` changes only the fields that are in the body. An empty text clears a field.
- A name has 1 to 100 characters, as `agentName` in `/api/events`. A description has a maximum of 500 characters. The other text fields have a maximum of 100.
- `GET /api/agents/{name}`, the `PUT` answer and the console form also have `description`. The list does not have it.
- The list is in the byte order of the names. It has no pages.
- `failures24h` uses the same event types as the traces (`.failed`, `.failure`, `.error`, `_failed`).

### Known limits

- The service reads the last time of each agent from all stored events. The time for this read increases with the number of events.
- The registry is not in the MCP tools. A new tool changes `tools/list`, which contract file 17 fixes for Java.
- An agent with the name `.` or `..` cannot be opened by its path.
- The console uses the workspace tenant `default` only.

### Tests

- Unit: validation, the merge of registered and discovered agents, the routes, the roles and CSRF.
- Contract: [34-agents.json](../contract/34-agents.json), Go only.
- Integration (CI): the store contract, the activity contract and two tenant isolation tests with rows from plain SQL.
- Console: the client, demo mode and one screen test.
