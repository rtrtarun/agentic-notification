# Roadmap

What is **not** built yet, as one numbered sequence of milestones. What exists is in [implementation-sync.md](implementation-sync.md); the records of finished milestones are in [milestones/](milestones/README.md).

## Rules for every milestone
- **Plan first.** Before any code, write the AGENTS.md plan: goals, architecture decisions, database changes, APIs, folder changes, risks, tests and acceptance criteria. **Owner approval is required before any code is written.**
- **Hard stop.** Implement, test, document and commit, then **stop**. Never continue to the next milestone automatically; wait for review.
- **Both services.** Each feature that exists in Go is built in Java too, with a shared contract file in [contract/](contract/README.md) written and run against Go first. A milestone that is Go-only or Java-only says so in its plan (milestone 40 is Go only; see the post-40 backlog).
- **The sacred invariant.** Critical events never touch AI, merging, muting, delay, budget, the queue or chosen channels. Any change near the critical path needs a test proving this still holds.
- Order is a proposal: the owner may reorder or split milestones when approving a plan.

## Status
| Milestone | State |
|---|---|
| 34 to 36 | Done and merged |
| 37 Java parity part 3 (rule fields, feedback and overrides, heuristic Attention Intelligence) | **Done and merged** (PR #14, 2026-11-10; [record](archived/milestones/milestone-37.md)) |
| 38 Learning | **Done and merged** (PRs #17, #18, #19; [plan](archived/milestones/milestone-38-plan.md), [record](archived/milestones/milestone-38.md)) |
| 39 Observability and MCP | **Plan approved 2026-11-21** ([plan](milestones/milestone-39-plan.md)); 39a (Java agent events and traces) and 39b (Java MCP) merged 2026-11-21 (PR #20, PR #21; [record](milestones/milestone-39.md)); 39c (OTLP span export) merged 2026-11-21 (PR #24); 39d (real MCP clients and Jaeger) done 2026-11-21, awaiting the final milestone review ([record](milestones/milestone-39.md)) |
| 40 Tenant API for app integrations | **Done and merged** ([record](milestones/milestone-40.md)): all thirteen phases, 40a-1 to 40d-2 (PRs #27 to #49, the last three on 2026-12-14); the owner's milestone review is open |
| 41 to 50 | Plans approved by the owner 2026-12-05 ([milestones/](milestones/README.md)); not started. These are the old 40 to 49, renumbered (see the table at the end) |

`DISPATCHER_ENABLED` (a setting in both services that turns a process's queue dispatcher off, so one service can own the queue when two share a database) is also merged (PR #13).

## Milestone 39: Observability and MCP
Traces, an OpenTelemetry exporter and MCP integration.
- Traces and agent event chaining (`traceId`, `parentEventId`) in Java; an OpenTelemetry exporter for the spans already recorded.
- MCP server in Java, matching Go.
- Verify against a real MCP client (Claude Code and the MCP Inspector) and a real trace viewer (Jaeger), slice 39d: done 2026-11-21; it found and fixed Java's agent-run threading (F15).

## Milestone 40: Tenant API for app integrations (Taskify)
Plan: [milestones/tenant-api-plan.md](milestones/tenant-api-plan.md) (approved 2026-11-23), record: [milestones/milestone-40.md](milestones/milestone-40.md). Go only. Built as slices 40a to 40d, one PR per phase. **Done: every phase is merged (2026-12-14).** It stays here until the owner's milestone review, then moves out of this list.
- 40a: tenant ids and the tenant column on every shared table, per-tenant rules, per-person contacts and preferences, isolation of the console and both dispatchers, `POST /v1/notify` through the attention pipeline, contract files 19 to 23 (Go only) and [app-integration.md](app-integration.md).
- 40b: `POST /v1/feedback`, a signed callback to the app, action links in messages. 40c: feedback analytics and app-submitted learning suggestions. 40d: an in-app feed and Slack direct messages.
- Critical events keep every guarantee: they never touch AI, merging, muting, delay or budgets, and are delivered inline.
- Not in this milestone: tenant digests (held `digest` items show in the in-app feed in 40d; scheduled email and Slack digests are tracked under milestone 47), per-tenant API keys (milestone 50), Java parity.

## Milestone 41: Delivery channels
SMS, Novu and further providers behind `NotificationProvider`.
- SMS (with the daily cap and no caller-chosen numbers) and the `NovuProvider` in Java; the channels API.
- Custom providers such as Courier and Knock, by demand, behind the same abstraction; never tightly coupled to one vendor.
- Critical events still go to every configured channel, inline.

## Milestone 42: Metrics
System health and usage metrics.
- `/metrics` and the analytics endpoints in Java, matching Go; counters for decisions per class, queue depth, dead letters, budget use and digest counts, and the OTLP span exporter's `sent`, `dropped` and `failed` counts (deferred here by the milestone 39 plan).
- Documented names and an example dashboard.

## Milestone 43: Inbox and read-path optimization
Inbox features, retention policies and finding F10.
- Inbox in Java, and event retention (purging old events) in Java as well as Go.
- **F10:** replace `inbox.Service.load`, the digest and learning reads, `GET /api/traces` and `GET /api/traces/{id}`, and the MCP `get_recent_events` and explain lookups, all of which read the newest 1000 events through `event.List` (Go) or `listRecent` (Java), with SQL filtering, sorting and keyset paging, in both services; counters for analytics.
- Acceptance: the inbox and a trace show events older than the newest 1000, results match the current behaviour for small data, and response time stays flat as events grow.

## Milestone 44: SDK foundation
TypeScript/JavaScript and Go SDKs, and a standard `/api/events` contract. Today only Python has an SDK ([../sdk/python](../sdk/python/README.md)). Phase 44a built the SDK test contract ([../sdk/contract](../sdk/contract/README.md)), with Python as its reference runner; record: [milestones/milestone-44.md](milestones/milestone-44.md).
- An SDK publishes agent steps to `POST /api/events` with `traceId` and `parentEventId` chaining, times tool calls, records retries, tokens and cost, never breaks the agent by default, and never decides severity (an agent's own severity is data; the rules set the class). Standard library or built-in HTTP client only; tested against a fake server and the real service binary; one CI job per SDK.
- A language-neutral SDK test contract, like `docs/contract`.
- Leanings recorded by the owner on 2026-11-21, to be confirmed in the plan: **hand-written** thin SDKs held to the shared JSON test contract (no OpenAPI code generation); **TypeScript and Go first** (the Go SDK can be used at once by the owner's own Go apps); cover **`/notify`** as well as `/api/events`. Java, .NET and Ruby SDKs and publishing (npm, Maven Central, pkg.go.dev, NuGet) come later, by demand.

## Milestone 45: Security, edge hardening and the critical double send
- **F2** double send of a critical event (moved here from core resilience (milestone 46, then numbered 45) by the owner on 2026-11-21, so the critical path is fixed before anything else hardens): reserve the event id before delivering (pending, deliver, mark sent), keeping delivery inline and dedup never merging critical events. Concurrent redelivery sends once; a failed send still lets the sender retry; the invariant tests still pass.
- **F1** inbound rate limiting: per-key limits on `/webhooks/github`, `/api/events`, `/notify`, `/api/mcp` and `/api/traces` (the last two deferred here by the milestone 39 plan), 429 when exceeded, the same in Go and Java, a new contract file. A flood is limited; critical events from a key within its limit are unaffected.
- **F11** trusted proxy: a `TRUSTED_PROXY` setting that reads `X-Forwarded-For` only from the proxy, in both services, so per-address limits are per person and a spoofed header from outside is ignored.
- **F12** sessions across sites: host the console and the API on one site (custom domain) so sign-in works without `AUTH_COOKIE_SAMESITE=none`.
- **F6** Java SSRF: check the address at connect time, or pin the resolved address, as Go does; a host whose DNS changes between check and connect is refused.
- **L1** secrets: secret management for deployments, local defaults kept clearly local; the deployment guide names where each secret lives.

## Milestone 46: Core resilience and audit
- **L2 to L5** audit gaps: audit list queries for unbounded selects, profile inbox and analytics queries, inspect heavy query plans, search discarded errors. A written results table; fixes as small changes.
- Housekeeping: raise packages below 80 percent coverage. Phase 46d (awaiting review): the two service-level `k8s/` directories are one root `k8s/` now.

## Milestone 47: Identity and console
- Account lifecycle: email verification and password reset (needs SMTP or Novu configured), single sign-on in Java.
- Per-person delivery: resolve a person's address at send time without storing it in jobs; personal digests, personal schedules and budgets. **Milestone 40 already delivers this for app tenants** (the contact is looked up when the email is sent, per-person preferences and a per-person budget); what remains is the same for the console's own people.
- Console: screens for rule predicates, per-rule channels, channels, personal preferences and "my digest"; translations for the newer screens; component tests.

## Milestone 48: Queue and scale
- NATS (named in the stack, unused today) if polling stops being enough.
- Share the circuit breaker across replicas.
- Acceptance: several replicas of Go and Java on one database and one broker behave as one service, and the invariant tests still pass.

## Milestone 49: Production readiness
- Verify against real services: PostgreSQL, Redis, Ollama, Claude, Novu, SNS and an OpenID provider; record the results and fix what they find. (MCP clients and the trace viewer were verified in slice 39d and are no longer part of this item.)
- Production hardening: AWS deployment, backup and restore drills, SLO dashboard, security review, load tests (the original milestone 10).

## Milestone 50: Hosted product
Split from production readiness (milestone 49, then part of 48) by the owner on 2026-11-21, so milestone 49 stays finishable.
- Multi-tenancy and billing for the hosted offering; event replay and an agent registry.
- **Milestone 40 already delivers** the tenant as a column on every shared table, tenant isolation of console reads and queues, and the `/v1` API for one app integration under one API key. **Still to do here:** per-tenant API keys, per-tenant Slack workspaces (OAuth), billing and a console for tenants.

## Where each earlier backlog item went
| Earlier item | Milestone |
|---|---|
| Learning, traces, MCP, SMS and Novu, metrics, inbox and retention | 38, 39, 41, 42, 43 |
| SDKs for other languages | 44 |
| F1, F2, F11, F12, F6, L1 | 45 |
| L2 to L5, housekeeping | 46 |
| F10 read-path window | 43 |
| Per-person delivery (for app tenants: 40), console completeness, account lifecycle | 47 |
| Queue and scale, observability exporter | 48, 39 |
| Providers (Courier, Knock, custom) | 41 |
| Verify against real services, production hardening | 49 |
| Hosted product (multi-tenancy, billing, replay, agent registry) | 50 (the tenant model and `/v1` API: 40) |
| An app integration (Taskify): tenant API, feedback, callbacks, analytics, learning, in-app feed, Slack DMs | 40 |

## Post-40 backlog
- **Java parity for the `/v1` tenant API** (contacts, rules, notify, preferences, feedback, callbacks and the later phases). **Not scheduled.** Milestone 40 is Go only; its contract files 19 and up carry `"goOnly": true` and Java's contract test reports them as skipped. When the owner schedules this, it needs its own approved plan, and the skipped files are the ready-made target.

## Milestone numbering (renumbered 2026-12-06)
Milestone 40 was inserted for the tenant API (decision 1 of the [tenant API plan](milestones/tenant-api-plan.md)), so the milestones that were numbered 40 to 49 are now 41 to 50. Milestone 39 and earlier plans and records keep the old numbers in their forward references (for example "milestone 41 metrics" in the milestone 39 plan means today's 42).

| Old | New | Milestone |
|---|---|---|
| 40 | 41 | Delivery channels |
| 41 | 42 | Metrics |
| 42 | 43 | Inbox and read path (F10) |
| 43 | 44 | SDK foundation |
| 44 | 45 | Security, edge hardening, critical double send |
| 45 | 46 | Core resilience and audit |
| 46 | 47 | Identity and console |
| 47 | 48 | Queue and scale |
| 48 | 49 | Production readiness |
| 49 | 50 | Hosted product |
