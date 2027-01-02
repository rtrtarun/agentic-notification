# Attention Orchestration Platform: Architecture

*Status as of 2026-12-15, `master` after milestone 40. **For the current design in depth, read the [technical manual](manual/README.md)** (HLD, LLD, every flow, feature and setting, checked against the code on 2026-12-15), the [decision records](adr/README.md), the [threat model](THREAT_MODEL.md) and the [edge cases](EDGE_CASES.md). Sections 15 to 17 of this page were redrawn from the code on the same date. The `/v1` tenant API of milestone 40 (Go only) is described in section 10.7, the [app integration guide](app-integration.md) and the [API reference](api-reference.md). The Go backend and console are described as of milestone 33, with learning score tuning (milestone 38) in the endpoint list; the Java service, which now matches Go for everything in [java-service.md](java-service.md) "What it does today", is described there, and the live status of both is [implementation-sync.md](implementation-sync.md). Sections 3, 5, 12, 13, 14, 19 and 22 and the terminology table in section 4 are current. The flows, contracts and diagrams in sections 6 to 11 and 15 to 18 describe the original pipeline; later milestones extended them and the milestone records (in [archived/milestones/](archived/milestones/)) are the detailed record, so check one before relying on a detail there.*
*Scope of this document: the Go backend (`go-server/notification-service`) and the web console (`apps/web`), with the Java service and the deployment files described where they touch them.*

> **Notifications are cheap. Human attention is expensive.**
> The platform decides *whether, when, where and how* a person should be interrupted. Providers such as Novu only deliver.

**Contents**

1. [Purpose and Scope](#1-purpose-and-scope)
2. [Source Documents and References](#2-source-documents-and-references)
3. [Executive Summary](#3-executive-summary)
4. [Terminology Reconciliation](#4-terminology-reconciliation)
5. [Feature Inventory](#5-feature-inventory)
6. [Feature Architecture](#6-feature-architecture)
7. [Definition Model](#7-definition-model)
8. [System Architecture](#8-system-architecture)
9. [Component Inventory](#9-component-inventory)
10. [End-to-End Flows](#10-end-to-end-flows)
11. [The Data Contracts](#11-the-data-contracts)
12. [What Has Been Delivered](#12-what-has-been-delivered)
13. [Forward Roadmap](#13-forward-roadmap)
14. [Architecture Delta Summary](#14-architecture-delta-summary)
15. [ER Diagram](#15--er-diagram-entity-relationship)
16. [UML: Key Class Relationships](#16--uml-key-class-relationships)
17. [Pipeline Lifecycle: State Machine](#17--pipeline-lifecycle-state-machine)
18. [Design Patterns Used](#18--design-patterns-used)
19. [Key API Endpoints](#19--key-api-endpoints)
20. [Cross-Cutting Concerns](#20-cross-cutting-concerns)
21. [Guidance Per Role](#21-guidance-per-role)
22. [Status-at-a-Glance](#22-status-at-a-glance)
23. [Change Record](#23-change-record)

---

## 1. Purpose and Scope

This is the single architecture reference for the Go backend of the Attention Orchestration Platform. It answers four questions:

1. What is the system *meant* to be (the product model)?
2. What *actually exists* in the code today?
3. Where do the documents, the plan and the code disagree?
4. What gets built next, and in what order?

It is written to be checked against the code. Every component, route, table and environment variable named here exists on `feature-impl` unless it is explicitly marked **planned**.

**In scope:** the Go service, its data model, its interfaces and its operating model.
**Out of scope:** AI model design, the Java service internals (see [java-service.md](java-service.md)), and commercial/SaaS concerns.

### 1.1 The 30-second mental model

```mermaid
flowchart LR
    SRC["Event sources<br/>GitHub webhooks, /notify callers"] --> L1
    subgraph L1["Layer 1: Event and Policy (deterministic, no AI)"]
        direction LR
        N["Normalise"] --> P["Policy rules<br/>critical / standard / background"] --> D["Dedup and thread"]
    end
    L1 -->|critical| L3
    L1 -->|"standard / background<br/>status = queued or merged"| Q[("events table<br/>waiting for Layer 2")]
    Q -.->|"planned"| L2["Layer 2: Attention Intelligence (AI)<br/>classify, group, digest, schedule"]
    L2 -.-> L3
    subgraph L3["Layer 3: Delivery"]
        direction LR
        PR["Provider interface"] --> CH["Email / Slack / Teams<br/>(Novu planned)"]
    end
    L3 --> U(("Person"))
    U -.->|"opened, dismissed, undo,<br/>always, never, replies"| L4["Layer 4: Feedback"]
    L4 -.->|"training signals (planned)"| L2
```

Solid arrows exist today. Dashed arrows are planned. The one rule that never bends: **critical events never touch AI and are never merged or suppressed.**

### 1.2 System context

```mermaid
flowchart TB
    GH["GitHub"] -->|"signed webhook"| SVC
    OPS["Operators / agents / n8n"] -->|"POST /notify (API key)"| SVC
    WEB["Attention console<br/>apps/web"] -->|"GET /events, GET /health, POST /feedback"| SVC
    PROM["Prometheus"] -->|"GET /metrics (API key)"| SVC
    subgraph SVC["Go service: notification-service"]
        direction TB
        API["HTTP interface"]
        PIPE["Pipeline"]
        DELIV["Delivery"]
    end
    SVC --> PG[("PostgreSQL<br/>events")]
    SVC -.->|"optional REDIS_URL"| RD[("Redis<br/>dedup window")]
    SVC -->|"SMTP"| MAIL["Mail server"]
    SVC -->|"HTTPS webhooks"| CHAT["Slack / Teams"]
    SVC -.->|"learning stub"| OLL["Ollama (local LLM)"]
    JAVA["Java service<br/>(parallel implementation)"] -.-> MAIL
```

---

## 2. Source Documents and References

Current documents are indexed in [README.md](README.md). Superseded notes (the original design narrative, the console design audit, market and vision notes, milestones 1 to 33) are in [archived/](archived/README.md).

| Document | What it is | Reliability today |
|---|---|---|
| [`AGENTS.md`](../agents.md) | Project charter: layers, rules, tech stack, the 10-milestone plan | Authoritative for intent. Milestone *numbers* no longer match the implemented milestones (see section 3) |
| [`implementation-sync.md`](implementation-sync.md) | What is built, proven, open and decided | Current; the status source of truth |
| [`roadmap.md`](roadmap.md) | What is not built yet | Current |
| [`java-service.md`](java-service.md) | The Java service: scope, layout, configuration, tests | Current |
| [`frontend.md`](frontend.md) | The console: screens, design language, states, structure | Accurate (component-level audit: [archived/design-notes/ui-architecture.md](archived/design-notes/ui-architecture.md)) |
| [`contract/`](contract/README.md) | Shared HTTP contract both services pass | Current |
| [`milestones/`](milestones/README.md) | The record of the current milestone (39); finished milestones 1 to 38 are in [archived/milestones/](archived/milestones/) | Accurate for what each delivered |
| [`rules/coding-standards.md`](rules/coding-standards.md) | Enforced and review-time standards | Accurate; items marked `[Gap]` are tracked |
| [`deployment.md`](deployment.md), [`runbook.md`](runbook.md) | Going live; symptoms, causes, actions | Accurate |
| [`CHANGELOG.md`](CHANGELOG.md) | Running index of every change | Accurate |
| [`.claude/`](claude-code.md) | Claude Code setup: `CLAUDE.md`, subagents, skills (`golang-pro`, `tarun-code-review`, `verify`, `milestone`, `api-requests` and others) | Accurate |

**External references cited by the project:** Novu design guide (digests, multi-channel), Apple notification summaries, Horvitz et al. (intelligent notification platform), MagicBell UI patterns.

---

## 3. Executive Summary

### The consolidated feature model

The product is **four layers around one invariant**.

| Layer | Job | Technology | AI allowed |
|---|---|---|---|
| **1. Event and Policy** | Ingest, normalise, validate, classify by rule and payload predicate, deduplicate, thread, apply preferences, overrides and the attention budget | Go, YAML and API-edited rules, PostgreSQL, Redis (optional) | **Never** |
| **2. Attention Intelligence** | Classify standard events, summarise held events into digests, explain decisions, suggest rule changes from feedback | A deterministic heuristic by default; optionally Ollama or Claude behind the same interfaces, with the heuristic as the fallback | Only here |
| **3. Delivery** | Send through channels behind an abstraction | SMTP, Novu (optional, email), Slack and Teams webhooks, SMS (mock, HTTP or SNS), a durable retry queue | No |
| **4. Feedback** | Capture opened, dismissed, undo, always, never, replies; store them; turn "always" and "never" into visible, reversible overrides | Go, PostgreSQL | No |

**The invariant, "never suppress" bucket:** security alerts, P1 incidents, payment failures and outages are `critical`. They skip Layer 2 entirely, are never merged by deduplication, are never muted, delayed, budgeted, deferred to a worker or changed by a suggestion, and are delivered synchronously, to every configured channel, before being recorded. An AI agent reporting its own step cannot make that step critical: only a rule decides the class. Each milestone from 25 on carries tests that pin this.

### What exists (milestone 33, plus 34 to 40 below)

- **Ingestion:** GitHub webhooks (HMAC, replay-safe IDs) and agent events (`POST /api/events`), both through the same pipeline; `/notify` for direct messages; an MCP server over stdio and `POST /api/mcp`.
- **Layer 1:** rules edited at run time (conditions on source, type, repository and payload predicates; optional per-rule channels; locked critical rules; strict YAML), deduplication and threading (in process or Redis; agent runs are one thread), quiet hours and mutes, always and never overrides, a rolling attention budget, an asynchronous worker that can take the attention step off the ingest path and release events held for quiet hours.
- **Layer 2:** heuristic classifier, digests (workspace-wide and per person), plain-language explanations, a learning engine that turns stored feedback into reviewable suggestions, optional Ollama and Claude adapters with a circuit breaker, a rate cap, redaction and strict validation of answers.
- **Layer 3:** a durable delivery queue with retries and dead letters, email through SMTP or Novu, Slack and Teams, SMS, strict STARTTLS option.
- **Layer 4:** stored, attributed feedback; overrides; audit trail.
- **Accounts:** argon2id passwords, server-side sessions, CSRF, roles, sign-in lock-out, generic OpenID Connect with an Entra ID shortcut; the API key still works for services.
- **Reading:** an inbox with state, filters and bulk actions, all notifications, activity, analytics, traces, digests, explanations, live updates, cursor pagination.
- **The console** (`apps/web`, React and TypeScript): 15 screens including Traces, five colour themes, nine languages (the newest screens are English only), and a complete demo mode that powers the hosted site.
- **Operations:** Prometheus metrics, structured logs with request IDs, `traceparent` propagation and span logs, retention, graceful shutdown, Docker Compose, Kubernetes manifests, GitHub Pages and GHCR workflows.
- **Since milestone 33:** the Java service at parity for the core (milestones 34 to 39b; the first 18 contract files); learning score tuning with admin approval (38); OTLP span export (39c); the Go-only `/v1` tenant API for app integrations (40): contacts, per-person preferences and budgets, tenant rules, `POST /v1/notify`, feedback and a feedback report, signed callbacks, single-use action links, the in-app feed, Slack direct messages through a bot, and app-submitted learning suggestions; and an interactive API reference at `/docs` (`API_DOCS_ENABLED`).
- **Size (milestone 36 count, not updated since):** 33 Go packages and two commands, about 690 Go test functions (milestone 36 count), 238 Vitest tests, and 376 Java tests offline (milestone 39b).

### What is not as complete as it looks

1. **Several parts have only run against fakes.** The PostgreSQL stores added in milestones 22 to 32, the Redis budget script, the Ollama and Claude adapters, Novu, SNS, OpenID Connect and the MCP server were tested against in-memory stores, local fake servers or recorded shapes. The PostgreSQL and Redis parts are exercised by integration tests that run only in CI, where they passed (section 12.2). What remains unproven is everything that needs a real third-party service: Ollama, Claude, Novu, SNS, an OpenID provider and a real MCP client.
2. **NATS is not used.** It is named in the intended stack (`AGENTS.md`) but is not in the Compose file and nothing publishes or consumes. The asynchronous worker polls a PostgreSQL queue; delivery polls too.
3. **A second implementation exists.** `java-server/` is a parallel notification service that this work did not review, and its CI job failed. **Decision (project owner): it is being implemented to the same standard as the Go service**, milestone by milestone. Milestone 34 built the core (rules, dedup, critical delivery, PostgreSQL persistence in the Go schema) and a shared HTTP contract (`docs/contract`); the rest follows.
4. **Workspace delivery targets are workspace-wide.** Since milestone 47e, a console person can choose a schedule, and the service delivers their personal digest by email and Slack when `PERSONAL_DELIVERY=on`. App tenants (milestone 40) do get per-person delivery: the dispatcher reads each person's address from `contacts` at send time.
5. **Tracing** is `traceparent` propagation, span logs and, since milestone 39c, an OTLP/HTTP exporter (`OTEL_EXPORTER_OTLP_ENDPOINT`).
6. **Learning is advisory.** It proposes rule and override changes; an admin applies them. Nothing changes silently.
7. **Newer console screens are English only**, and have no fields yet for rule predicates, per-rule channels or personal preferences (API only).
8. **Two overlapping send paths remain:** `POST /notify` and the event pipeline.

### What comes next

Run everything against the real services it was written for (PostgreSQL, Redis, Ollama, Claude, Novu, SNS, an OpenID provider, a real MCP client), per-person delivery, NATS or another queue if polling stops being enough, and the SaaS concerns (tenancy, billing). Section 13 lists them.


---

## 4. Terminology Reconciliation

The documents use several words for the same idea, and one word for several ideas. This is the canonical vocabulary used in this document.

| Canonical term | Also seen as | Meaning | In code |
|---|---|---|---|
| **Event** | notification, alert, signal | A normalised thing that happened in a source system | `event.Event` |
| **Attention class** | notification class, priority bucket, criticality | `critical`, `standard`, `background` | `Event.AttentionClass`, `event.Attention*` |
| **Never-suppress bucket** | critical path, bypass | The `critical` class and the guarantees attached to it | `pipeline.Handle` critical branch |
| **Decision state** | decision status, outcome | What the system decided for an event: status, reason, matched rule, confidence | `event.DecisionState` |
| **Decision status** | state, lifecycle | `sent`, `queued`, `merged`, `digest`, `delayed`, `budget_exceeded` (all assigned since milestone 25 to 29) | `event.Decision*` |
| **Policy rule** | smart rule, routing rule | A YAML condition (source, type, repository) mapped to an attention class | `policy.Rule` |
| **Policy engine** | rule engine | First-match evaluator of rules | `policy.Engine` |
| **Dedup key** | merge key | Fingerprint of "the same thing again" | `dedup.DedupKey` |
| **Thread** | group, conversation | Events about one subject (a PR, an issue) | `Event.ThreadID` |
| **Pipeline** | orchestrator, flow | The ordered Layer 1 flow plus delivery and persistence | `pipeline.Pipeline` |
| **Provider** | channel, connector, vendor | An implementation that delivers a message | `delivery.Provider` |
| **Channel** | | A medium: email, Slack, Teams, SMS | provider-specific |
| **Delivery** | send, dispatch | Calling providers to reach a person | `delivery.Service` |
| **Feedback** | signal, label | A user's reaction to a notification | `feedback.EventFeedback` |
| **Attention budget** | interruption budget | A rolling cap on standard interruptions per workspace (`ATTENTION_BUDGET_PER_HOUR`); events over it are held for the next digest, never dropped | `pkg/budget` |
| **Digest** | summary, roll-up | One message summarising held events, workspace-wide or per person | `pkg/attention` |
| **Agent** | (1) the sender in `/notify`, (2) AI agents in the vision docs, (3) "Layer 2" | In `/notify`, `agent` identifies the caller (`AgentInfo`). It is *not* the AI layer | `notification.AgentInfo` |
| **Attention Layer / Layer 2** | AI layer, intelligence | The only place judgement (as opposed to a rule) lives: classification, digests, explanations, suggestions. Optional models sit behind the same interfaces as the heuristic | `pkg/attention`, `pkg/attention/llm`, `pkg/learning` |
| **Console** | dashboard, web app, UI | The operator-facing web app that shows decisions and takes feedback | `apps/web` |
| **Ledger** | event list, timeline | The console list; row size follows attention class | `components/Ledger.tsx` |
| **Flag** | badge, pill | Shape and colour marking a class (pennant, square, outline) or a merge (swallowtail) | `components/Flag.tsx` |
| **Replay / redelivery** | retry | GitHub resending the same delivery ID | `pipeline.ErrDuplicateDelivery` |
| **Suppression vs budget** | | Suppression hides an event; budget defers it. Critical is never subject to either | design rule |

---

## 5. Feature Inventory

Status: **Done** (built, tested), **Partial** (built, with a known gap), **Planned** (designed, not built), **Not planned** (in a vision document only).

| # | Feature | Layer | Status | Where | Notes |
|---|---|---|---|---|---|
| 1 | GitHub webhook ingestion | 1 | Done | `server/handlers.go` | Any GitHub event type; payload stored as JSONB |
| 2 | Webhook signature verification | 1 | Done | `server/webhook_auth.go` | HMAC-SHA256, constant time, fail closed |
| 3 | Event normalisation | 1 | Done | `normalizeGitHubEvent` | GitHub only; ID embeds the delivery ID |
| 4 | Redelivery idempotency | 1 | Done | `pipeline`, `event.Exists` | `200 duplicate`, nothing re-sent |
| 5 | Policy rules from YAML | 1 | Done | `policy` | Source, event type, repository; first match wins |
| 6 | Attention classes | 1 | Done | `event`, `policy` | Unknown classes rejected at load |
| 7 | Deduplication | 1 | Done | `dedup` | Memory or Redis; window `DEDUP_WINDOW` |
| 8 | Threading | 1 | Done | `dedup.ThreadID` | By repo and PR/issue number |
| 9 | Grouping (many events into one) | 1/2 | Done | `pkg/attention` | Threads, and digests that group held events by repository and source |
| 10 | Persistence and retention | 1 | Done | `event`, `db` | PostgreSQL, 90 days default |
| 11 | Critical delivery, never merged | 1/3 | Done | `pipeline` | Synchronous, all channels concurrent |
| 12 | Email delivery (SMTP) | 3 | Done | `delivery.SMTPProvider`, `mail` | STARTTLS when offered |
| 13 | Slack and Teams delivery | 3 | Done | `delivery.WebhookProvider` | https and allow-list; private IPs blocked |
| 14 | SMS delivery | 3 | Done | `pkg/sms`, `delivery.SMSProvider` | Mock, HTTP and Amazon SNS gateways; daily cap |
| 15 | Novu provider | 3 | Done | `delivery/novu.go` | Email, with SMTP as the fallback; not run against the real service |
| 16 | Agent `/notify` API | 3 | Done | `server`, `notification` | Validated, authenticated |
| 17 | Feedback capture | 4 | Done | `pkg/feedback` | Stored, attributed, validated against the event |
| 18 | Overrides (always/never notify) | 4 | Done | `pkg/overrides` | Visible and reversible; never apply to critical events |
| 19 | Preference storage | 4 | Done | `pkg/preferences` | Workspace and per person; quiet hours and mutes |
| 20 | AI classification of standard events | 2 | Done | `pkg/attention`, `pkg/attention/llm` | Heuristic by default; Ollama or Claude optional with fallback; models not run against the real services |
| 21 | Digest generation | 2 | Done | `pkg/attention` | Workspace and per person; stored; the workspace one can be delivered |
| 22 | Scheduling and attention budget | 2 | Done | `pkg/budget`, `attention.Worker` | Rolling budget; quiet-hours release; async worker (opt in) |
| 23 | Learning from feedback | 2 | Done | `pkg/learning` | Reviewable suggestions; an admin applies them; never touches critical or locked rules |
| 24 | Natural-language explanation | 2 | Done | `GET /api/explain/{id}` | Templated sentences; a model may reword them, labelled |
| 25 | Metrics and latency histograms | ops | Done | `metrics` | Prometheus text, per route |
| 26 | Structured logs and request IDs | ops | Done | `server/requestid.go` | JSON, `request_id` |
| 27 | Distributed tracing | ops | Partial | `pkg/telemetry` | `traceparent` and span logs; no collector export |
| 28 | Event read API | UI | Done | `server` | `GET /events` and `GET /api/notifications` with cursor pagination |
| 30 | MCP server and SDK | integration | Done | `pkg/mcp`, `cmd/mcp-server`, `sdk/python` | Over stdio and `POST /api/mcp`; not tried with a real MCP client |
| 32 | NATS event bus | infra | Planned | | In the intended stack only; not in Compose, and nothing uses it (the worker and delivery poll PostgreSQL) |
| 33 | Attention console | UI | Done | `apps/web` | 15 screens, demo mode, themes, languages |
| 34 | Multi-source ingestion (not only GitHub) | 1 | Done | `pkg/agentevents` | Agent events through `POST /api/events` into the same pipeline |
| 35 | Authentication for users | security | Done | `pkg/auth` | Sessions, roles, OpenID Connect; not run against a real provider |
| 36 | Agent event ingestion and traces | 1/UI | Done | `pkg/agentevents`, `pkg/traces` | Trace, parent and agent name; telemetry in `payload.metadata`; Traces screen |
| 37 | Payload predicates and per-rule channels | 1 | Done | `pkg/policy` | Strict YAML; a critical rule cannot choose channels |
| 38 | Asynchronous attention worker | 2 | Done | `attention.Worker`, `event.WorkQueue` | `FOR UPDATE SKIP LOCKED`; opt in with `ATTENTION_ASYNC` |
| 39 | Cursor pagination | UI | Done | `pkg/pagination` | `(created_at, id)`; numbered pages still work |
| 40 | Strict STARTTLS | 3 | Done | `pkg/mail` | `SMTP_REQUIRE_STARTTLS` |
| 41 | Per-person preferences and digests | 2/4 | Partial | `pkg/preferences`, `pkg/attention` | Stored and readable; not delivered to the person |
| 42 | Event replay | UI | Not planned | | Vision document only |
| 43 | Agent registry | integration | Done | `pkg/agents` | Go and console (milestone 50b). Only descriptive: it does not control ingestion |
| 44 | Hosted workspaces | security | Partial | `pkg/orgs` | Go only (milestone 50c-lite). Workspaces and keys (50c-lite); a workspace key reads its own events, inbox, traces and analytics (50d-lite); open sign-up with single sign-on makes a workspace for each new person (MVP step 3); alerts go to the in-app inbox of the workspace, which can act on them and manage its own agent keys (MVP step 4) |

---

## 6. Feature Architecture

### The logical model

Four nouns and one verb drive everything.

```mermaid
flowchart TB
    subgraph Definitions["Definition layer (data, not code)"]
        RULES["Policy rules<br/>YAML"]
        CLASSES["Attention classes<br/>critical / standard / background"]
        STAT["Decision statuses"]
    end
    subgraph Runtime["Runtime layer"]
        EV["Event"]
        PIPE["Pipeline (the verb: decide)"]
        DEC["Decision state"]
    end
    subgraph Effects["Effect layer"]
        STORE[("events table")]
        SEND["Delivery"]
        FB["Feedback"]
    end
    RULES --> PIPE
    CLASSES --> PIPE
    EV --> PIPE
    PIPE --> DEC
    DEC --> EV
    PIPE --> SEND
    PIPE --> STORE
    FB -.->|"future: adjusts rules and prefs"| RULES
```

The pipeline is the only place that decides. Handlers decode and encode. Repositories store. Providers send. Layer 2, when built, becomes a second decider for events the pipeline leaves `queued`; it never sees `critical`.

---

## 7. Definition Model

"Definition" means the data that tells the system *how to decide*, as opposed to the code that executes decisions.

### How the concepts relate

```mermaid
flowchart LR
    RF["RulesFile (YAML)"] -->|"1..n"| RULE["Rule<br/>name"]
    RULE -->|"when"| COND["RuleCondition<br/>source, eventType, repository"]
    RULE -->|"then"| OUT["RuleOutcome<br/>attentionClass, reason"]
    OUT -->|"must be one of"| AC["critical | standard | background"]
    ENG["Engine"] -->|"first match wins"| RULE
    ENG --> PD["PolicyDecision<br/>class, reason, matchedRule"]
    PD --> DS["DecisionState<br/>status, reason, matchedRule,<br/>modelVersion, confidence"]
    DS --> EVT["Event.DecisionState"]
```

- A **rule** is `name` + `when` (any of source, event type, repository; omitted fields match anything) + `then` (attention class and a human reason).
- Rules are evaluated **in file order; the first match wins.** No match means `standard` with the reason `no matching rule, default standard`.
- `ParseRules` rejects an empty file, a missing name, a missing class and an unknown class, so a typo such as `critcal` cannot silently demote an alert.
- With no `RULES_PATH`, built-in defaults apply: GitHub security advisories are critical; all other GitHub events are standard.
- The shipped `config/rules.yaml` adds Dependabot alerts (critical) and stars (background).

### What is missing from the definition layer

| Gap | Consequence |
|---|---|
| Conditions cannot test **payload fields** (severity, branch, label, author) | A `push` to `main` and to a feature branch look identical to the engine |
| No **priority or ordering controls** beyond file order | Rule authors must manage order by hand |
| No **per-user or per-team scope** | Every recipient gets the same classification |
| No **attention budget, quiet hours or schedule** definitions | Layer 2 has nothing to enforce |
| No **channel routing definitions**: critical recipients are the static `DEFAULT_NOTIFY_EMAIL` and Slack/Teams URLs | Cannot route "security to on-call, billing to finance" |
| **No rule versioning, audit trail or hot reload**; rules load once at start | Changing a rule needs a restart and leaves no history |
| **Unknown YAML keys are ignored** (non-strict decode) | A misspelt `eventTpye` silently matches everything |
| No **dry-run or test harness** for rules | Cannot preview what a rule change would do to past events |
| **Feedback types are not defined**: any string is accepted, and the dashboard offers `opened/dismissed/replied/ignored` while the charter names `opened/dismissed/undo/always/never/replies` | Training signals will be inconsistent |
| `DecisionState.ModelVersion` and `Confidence` exist but nothing sets them | Reserved for Layer 2 |

---

## 8. System Architecture

```mermaid
flowchart TB
    subgraph IF["Interfaces (pkg/server)"]
        direction LR
        MW["Middleware chain<br/>request id, CORS, logging and metrics,<br/>auth, timeout"]
        H["Handlers<br/>decode, call one method, encode"]
    end
    subgraph APP["Application"]
        direction LR
        PIPE["pipeline.Pipeline"]
        VAL["notification.ValidatingService"]
        NS["notification/impl"]
    end
    subgraph DOM["Domain"]
        direction LR
        EVT["event.Event"]
        POL["policy.Engine"]
        DD["dedup.Deduper (interface)"]
        REPO["event.Repository (interface)"]
        PROV["delivery.Provider (interface)"]
    end
    subgraph INF["Infrastructure"]
        direction LR
        PG["PostgresRepository"]
        MEM["InMemoryRepository"]
        MD["MemoryDeduper"]
        RD["RedisDeduper"]
        SMTP["SMTPProvider + mail"]
        WH["WebhookProvider"]
        MULTI["MultiProvider"]
    end
    IF --> APP --> DOM
    INF -. implements .-> DOM
```

Dependencies point inward. Interfaces live next to their consumers; implementations are injected in `server.NewServer`. There is no package-level mutable state.

### 8.1 Layer responsibilities

| Layer | Package(s) | Responsibility | Must not |
|---|---|---|---|
| **Interfaces** | `server`, `util` | Routing, auth, CORS, size and time limits, status codes, JSON | Contain business rules or SQL |
| **Application** | `pipeline`, `notification`, `notification/impl` | Orchestrate a use case; validate untrusted requests | Know about HTTP or SQL |
| **Domain** | `event`, `policy`, `dedup` (interface and key logic), `delivery.Provider`, `feedback` | Entities, rules, contracts | Import infrastructure |
| **Infrastructure** | `db`, `event.PostgresRepository`, `dedup.RedisDeduper`, `delivery.SMTPProvider`, `delivery.WebhookProvider`, `mail`, `learning`, `metrics` | Talk to PostgreSQL, Redis, SMTP, HTTP, Ollama | Decide policy |
| **Composition root** | `cmd/notification-service`, `server.NewServer` | Read config, build and wire everything | Hold logic |

### 8.2 Why the orchestrator exists

The `pipeline.Pipeline` is the single place where *decide* happens, for three reasons:

1. **It enforces the invariant.** The critical branch (deliver, then record) and the "never merge critical" rule live in one function, not scattered across handlers. A new ingestion route cannot bypass it.
2. **It makes failure behaviour explicit.** The order is fixed: duplicate check, policy, dedup, deliver, save. On a failed delivery or save it releases the dedup entry so the retry is processed, not suppressed. On a dedup-store outage it fails open.
3. **It keeps layers swappable.** Policy, deduper, repository and provider are injected interfaces, so Layer 2 can be added as another stage without touching handlers, and Novu can replace SMTP without touching the pipeline.

---

## 9. Component Inventory

The table lists the fifteen packages of the original pipeline. The service now has 40 packages and three commands; the full list is in the [LLD, section 1.1](manual/lld.md#11-packages).

| Package | Role | Key types and functions | Layer |
|---|---|---|---|
| `cmd/notification-service` | Entry point | `main`: load config, build slog logger, trap SIGINT/SIGTERM, run | root |
| `config` | Environment configuration, validated at start | `Config`, `LoadConfig`, `WebhookHostAllowList` | infra |
| `server` | HTTP routing, middleware, handlers, retention loop | `Server`, `NewServer`, `Handler`, `Run`, `eventsHandler`, `authMiddleware`, `webhookAuthMiddleware`, `corsMiddleware`, `timeoutMiddleware`, `runRetention` | interface |
| `pipeline` | The orchestrator | `Pipeline.Handle`, `ErrDuplicateDelivery`, `WithDeduper`, `WithLogger` | application |
| `notification` | Request model, validation | `NotificationRequest`, `Limits`, `ValidatingService`, `ErrInvalidRequest` | application |
| `notification/impl` | Default send service | `NotificationServiceImpl.Send` | application |
| `event` | Entity and persistence | `Event` (with `CreatedAt`), `DecisionState`, `Repository`, `Purger`, `PostgresRepository`, `InMemoryRepository` | domain / infra |
| `policy` | Rule engine | `Rule`, `Engine.Evaluate`, `LoadRulesFromFile`, `ParseRules`, `DefaultRules` | domain |
| `dedup` | Dedup and threading | `Deduper`, `MemoryDeduper`, `RedisDeduper`, `KeyStore`, `DedupKey`, `ThreadID` | domain / infra |
| `delivery` | Layer 3 providers | `Provider`, `Service`, `SMTPProvider`, `WebhookProvider`, `MultiProvider`, `StubProvider` | domain / infra |
| `mail` | Cancellable SMTP client | `Send` | infra |
| `db` | Connection and schema | `Connect`, `PoolConfig`, `Migrate`, `MigrateLocked` | infra |
| `feedback` | Layer 4 capture | `Recorder`, `InMemoryRecorder`, `EventFeedback` | domain |
| `learning` | Layer 2 stub | `Service.Summarize` (Ollama) | infra |
| `metrics` | Prometheus text exposition | `Registry`, `ObserveRequest`, `WritePrometheus` | infra |
| `util` | HTTP helpers | `WriteJSON`, `ErrorResponse` | interface |

**Other deployables:** `apps/web` (the console, below), `java-server/notification-service` (parallel Java service), `deploy/`, `k8s/`, `docker-compose.yml`.

**SDKs:** `sdk/python` (the Python SDK), `sdk/typescript` (the TypeScript SDK for Node.js 18 or later, server-side only, milestone 44b), `sdk/go` (the Go SDK, milestone 44c) and `sdk/contract` (the language-neutral SDK test contract, milestone 44a). Each SDK passes the contract against a fake server, and its CI job runs the live file against the real Go service. See [../sdk/README.md](../sdk/README.md).

### 9.1 Web console (`apps/web`)

React 18 and TypeScript, built with Vite, one runtime dependency beyond React (a self-hosted variable font). Logic lives in `lib/` and is unit-tested; components only render.

| Module | Role |
|---|---|
| `lib/api.ts` | The only code that calls `fetch`. Maps every failure to a kind (`unauthorized`, `unconfigured`, `unreachable`, `rejected`, `server`) |
| `lib/events.ts` | Plain-language labels, thread grouping, last-hour summary, relative time |
| `lib/settings.ts` | Service address and API key in `sessionStorage`; URL validation |
| `hooks/useEvents.ts` | Loads events, refreshes every 15 s while the tab is visible, keeps the last events during an outage |
| `components/` | `Header`, `Lead`, `Ledger`, `EventSheet`, `SettingsDialog`, `Notices`, `Flag` |

```mermaid
flowchart LR
    API["lib/api.ts<br/>fetch client"] --> HOOK["hooks/useEvents<br/>poll 15 s"]
    SET["lib/settings.ts<br/>sessionStorage"] --> APP["App.tsx"]
    HOOK --> APP
    LANG["lib/events.ts<br/>plain language, threads"] --> UI
    APP --> UI["Header, Lead, Ledger,<br/>EventSheet, Notices"]
    UI -->|"feedback"| API
```

Design language, states and copy rules: [frontend.md](frontend.md).

---

## 10. End-to-End Flows

### 10.1 Webhook to decision (the main flow)

```mermaid
sequenceDiagram
    autonumber
    participant GH as GitHub
    participant MW as Middleware
    participant H as Handler
    participant P as Pipeline
    participant R as Repository
    participant DD as Deduper
    participant D as Delivery
    GH->>MW: POST /webhooks/github (signature, event, delivery id)
    MW->>MW: request id, CORS, logging
    MW->>MW: size limit, HMAC check
    alt bad signature or no secret configured
        MW-->>GH: 401 or 503
    else signature valid
        MW->>H: request with timeout
        H->>H: validate event type, decode, build Event (id from delivery id)
        H->>P: Handle(ctx, event)
        P->>R: Exists(event id)
        alt already stored (redelivery)
            P-->>H: ErrDuplicateDelivery
            H-->>GH: 200 duplicate
        else new event
            P->>P: policy.Evaluate sets class and reason
            P->>DD: Check(event)
            alt class is critical
                P->>D: Send to email, Slack, Teams concurrently
                alt one or more channels failed
                    P->>DD: Forget(key)
                    P-->>H: error
                    H-->>GH: 500 generic (an operator redelivers it; GitHub does not)
                else at least one channel succeeded
                    P->>P: status = sent
                end
            else standard or background
                P->>P: status = merged if duplicate, else queued
            end
            opt delivery did not fail
                P->>R: Save (ON CONFLICT DO NOTHING)
                alt save failed
                    P->>DD: Forget(key)
                    P-->>H: error
                    H-->>GH: 500 generic
                else saved
                    P-->>H: result
                    H-->>GH: 202 accepted with class and decision state
                end
            end
        end
    end
```

### 10.2 Agent notification (`POST /notify`)

```mermaid
sequenceDiagram
    autonumber
    participant C as Caller
    participant MW as Middleware
    participant V as ValidatingService
    participant S as Service impl
    participant M as MultiProvider
    C->>MW: POST /notify with X-API-Key
    MW->>MW: auth (fails closed), body limit, timeout
    MW->>V: Send(request)
    V->>V: https, host allow-list, plain addresses,<br/>single-line title, size caps
    alt request invalid
        V-->>C: 400 with reason
    else request valid
        V->>S: Send
        S->>M: Send
        par concurrent channels
            M->>M: SMTP provider
        and
            M->>M: Webhook provider (private IPs blocked, no redirects)
        end
        M-->>S: joined errors or nil
        S-->>C: 202 accepted, or 500 generic
    end
```

### 10.3 Deduplication across replicas

```mermaid
flowchart LR
    E["Event"] --> K["DedupKey =<br/>thread | type | action | head commit"]
    K --> Q{"REDIS_URL set?"}
    Q -->|no| M["MemoryDeduper<br/>per process, 100k cap"]
    Q -->|yes| R["RedisDeduper<br/>SET NX with TTL = window"]
    M --> DUP{"duplicate in window?"}
    R --> DUP
    R -.->|"Redis error"| OPEN["fail open: treat as unique"]
    DUP -->|yes, standard/background| MERGE["status = merged,<br/>merged_into = original id"]
    DUP -->|yes, critical| KEEP["still delivered, never merged"]
    DUP -->|no| NEW["status = queued (or sent if critical)"]
```

### 10.4 Retention

```mermaid
flowchart LR
    T["Run at start, then hourly"] --> C["cutoff = now - EVENT_RETENTION"]
    C --> DEL["DELETE FROM events WHERE created_at < cutoff"]
    DEL --> LOG["log deleted count"]
```

Runs only when the repository is PostgreSQL and `EVENT_RETENTION` is above zero. It stops on shutdown.

### 10.5 Start-up and shutdown

```mermaid
flowchart TB
    A["LoadConfig"] --> B["Connect PostgreSQL (pool) and MigrateLocked"]
    B --> C["Connect Redis if configured (fails fast)"]
    C --> D["Load rules (YAML or defaults)"]
    D --> E["Build provider: webhook, plus SMTP if configured"]
    E --> F["Wire pipeline, validating service, metrics"]
    F --> G["Serve HTTP and start retention loop"]
    G --> H["SIGINT / SIGTERM"]
    H --> I["Shutdown with 10s grace"]
    I --> J["Wait for retention loop, close DB and Redis"]
```

### 10.6 Console: read and give feedback

```mermaid
sequenceDiagram
    autonumber
    actor O as Operator
    participant C as Console
    participant S as Service
    O->>C: open the console
    C->>S: GET /events?limit=200 (X-API-Key)
    alt key rejected (401)
        S-->>C: 401
        C-->>O: "The service rejected this API key." with Enter API key
    else service has no key set (503)
        S-->>C: 503
        C-->>O: "The service has no API key, so it refuses every request."
    else service unreachable
        C-->>O: "Can't reach the address" with the CORS setting to check
    else ok
        S-->>C: events, newest first, no payloads
        alt no events
            C-->>O: "No events yet." with webhook setup steps
        else events
            C-->>O: latest critical event, last-hour sentence, ledger
        end
    end
    loop every 15 s while the tab is visible
        C->>S: GET /events
    end
    O->>C: open an event
    C-->>O: reason, matched rule, what the class means
    O->>C: Dismiss (not offered: Never notify me, for critical)
    C->>S: POST /feedback {eventId, action}
    S-->>C: 202
    C-->>O: "Dismissed." with Undo (sends action undo)
```

### 10.7 App notification (`POST /v1/notify`, milestone 40a-4c, Go only)

An app backend (Taskify) sends one notification for one person. The guide for the people who call it is [app-integration.md](app-integration.md); the HTTP contract for it is `docs/contract/19` to `23`. It is decided by the same four-layer pipeline, with a tenant branch (`pipeline.handleTenant`) that never touches the console workspace's preferences, overrides, tuning, targets or digest.

```mermaid
flowchart TD
    A[POST /v1/notify<br/>API key only] --> B{valid? tenant not default}
    B -- no --> E400[400 names the field]
    B -- yes --> C[keyed lock on the event id<br/>id = n- + SHA-256 tenant, key]
    C --> D{event id already stored?}
    D -- yes --> E200[200 duplicate<br/>stored class and status]
    D -- no --> F[locked workspace critical rules,<br/>then the tenant's rules, else standard]
    F --> G[dedup with tenant keys<br/>critical is tagged, never merged]
    G --> H{critical?}
    H -- yes --> I[read the person's email<br/>send inline to that one address<br/>in-app, status sent]
    I -- send fails --> E503[forget dedup, store nothing<br/>503 Retry-After 5]
    H -- no --> J[heuristic only, never a model<br/>mute, quiet hours, per-person budget,<br/>channels narrowed by the rule]
    J --> K[queued or delayed email job,<br/>in-app only, or held: digest / budget_exceeded]
    I --> L[save the event]
    K --> L
    L --> E202[202 id, attentionClass, decisionStatus]
```

Critical events skip every box between the rules and the save except the inline send: no classifier, preferences, budget, request or rule channels, async worker or workspace channels. A person with no address (or an instance with no email provider) gets in-app only. Everything that is not a bad request answers 503 with `Retry-After: 5`, which Taskify retries. Held events carry the tenant and recipient, so the workspace list and digest never show them.

**Slack direct messages (40d-2).** With `SLACK_BOT_TOKEN` set, `slack` is a second tenant channel next to email. It is a delivery provider (`delivery.SlackBotProvider`, `chat.postMessage` to the person's `slackUserId`, one bot, one Slack workspace per deployment) behind the same `Provider` interface and the same tenant queue: a standard event queues an email job and a Slack job, the dispatcher sends the Slack one with link buttons built at send time from the stored notification (so no job holds a link), retries rate limits and outages (honouring `Retry-After`) and dead-letters permanent Slack errors. A critical event keeps its inline email exactly as before; the Slack DM is best-effort after it, in the background with its own timeout, so Slack can never delay, block or fail a critical delivery, and critical events are still never queued. The pipeline and domain only know a one-method `TenantSlack` interface.


---

## 11. The Data Contracts

### 11.1 Canonical event (Go and JSON)

```go
type Event struct {
    ID             string                 // "github-<event>-<delivery id>"
    Source         string                 // "github"
    EventType      string                 // header X-GitHub-Event
    Repository     string                 // payload.repository.full_name
    AttentionClass string                 // critical | standard | background
    DecisionState  *DecisionState
    DedupKey       string
    ThreadID       string                 // "source:repo:number"
    MergedInto     string                 // original event id when merged
    Payload        map[string]interface{} // full webhook body
    CreatedAt      time.Time              // set when stored
}
```

```json
{
  "id": "github-pull_request-72d3162e-cc78-11e3-81ab-4c9367dc0958",
  "source": "github",
  "eventType": "pull_request",
  "repository": "octo/repo",
  "attentionClass": "standard",
  "decisionState": {
    "status": "queued",
    "reason": "default routing",
    "matchedRule": "default-github"
  },
  "dedupKey": "github:octo/repo:42|pull_request|opened|",
  "threadId": "github:octo/repo:42",
  "createdAt": "2026-11-04T06:32:05Z",
  "payload": { "action": "opened", "number": 42 }
}
```

### 11.2 Policy rules (YAML)

```yaml
rules:
  - name: github-security-advisory
    when: { source: github, eventType: security_advisory }
    then: { attentionClass: critical, reason: security vulnerability detected }
  - name: default-github
    when: { source: github }
    then: { attentionClass: standard, reason: default routing }
```

### 11.3 Notification request (`POST /notify`)

```json
{
  "agent": { "name": "agent1", "owner": "dev", "group": "ops" },
  "title": "Alert",
  "message": "Hello",
  "emailRecipients": ["user@example.com"],
  "slackWebhookUrls": ["https://hooks.slack.com/services/..."],
  "teamsWebhookUrls": ["https://example.webhook.office.com/..."]
}
```

Limits: title one line, at most 200 characters; message at most 20,000; 20 recipients; 10 webhook URLs; https only; hosts from the allow-list.

### 11.4 Feedback

```json
{ "id": "", "eventId": "github-star-guid-1", "userId": "u1", "action": "dismissed", "reason": "noise", "createdAt": "" }
```

`eventId` and `action` are required. Nothing else is validated (see section 3).

### 11.4a Event list (`GET /events`)

```json
{
  "events": [
    {
      "id": "github-security_advisory-sa1",
      "source": "github",
      "eventType": "security_advisory",
      "repository": "octo/payments",
      "attentionClass": "critical",
      "decisionState": { "status": "sent", "reason": "security vulnerability detected", "matchedRule": "github-security-advisory" },
      "threadId": "github:octo/payments",
      "createdAt": "2026-11-04T06:32:05Z"
    }
  ]
}
```

Newest first. `limit` is 1 to 500 (default 100). The raw `payload` is deliberately omitted because it can carry names and emails.

### 11.5 Responses

| Case | Status | Body |
|---|---|---|
| Events listed | 200 | `{events: [...]}` newest first |
| Event accepted | 202 | `{status, eventId, attentionClass, decisionState}` |
| Webhook redelivery | 200 | `{"status":"duplicate","eventId":"..."}` |
| Validation failure | 400 | `{"error":"invalid notification request: <reason>"}` |
| Missing/invalid key | 401 | `{"error":"missing or invalid api key"}` |
| Server not configured | 503 | `{"error":"api key not configured"}` or `webhook secret not configured` |
| Body too large | 413 | `{"error":"request body too large"}` |
| Internal failure | 500 | `{"error":"internal error"}` (detail is in logs, keyed by `X-Request-ID`) |

### 11.6 Metrics

Both services serve `GET /metrics` in the Prometheus text format. The route needs the API key or a session. Milestone 42a adds decision, budget, digest and delivery counters, the span exporter's counts and one queue gauge. The request metrics (`http_requests_total{route,code}`, `http_request_duration_seconds`, `notifications_accepted_total`) were already there. [metrics.md](metrics.md) is the reference for every name, label and reporter.

Label values come from closed sets, so scanners cannot create unbounded cardinality. No metric carries a tenant, person, event or address. The counters only observe. Nothing reads them to decide. The Java service serves the same names (milestone 42b).

### 11.7 Configuration

Security: `API_KEY`, `ALLOW_UNAUTHENTICATED_API`, `GITHUB_WEBHOOK_SECRET`, `ALLOW_UNSIGNED_WEBHOOKS`, `CORS_ALLOWED_ORIGINS`, `NOTIFY_ALLOWED_WEBHOOK_HOSTS`, `NOTIFY_ALLOWED_EMAIL_DOMAINS`, `MAX_BODY_BYTES`, `REQUEST_TIMEOUT`. Delivery: `DISPATCHER_ENABLED` (default true; set false on one of two services sharing a database).
Storage: `DATABASE_URL`, `DB_MAX_OPEN_CONNS`, `DB_MAX_IDLE_CONNS`, `DB_CONN_MAX_LIFETIME`, `EVENT_RETENTION`, `REDIS_URL`, `DEDUP_WINDOW`, `RULES_PATH`.
Delivery and logs: `DEFAULT_NOTIFY_EMAIL`, `SMTP_*`, `SLACK_WEBHOOK_URL`, `TEAMS_WEBHOOK_URL`, `LOG_LEVEL`, `PORT`.
Defaults fail closed. Full table: [configuration reference](configuration.md).

---

## 12. What Has Been Delivered

### 12.1 Milestone history

Each milestone has its own document, `docs/milestones/milestone-N.md`, with decisions, tests, acceptance and honest limits. The running index is [CHANGELOG.md](CHANGELOG.md).

| Milestone | Delivered |
|---|---|
| 1 to 4 | Repository, Docker, CI, basic API and React app, API key authentication, configuration, logging, GitHub webhook ingestion and persistence, rule engine and criticality |
| 5 to 9 | Persistence of events and decisions, the delivery abstraction (`Provider`, `Service`), SMTP, a first in-memory feedback endpoint, an Ollama stub |
| 10 to 12 | Local deployment, the end-to-end critical pipeline with YAML rules, deduplication and threading |
| 13 | Security and production hardening (see [milestones/milestone-13.md](archived/milestones/milestone-13.md)) |
| 14 | Operator console and read API |
| 15 to 21 | Inbox with state and a detail drawer; All notifications; Overview, Activity and Analytics; editable Rules and Policies; Channels and Integrations; Preferences and live updates; Help and Support |
| 22 | Built-in delivery: a durable queue with retries and dead letters, SMS gateways |
| 23 | Accounts, sessions, roles and single sign-on |
| 24 | Stored feedback and always and never overrides |
| 25 | Attention Intelligence: heuristic classifier, digests, explanations |
| 26 | Ollama and Claude adapters behind Attention, with fallback |
| 27 | Verification: PostgreSQL contract tests and adapter replay tests |
| 28 | Learning engine: feedback becomes reviewable suggestions |
| 29 | Asynchronous attention worker and attention budgets |
| 30 | Strict rules, payload predicates, per-rule channels, per-person preferences and digests |
| 31 | AgentPulse: agent events, traces, the MCP server and the Traces screen |
| 32 | Novu provider, cursor pagination, request tracing, strict STARTTLS |
| 33 | This reconciliation of the documentation, and the Python SDK |

### 12.2 Quality gates

What was **verified locally** (Windows, after each milestone) and what was **confirmed in CI** are different, and this table keeps them apart.

| Gate | Local | CI |
|---|---|---|
| `gofmt`, `go vet`, `go vet -tags integration` | Pass | Format and vet steps passed |
| `go test -cover ./...` | Pass | |
| `golangci-lint` v2.15 | Not available locally | Found about 25 issues over four rounds, all fixed; **lint and the vulnerability scan pass** |
| `-race`, PostgreSQL and Redis integration tests, 80 percent coverage gate | Not runnable locally (no C compiler, no Docker) | **Pass** (run 42356002884, commit 367d735, PostgreSQL 16 and Redis 7). The first real run had failed on two bugs the in-memory tests could not see (overrides could not be saved in PostgreSQL; an integration test used `TRUNCATE` across a foreign key); both were fixed |
| Web: `npm test`, `npm run build` | 230 tests pass, build succeeds | The web job passes |
| Java service | Rewritten in milestone 34 (core) | Passes locally and on GitHub (run 42368107261 on commit b562715) |

Local statement coverage by package is in [implementation-sync.md](implementation-sync.md); several packages are below the 80 percent target when integration tests do not run.

### 12.3 Verdict

**Sound and broad, with its least-proven parts clearly marked.** The deterministic core, the delivery path, the intelligence layer and the console are built and tested. The first CI run on this branch found real defects in code that had only been run in memory, which is exactly why the integration tests exist. The Go, web and Python SDK CI jobs pass on commit 367d735; the Java job fails and is unrelated. What is still unproven is anything that needs a real third-party service (Ollama, Claude, Novu, SNS, an OpenID provider, a real MCP client).

### 12.4 Known limits and deferred items

| Item | Detail |
|---|---|
| Real services | PostgreSQL stores, Redis budget, Ollama, Claude, Novu, SNS, OpenID Connect and MCP clients were not exercised end to end by the author |
| Per-person delivery | Workspace: personal digests are delivered on the schedule of each person (milestone 47e, with `PERSONAL_DELIVERY=on`). App tenants: delivered per person (milestone 40) |
| Learning | Suggests; never applies on its own. Go reads each event that has feedback (milestone 43b). Java reads the newest 1000 events |
| Tracing | `traceparent`, span logs and OTLP/HTTP export (milestone 39c) |
| Event window | In Java, digests, traces and learning read the newest 1000 events. In Go, the inbox, analytics and activity do |
| Console | Newer screens English only; no screens yet for rule predicates, per-rule channels or personal preferences |
| Java service | Matches Go for the core: `/notify`, rules, queue, dedup, accounts, feedback, heuristic Attention Intelligence, learning, traces and MCP (milestones 34 to 39b; the first 18 contract files). Delivery is built for email through Novu and for text messages through mock, HTTP and SNS gateways (milestones 41a to 41c). The channels API is served too (41d). Metrics are served too (42b). Analytics and activity are served too (42c). Event retention is built too (43a). Single sign-on is served too (47c). To follow: inbox and a language model (milestones 43 to 47). The `/v1` tenant API (milestone 40) is Go only. Its contract files 19 to 24 are marked `goOnly`, and Java reports them as skipped |
| NATS | In the intended stack only; not in Compose and not used |
| At-least-once critical delivery | If an alert is delivered but saving fails, the redelivery notifies again. Deliberate: a duplicate beats a lost critical alert |

---

## 13. Forward Roadmap

| Step | Goal |
|---|---|
| **Verify against real services** | Run PostgreSQL, Redis, Ollama, Claude, Novu, SNS, an OpenID provider and a real MCP client against the code; record results; fix what they find. Get the CI run green end to end, including `-race` and the coverage gate |
| **SDKs for other languages** | Milestone 44: hand-written SDKs held to one test contract (`sdk/contract`). TypeScript is built (44b, `sdk/typescript`). Go is next (44c). Java, .NET and Ruby are not planned |
| **Per-person delivery** | Resolve a person's address at send time without storing it in jobs; deliver personal digests; per-person schedules and budgets |
| **Console completeness** | Screens for predicates, per-rule channels, personal preferences and "my digest"; translations for the newer screens; component-level tests |
| **Queue and scale** | Move the worker and delivery from polling to NATS (or another queue) if polling stops being enough; share the circuit breaker across replicas |
| **Observability** | Done in milestone 39c (OTLP/HTTP exporter, both services) |
| **Product** | Event replay, multi-tenancy and billing for the hosted offering. The agent registry is built (milestone 50b) |
| **Java parity** | Milestones 34 to 39b brought the core, `/notify`, rules, the durable queue, Redis dedup, accounts, feedback and overrides, heuristic Attention Intelligence, learning, agent traces and MCP to Java, with an 18-file shared contract (`docs/contract`, replayed by both services; files 19 and up pin the Go-only `/v1` API). Delivery and the channels API followed in milestone 41. Java metrics and analytics followed in milestone 42. Java event retention followed in milestone 43a. Next: the inbox (milestone 43), extending the contract each time |
| **Housekeeping** | Raise packages below 80 percent coverage. Milestone 46d made one `k8s/` directory from the two Kubernetes directories |

---

## 14. Architecture Delta Summary

What the plan and vision say versus what is built.

| Area | Planned or promised | Built | Delta |
|---|---|---|---|
| Layer 1 policy and dedup | Rules, criticality, dedup, threading, payload predicates, scoped routing | All, including strict YAML, payload predicates, per-rule channels and agent-run threads | None known |
| Layer 2 AI | Classify, group, digest, schedule, learn, explain | Heuristic plus optional Ollama and Claude; digests; explanations; budget and worker; suggestions from feedback | Models not exercised against the real services; learning is advisory |
| Layer 3 delivery | Novu via abstraction; email, Slack, SMS | SMTP, Novu, Slack, Teams, SMS, durable queue | Novu not run against the real service |
| Layer 4 feedback | Opened, dismissed, undo, always, never, replies; training signals | Stored, attributed, overrides, learning suggestions | None known |
| Data | PostgreSQL events, decisions, feedback, preferences | 22 tables (section 15): the workspace tables plus learning adjustments and runs, and the tenant tables of milestone 40 (contacts, tenant rules, tenant preferences, callbacks, used action tokens) | PostgreSQL paths proven only in CI |
| Cache | Redis for dedup keys and budget counters | Redis dedup and budget | Budget script proven only in CI |
| Messaging | NATS event bus | Not used | Deferred; PostgreSQL queue instead |
| Security | Auth, hardening | API key, accounts, sessions, CSRF, roles, OIDC, audit, HMAC, SSRF controls, strict STARTTLS option | OIDC not run against a real provider |
| Observability | Logging, tracing | Logs, request IDs, Prometheus, `traceparent`, span logs, OTLP export | None known |
| Integration | MCP server, SDK, agent registry, replay | MCP server (stdio and HTTP), Python SDK, agent events and traces, agent registry (Go) | Replay not built; MCP not tried with a real client |
| UI | Dashboard, digest UI, traces | 15 screens, demo mode, themes, languages | Newer screens English only |
| Docs | Accurate status | Reconciled in milestone 33 | Keep `implementation-sync.md` current |


---

## 15. 🗃️ ER Diagram (Entity Relationship)

Redrawn from `pkg/db/migrate.go` on 2026-12-15. The schema has 22 tables. Relations are logical: there are no foreign keys, so retention can delete old events without cascading. Every column and owner package is listed in the [LLD, section 6](manual/lld.md#6-data-model).

```mermaid
erDiagram
    EVENTS ||--o| NOTIFICATION_STATE : "inbox state"
    EVENTS ||--o{ EVENT_TRAIL : "user actions"
    EVENTS ||--o{ DELIVERY_JOBS : "queued or logged sends"
    EVENTS ||--o{ FEEDBACK : "signals"
    EVENTS ||--o{ EVENTS : "merged_into"
    OVERRIDES ||--o{ FEEDBACK : "made by always or never"
    USERS ||--o{ SESSIONS : "signed in"
    USERS ||--o{ USER_IDENTITIES : "single sign-on"
    USERS ||--o| USER_PREFERENCES : "personal"
    USERS ||--o{ AUDIT_LOG : "actor"
    LEARNING_RUNS ||--o{ LEARNING_ADJUSTMENTS : "proposes"
    CONTACTS ||--o{ DELIVERY_JOBS : "address read at send time"
    TENANT_CALLBACKS ||--o{ DELIVERY_JOBS : "callback jobs"
    ACTION_TOKENS_USED ||--o| DELIVERY_JOBS : "one callback per click"
    EVENTS {
        text id PK
        text tenant_id "default = workspace"
        text recipient_id
        text idempotency_key
        text attention_class
        text decision_status
        text dedup_key
        text thread_id
        text merged_into
        text attention_state
        text trace_id
        bool in_app
        jsonb payload
        timestamptz created_at
    }
    DELIVERY_JOBS {
        text id PK
        text event_id "UNIQUE with channel"
        text channel
        text status "pending sending sent dead"
        int attempts
        timestamptz next_attempt_at
        timestamptz lease_until
        bool direct
        text tenant_id
    }
    CONTACTS {
        text tenant_id PK
        text user_id PK
        text email
        text slack_user_id
        text phone
    }
```

The other tables: `preferences` (workspace, one row), `policy_rules` (ordered workspace rules), `digests`, `learning_suggestions`, `tenant_rules`, `tenant_preferences`. Workspace-scoped tables carry `tenant_id` (default `'default'`), and every console query filters it ([ADR 0004](adr/0004-tenant-isolation-by-column.md)).

---

## 16. 📐 UML: Key Class Relationships

Redrawn from the code on 2026-12-15. Interfaces are next to their consumers; `server.NewServer` wires the implementations.

```mermaid
classDiagram
    direction LR
    class Pipeline {
        +Handle(ctx, Event) Event, error
        +ProcessPending(ctx, Event)
        +ReleaseDelayed(ctx, Event)
    }
    class Engine {
        +Evaluate(Event)
        +EvaluateTenant(Event, rules)
        +SetRules(rules)
    }
    class Deduper {
        <<interface>>
        +Check(ctx, Event)
        +Forget(ctx, key, id)
    }
    class Repository {
        <<interface>>
        +Save() Exists() List()
    }
    class WorkQueue {
        <<interface>>
        +ClaimPending() ListDelayed() UpdateDecision()
    }
    class Classifier {
        <<interface>>
        +Classify(ctx, Event)
    }
    class Guarded
    class Heuristic
    class Budget {
        <<interface>>
        +Take(ctx, scope)
    }
    class Overrides
    class Preferences
    class Outbox {
        +Enqueue(ctx, Message)
    }
    class Store {
        <<interface>>
        +Enqueue() Claim() ClaimTenant() Complete() Fail()
    }
    class Dispatcher {
        +RunOnce(ctx)
    }
    class Provider {
        <<interface>>
        +Send(ctx, Request)
        +Name()
    }
    class MultiProvider
    class Recipients {
        <<interface>>
        +Address(tenant, user, channel)
    }
    class JobSender {
        <<interface>>
        +Send(ctx, Job)
    }
    class TenantSlack {
        <<interface>>
    }
    class Worker
    Pipeline --> Engine : rules
    Pipeline --> Deduper : dedup
    Pipeline --> Classifier : standard only
    Pipeline --> Overrides : non-critical only
    Pipeline --> Preferences : non-critical only
    Pipeline --> Budget : standard only
    Pipeline --> MultiProvider : critical, inline
    Pipeline --> Outbox : queued only
    Pipeline --> Repository : save
    Pipeline --> TenantSlack : critical DM, background
    Classifier <|.. Guarded
    Classifier <|.. Heuristic
    Guarded --> Classifier : wraps a model
    Outbox --> Store
    Dispatcher --> Store : claim with lease
    Dispatcher --> Provider : send
    Dispatcher --> Recipients : tenant address at send time
    Dispatcher --> JobSender : callbacks
    Provider <|.. MultiProvider
    Worker --> WorkQueue
    Worker --> Pipeline : ProcessPending, ReleaseDelayed
```

---

## 17. 🔄 Pipeline Lifecycle: State Machine

The code was redrawn on 2026-12-15. Milestone 45a added the critical reservation to the diagram. Every status below is reachable and stored in `events.decision_status`. The 503 answers store nothing. The stage order is in the [LLD, section 4](manual/lld.md#4-the-pipeline).

```mermaid
stateDiagram-v2
    [*] --> Received: event accepted
    Received --> Ignored: id already stored
    Ignored --> [*]: 200 duplicate, nothing sent
    Received --> Busy: critical, same id is being sent (lease not expired)
    Busy --> [*]: 503 Retry-After 5, nothing stored or sent
    Received --> Sending: critical, reserved with a 2-minute lease
    Sending --> Sent: inline send done, final decision stored
    Sending --> Released: any channel failed, reservation deleted
    Received --> Unguarded: critical, reservation write failed
    Unguarded --> Sent: inline send done, outcome stored
    Unguarded --> Released: send or save failed, nothing stored
    Sending --> Sending: lease passed after a crash, taken over
    Released --> [*]: the caller retries, the event is new
    Received --> Merged: non-critical duplicate in the window
    Received --> Digest: background, muted or never-notify
    Received --> Delayed: standard in quiet hours
    Received --> BudgetExceeded: standard over the hourly budget
    Received --> Queued: non-critical that will interrupt
    Delayed --> Queued: worker, when quiet hours end
    Queued --> [*]: dispatcher sends the jobs
    Digest --> [*]: next digest
    BudgetExceeded --> [*]: next digest
    Sent --> [*]
    Merged --> [*]
```

| Status | Set by | Meaning |
|---|---|---|
| `sending` | pipeline, critical branch, before the send | Reserved for one send. `reserved_until` holds the lease. Completed to `sent`, or deleted on failure. The console shows "Sending now" |
| `sent` | pipeline, critical branch; tenant in-app only | Delivered inline, or shown in the in-app feed only |
| `queued` | pipeline or worker | Delivery jobs are in `delivery_jobs` (with `ATTENTION_ASYNC`, also while waiting for the worker) |
| `merged` | pipeline, duplicate | Folded into `merged_into`; never for critical |
| `digest` | override "never", mute, background class, tenant routing | Held for the next digest |
| `delayed` | quiet hours | Released by the worker (workspace) or by the job's `next_attempt_at` (tenant) |
| `budget_exceeded` | attention budget | Held for the next digest |

The tests enforce these invariants:

- A critical event is never merged, delayed, held or deferred.
- A failed send or a failed save never leaves a dedup entry. The entry would suppress the retry.
- A redelivered id never notifies twice.
- Two deliveries of one critical id at the same time send it once (`TestCriticalConcurrentRedeliverySendsOnce` in Go, `CriticalReservationTest` in Java).

The catalogue of such cases is [EDGE_CASES.md](EDGE_CASES.md).

---

## 18. 🧰 Design Patterns Used

| Pattern | Where | Why |
|---|---|---|
| **Clean / layered architecture** | Whole service | Dependencies point inward; domain has no I/O imports |
| **Repository** | `event.Repository`, `PostgresRepository`, `InMemoryRepository` | Swap storage; tests use the in-memory fake |
| **Strategy** | `delivery.Provider` (SMTP, Webhook, Stub; Novu later) | Choose delivery by configuration |
| **Composite** | `MultiProvider` | Treat many providers as one; concurrent fan-out with joined errors |
| **Decorator** | `ValidatingService`, middleware chain | Add validation, auth, logging without changing the wrapped code |
| **Adapter** | `dedup.redisStore` over go-redis | Keep the Redis client out of domain logic and out of tests |
| **Null object** | `StubProvider`, in-memory deduper and repository | Run and test without infrastructure |
| **Dependency injection** | `server.NewServer` | One composition root; no globals |
| **Pipeline / chain of responsibility** | `pipeline.Handle` | Ordered stages with one invariant |
| **Idempotent consumer** | Delivery-ID event IDs, `Exists`, `ON CONFLICT DO NOTHING` | Safe under at-least-once webhooks |
| **Fail closed / fail open (by risk)** | Auth, webhook secret, rules: closed. Dedup store: open | Security gates deny on doubt; availability features never suppress an alert |
| **Compensating action** | `Deduper.Forget` after a failed save or delivery | Undo a side effect so a retry is processed |
| **Bounded resources** | Body limit, request timeout, pool size, dedup cap, feedback cap, list cap | Prevent unbounded memory, latency and load |
| **Functional options (builder-style)** | `WithDeduper`, `WithLogger` | Optional collaborators without constructor sprawl |
| **Advisory lock** | `MigrateLocked` | One replica migrates at a time |
| **Closed label set** | `routeLabel` | Bounded metric cardinality |

---

## 19. 🔌 Key API Endpoints

The full list of routes, grouped by who calls them, is the **[API reference](api-reference.md)**. It moved there from this section so there is one list to keep current.

**Middleware order**, outermost first: request ID, tracing, CORS, logging and metrics, auth (protected routes) or signature (webhook), request timeout, handler. Logging wraps auth so rejected requests are counted; unknown paths share one metric label so a scan cannot create unbounded series.

---

## 20. Cross-Cutting Concerns

### 20.1 Security

| Control | Mechanism |
|---|---|
| Authentication | `X-API-Key`, constant-time compare, fails closed when unset |
| Webhook integrity | HMAC-SHA256 over the raw body, constant time, fails closed |
| Replay | Delivery ID is part of the event ID; redeliveries are no-ops |
| SSRF | https only, host allow-list, private/loopback/link-local blocked for the address that is dialled (Go: at dial time; Java: the checked address is pinned), redirects not followed |
| Injection | Parameterised SQL only; mail headers flattened; recipients parsed |
| Browser | CORS closed unless origins are listed |
| Resource abuse | Body limit on every route, server and per-request timeouts, pool limits. Go: a rate limit for each caller and route group (`pkg/ratelimit`, in process) after authentication and before the body is decoded |
| Secrets | Environment or Kubernetes Secret; never logged; `secret.example.yaml` shows the keys |
| Supply chain | `govulncheck` in CI; pinned toolchain; pinned linter |
| Data | Retention deletes events after 90 days by default. Payloads can contain names and emails, so keep TLS on the database link |

### 20.2 Performance and scalability

- Stateless service; scale by replicas. Set `REDIS_URL` first, or each replica dedups alone.
- Hot path: one `Exists` read, one dedup check and one insert. Critical events also have concurrent sends. Their own 60-second deadline limits these sends.
- Known ceiling: the service sends a critical event inside the webhook request.
  - A slow provider holds the request until the send ends. The maximum is 60 seconds, also when the caller disconnects.
  - GitHub stops after 10 seconds and does not redeliver automatically. The id check absorbs a manual redelivery.
  - Standard and background events use the queue. With `ATTENTION_ASYNC`, a worker does the attention step.
  - Critical events stay inline by design ([ADR 0001](adr/0001-critical-events-bypass-everything.md)).
- `List` reads the newest 1,000 events for analytics and activity. The inbox, `GET /events` and the in-app feed reach all stored events. Traces, digests and integrations have their own queries (milestone 43c). They also reach all stored events.

### 20.3 Reliability and failure modes

| Failure | Behaviour |
|---|---|
| One delivery channel down | Other channels still sent; errors joined and logged |
| All channels down (critical) | 500, dedup entry released. GitHub does not redeliver automatically: an operator redelivers the webhook ([runbook](runbook.md#redeliver-a-failed-github-webhook)) |
| Database down | 500 generic; retry processed later |
| Redis down at runtime | Fail open: events treated as unique |
| Redis unreachable at start | Start-up fails fast |
| Duplicate webhook | 200 `duplicate`, no side effects |
| A repeat of a critical event arrives while the first send is in flight (45a, 45b) | 503 `Retry-After: 5`. Nothing is sent or stored. The first attempt decides the outcome |
| The reservation write fails (45a, 45b) | The service sends the critical event anyway. It writes a warn log with the event id. It stores the outcome if possible. If not, the request fails as a failed save, and a retry sends again |
| The process stops during a critical send (45a, 45b) | The reservation stays `sending` until its 2-minute lease passes. The first retry after that sends the alert. The console shows the stuck row as "Sending now" |
| Process stops | Graceful drain up to 10 s, then close DB and Redis |

### 20.4 Observability

JSON logs with `request_id`, `event_id`, `thread_id`, `attention_class`, `decision_status`, `http_status`; Prometheus counters and latency histograms (P99 via `histogram_quantile`); alert on burn rate, not raw thresholds. Runbook: [runbook.md](runbook.md). Tracing: W3C `traceparent`, span logs, and OTLP/HTTP export when `OTEL_EXPORTER_OTLP_ENDPOINT` is set.

### 20.5 Testing strategy

Unit tests use in-memory fakes behind the same interfaces as production. Real-infrastructure tests (`-tags integration`) run against PostgreSQL. Invariant tests cover "critical is never merged", "redelivery never notifies twice" and "a failed save does not suppress the retry". CI runs the race detector and an 80% coverage gate.

---

## 21. Guidance Per Role

| Role | Start here | Rules of thumb |
|---|---|---|
| **New backend engineer** | Sections 8, 9, 10.1; the service README | Handlers stay thin. New I/O gets an interface, a fake, a context and a timeout. Add a test for the failure path, not just success |
| **Operator / SRE** | [runbook.md](runbook.md), sections 19 and 20 | Probe `/health` (no key). Set `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `REDIS_URL` before scaling. Alert on 5xx ratio and P99 of `/webhooks/github` |
| **Security reviewer** | [THREAT_MODEL.md](THREAT_MODEL.md), section 20.1 | Check fail-closed defaults, allow-lists, constant-time compares. Open items are the accepted risks in the threat model, for example the shared API key until milestone 50 |
| **AI / ML engineer (Layer 2)** | Sections 3, 7, 13 (B and C), 17 | You only ever receive `standard` and `background`. Set `modelVersion` and `confidence`. Never call a model from Layer 1, and never alter a `critical` decision |
| **Frontend engineer** | [frontend.md](frontend.md), sections 9.1, 10.6, 11.4a, 19 | Logic goes in `lib/` with tests; components only render. Keep meaning in shape and width as well as colour; copy is plain, sentence case, and errors say what to do. Never ship an API key in a bundle |
| **Product owner** | Sections 3, 5, 12.3, 14; [features](manual/features.md) | All four layers are built. What remains is proving the parts that have run only against fakes, workspace per-person delivery, and the hosted-product work of milestone 50 |
| **Integrator (agents, n8n)** | Sections 11.3, 19 | Send over `/notify` with an API key; webhook and email targets must be on the allow-list; expect 400 with a reason |

---

## 22. Status-at-a-Glance

"Done" means built and tested locally. "Proven" additionally means it has run against the real service or in CI; the column says which.

| Area | Status | Proven |
|---|---|---|
| Layer 1: ingestion, rules (payload predicates, channels, strict YAML), dedup, threading | **Done** | Locally; PostgreSQL and Redis paths in CI |
| Critical path (never suppress, never deferred, never budgeted, never changed) | **Done** | Invariant tests in every milestone from 25 |
| Layer 2: heuristic classifier, digests, explanations | **Done** | Locally |
| Layer 2: Ollama and Claude adapters | **Done** | Against local fakes only |
| Layer 2: learning suggestions | **Done** | Locally; repository in CI |
| Attention budget, async worker, quiet-hours release | **Done** | Locally; PostgreSQL queue and Redis script in CI |
| Layer 3: email (SMTP, Novu), Slack, Teams, SMS, retry queue | **Done** | Locally; Novu and SNS against fakes only |
| Layer 4: feedback, overrides, audit | **Done** | Locally; PostgreSQL stores in CI |
| Accounts, sessions, roles, OpenID Connect | **Done** | OIDC against a fake provider only |
| Agent events, traces, MCP server, Python SDK | **Done** (Go; Java since milestone 39) | Claude Code and the MCP Inspector through the stdio server against both services; the Python SDK against both; spans read back from Jaeger (slice 39d) |
| PostgreSQL persistence and retention | **Done** | CI |
| Redis dedup and budget across replicas | **Done** | CI |
| Security hardening | **Done** | Lint and vulnerability scan passed in CI |
| Metrics, logs, request IDs, `traceparent`, span logs and OTLP export | **Done** | Spans read back from Jaeger (slice 39d) |
| Console: 15 screens, demo mode, themes, languages | **Done** | 238 Vitest tests, production build; newer screens English only |
| Docker, compose, Kubernetes, CI | **Done** | The Go and web CI jobs pass the steps that have run; see section 12.2 |
| Per-person delivery | Tenants: **Done** (milestone 40). Workspace: not built | Workspace personal digests are stored, not delivered |
| `/v1` tenant API (contacts, rules, notify, feedback, callbacks, action links, in-app feed, Slack DMs, app learning) | **Done** (Go only) | CI, including PostgreSQL; contract files 19 to 27 |
| Interactive API reference (`/docs`, `/openapi.json`) | **Done** (Go only, off by default) | Tests compare the description with the routes; rendered in a headless browser |
| NATS | Not used | Named in the intended stack only |
| Java service | Parity through milestone 39b; the rest planned (milestones 41 to 47); `/v1` not scheduled | `java-service` job green on `master` (run 44879871735) |
| Event replay | Not planned | Vision documents only |

**One-line summary:** the four layers are built end to end and the critical invariant is tested at every layer; the remaining work is proving the parts that have only run against fakes, per-person delivery, and the console screens that are still API-only.

---

## 23. Change Record

Everything changed on `feature-impl` since the milestone 13 plan, in the order it happened. The running index is [CHANGELOG.md](CHANGELOG.md); per-milestone detail is in [milestones/milestone-13.md](archived/milestones/milestone-13.md) and [milestones/milestone-14.md](archived/milestones/milestone-14.md).

| # | Change | Where | Why |
|---|---|---|---|
| 1 | Added the `golang-pro` and `tarun-code-review` skills | [`.claude/skills/`](../.claude/skills/README.md) | Reference guides for Go work and PR review |
| 2 | Principal-engineer review of the Go service (verdict BLOCK), then fixed | [milestones/milestone-13.md](archived/milestones/milestone-13.md) step 6 | Close the security, reliability and scale findings |
| 3 | API and webhook security: fail-closed auth with constant-time compare, SSRF and recipient validation, header-injection defence, body limits, server timeouts, CORS allow-list | `server`, `notification`, `delivery`, `config` | An open `/notify` could be used to reach internal hosts |
| 4 | Reliability: concurrent channels with joined errors, webhook idempotency via the delivery ID, dedup `Forget` after failure, push commits in the dedup key, collision-free event IDs | `delivery`, `pipeline`, `dedup`, `server` | Critical alerts must not be lost or duplicated, and retries must not be suppressed |
| 5 | Scale and data: Redis dedup, pool settings, migration advisory lock, retention, capped list, `created_at` index, capped feedback recorder | `dedup`, `db`, `event`, `feedback`, `server` | Run more than one replica and bound growth |
| 6 | Observability: Prometheus metrics with latency histograms, `http_status` log field, real status codes in logs and metrics | `metrics`, `server` | Alert on burn rate and P99; fix a bug that logged 200 for everything |
| 7 | Bugs found and fixed: status always 200, NULL `repository` on list, unknown attention class accepted, unbuildable Go Dockerfile, Go standard library vulnerabilities | `server`, `event`, `policy`, `Dockerfile`, `go.mod` | Found by the integration test, the smoke test and the vulnerability scan |
| 8 | Deployment: multi-stage non-root Docker image, Kubernetes secrets and probes, compose Redis and CORS, toolchain Go 1.26.10 | `Dockerfile`, `k8s/`, `docker-compose.yml`, `go.mod` | No secrets in manifests; clean vulnerability scan |
| 9 | CI: gofmt, vet with integration tag, `golangci-lint` v2.15, `govulncheck`, race tests against PostgreSQL, 80% coverage gate, `mvn verify`, web tests | `.github/workflows/ci.yml`, `.golangci.yml` | Enforce the standards instead of documenting them |
| 10 | Tests: PostgreSQL integration tests, delivery, dedup, pipeline, server, config, policy and learning coverage | `*_test.go` | Real-infrastructure and invariant tests |
| 11 | Docs: runbook, a README in every package, this architecture document | `docs/`, `pkg/*/README.md` | Operability and a single reference |
| 12 | **Read API** `GET /events` and `Event.CreatedAt` | `server/handlers.go`, `event` | The console needs to read decisions |
| 13 | **Attention console**: new frontend with its own design language (signal flags, width-encoded type), typed API client, plain-language helpers, error and empty states, settings in `sessionStorage` | `apps/web`, [frontend.md](frontend.md) | Replace the placeholder dashboard |
| 14 | Frontend tooling: Vitest and 34 tests, `npm test` in CI, favicon, generated `tsbuildinfo` and `vite.config.js` untracked and ignored, compose CORS now includes `http://localhost:3000` | `apps/web`, `.gitignore`, `docker-compose.yml`, CI | Test the logic; stop tracking build output |
| 15 | Documentation of all of the above | `docs/milestones/milestone-14.md`, `docs/frontend.md`, `apps/web/README.md`, service README, runbook, CHANGELOG, this document | Every change recorded |

**Breaking changes to know about:** protected routes return 503 until `API_KEY` is set; `/metrics` is Prometheus text; the log field `status` is now `http_status`; webhook event IDs embed the delivery ID; `dedup.Deduper`, `event.Repository` and `db.Connect` changed signature. Full list: [CHANGELOG.md](CHANGELOG.md).

### 23a. Milestones 15 to 21 (console and operations)

| Milestone | Backend | Console |
|---|---|---|
| 15 | `pkg/inbox`, `/api/notifications` (state, trail, bulk), tables `notification_state`, `event_trail` | Routed shell, Inbox v2, detail drawer |
| 16 | none (existing filters reused) | All Notifications table, CSV export |
| 17 | `pkg/insights`, `/api/analytics`, `/api/activity`, `inbox.Repository.RecentTrail` | Overview, Activity, Analytics |
| 18 | `pkg/rules`, `/api/rules` (CRUD, reorder, dry run), `/api/policies`, table `policy_rules`, run-time `policy.Engine.SetRules`, locked rules | Rules, Policies |
| 19 | `pkg/channels`, `pkg/integrations`, `/api/channels`, `/api/channels/{id}/test`, `/api/integrations` | Channels, Integrations |
| 20 | `pkg/preferences`, `pkg/stream`, `/api/preferences`, `/api/stream` (SSE), table `preferences`, pipeline hooks | Preferences, live indicator |
| 21 | none | Help and Support, diagnostics |

Layer rules held throughout: Layer 1 stays deterministic (rules, preferences and dedup contain no AI), and critical events are never merged, delayed, muted or lowered. That is enforced in `pkg/rules` (locked rules), `pkg/preferences` (`Decide`) and `pkg/inbox` (priority guard), each with tests. Details: [milestones/milestone-16.md](archived/milestones/milestone-16.md) to [milestones/milestone-21.md](archived/milestones/milestone-21.md).

**Still open:** user authentication, pagination and search, persisted and validated feedback, the AI attention worker, digests, Novu, tracing, STARTTLS requirement, and the Java service review (section 13).

### 23b. Milestones 22 to 33

Milestones 22 to 38 are recorded in [CHANGELOG.md](CHANGELOG.md) and in `docs/archived/milestones/milestone-22.md` to `milestone-38.md`, and summarised in section 12.1; milestone 39 is in [milestones/](milestones/README.md). The shared handshake between design and implementation, including decisions, verification gaps and open questions, is [implementation-sync.md](implementation-sync.md).
