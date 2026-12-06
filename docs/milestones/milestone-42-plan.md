# Milestone 42 plan: metrics (Go counters, Java `/metrics`, Java analytics)

Status: **approved by the owner 2026-12-05.** Roadmap entry: "Metrics" (`docs/roadmap.md` numbers it 41). Build order: 42a, 42b, 42c, one PR each against `master`, stopping after each. Contract files 29 and 30 assume milestone 41 used 27 and 28.

## What exists today
- **Go `GET /metrics`:**
  - It serves `notifications_accepted_total`, `http_requests_total{route,code}` and `http_request_duration_seconds` (buckets 5 ms to 30 s), in Prometheus text with no client library.
  - It is behind the API key or a session, and accepts **any method**.
  - Route labels come from a closed set (`knownRoutes`, including `/healthz`, `/v1/tenants`, `/v1/rules`).
- **Go span exporter:** its `sent`, `dropped` and `failed` counts are only logged at shutdown.
- **Java:** no `/metrics`, no `/healthz` (agents.md §2 requires both), no `Authorization: Bearer`. `Routes.KNOWN` lacks `/healthz`, `/v1/tenants` and `/v1/rules`. No analytics or activity, no inbox.
- **Go analytics:** `/api/analytics` and `/api/activity` are computed by `pkg/insights` from inbox items over the newest 1000 events (finding F10, milestone 43).

## Guardrails (every phase)
1. **Observation only.** A counter is an in-memory atomic increment after a decision. Nothing reads it to decide. There is no I/O on the request path. The only database read is the queue gauge, at scrape time, with a timeout.
2. **Bounded labels.** Every label value comes from a closed set. No tenant, user, event, rule, repository or path labels.
3. **No payload, address or secret in any metric.**
4. **The same names, types, labels and values in Go and Java,** pinned by the contract.

## Phases
| Phase | Scope | Shared proof |
|---|---|---|
| 42a | Go: new counters and gauges, exporter counts, `/metrics` method check, `docs/metrics.md`, example dashboard, text expectations in the runners | `29-metrics.json` (Java skips it until 42b) |
| 42b | Java: `/metrics` with the same names, `/healthz`, Bearer auth, route labels | `29-metrics.json` in Java |
| 42c | Java: `/api/analytics`, `/api/activity`, a read-only inbox projection | `30-analytics.json` |

---

## Phase 42a: Go metrics, names and dashboard

### 1. Goals
- Counters for decisions per class, budget use, digests, critical inline sends, dispatcher outcomes and SMS capping.
- A queue depth gauge, and the span exporter's counts.
- Every name documented in `docs/metrics.md`, plus an example Grafana dashboard and a Prometheus scrape configuration.
- A contract file Java will satisfy in 42b.

### 2. Architecture decisions
- **Metric set** (all counters unless noted; label values are closed sets):

  | Name | Labels | Counted when |
  |---|---|---|
  | `notifications_accepted_total` | (none) | (exists) |
  | `http_requests_total`, `http_request_duration_seconds` | `route`, `code` | (exist) |
  | `attention_decisions_total` | `class` (critical, standard, background); `status` (sent, queued, merged, digest, delayed, budget_exceeded, none) | The pipeline returns a decision at ingest |
  | `attention_budget_checks_total` | `result` (allowed, exceeded, unavailable) | The budget is consulted (never for critical) |
  | `attention_digests_total`, `attention_digest_events_total` | (none) | A digest is stored |
  | `delivery_inline_total` | `result` (sent, failed) | A critical inline delivery ends |
  | `delivery_jobs_total` | `channel` (email, slack, teams, sms, other); `result` (sent, retry, dead) | The dispatcher finishes an attempt |
  | `delivery_capped_total` | `channel` | A job is dead-lettered by the daily cap |
  | `delivery_queue_jobs` (gauge) | `status` (pending, sending, dead) | Read from the store at scrape time |
  | `span_export_spans_total` | `result` (sent, dropped, failed) | Read from the exporter at scrape time; always shown, 0 when export is off |

- **Hooks, through constructor injection:**
  - A small `pipeline.Recorder` interface (`Decided`, `BudgetChecked`, `InlineDelivered`) set with `WithRecorder`.
  - Equivalent recorders on the dispatcher and the digest generator.
  - `*metrics.Registry` implements them all. A nil recorder is a no-op.
  - Decisions are counted at ingest only. Events the async worker decides later show as `queued` (Java has no worker, so parity holds).
- **Gauge:**
  - New `delivery.Store.Depth(ctx)` counts `pending`, `sending` and `dead` with `status IN (...)`, which uses the existing status index.
  - Scrape-time query with a 2-second timeout. On error the gauge lines are left out, the rest of `/metrics` still answers 200, and a warning is logged.
- **Go fix:** `/metrics` answers 405 `method not allowed` with `Allow: GET` for any other method.
- **Docs:**
  - `docs/metrics.md` covers each metric's type, labels, meaning and who reports it.
  - Aggregation: sum counters across processes; use `max` for the database-backed gauge, which every process reports.
  - It includes PromQL examples and suggested alerts: any `delivery_inline_total{result="failed"}`, rising dead letters, growing `pending`, dropped spans.
  - Scraping: `/metrics` needs the key; Prometheus sends it with `authorization: {type: Bearer, credentials_file: ...}`.
- **Dashboard:**
  - `deploy/grafana/attention-overview.json` (Grafana JSON model) with panels for request rate, p99 by route, 5xx ratio, decisions by class and status, critical inline failures, budget exceeded, digests, queue depth, dead letters and capped by channel, and dropped spans.
  - `deploy/prometheus/prometheus.yml` example scraping both services.
- **Contract runner:** both runners gain `textContains` and `textAbsent` for non-JSON bodies. They use 41d's `headers` for `Content-Type`.
- **No new infrastructure** unless approved (question 2).

### 3. Database changes
None. `Depth` uses existing columns and the `delivery_jobs_tenant_idx` or `delivery_jobs_due_idx` index. **Java:** nothing.

### 4. APIs
- **`GET /metrics`** (API key or session)
  - 200 `text/plain; version=0.0.4; charset=utf-8`
  - 401 `missing or invalid api key`
  - 405 `method not allowed` with `Allow: GET` (new)
  - 503 `api key not configured`
  - Never 500 for a failing gauge.
- No other change.

### 5. Folder changes
- **Go:** `pkg/metrics` (counters, gauge callbacks, README), `pkg/pipeline` (`Recorder`), `pkg/delivery` (dispatcher recorder, `Store.Depth` in memory and PostgreSQL), `pkg/attention` (digest recorder), `pkg/telemetry` (unchanged; `Stats` is read), `pkg/server` (wiring, method check), `pkg/server/contract_test.go`.
- **Contract:** `docs/contract/29-metrics.json`; README (`textContains`, `textAbsent`). Java's `ContractTest` skips file 29 until 42b, as the 38b precedent did.
- **Deploy:** `deploy/grafana/attention-overview.json`, `deploy/prometheus/prometheus.yml`.
- **Docs:** new `docs/metrics.md` and `docs/milestones/milestone-42.md`; `architecture.md` §11.6 points to `metrics.md`; `deployment.md` (scraping); `runbook.md` (dead letters rising, queue growing, spans dropped); `CHANGELOG.md`.

### 6. Risks
- **Cardinality growth.** Mitigation: closed-set mapping functions with an `other` bucket, and tests that an unknown status or channel becomes `other` or `none`.
- **Scrape load on the database.** Mitigation: one grouped count over unfinished rows only, with a timeout.
- **Double counting across processes.** Mitigation: documented aggregation rules, and the dashboard uses `max` for the gauge.
- **A recorder touching the critical path.** Mitigation: increments happen after the decision; there is no lock shared with delivery; tests below.
- **Tenant traffic in the counts.** See question 1.

### 7. Tests
- **Unit:**
  - Registry rendering: `# HELP` and `# TYPE` lines, integer formatting, sorted labels, `other` mapping.
  - Each recorder call site.
  - `Depth` on memory, and the `/metrics` method check.
  - A gauge failure leaves out only the gauge.
  - The exporter counts are shown.
- **Integration (`-tags integration`):** `Depth` on PostgreSQL, through the delivery store contract.
- **Contract:** `29-metrics.json`:
  - 401 without a key; 405 for POST.
  - A critical, a standard and a redelivered webhook, then `GET /metrics` with `textContains` exact lines:
    - `attention_decisions_total{class="critical",status="sent"} 1`
    - `attention_decisions_total{class="standard",status="queued"} 1`
    - `delivery_inline_total{result="sent"} 1`
    - `delivery_queue_jobs{status="pending"} 0`
    - `span_export_spans_total{result="dropped"} 0`
    - `http_requests_total{route="/webhooks/github",code="2xx"} 3`
    - `http_requests_total{route="/metrics",code="4xx"} 2`
    - each `# TYPE` line
  - The `Content-Type` header.
  - A `GET /healthz` step (Go already serves it).
- **Critical path:**
  - A critical event is delivered inline and stored identically with the recorder on and off.
  - The budget recorder is never called for a critical event.
  - A `/metrics` scrape blocked on a slow `Depth` doesn't delay a concurrent critical webhook (timed test).

### 8. Acceptance criteria
- [ ] Every metric in the table is emitted by Go with documented names, and `29-metrics.json` passes on Go.
- [ ] The dashboard JSON imports into Grafana and its queries use only documented names (checked by a small test that parses the JSON and matches metric names against `docs/metrics.md`).
- [ ] The critical-path tests pass; the guard review is recorded.
- [ ] Go suite, `go vet`, `gofmt` clean; coverage at least 80 percent on changed packages; docs updated.

### Open questions (42a)
1. **Scope:** should metrics describe the whole deployment (all tenants, no tenant label)? Recommended. It makes `Depth` a new deliberate exception to the tenant filter (agents.md §4 would list it). The alternative is console-only, filtered like `Counts`.
2. Add Prometheus and Grafana to the optional `observability` compose profile so the dashboard can be checked locally, or ship only the JSON and the scrape config? Recommended: JSON and config only.
3. Keep `/metrics` behind the API key (recommended), or a separate scrape token?
4. Accept the Go 405 fix?
5. Count decisions only at ingest (async re-decisions not counted)?

---

## Phase 42b: Java `/metrics`, `/healthz` and Bearer auth

### 1. Goals
- Java serves `/metrics` with exactly Go's names, labels, buckets and values for the same requests.
- Java serves `/healthz`, as agents.md §2 requires.
- Java accepts `Authorization: Bearer <key>` wherever it accepts `X-API-Key`, as Go has since 40a-1, so Prometheus can scrape it.
- Java's route labels match Go's.

### 2. Architecture decisions
- **Registry:** `infrastructure/Metrics` uses `LongAdder` and `AtomicLong` with Go's buckets, and renders the same text with integers written without `.0`. It implements the new `Ports.Recorder`, which `Pipeline`, `Dispatcher` and `Digests.Generator` call.
- **Request metrics:** recorded in `HttpApi.serve` after the response, so rejected requests count, as in Go. Labels come from `Routes.label`.
- **`Routes.KNOWN`:** gains `/healthz`, `/v1/tenants` and `/v1/rules` (Go's list), and the `/v1/<collection>` collapse. `Routes.traced` excludes `/healthz` as well as `/health`.
- **`/healthz`:** the same answer as `/health`, with no key and not traced.
- **Bearer:** in `ApiSupport`. `X-API-Key` wins when both are sent; the comparison is constant-time, as now.
- **Gauge:** new `DeliveryStore.depth()` (memory and PostgreSQL, Go's SQL) with a 2-second query timeout.
- **Exporter counts:** read from `OtlpExporter.stats()` at scrape time.
- **No new library;** this follows the plain-JDK rule.

### 3. Database changes
None. **Java:** nothing.

### 4. APIs
- **`GET /metrics`:** as in Go (200; 401; 405 with `Allow: GET`; 503).
- **`GET /healthz`:** 200 `{status, service, version}`, no key. Like `/health`, it doesn't check the method.
- **Auth on every protected route:** `Authorization: Bearer <key>` is accepted. A wrong Bearer key gets 401 `missing or invalid api key`.

### 5. Folder changes
- **Java:** new `infrastructure/Metrics.java`, `interfaces/MetricsApi.java`; changes to `application/Ports.java`, `Pipeline.java`, `Dispatcher.java`, `Digests.java`; `interfaces/HttpApi.java`, `ApiSupport.java`, `Routes.java`; `infrastructure/PostgresDeliveryStore.java`, `MemoryStores.java`; `Main.java`; tests.
- **Contract:** remove Java's skip of file 29; add Bearer and `/healthz` steps to 29, written against Go first.
- **Docs:** `java-service.md`, `implementation-sync.md`, `metrics.md` (both services), `deployment.md`, `CHANGELOG.md`.

### 6. Risks
- **Text format drift** (float formatting, label order). Mitigation: exact-line contract checks, and a unit test comparing Java's render of a fixed registry with Go's output stored as a fixture in `docs/contract/providers/metrics-render.txt`.
- **Bearer widening auth.** Mitigation: the same key and the same constant-time check. Tests for a wrong scheme, an empty token, and both headers sent.
- **Contention from recording on the hot path.** Mitigation: lock-free adders.

### 7. Tests
- **Unit:** rendering against the fixture; each recorder call; `other` mapping; route labels (Go's table of cases); `/healthz`; Bearer cases; `/metrics` 405.
- **Integration (Java PostgreSQL):** `depth()` counts unfinished jobs and ignores `sent`. A tenant row is counted or not, per 42a's question 1.
- **Contract:** `29-metrics.json` passes in Java unchanged from Go.
- **Critical path (`SacredInvariantTest`):**
  - A critical event is delivered inline and stored identically with the recorder present.
  - The budget is never checked for it.
  - A scrape blocked on `depth()` doesn't delay a critical webhook.

### 8. Acceptance criteria
- [ ] `29-metrics.json` passes in both runners.
- [ ] Prometheus can scrape both services with a Bearer key (checked in the PR, and in Compose if 42a's question 2 says so).
- [ ] `/healthz` answers in Java.
- [ ] Route labels are identical (table test).
- [ ] Invariant tests pass; coverage at least 80 percent; docs updated.

### Open questions (42b)
1. Accept Bearer auth in Java in this phase? It is parity with 40a-1's Go auth and is needed by Prometheus.

---

## Phase 42c: Java analytics and activity

### 1. Goals
`GET /api/analytics?range=` and `GET /api/activity?limit=` in Java, matching Go: totals by level and outcome, a time series, top sources, repositories and event types, the attention summary, and the activity timeline. The workspace (tenant `default`) only.

### 2. Architecture decisions
- **Pure ports from Go:**
  - `application/Insights` ports `Analyze`, `BuildActivity`, `ParseRange` and `ParseLimit`, with Go's bucket maths in UTC, `top` ordering (count descending, then name in byte order) and median.
  - `application/InboxItems` ports `LevelOf`, `OutcomeOf` and `Item`; `domain/Level` and `domain/Outcome` are new.
  - Critical is always `critical`, whatever override is stored.
- **Read-only inbox projection:**
  - `Ports.InboxStateReader` provides `all()` (states by event id) and `recentTrail(limit)`.
  - A memory implementation (empty until 43h writes states) and a PostgreSQL one over `notification_state` and `event_trail`, with Go's `workspaceOnly` `EXISTS` tenant filter.
  - Writes arrive in milestone 43.
- **Source:** events from `listRecent(1000)`, the same window as Go today. Milestone 43 replaces both services' sources with SQL aggregates behind the same `Insights` port, so this work is kept: `Analyze` becomes the memory implementation and the test oracle.
- **Encoding (Go's rules):**
  - `heldBackPercent` whole numbers without `.0`.
  - `medianReadSeconds` is `null` when nothing was read.
  - Times are RFC 3339 in UTC.
- **Query quirks pinned by the contract:**
  - `limit=0` means the default, 50.
  - A non-number gets `limit must be a whole number from 1 to 200`.
  - A negative number or more than 200 gets `limit must be between 1 and 200`.

### 3. Database changes
None. `notification_state` and `event_trail` exist (milestone 15). **Java:** read-only use of both.

### 4. APIs
- **`GET /api/analytics?range=24h|7d|30d`** (empty means `7d`)
  - 200 `{range, from, to, bucketSeconds, totals, attention, series, topSources, topRepositories, topEvents}`
  - 400 `range must be 24h, 7d or 30d`
  - 401
  - 405 `method not allowed` with `Allow: GET`
  - 500 `internal error`
  - 503 `insights are not available` or `api key not configured`
- **`GET /api/activity?limit=`**
  - 200 `{entries:[{at, kind, step?, detail?, eventId, source, eventType, repository?, priority, outcome?, reason?}]}`
  - 400 (the two messages above)
  - 401; 405 with `Allow: GET`; 500; 503

### 5. Folder changes
- **Java:** new `domain/Level.java`, `Outcome.java`; `application/InboxItems.java`, `Insights.java`; `infrastructure/InboxStateStores.java`; `interfaces/InsightsApi.java`; changes to `HttpApi.java`, `Main.java`, `ContractTest`; tests including the ported Go `insights_test` fixtures and additions to `PostgresTenantIsolationTest`.
- **Contract:** `docs/contract/30-analytics.json`, written and run against Go first.
- **Docs:** `java-service.md`, `implementation-sync.md`, `milestone-42.md`, `CHANGELOG.md`.

### 6. Risks
- **Time-dependent answers.** Mitigation: the contract compares totals, attention and top lists only, with `present` for `series`, `from` and `to`; unit tests use an injected clock with Go's fixtures.
- **Tie order in top lists.** Mitigation: byte-order name comparison and a test with equal counts.
- **Tenant state rows leaking.** Mitigation: the `EXISTS` filter and an isolation test with a tenant event's state row inserted by SQL.
- **Rework in milestone 43.** Mitigation: the port boundary keeps `Analyze` as the memory implementation.

### 7. Tests
- **Unit:** every Go `insights_test` and `priority_test` case ported; `ParseRange` and `ParseLimit` messages; encoding of `null` and whole floats; critical with a stored `priority_override` still counts as critical and in `openCritical`.
- **Integration (Java PostgreSQL):** the reader sees workspace states and trail rows, never a tenant's. A state row written by Go is read identically.
- **Contract:** `30-analytics.json`:
  - Auth; 405; a bad range; the default range.
  - After a critical, a standard, a background and a merged repeat: `totals` (events, critical, normal, low, delivered, held, merged, recorded, unread), `attention` (interruptions, heldBack, `readCount: 0`, `medianReadSeconds: null`, `openCritical: 1`) and `topSources`.
  - Activity at `limit=2`, `limit=0`, `limit=abc` and `limit=500`.
- **Critical path:** analytics is read-only. A test asserts no call writes, and that a critical event is never shown below `critical`.

### 8. Acceptance criteria
- [ ] `30-analytics.json` passes in both runners; Go's fixtures pass in Java.
- [ ] Tenant rows never appear (PostgreSQL isolation test).
- [ ] Coverage at least 80 percent; docs updated; milestone 42 record complete.

### Open questions (42c)
1. Build Java analytics here on the 1000-event window, as the roadmap orders it (recommended, little rework)? Or move it into milestone 43 after the SQL read model exists, building it once?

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

Contract files are numbered after milestone 40's 19 to 26: `27-sms.json` (41a), `28-channels.json` (41d), `29-metrics.json` (42a, 42b), `30-analytics.json` (42c), `31-inbox.json` (43g), `32-inbox-actions.json` (43h).

### Owner decisions on the open questions (2026-12-05)
- **42a Q1** Whole-deployment scope approved; `Depth` added to `agents.md` section 4 as an exception.
- **42a Q2** Files only: `deploy/grafana/attention-overview.json` and `deploy/prometheus/prometheus.yml`.
- **42a Q3** `/metrics` stays behind the API key or a session; Prometheus scrapes with `authorization: {type: Bearer, credentials_file: ...}`.
- **42a Q4** Go answers 405 with `Allow: GET` for any other method on `/metrics`.
- **42a Q5** Decisions are counted at ingest only (parity, no double counting).
- **42b Q1** `Authorization: Bearer` in Java approved.
- **42c Q1** Java analytics built in 42c as ordered, on the 1000-event window; `Application.Insights` (`Analyze`) stays as the memory store and the SQL equivalence oracle for 43g.

### Technical fixes folded in (owner, 2026-12-05)
- **42b, Prometheus number formatting in Java.** Bucket labels use the exact strings `0.005`, `0.01`, `0.025`, `0.05`, `0.1`, `0.25`, `0.5`, `1`, `2.5`, `5`, `10`, `30`, `+Inf` (never `Double.toString`, which gives `5.0E-4` or a trailing `.0`). `_sum` is formatted with `BigDecimal.valueOf(sum).stripTrailingZeros().toPlainString()`, `-0` normalised to `0`. Verified against `docs/contract/providers/metrics-render.txt`.
