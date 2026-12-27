# High-level design (HLD)

This page gives the full picture of the platform. Read it first. The [low-level design](lld.md) gives the details.

## 1. Purpose

Notifications cost little to send. Human attention costs much. The platform decides **when, where, whether and how** to interrupt a person.

The platform is not a delivery service. Delivery services (SMTP, Novu, Slack, Teams, SMS) send messages. This platform decides which messages to send, and when to send them. It is above the delivery services.

The platform must:

- Send each critical event immediately, on every configured channel.
- Hold, group or delay events that are not urgent.
- Explain each decision in plain words.
- Learn from feedback, but change nothing without the approval of an admin.
- Run fully on your own computers, with Docker Compose. A cloud account is not necessary.

## 2. System context

```mermaid
flowchart LR
    GH["GitHub<br/>(webhooks)"] -->|"signed POST"| SVC
    AG["AI agents<br/>(SDK, MCP)"] -->|"agent steps"| SVC
    APP["App backends<br/>(for example Taskify)"] -->|"/v1/ API"| SVC
    OP["Operators and admins<br/>(web console)"] -->|"/api/ routes"| SVC
    SVC["Attention Orchestration<br/>Platform (Go service)"]
    SVC -->|"email"| MAIL["SMTP or Novu"]
    SVC -->|"webhook or DM"| CHAT["Slack, Teams"]
    SVC -->|"text"| SMS["SMS gateway<br/>(HTTP or Amazon SNS)"]
    SVC -->|"signed callback"| APP
    SVC -->|"optional"| LLM["Ollama or Claude<br/>(layer 2 only)"]
    SVC -->|"spans"| OTLP["OpenTelemetry collector"]
    SVC --- PG[("PostgreSQL")]
    SVC --- RD[("Redis")]
```

| Actor | What it does |
|---|---|
| GitHub | Sends webhooks. The service checks the HMAC signature of each one. |
| AI agents | Send each step of a run (`POST /api/events`), or use the MCP tools. |
| App backends | Use the `/v1/` API to send notifications to their own users. Each app is a tenant. |
| Operators and admins | Use the web console to read, decide, change rules and approve learning. |
| Delivery providers | Send messages. The service never depends on one provider. |
| Language models | Optional. They can only move a standard event to background. |

## 3. The four layers

The design has four layers. Each layer has one job.

| Layer | Job | Rule |
|---|---|---|
| 1. Event and policy | Ingest, normalize, validate, set the attention class, deduplicate, make threads, apply policy. | No AI, ever. |
| 2. Attention intelligence | Classify, score, group, make digests, schedule, learn preferences, explain. | The only layer that can use AI. It falls back to a deterministic heuristic. |
| 3. Delivery | Send through a provider: SMTP, Novu, Slack, Teams, SMS, webhook, Slack bot. | Not coupled to one provider. |
| 4. Feedback | Record opened, dismissed, undo, always, never, replies and app signals. | Becomes the evidence for layer 2. |

```mermaid
flowchart TB
    IN["Event in"] --> L1["Layer 1<br/>rules, dedup, policy"]
    L1 -->|"critical"| L3C["Layer 3<br/>send now, inline"]
    L1 -->|"standard or background"| L2["Layer 2<br/>classify, budget, digest"]
    L2 --> L3["Layer 3<br/>delivery queue"]
    L3C --> P["Person"]
    L3 --> P
    P -->|"feedback"| L4["Layer 4<br/>signals"]
    L4 -->|"evidence, then admin approval"| L2
```

A critical event goes from layer 1 directly to layer 3. It does not go through layer 2. [ADR 0001](../adr/0001-critical-events-bypass-everything.md) and [ADR 0002](../adr/0002-ai-only-in-layer-2-with-heuristic-fallback.md) give the reasons.

## 4. Deployable units

| Unit | Path | Job |
|---|---|---|
| Go service | `go-server/notification-service` (`cmd/notification-service`) | The reference service. It has all features. It owns the database schema. |
| Migrator | `cmd/migrate` | Creates or upgrades the schema, then stops. The Go service also migrates when it starts. |
| MCP server | `cmd/mcp-server` | A stdio Model Context Protocol server. It calls the Go or Java service over HTTP. |
| Java service | `java-server/notification-service` | A parity service on plain JDK 17. It never migrates. It has no `/v1/` API. |
| Web console | `apps/web` | React and TypeScript. It also runs as a static demo on GitHub Pages. |
| Python SDK | `sdk/python` | Sends agent steps with `trace_id` and `parent_event_id`. |

The Go service and the Java service must not both run the delivery queue on one database, unless both have the same channels. [ADR 0003](../adr/0003-go-owns-the-schema.md) gives the reasons.

## 5. Data stores

| Store | Necessary | Use | Without it |
|---|---|---|---|
| PostgreSQL 16 | No, but necessary in production | All durable data: events, decisions, queue, rules, accounts, feedback, learning, tenant data. | The service keeps data in memory. A restart loses all data. |
| Redis 7 | No | Shares the dedup window and the attention budget across replicas. | Each replica deduplicates and counts alone. |

The service does not use a message broker. Workers poll PostgreSQL with `FOR UPDATE SKIP LOCKED`. [ADR 0005](../adr/0005-workers-poll-postgresql.md) gives the reasons.

## 6. Tenancy

The platform has two kinds of data owner.

- **The workspace** is the console's own data. Its tenant id is `default`. People sign in to the console to use it.
- **A tenant** is an app, for example Taskify. It uses the `/v1/` API with the service API key. Each tenant has its own id, rules, contacts, preferences, callback URL and learning.

Workspace-scoped tables have a `tenant_id` column. Every console query reads only `tenant_id = 'default'`. Every `/v1/` request refuses the tenant `default`. A tenant cannot read the data of a different tenant. [ADR 0004](../adr/0004-tenant-isolation-by-column.md) gives the reasons.

## 7. Security architecture

| Area | Control |
|---|---|
| Service callers | The `X-API-Key` header (or `Authorization: Bearer` on `/v1/`). The service compares it in constant time. Without `API_KEY`, protected routes answer `503`. |
| People | Accounts with argon2id passwords, server-side sessions in the `attn_session` cookie, a CSRF token, roles (admin, member), lock-out, an audit log, and optional OpenID Connect. |
| GitHub | HMAC SHA-256 over the raw body. Without `GITHUB_WEBHOOK_SECRET`, the route answers `503`. |
| Outbound URLs | `https` only, host allow-lists, private addresses refused when the connection opens, no redirects. |
| Action links | Signed single-use tokens. Logs, metrics and spans contain only the route template. |
| Browser | CORS is closed until you list origins. Action pages and the API reference have a strict content security policy. |
| Secrets | Settings only, never in the database or the logs. |

The [threat model](../THREAT_MODEL.md) gives each threat and its evidence.

## 8. Quality goals

| Goal | How the design meets it |
|---|---|
| Safety of critical events | One code path. Tests prove that critical events skip AI, dedup merges, preferences, budgets and the worker. |
| Availability | A dedup or budget store failure lets the event through ("fail open"). A security check failure refuses the request ("fail closed"). |
| Scalability | The service has no state of its own. Add replicas. Redis shares the dedup window and the budget. The queue uses leases. |
| Low cost | One Go binary, PostgreSQL, and optional Redis. No broker, no cloud service, no SDKs for AWS or tracing. |
| Observability | JSON logs, Prometheus metrics with a closed label set, W3C trace context and an OTLP exporter. |
| Testability | Each store has a memory version and a PostgreSQL version. One contract test runs on both. |
| Maintainability | Clean architecture. Small interfaces. One composition root. |
| Portability | The Java service passes the same HTTP contract files (`docs/contract/`). |

## 9. Deployment views

**Local.** `docker compose up --build` starts PostgreSQL, Redis, the Go service on port 8080 and the Java service on port 8081. The profile `observability` adds Jaeger.

**Cluster.** The `k8s/` folder has an example Secret, `k8s/go/` and `k8s/java/`. Each of the two folders has a Deployment, a Service and a ConfigMap. Apply `k8s/go/` first. The Java service is optional. Its ConfigMap stops its queue dispatcher, digest schedule and learning schedule, because the Go service does this work. Run two or more replicas with `REDIS_URL` set. The schema migrates under an advisory lock, so replicas can start together.

**Upgrade order.** Upgrade the Go service first. The Java service waits up to 60 seconds for the schema, and then refuses to start if the schema is old.

The [deployment guide](../deployment.md) and the [runbook](../runbook.md) give the procedures.

## 10. Technology choices

| Choice | Reason | Decision |
|---|---|---|
| Go, standard library HTTP | One small binary, fast start, strong concurrency, no framework and no vendor SDKs. | [ADR 0011](../adr/0011-standard-library-and-no-vendor-sdks.md) |
| PostgreSQL as store and queue | One durable system to operate. `SKIP LOCKED` gives a safe queue. | [ADR 0005](../adr/0005-workers-poll-postgresql.md) |
| Redis, optional | Shared counters for several replicas. Not necessary for one replica. | [ADR 0005](../adr/0005-workers-poll-postgresql.md) |
| A deterministic heuristic before any model | The service works with no model, and its decisions are repeatable. | [ADR 0002](../adr/0002-ai-only-in-layer-2-with-heuristic-fallback.md) |
| A shared HTTP contract in JSON files | Two languages, one behaviour. | [ADR 0007](../adr/0007-shared-http-contract.md) |
| Memory and PostgreSQL stores with one contract | Fast unit tests and real database tests check the same rules. | [ADR 0010](../adr/0010-one-store-contract-for-memory-and-postgresql.md) |
| React and TypeScript console, no UI library | Small, fast, and easy to keep. | [frontend.md](../frontend.md) |
