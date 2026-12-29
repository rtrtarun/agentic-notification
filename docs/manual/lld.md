# Low-level design (LLD)

This page gives the internal design of the Go service. It describes the packages, the interfaces, the order of the stages, the tables, the state machines and the concurrency rules. Read the [HLD](hld.md) first.

All paths are in `go-server/notification-service`. Each package also has a `README.md` with more detail.

## 1. Code structure

The code uses clean architecture. Dependencies point inward: interfaces, then application, then domain. Infrastructure implements the domain interfaces.

```mermaid
flowchart TB
    subgraph IF["Interfaces"]
        SRV["pkg/server<br/>routes, middleware, handlers"]
        MCP["pkg/mcp"]
        DOCS["pkg/apidocs"]
    end
    subgraph APP["Application"]
        PIPE["pkg/pipeline"]
        AN["pkg/appnotify"]
        NOTE["pkg/notification"]
        ACT["pkg/actions"]
    end
    subgraph DOM["Domain"]
        EV["pkg/event"]
        POL["pkg/policy"]
        DD["pkg/dedup"]
        ATT["pkg/attention"]
        PREF["pkg/preferences"]
        OVR["pkg/overrides"]
        BUD["pkg/budget"]
        FB["pkg/feedback"]
        LRN["pkg/learning"]
    end
    subgraph INF["Infrastructure"]
        DB["pkg/db"]
        DEL["pkg/delivery"]
        SMS["pkg/sms"]
        MAIL["pkg/mail"]
        LLM["pkg/claude, pkg/ollama"]
        TEL["pkg/telemetry, pkg/metrics"]
    end
    IF --> APP --> DOM
    INF -. implements .-> DOM
```

These rules apply to all code:

- A handler decodes the request, calls one service method and encodes the answer. It has no business rules.
- SQL is only in the PostgreSQL implementation of a store.
- An interface is next to the code that uses it.
- `server.NewServer` and `cmd/*/main.go` connect all parts. There is no package-level state that changes.
- Each I/O call takes a `context.Context` first and has a timeout.

### 1.1 Packages

| Package | Layer | Job |
|---|---|---|
| `server` | Interface | Routes, middleware, handlers, start and stop, the retention loop. |
| `apidocs` | Interface | The OpenAPI description (`/openapi.json`) and Swagger UI (`/docs`). |
| `mcp` | Interface | The Model Context Protocol tools, over HTTP and stdio. |
| `stream` | Interface | Server-sent events that tell the console to refresh. |
| `pipeline` | Application | The orchestrator. It is the only place that decides an event. |
| `appnotify` | Application | `POST /v1/notify`: validate, make the event id, lock the key, call the pipeline. |
| `notification` | Application | `POST /notify`: the request model and its validation. |
| `actions` | Application | Action link tokens, the confirmation page, and redeem in one transaction. |
| `callbacks` | Application | Tenant callback URLs, the signer and the sender. |
| `event` | Domain | The event model and its repository. |
| `policy` | Domain | The rule engine (layer 1). |
| `rules` | Domain | Change the rules while the service runs. Tenant rules. |
| `dedup` | Domain | Dedup keys, threads, the memory and Redis dedupers. |
| `preferences` | Domain | Quiet hours and mutes, for the workspace, for each person and for tenant people. |
| `overrides` | Domain | "Always notify" and "never notify" choices. |
| `budget` | Domain | The attention budget: a limit of interruptions in each hour. |
| `attention` | Domain | Layer 2: the heuristic, the guard, digests, explanations, tuning. |
| `attention/llm` | Infrastructure | A model-backed classifier with a fallback to the heuristic. |
| `feedback` | Domain | Layer 4 signals and the evidence counts. |
| `learning` | Domain | Suggestions, score tuning, runs, app suggestions. |
| `inbox`, `insights` | Domain | The console inbox state, analytics and the tenant feedback report. |
| `auth` | Domain | Accounts, passwords, sessions, roles, lock-out, audit, OpenID Connect. |
| `contacts`, `recipients`, `feed`, `tenant` | Domain | Tenant contacts, the in-app feed, and id validation. |
| `agentevents`, `traces` | Domain | Agent steps and runs. |
| `agents` | Domain | The agent registry. It only describes agents. |
| `channels`, `integrations` | Domain | Channel status and tests, integration status. |
| `delivery` | Infrastructure | Providers, the queue, the dispatcher, the outbox. |
| `sms`, `mail`, `claude`, `ollama` | Infrastructure | Clients for outside systems. No vendor SDK. |
| `db` | Infrastructure | Connection, migrations, the test database helper. |
| `telemetry`, `metrics` | Infrastructure | Spans, the OTLP exporter, Prometheus text. |
| `config` | Infrastructure | Read and check the environment variables. |
| `pagination`, `util` | Shared | Cursors, JSON helpers. |

## 2. Composition root

`server.NewServer` builds the service in this order. If a step fails, the service closes what it opened and stops.

1. Open PostgreSQL (if `DATABASE_URL` is set) and run `MigrateLocked`.
2. Make the event repository and the deduper (Redis if `REDIS_URL` is set, else memory).
3. Load the rules (from `RULES_PATH`, else the built-in rules). Make the policy engine.
4. Make the SMS gateway, the channel targets and the routes.
5. Make the rules service. Start accounts (`initAuth`): bootstrap the first admin.
6. Make the delivery store, the outbox and attention intelligence.
7. Make the contacts service and the dispatcher. Then make the address resolver (`recipients`) for the dispatcher.
8. Make callbacks, the channel tester, preferences, tenant preferences and tenant rules.
9. Make the inbox, insights, feedback, action links and the Slack bot.
10. Make the API reference (only if `API_DOCS_ENABLED=true`).
11. Make learning, tuning, the MCP server and the tracer.
12. Make the pipeline. Connect the outbox, overrides, dedup, preferences, publisher and tracer.

`Server.Run` then starts the HTTP server, the dispatcher, the retention loop, the attention worker, the digest scheduler and the learning schedule.

## 3. HTTP layer

### 3.1 Middleware order

The outermost middleware is first:

1. Request id (`X-Request-ID`, or a new one).
2. Tracing: keep the incoming `traceparent`, or start a new trace.
3. CORS (not on action links or the API reference).
4. Logging and metrics. This is outside auth, so the service counts refused requests.
5. Authentication. The kind changes with the route group (table below).
6. Request timeout (`REQUEST_TIMEOUT`). The stream has no timeout.
7. The handler.

### 3.2 Route groups

| Group | Routes | Authentication |
|---|---|---|
| Protected | `/notify`, `/feedback`, `/events`, `/metrics`, most `/api/` routes | API key, or a session (with the CSRF token for changes). |
| Public | `/api/auth/status`, `login`, `signup`, `oidc/start`, `oidc/callback` | None. Lock-out and uniform errors protect them. |
| Service only | All `/v1/` routes except actions | API key only. A session gets `401`. |
| Token | `/v1/actions/{token}` | The signed token. No key, no CORS. |
| Signature | `/webhooks/github` | HMAC SHA-256 of the raw body. |
| Open | `/health`, `/healthz` | None. |
| Reference | `/docs`, `/docs/*`, `/openapi.json` | None. Present only when `API_DOCS_ENABLED=true`. |

### 3.3 Route labels

Metrics, spans and access logs use a **route label**, not the real path. The label comes from a closed list (`knownRoutes` in `middleware.go`):

- `/api/x/...` becomes `/api/x`. `/v1/x/...` becomes `/v1/x`.
- `/v1/actions/...` becomes `/v1/actions/{token}`. The token never goes to a log.
- `/docs/...` becomes `/docs`.
- All other paths become `other`. A scanner cannot make new metric series.

The test `TestEveryRouteIsDocumented` makes sure that each label is in `openapi.yaml`. The test `TestEveryDocumentedPathIsRouted` makes sure that each documented path has a route.

### 3.4 Limits and timeouts

| Limit | Value | Where |
|---|---|---|
| Request body | `MAX_BODY_BYTES` (1 MiB) | Every route. `413` if larger. |
| Action link form | 4 KB | `/v1/actions/{token}` |
| Request deadline | `REQUEST_TIMEOUT` (25 s) | Protected routes. |
| Read header, read, write, idle | 10 s, 30 s, 40 s, 120 s | `http.Server` |
| Shutdown grace | 10 s | `Run` |
| Background Slack drain at stop | 10 s | `closeAll` |
| Channel test gap | 10 s | `/api/channels/{id}/test` |
| Stream connections | 100 | `stream.Broker` |

### 3.5 Errors

The service answers errors as JSON `{"error": "..."}`. These rules apply:

- A `400` names the field. It does not repeat the value, because a value can be personal.
- A `500` has a general message. The log has the cause, with addresses and URLs masked.
- `/v1/notify` answers `503` with `Retry-After: 5` for each failure that is not a bad request. The app can retry safely.
- A critical event that another request is sending answers `503` with `Retry-After: 5` and the text `event is being delivered; retry shortly` (`/webhooks/github`, `/api/events`, `/v1/notify`; MCP `publish_event` returns a tool error). Nothing is sent or stored by that request.
- An object of a different tenant answers `404`, the same as an unknown id.

## 4. The pipeline

`pipeline.Pipeline.Handle` is the only function that decides an event. An event with tenant `default` goes through the workspace path. Other events go through the tenant path.

### 4.1 Workspace path

```mermaid
flowchart TD
    A["Handle(event)"] --> B{"id stored or being sent?"}
    B -- stored --> DUP["ErrDuplicateDelivery<br/>(200 duplicate)"]
    B -- being sent --> BUSY["ErrDeliveryInProgress<br/>(503 Retry-After 5)"]
    B -- new or stale --> C["policy.Evaluate<br/>class, reason, rule, channels"]
    C --> D["dedup.Check<br/>key and thread"]
    D --> E{"critical?"}
    E -- yes --> RS["reserve as sending<br/>lease 2 minutes"]
    RS -- "reserved, or the write failed (send anyway)" --> F["deliverCritical<br/>all channels at the same time"]
    F -- any failed --> G["release the reservation, forget dedup key<br/>return error"]
    F -- all sent --> H["status sent<br/>complete the reservation, or save"]
    E -- no --> I{"duplicate?"}
    I -- yes --> M["status merged"]
    I -- no --> J{"ATTENTION_ASYNC?"}
    J -- yes --> K["queued, wait for the worker"]
    J -- no --> L["attend:<br/>1 classify, 2 overrides or preferences, 3 budget"]
    L --> N{"status still empty?"}
    N -- yes --> Q["status queued"]
    Q --> R["outbox.Enqueue"]
    N -- no --> S["digest, delayed or budget_exceeded"]
    H --> U
    M --> T
    K --> T
    R --> T
    S --> T
    T -- fails --> G
    T -- ok --> U["publish to the stream<br/>return the event"]
```

The `attend` step has three parts, in this order:

1. **Classify.** Only for a `standard` event that its rule marks adaptive, and that no override covers. The classifier can move the event to `background`. It cannot do more.
2. **Overrides, then preferences.** "Never notify" makes the event `background` with status `digest`. "Always notify" keeps it, and the service skips the preferences. Otherwise, a muted source or repository gives `digest`. Quiet hours give `delayed`.
3. **Budget.** Only for a `standard` event with a standard route and no override. If the hour is full, the status is `budget_exceeded`. The next digest contains the event.

### 4.2 Tenant path

`handleTenant` (`pipeline/tenant.go`) runs these stages:

1. Check the stored id. A repeat returns the stored class and status.
2. Read the tenant's rules. A read failure fails the request. It never means "no rules".
3. `policy.EvaluateTenant`: the workspace's **locked critical** rules first, then the tenant's rules. If no rule matches, the class is `standard`.
4. Dedup with tenant keys (`t|tenant|user|...`).
5. Critical: read the person's email, send to that one address, inline. Then, if a Slack bot is set, send a direct message in the background.
6. Not critical: `routeTenant` (below).
7. Save.

`routeTenant` uses the first row that applies:

| Order | Condition | Result |
|---|---|---|
| 1 | Class is `background` | `digest` (held) |
| 2 | Only `digest` is allowed, or no channel | `digest` (held) |
| 3 | The person muted the event type | `digest` (held) |
| 4 | Email is possible and it is the person's quiet hours | `delayed`: the job waits until the window ends |
| 5 | Email is possible and the person's budget is full | `budget_exceeded` |
| 6 | Email or Slack is possible | `queued`: one job for each channel |
| 7 | Only `in_app` is allowed | `sent` (in-app only) |
| 8 | All other cases | `digest` (held) |

The allowed channels are the channels of the request (all five if it names none), narrowed by the channels of the matching rule. Layer 2 for tenant events is the heuristic only. The service never gives a tenant event to a model.

## 5. Main interfaces

| Interface | Package | Methods | Implementations |
|---|---|---|---|
| `event.Repository` | `event` | `Save`, `Exists`, `List` | `InMemoryRepository`, `PostgresRepository` |
| `event.WorkQueue` | `event` | `ClaimPending`, `ListDelayed`, `UpdateDecision` | both repositories |
| `dedup.Deduper` | `dedup` | `Check`, `Forget` | `MemoryDeduper`, `RedisDeduper` |
| `delivery.Provider` | `delivery` | `Send`, `Name` | SMTP, Novu, webhook, SMS, Slack bot, multi |
| `delivery.Store` | `delivery` | `Enqueue`, `Record`, `Claim`, `ClaimTenant`, `Complete`, `Fail`, `Requeue`, `List`, `Counts`, `CountSent` | memory, PostgreSQL |
| `delivery.Recipients` | `delivery` | `Address(tenant, user, channel)` | `recipients.Resolver` |
| `delivery.JobSender` | `delivery` | `Send(job)` | `callbacks.Sender` |
| `delivery.MessageDecorator` | `delivery` | add text at send time | `actions.Decorator` |
| `attention.Classifier` | `attention` | `Classify` | `Heuristic`, `llm` (wrapped by `Guarded`) |
| `budget.Budget` | `budget` | `Take(scope)` | `MemoryBudget`, `RedisBudget` |
| `pipeline.TenantSlack` | `pipeline` | one send method | `delivery.SlackBotProvider` |

## 6. Data model

`pkg/db/migrate.go` owns the schema. Each statement is idempotent and additive. The migration runs in one transaction under an advisory lock. `pkg/db/indexes.go` then builds the indexes of the large tables with `CREATE INDEX CONCURRENTLY`.

```mermaid
erDiagram
    EVENTS ||--o| NOTIFICATION_STATE : "has"
    EVENTS ||--o{ EVENT_TRAIL : "has"
    EVENTS ||--o{ DELIVERY_JOBS : "sent by"
    EVENTS ||--o{ FEEDBACK : "receives"
    USERS ||--o{ SESSIONS : "has"
    USERS ||--o{ USER_IDENTITIES : "has"
    USERS ||--o| USER_PREFERENCES : "has"
    OVERRIDES ||--o{ FEEDBACK : "made by"
    LEARNING_RUNS ||--o{ LEARNING_ADJUSTMENTS : "proposes"
    CONTACTS }o--|| TENANT : "belongs to"
    TENANT_RULES }o--|| TENANT : "belongs to"
    TENANT_PREFERENCES }o--|| TENANT : "belongs to"
    TENANT_CALLBACKS |o--|| TENANT : "belongs to"
    ACTION_TOKENS_USED }o--|| TENANT : "belongs to"
```

The relations are logical. The schema has no foreign keys, so retention can delete old events.

| Table | Owner package | Key columns | Purpose |
|---|---|---|---|
| `events` | `event` | `id`, `tenant_id`, `recipient_id`, `idempotency_key`, `attention_class`, `decision_status`, `dedup_key`, `thread_id`, `merged_into`, `attention_state`, `trace_id`, `in_app`, `title`, `body`, `payload`, `created_at` | Every event and its decision. |
| `notification_state` | `inbox` | `event_id`, `read_at`, `archived_at`, `deleted_at`, `snoozed_until`, `priority_override`, `tenant_id` | What a console person did with a notification. |
| `event_trail` | `inbox` | `event_id`, `step`, `detail`, `at`, `tenant_id` | The timeline of user actions. |
| `preferences` | `preferences` | `id`, `body` | The workspace quiet hours and mutes (one row). |
| `user_preferences` | `preferences` | `user_id`, `body` | A console person's own preferences. |
| `policy_rules` | `rules` | `position`, `id`, `body` | The workspace rules, in order. |
| `delivery_jobs` | `delivery` | `id`, `event_id`, `channel`, `status`, `attempts`, `next_attempt_at`, `lease_until`, `last_error`, `direct`, `tenant_id`, `recipient_id` | The delivery queue and log. Unique on `(event_id, channel)`. |
| `users` | `auth` | `id`, `email`, `role`, `password_hash`, `disabled`, `status` | Console accounts. |
| `user_identities` | `auth` | `issuer`, `subject`, `user_id` | Single sign-on links. |
| `sessions` | `auth` | `hash`, `user_id`, `csrf`, `expires_at` | Sessions. The hash is SHA-256 of the cookie token. |
| `feedback` | `feedback` | `id`, `event_id`, `user_id`, `action`, `scope`, `override_id`, `tenant_id`, `snooze_duration`, `task_id` | Layer 4 signals. |
| `overrides` | `overrides` | `id`, `scope_key`, `mode`, `created_by`, `tenant_id` | Always and never choices. Unique per scope. |
| `digests` | `attention` | `id`, `window_end`, `body`, `tenant_id` | Stored digests. |
| `learning_suggestions` | `learning` | `id`, `status`, `body`, `tenant_id` | Rule suggestions from feedback. |
| `learning_adjustments` | `learning` | `id`, `scope_key`, `delta`, `status`, `evidence`, `impact`, `version`, `origin`, `claimed_evidence`, `tenant_id` | Score adjustments: learned, or proposed by an app. |
| `learning_runs` | `learning` | `id`, `status`, `started_at`, `finished_at` | Learning runs. A partial unique index permits one run at a time. |
| `audit_log` | `auth` | `id`, `at`, `actor`, `action`, `target`, `ip`, `detail` | The security log. |
| `contacts` | `contacts` | `tenant_id`, `user_id`, `email`, `slack_user_id`, `phone` | How to reach a tenant person. |
| `tenant_rules` | `rules` | `tenant_id`, `id`, `seq`, `name`, `body` | A tenant's own rules. Unique on `(tenant_id, name)`. |
| `tenant_preferences` | `preferences` | `tenant_id`, `user_id`, `quiet_start`, `quiet_end`, `quiet_timezone`, `muted_event_types` | A tenant person's quiet hours and mutes. |
| `tenant_callbacks` | `callbacks` | `tenant_id`, `url` | One callback URL for each tenant. |
| `action_tokens_used` | `actions` | `token_hash`, `tenant_id`, `used_at` | Used action links. The token itself is never stored. |

### 6.1 Identifiers

| Kind | Format | Why |
|---|---|---|
| GitHub event | `github-<event>-<X-GitHub-Delivery>` | A redelivery has the same id, so the service ignores it. |
| Agent event | the `id` that the agent sends, or a new id | The same id two times stores one event. |
| Tenant event | `n-` + 32 hex of SHA-256(tenant, NUL, idempotency key) | The same key gives the same event. |
| Tenant feedback | `f-` + 32 hex of SHA-256(tenant, NUL, key) | A retry is a no-op. |
| App suggestion | `ta-` + 24 hex of SHA-256(tenant, source, type) | It never meets a console id. |
| Callback | `cb-` + 32 hex of SHA-256("callback", NUL, token) | Each retry of one click has the same id. |

## 7. State machines

### 7.1 Event decision status

```mermaid
stateDiagram-v2
    [*] --> Received
    Received --> Ignored: id already stored
    Received --> Sending: critical, reserved with a 2-minute lease
    Sending --> Sent: critical, all channels sent
    Sending --> Released: critical, any channel failed
    Received --> Unguarded: critical, the reservation write failed
    Unguarded --> Sent: sent and stored
    Unguarded --> Released: send or save failed, nothing stored
    Sending --> Sending: lease passed after a crash, taken over
    Released --> [*]: the caller retries
    Received --> Merged: not critical, duplicate in the window
    Received --> Queued: not critical, will interrupt
    Received --> Digest: background, muted or never
    Received --> Delayed: quiet hours
    Received --> BudgetExceeded: budget full
    Delayed --> Queued: the window ends (worker)
    Digest --> [*]: in the next digest
    BudgetExceeded --> [*]: in the next digest
    Queued --> [*]: the dispatcher sends the jobs
    Sent --> [*]
    Merged --> [*]
```

| Status | Meaning |
|---|---|
| `sending` | The service stores a critical event with this status while it sends the event. The lease is `reserved_until`. When the send succeeds, the status becomes `sent`. When a channel fails, the service deletes the reservation. If the database refuses the reservation, the service sends the event anyway, and the event never has this status. |
| `sent` | Sent inline (critical), or in-app only (tenant). |
| `queued` | Delivery jobs are in the queue. |
| `merged` | A duplicate. `merged_into` names the first event. |
| `digest` | Held for the next digest. |
| `delayed` | Held until quiet hours end. |
| `budget_exceeded` | Held, because the budget for the hour is full. |

### 7.2 Delivery job

```mermaid
stateDiagram-v2
    [*] --> pending: Enqueue
    pending --> sending: Claim (lease 2 min)
    sending --> sent: provider accepted
    sending --> pending: temporary error, wait 30 s doubled up to 1 h
    sending --> dead: permanent error, or the last attempt failed
    sending --> pending: lease expired (the worker stopped)
    dead --> pending: admin retry (workspace jobs only)
```

The dispatcher polls each 2 seconds and claims 20 jobs. The attempt limit is 5. A callback job has 12 attempts. SMS has a daily limit; a job over it is `dead`. The limit never applies to a critical event, because the service never queues a critical event.

### 7.3 Learning adjustment

```mermaid
stateDiagram-v2
    [*] --> proposed: learning run, or app suggestion
    proposed --> active: admin approves (guardrail checked again)
    proposed --> rejected: admin rejects
    active --> retired: admin retires
    rejected --> proposed: app proposes again
    retired --> proposed: app proposes again
```

On the `/v1/` API the names are `PENDING_APPROVAL`, `APPROVED`, `REJECTED` and `RETIRED`.

### 7.4 Account

```mermaid
stateDiagram-v2
    [*] --> active: bootstrap, or an admin creates it
    [*] --> pending: sign-up (AUTH_SIGNUP=approval)
    pending --> active: admin approves
    pending --> rejected: admin rejects
    active --> disabled: admin disables (sessions end)
    disabled --> active: admin enables
```

### 7.5 Action link

```mermaid
stateDiagram-v2
    [*] --> unused: link made (expires 7 days after the event)
    unused --> unused: GET shows the page (no change)
    unused --> used: POST with the CSRF value (one transaction)
    unused --> expired: 7 days pass
    used --> used: POST again shows "already done"
```

## 8. Concurrency

| Mechanism | Where | Effect |
|---|---|---|
| `pg_try_advisory_xact_lock` | `db.MigrateLocked`, `db.BuildIndexes` | Replicas change the schema one at a time. |
| `FOR UPDATE SKIP LOCKED` with a lease | delivery queue, attention worker | Several replicas share one queue. A stopped worker's job comes back when the lease ends. |
| `ON CONFLICT (id) DO NOTHING` | events, feedback, tokens | A retry stores one row. |
| A lock for each key | `appnotify/keylock.go` | Two requests with the same idempotency key in one process run one after the other. |
| Redis `SET NX` with a TTL | `dedup.RedisDeduper` | One dedup window for all replicas. |
| One Lua script | `budget.RedisBudget` | One atomic count for all replicas. |
| Partial unique index | `learning_runs` | One learning run at a time across all services. |
| Compare and set | `learning.SaveTenantIf` | Two decisions on one suggestion cannot both win. |
| A limit of 16 | critical Slack direct messages | Background sends cannot grow without limit. |
| Non-blocking publish | `stream.Broker` | A slow console cannot slow the pipeline. |

## 9. Failure rules

| Failure | Behaviour | Reason |
|---|---|---|
| Dedup store error | The event is unique ("fail open"). | Dedup must never suppress an alert. |
| Budget store error | The event goes through. | The budget must never suppress an event. |
| Classifier or model error | The rule's decision stays. | Layer 2 is optional. |
| All critical channels fail | The dedup key is released. The caller gets an error and retries. | The retry must not be merged. |
| Save fails | The dedup key is released. | The same reason. |
| One delivery channel fails | The other channels still send. | One channel must not block an alert. |
| Queue write fails (non-critical) | The service logs it and keeps the event. | The event is not lost. |
| Redis is unreachable at start | The start fails. | An error in the settings must be seen at once. |
| A missing secret (API key, webhook secret) | The route answers `503` ("fail closed"). | Security checks refuse on doubt. |

## 10. Logs, metrics and spans

- Logs are JSON on stdout (`log/slog`). The keys are stable: `request_id`, `event_id`, `thread_id`, `attention_class`, `decision_status`, `http_status`.
- Logs never contain secrets, tokens, payload bodies or contact addresses.
- `/metrics` has `http_requests_total`, `http_request_duration_seconds` and `callbacks_dead_total`. The labels come from the closed route list.
- Spans: `<method> <route>`, `pipeline.Handle`, `policy.Evaluate`, `dedup.Check`, `attention.Classify`, `delivery.Send`. A span has only attributes from an allow-list. A failed span's message is always `failed`.
