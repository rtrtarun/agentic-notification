# Implementation status

The single place that says **what is built, what was proven, what is open and who decided what**. Rule: the code and tests are the truth; if this file disagrees with them, this file is the bug. Update it in the same commit as any milestone work. Never mark something done that has not been run.

*Last updated: 2026-11-21, after slice 39d (real-client verification; awaiting the owner's milestone review). The version before the 2026-11-07 cleanup, with the decision log for milestones 26 to 33, is [archived/design-notes/implementation-sync-through-m35.md](archived/design-notes/implementation-sync-through-m35.md). The milestone 40 rows were updated 2026-12-14, when its last phases (40c-2, 40d-1, 40d-2) were merged.*

## 1. Ground rules
1. Critical events never touch AI and are never merged, muted, budgeted, delayed, deferred or queued. They are delivered inline. Every milestone adds a test proving it.
2. Clean Architecture: handlers decode, call one service, encode; no SQL outside repositories; constructor injection only.
3. Every change updates [CHANGELOG.md](CHANGELOG.md) and the relevant document in the same commit.
4. "Verified" always names the command or CI run. Checks that could not run are listed in section 4 as **not verified**.

## 2. What is built

| Area | Go service | Java service | Detail |
|---|---|---|---|
| Webhook ingestion, normalization, rules (strict YAML, locked critical rules) | Yes | Yes (M34) | [architecture.md](architecture.md), [java-service.md](java-service.md) |
| Dedup and threading (memory, or Redis shared across replicas and services) | Yes | Yes (M34, M35; agent runs threaded per run since 39d) | One run is one thread (`<source>:trace:<run>`) in both; the keys are the same text, so Redis dedups across services |
| Critical path (inline, never suppressed) | Yes | Yes (16 invariant tests) | |
| `/notify`, rules and policies API, durable delivery queue | Yes | Yes (M35, contract 07 to 09) | [contract/](contract/README.md) |
| Rule `payloadMatch` and per-rule `channels` | Yes | Yes (M37a, contract 11) | |
| Accounts, sessions, roles, sign-up with admin approval | Yes | Yes (M36, contract 10) | |
| OpenID Connect single sign-on | Yes | Yes (M47c, contract 36, 38 and 39) | Same cookie format; a verified email is necessary to link or make an account |
| Feedback (`/feedback`) and always/never overrides (`/api/overrides`) | Yes | Yes (M37b, contract 12) | Overrides cache is per process in both |
| Heuristic Attention Intelligence: classifier, explanations, digests, attention budget | Yes | Yes (M37c, contract 13; digests stored, not delivered; no personal digests) | Budget shared through Redis |
| Language-model classification and digest wording (Ollama, Claude) | Yes | **No** (refused at start) | |
| Quiet-hours preferences, async attention worker | Yes | **No** | |
| Learning suggestions (review, apply, dismiss) | Yes | Yes (M38a, contract 14) | Same suggestion id hash |
| Learning score tuning (offline, approval-gated) | Yes (M38b, contract 15) | Yes (M38c, contract 15) | Same arithmetic, ids and shared tables; one running run across both |
| Agent steps and traces (`/api/events`, `/api/traces`) | Yes | Yes (M39a, contract 16) | Same tie order; chain columns NULL outside a run |
| MCP server (`/api/mcp`; stdio through Go's `cmd/mcp-server`) | Yes | Yes (M39b, contract 17; the stdio server also works against Java) | Protocol `2024-11-05`; Claude Code 2.1.328 and MCP Inspector 2.16.0 call all four tools against both (39d) |
| `traceparent` propagation, spans and OTLP span export | Yes (M39c export) | Yes (M39c, contract 18) | Off unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set; read back from Jaeger 2.11.0 by `scripts/verify_jaeger.py` (39d) |
| `/v1` tenant API for app integrations (contacts, rules, notify, preferences, feedback and analytics, callbacks and action links, learning suggestions, in-app feed, Slack direct messages) | Yes (M40a-1 to 40d-2, contract 19 to 27) | **No** (Go only; Java reads and claims only tenant `default` since 40a-3; not scheduled) | [app-integration.md](app-integration.md), [milestones/milestone-40.md](milestones/milestone-40.md) |
| SMS (mock, HTTP and SNS gateways, daily cap) | Yes | Yes (41a; SNS in 41c, fixture `providers/sns-publish.json`) | SNS is tested with a fake server only. No real SNS call is verified (F9) |
| Novu (email through the trigger API, SMTP fallback) | Yes | Yes (41b, fixture `providers/novu-trigger.json`) | Fakes only; a real Novu call is not verified (F9) |
| Channels API (`GET /api/channels`, `POST /api/channels/{id}/test`) | Yes | Yes (41d, contract 29) | Tests run against loopback targets only; no real channel is verified (F9) |
| Metrics (`GET /metrics`: decisions, budget, digests, inline and dispatcher deliveries, queue gauge, span export) | Yes (M42a, contract 30) | Yes (M42b, contract 30, fixture `providers/metrics-render.txt`) | [metrics.md](metrics.md), [milestones/milestone-42.md](milestones/milestone-42.md) |
| Analytics (`/api/analytics`, `/api/activity`) | Yes | Yes (M42c, contract 31) | [milestones/milestone-42.md](milestones/milestone-42.md) |
| Event retention (`EVENT_RETENTION`, hourly purge) | Yes | Yes (M43a) | The same statement. No contract file, because it has no HTTP behaviour. [milestones/milestone-43.md](milestones/milestone-43.md) |
| Inbox | Yes | **No** (M43) | |
| Web console, 15 screens, demo mode | Talks to Go | Not wired: Java has no CORS, inbox or live stream; the Traces screen shows Java's runs when served from the same origin (39d) | [frontend.md](frontend.md) |
| Live updates across replicas (Redis pub/sub, cues only) | Yes (M48f; needs `REDIS_URL`) | **No** (no live stream) | [milestones/milestone-48.md](milestones/milestone-48.md) |
| Go SDK (`sdk/go`, 44c: steps, reads, `notify`) | Talks to Go. It passes every SDK contract file: the fake-mode files in CI job `go-sdk`, and the live file against the Go binary | No. The live run does not target Java (owner decision, 2026-12-05) | [../sdk/go/README.md](../sdk/go/README.md), [../sdk/contract/README.md](../sdk/contract/README.md) |
| Python SDK (steps, reads, `notify` since 44a) | Talks to Go. The SDK contract (`sdk/contract`, 44a) runs against the Go binary in CI | Yes: `example.py` run against Java gives the same trace as against Go, apart from ids and times (39d). The live run does not target Java (owner decision, 2026-12-05) | [../sdk/python/README.md](../sdk/python/README.md), [../sdk/contract/README.md](../sdk/contract/README.md) |
| TypeScript SDK (steps, reads, `notify`; 44b) | Talks to Go. CI job `typescript-sdk` runs every SDK contract file, and the live file against the Go binary | Not tested. The live run does not target Java (owner decision, 2026-12-05) | [../sdk/typescript/README.md](../sdk/typescript/README.md) |

Finished milestone records, 1 to 38, are in [archived/milestones/](archived/milestones/); the current one is in [milestones/](milestones/README.md).

## 3. Decisions in force
| Decision | Why | Source |
|---|---|---|
| Store contract tests run against memory stores always and PostgreSQL under `-tags integration` | The memory run proves the test is right before trusting it against a database | M27 |
| A model only supplies wording for digests; groups and counts come from the heuristic | A model cannot invent or drop an event | M26 |
| The attention budget is a rolling window, default 10 standard events per hour | Spec; held events are explained and digested, never dropped | M29 |
| `ATTENTION_ASYNC` defaults off; the worker always runs | Async was not run against a real database | M29 |
| Java: plain JDK, Jackson, HikariCP, no Spring; Go owns the schema; Java never migrates | Fast start; two migrators on one schema drift | M34 |
| Every Java feature is held to a shared contract file written and run against Go first; Go is the reference, and a Go behaviour found wrong is fixed in Go in the same slice | "The same" is proven by tests, not by reading code | M34 onward |
| Java: PostgreSQL classes and the Redis adapter sit outside the 80 percent coverage gate | Owner decision: `mvn verify` must pass with no database; CI runs the integration tests | M35 |
| Java: critical delivery fails if any channel fails | A partly delivered security alert must be retried, not recorded as sent | M35 |
| Java posts webhooks with its own small client (`PinnedWebhookPoster`), which connects to the address that it checked | The JDK HTTP client has no dial hook (finding F6) | M45f |
| Two services on one database run one queue dispatcher (`DISPATCHER_ENABLED=false` on the other). Learning and retention schedules are shared through `schedule_leases`. Only Go runs the digest schedule | Both dispatchers claim the same jobs | M35, PR #13, M37c, M38, M48d |
| Sign-up is off by default; when on, an account starts **pending** and an admin must approve it | One workspace: everyone signed in sees every event | M36 |
| The API key is for services; the console hides it under "Advanced", and signing out forgets it | People use accounts; a key left in the tab is access | M36 |
| Java hashes passwords as Go does (argon2id, same format, BouncyCastle) | An account made by one service signs in on the other | M36 |
| Images are published for both services tagged with the `VERSION` file (for example `0.40.0`, `0.40`, `latest`, `sha-<commit>`); `/health` returns the version; each new version also gets a GitHub Release | A running service can be identified without a commit hash | M36 |
| Learning is offline or asynchronous and never in the live path; **every adjustment needs an admin's approval**, whatever its size; defaults ±20 points, 5 signals from 2 people, 30-day lookback, 14-day half-life | Predictability and auditability first | M38 plan |
| Event lists break `created_at` ties by `id` in every store (PostgreSQL and memory, Go and Java) | One order everywhere, so traces match between services and between test and production | M39a |
| MCP argument refusals are the service's own words (`unknown argument "x"`, `argument limit must be a whole number`), not `encoding/json`'s text | Go's text named Go types and changed between Go versions | M39b |
| MCP stays on protocol `2024-11-05` and answers it whatever the client proposes | Parity first. Checked in 39d: Claude Code 2.1.328 and the MCP Inspector 2.16.0 propose `2025-11-25` and work with the `2024-11-05` answer, so no upgrade is needed yet | M39 plan, 39d |
| The OTLP span export is hand-written OTLP/HTTP JSON in both services, off unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set, and never carries payloads or secrets | No SDK dependency tree; a collector can never slow a request | M39 plan |
| `/health` is not traced (no span, no `traceparent`); only bit 0 of the traceparent flags means sampled, and only sampled spans are exported | Probes would fill the trace store; the caller's sampling decision is respected | M39 plan, M39c |
| Java passes the span context explicitly as a parameter (no `ThreadLocal`, no exchange attributes) | Owner guardrail; nothing hidden per thread | M39c |
| Placeholder `example` identity renamed to `agentpulse` (Java package, Go module) | Owner decision after the M34 review | M34 |
| Tenant rules live in their own `tenant_rules` table, not in `policy_rules` (a change from the milestone 40 plan) | Both services save console rules by replacing the whole of `policy_rules`, which would delete tenant rules and load them into the workspace engine | M40a-2 |
| A tenant rule's `matchAny` entries are `{eventTypes, payloadMatch}` with exact, case-sensitive equality; a critical tenant rule may list channels, which are ignored; an identical repeat of a create returns the same id | The shape and retry behaviour of Taskify's client | M40a-2 |
| Console queries filter `tenant_id = 'default'` in both services before any code writes tenant rows. Exceptions: the duplicate check (ids are unique across tenants), retention (applies to everyone), the SMS daily cap (limits spend) and, since 40c-2, `learning.TenantAdjustmentRepository.ListActiveApp` (reads every tenant's approved app adjustments only to build the in-memory scoring snapshot, which is keyed by tenant) | A tenant's data must never reach the console or workspace channels | M40a-3, M40c-2 |
| `POST /v1/notify` (Go only) decides a tenant event once, at ingest, with the heuristic only (never a configured model), a person's preferences and budget, and eight fixed routing rows; a critical tenant event is emailed inline to that person's address only (in-app only without an address or email provider) | App users are not the workspace: no workspace targets, preferences, tuning or digest; the sacred invariant holds over HTTP | M40a-4c |
| Every `/v1/notify` failure that is not a bad request is 503 with `Retry-After: 5` (never 500 or 429), including a failed read of the tenant's rules or the person's preferences and a failed inline critical email | Taskify retries 429 and 5xx only; failing closed never demotes or mutes a critical event by accident | M40a-4c |
| A contract file marked `"goOnly": true` is replayed by Go and reported as skipped by Java (`Assumptions.abort`); a file may set a top-level `env` that Go applies to that file's fresh service | Milestone 40 is Go only (owner, 2026-12-05); a Go-only file would otherwise fail Java's build | M40a-5 |
| A quiet-hours email waits in `delivery_jobs.next_attempt_at` (event status stays `delayed`); the budget is not re-checked when it is sent | Quiet hours are decided once at ingest (owner, 2026-12-05) | M40a-4c |
| `PROMPT_SPEC.md` stays untracked | It is an input prompt, not product documentation | M27 |

## 4. Verification gates
| Gate | Status |
|---|---|
| `gofmt`, `go vet` (with and without `-tags integration`), `go test ./...` | Pass locally (slice 39d) |
| Go integration tests (`-tags integration`) against PostgreSQL 16 and Redis 7 | Pass locally (milestone 39a, 2026-11-21) and in CI |
| `go test -race`, `golangci-lint`, `govulncheck` | Not runnable locally; **green in CI** |
| `mvn verify` (Maven container) | With PostgreSQL and Redis: 426 tests, none skipped, 95.0 percent (slice 39d). Offline: 395 tests, 5 skipped, 90.7 percent (milestone 39c) |
| `npm test -- --run`, `npm run build` | Pass locally. On 2026-12-27: 262 Vitest tests in 29 files. 24 of them are component tests (jsdom, milestone 47g). Before milestone 47g: 238 tests (milestone 36). The build passes. The test dependencies do not change the bundle. Not yet run in CI |
| Shared HTTP contract (23 files) | Go `TestContract` passes all 23; Java `ContractTest` runs files 01 to 18 and reports 19 to 23 as skipped (`goOnly`) |
| Go and Java on one PostgreSQL | One agent run published through both gave identical traces (M39a); Go's stdio MCP server answered against the Java jar as against Go (M39b); both exported the same span tree for one caller trace to a fake OTLP collector (M39c) and to Jaeger (39d); one agent step sent to Go and again to Java is merged by Java through the shared Redis key (39d) |
| Latest recorded CI | `master` after merging PR #24 (slice 39c): CI run 44913179270 and "Publish service images" run 44913179273, both green. Earlier: PR #20 (run 44879506261) and PR #21 (run 44879871735): `go-service`, `java-service`, `web`, `python-sdk` all green. The "Publish service images" workflow succeeded on both merges (runs 44879506245, 44879871660); `VERSION` is still `0.36.0`, so no new GitHub Release was made |
| Sign-up, approval and sign-in in a browser against the live service | **Not verified** |
| Real Ollama, Claude, Novu, SNS, OpenID provider | **Not verified.** Fakes and replay tests only (milestone 49) |
| Real MCP client, real collector and trace viewer | **Verified 2026-11-21 (slice 39d)** in Docker Compose: Claude Code 2.1.328 (`claude mcp add`, `claude -p`) and MCP Inspector 2.16.0 (CLI) called all four tools through the stdio server against Go and against Java; `scripts/verify_jaeger.py` read both services' spans back from Jaeger 2.11.0, including one trace across both. Details in [milestones/milestone-39.md](milestones/milestone-39.md#slice-39d-real-client-verification) |

**Go coverage (milestone 46c).** CI measures coverage with `-race` and the integration tests. There are two gates:

- The total coverage is 80 percent or more.
- Each package is 80 percent or more, or it is in `go-server/notification-service/coverage-exceptions.txt`.

The script `scripts/coverage-gate.sh` in the service directory applies the second gate. It writes the table to the job summary.

The exceptions are `cmd/migrate`, `cmd/notification-service` and `pkg/db/dbtest`.

Without PostgreSQL, these packages are below 80 percent: `auth`, `db`, `event`, `feedback`, `inbox`, `learning`, `overrides` and `rules`. They reach the minimum with the integration tests, so they are not exceptions. Thus, a unit test run alone does not show the CI result.

## 5. Open questions for the owner
1. **Default budget.** `ATTENTION_BUDGET_PER_HOUR=10` quietly holds events in busy workspaces after an upgrade. Keep it, or default to 0 and announce it?
2. **Critical delivery inside the request (F3).** Keep it (a failure makes the sender retry) or accept a bounded wait? Today the slowest channel sets webhook latency (10 s provider timeout, 40 s server write timeout).
3. **Versioning policy.** Answered for now: a release is cut when the owner asks, with the minor number following the milestone (`0.39.0` covers milestones 37 to 39b). Still open: start at `1.0.0` for the first hosted release?
4. **MCP and notifications.** A `tools/call` sent as a JSON-RPC notification (no id) still runs, in both services, and is locked in contract file 17 for parity. Keep it, or refuse to run tools without an id?
5. **App integration user ids (milestone 40a-1).** The plan fixes no format for `userId`. Built as `^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$`. Taskify's contract (R2.4) allows 1 to 128 characters from space to tilde, which is wider: confirm its ids fit, or widen ours.
6. **Digests for app users (milestone 40a-4).** Preferences have an API (40a-4a) and `/v1/notify` applies them (40a-4c); held events are marked `digest` or `budget_exceeded` and kept out of the workspace digest, but nothing builds or reads a tenant digest. Held `digest` items show in the in-app feed (40d-1, merged); scheduled email and Slack digests are tracked under milestone 47. Still open: confirm that is enough.
7. **Two replicas, one idempotency key (milestone 40a-4c).** The keyed lock works inside one process only. Two replicas can receive the same key at the same moment. Both can then run the pipeline. For a critical event, this sends it twice. The unique event id stops the second save. Workspace events had the same check-then-act problem (F2). Milestones 45a (Go) and 45b (Java) close it, because the reservation is a row in the shared database. A repeat whose first event is not yet visible answers 503, so a sender retries it.

Answered or scheduled: two dispatchers (`DISPATCHER_ENABLED`, PR #13); Java retention (done in 43a) and the F10 read window (milestone 43); rate limiting F1, the critical double send F2 and the trusted proxy F11 (milestone 45); per-person delivery, email verification and password reset (milestone 47); multi-tenancy (milestone 50). See [roadmap.md](roadmap.md).

## 6. Audit findings
First logged on 2026-11-07 by a reverse-engineering audit of the code (archived as [archived/design-notes/feature-flows.md](archived/design-notes/feature-flows.md), section 6). They were read from the code, not reproduced. An item is closed only when a milestone changes the code and a test proves it.

| ID | Severity | Finding | State |
|---|---|---|---|
| F1 | High | No inbound rate limiting on ingestion endpoints (limiters exist only for sign-in, channel tests, model calls, SMS) | **Go: fixed in milestone 45d** (built, awaiting review). Each caller has a limit for each route group, also for `/api/mcp`, `/api/traces` and the `/v1/` writes. The answer is `429` with `Retry-After`. The tests are `pkg/server/rate_limit_test.go` and contract file 33. **Java: fixed in milestone 45e** (built, awaiting review). Same setting, same buckets, same answer. Java has no `/v1/` routes. Contract file 33 runs in both services, and its `/v1` steps are marked `goOnly` for Java |
| F2 | High | Check-then-act on duplicate deliveries: two concurrent deliveries of one critical event can both send (`Exists` then `Save` in the pipeline, both services) | **Closed.** Go: milestone 45a. Java: milestone 45b. Each service reserves the event as `sending` before it sends it. A repeat in flight gets `503` with `Retry-After: 5`. A stale reservation is taken over after 2 minutes. Go tests: `TestCriticalConcurrentRedeliverySendsOnce` and `TestCriticalInFlightAnswersInProgressWithoutSending`. Java tests: `CriticalReservationTest.concurrentRedeliveryOfACriticalEventSendsItOnce`, `CriticalReservationTest.anEventInFlightAnswersInProgressWithoutSending` and `PostgresReservationTest` |
| F3 | Medium | Critical delivery runs inside the webhook request; latency equals the slowest channel | Open question 2 |
| F4 | Medium | Workers poll PostgreSQL, so deferred and retried work waits up to one interval; NATS unused | Milestone 48 |
| F5 | Medium | Two dispatchers on one database can dead-letter a job for a missing channel | Mitigated by `DISPATCHER_ENABLED` (PR #13) |
| F6 | Medium | Java SSRF check was pre-flight, not dial-time, so a changing DNS answer was not covered | **Closed** in milestone 45f. Java connects to the address that it checked. The test is `aDnsAnswerThatChangesAfterTheCheckIsNeverUsed` |
| F7 | Medium | Dedup, budget and classifier fail open by design: no alert is hidden, duplicates or extra interruptions are possible | Accepted behaviour; documented in [architecture.md](architecture.md) |
| F8 | Medium | Java had no accounts; the API key was its only gate | **Closed** in milestone 36 |
| F9 | Medium | Ollama, Claude, Novu, SNS, OpenID Connect and the Java SMTP success path have only run against fakes | Open; milestone 49. **Narrowed in slice 39d:** the MCP server has now been driven by real clients (Claude Code, MCP Inspector) and the span export read back from a real trace viewer (Jaeger). **49b:** live tests and a check script for Ollama and Claude exist. The owner did not run them yet, so both stay unverified |
| F15 | High | Java ignored the agent run when threading and deduplicating: every agent step of one source shared one thread (`agent:`), so steps of different runs were merged and grouped together, and Java's Redis keys never matched Go's | **Closed** in slice 39d (found by the real-client check); `Dedup` now writes Go's thread and key text, pinned by tests in both services and two new steps in contract file 16 |
| F10 | Medium | Inbox, digests, learning, traces, MCP reads and explanations read the newest 1000 events into memory (`event.List` in Go, `listRecent` in Java): older events are invisible to them and cost grows per request | Open; milestone 43. **Go, part 1 (43b, built, awaiting review):** event pages, lookups by id, explanations, MCP reads, feedback, learning and tuning no longer use the window. **Go, part 2 (43c, built, awaiting review):** traces, digests and integrations no longer use the window. **Go, part 3 (43d, merged, PR #89):** the inbox list, counts, detail and actions reach all retained events. Open in Go: analytics and activity (43e). Open in Java: 43f |
| F11 | Medium | Behind a proxy every person shares one address, so the per-address sign-up and sign-in limits are shared by everyone | Closed in milestone 45c: set `TRUSTED_PROXY`. Render needs its proxy range (owner action) |
| F12 | Medium | Sessions need the console and the API on one site, or `AUTH_COOKIE_SAMESITE=none`; browsers that block third-party cookies still refuse it | **Ready, not deployed** (milestone 45h). The guide [Console and API on one site](deployment.md#console-and-api-on-one-site), the Pages variable `CONSOLE_BASE_PATH` and a start-up warning for `none` are in place. The finding closes when the owner moves the live site and records the browser check |
| F13 | Medium | An approved member sees every event: one workspace, no tenancy | Open; milestone 50 |
| F14 | Medium | CI did not run on `master`, the default branch | **Closed** in milestone 36; CI runs on `master` (runs above) |
| S1 | Medium | API answers in Go and Java have no `nosniff`, `Cache-Control: no-store`, `Referrer-Policy` or `Permissions-Policy` (security review 49h) | Open; fix PR. Evidence and fix in [security/review.md](security/review.md) |
| S2 | Medium | The console has no content security policy, and it keeps the API key in `sessionStorage` | Open; fix PR |
| S3 | Medium | The services ran with the database owner role (DDL rights) | **Fixed in 49h:** `MIGRATE_ON_START=false`, `deploy/postgres/runtime-role.sql`, `./migrate` in the Go image. The owner applies it in production |
| S4 | Medium | Java HTTP server: 16 fixed threads, no time limit to read a request | Open; fix PR (Java is not deployed) |
| S5 | Low | `golang.org/x/crypto` v0.31.0: advisories in packages that are not imported | Allow-listed in Trivy until 2027-02-28; bump in a fix PR |
| S6 | Low | `react-router` 6.30.6 advisories that do not apply to the console as used | Allow-listed until 2027-02-28; move to version 7 |
| S7 | Medium | Console build and test tools (Vite 5, Vitest 2, jsdom 26) have critical and high advisories | Open; full `npm audit` is report only until fixed |
| S8 | Medium | Go image on `alpine:3.21` (past end of support); a BusyBox advisory | Allow-listed until 2027-01-31; fix PR |
| S9 | High | Jackson 2.17.2 in the Java service: 8 high advisories | Allow-listed until 2027-01-31; fix PR first |
| S10 | Low | `Secure` cookie flag follows `X-Forwarded-Proto` in `auto` mode | Open; production checklist |
| S11 | Medium | Swagger UI on `/docs` bundles a vulnerable DOMPurify (found by ZAP) | Open; update Swagger UI |
| S12 | Info | gitleaks: 8 test fixtures and examples in the history (and 1 on an open branch), no real secret | Accepted; `.gitleaksignore` |
| MS1 | High | A plain `CREATE INDEX` in the migration transaction blocked writes to `events`, `critical` events included, for the full build (45.7 s at 1 million rows) | **Fixed in 49a:** `db.BuildIndexes` uses `CREATE INDEX CONCURRENTLY` |
| MS2 | Medium | Java did not check the host name of a `rediss://` certificate | **Fixed in 49a**; test `JedisKeyStoreTlsTest` |
| MS3 | Medium | The guides used `sslmode=require`, which does not check who answers | **Guides changed in 49a.** The owner changes the production `DATABASE_URL` (milestone 49, owner action 8) |
| MS4 | Low | A console event gets its time from the database clock, and the digest window ends at the service clock. When the database is ahead, a new event can wait for the next digest. No event is lost | Accepted (found in 49a). The Go contract runner pauses between steps on PostgreSQL |
| MS5 | High | With `binary_parameters=yes` on `DATABASE_URL`, the Go service cannot write `JSONB` values (`unsupported jsonb version number`): rules, preferences, digests and learning. A new database does not start. The Render example of 2026-11-07 used this parameter | **Fixed** on `fix/jsonb-binary-parameters` (awaiting review): the PostgreSQL stores pass JSON as text, and their contracts also run with the parameter. Found in 49a on PostgreSQL 16. The pooled host stays not supported until a `LIVE_POOLED=1` run |
| L1 | Low | Local secrets are hardcoded in `docker-compose.yml` (`local-dev-key`, webhook secret, SMTP password), local use only | **Fixed in 45g** (awaiting review): the Compose secrets are overridable local defaults, both services accept `<NAME>_FILE`, refuse `change-me` and warn on the local defaults |
| F17 | High | Each inbox list, item, action, analytics and activity request reads every state row of the workspace (A01) | **Partly fixed in 43d** (Go, awaiting review): the inbox list, item and actions read only the rows that they need. Analytics and activity still read every row (43e) |
| F18 | High | "Mark all read" writes one statement for each event, with no transaction. It can reach the request timeout and return `500` with a part of the rows written (A02) | **Fixed in 43d** (Go, awaiting review): one statement. The tests are the `mark all read` case of `storeContract` and `TestConsoleStoresNeverSeeTenantRows` |
| F19 | Medium | A failed write to the security audit trail is discarded with no log, in both services (A17) | Open; milestone 46b candidate |
| F20 | Medium | A failed enqueue leaves a `standard` or `background` event `queued` with no delivery job. No metric counts it, and nothing tries again (A18) | Open; milestone 46b candidate, retry in milestone 48 |
| F21 | Medium | Only `events` have retention, in Go and in Java (43a). Delivery jobs, feedback, digests, audit rows and learning rows grow without a limit (A07) | Open; the owner decides the periods |
| L2 | Low | Every list query for an unbounded `SELECT` | Audited in 46a; see the [findings table](milestones/milestone-46.md#findings) |
| L3 | Low | Inbox and analytics queries for N+1 patterns | Audited in 46a; see the [findings table](milestones/milestone-46.md#findings) |
| L4 | Low | Query plans of heavy queries | Audited in 46a; see the [findings table](milestones/milestone-46.md#findings) |
| L5 | Low | Every discarded error | Audited in 46a; see the [findings table](milestones/milestone-46.md#findings) |

## 7. Owner decisions (dated)
- **2026-12-05, milestone 40 phases 40a-4 to 40d-2 and milestones 41 to 50:** plans approved. The roadmap is renumbered (old 40 to 49 become 41 to 50); Java parity for `/v1` is "not scheduled" (a post-40 backlog item); milestone 39's forward references stay as written; contract files 19 to 26 are Go only. Done in phase 40a-5.
- **2026-11-28, milestone 40a-2:** accepted, including the changes from the plan. Each phase gets its own pull request, and commits carry no `Co-Authored-By` trailer.
- **2026-11-23, milestone 40 plan:** approved ([milestones/tenant-api-plan.md](milestones/tenant-api-plan.md)); slice 40a is built in phases, each reviewed before the next.
- **2026-11-21, slice 39c review:** contract file 18 and the Go change that stops tracing `/health` accepted; merged as PR #24. For 39d: check spans as Jaeger parsed them (not only the collector's 200), one trace across both services, the Python SDK and console against Java, record client versions and protocol findings, fix bugs but keep any protocol upgrade out of scope.
- **2026-11-21, milestone 39 plan:** approved with four decisions (hand-written OTLP/HTTP JSON exporter in both services; slices 39a to 39d with a stop after each; Claude Code, the MCP Inspector and Jaeger v2 for the real-client check; MCP protocol `2024-11-05` kept) and extra guardrails per slice, recorded in [milestones/milestone-39-plan.md](milestones/milestone-39-plan.md).
- **2026-11-21, slice 39a review:** the Go tie-break change and Java's fixed order for two bad ids accepted; the in-memory stores to order like PostgreSQL (done). Merged as PR #20.
- **2026-11-21, roadmap:** F2 moves into milestone 44; milestone 48 is split into 48 Production readiness and 49 Hosted product; milestone 43 records the SDK leanings (hand-written, TypeScript and Go first, `/notify` covered).
- **2026-11-21, release:** cut release `0.39.0` (milestones 37 to 39b), the first since `0.36.0`.
- **2026-11-21, documentation:** finished milestone records (34 to 38), the AgentPulse MVP vision and the milestone 36 audit moved to the archive; current documents brought up to milestone 39b.
- **2026-11-10, milestone 38 plan:** approved with six decisions (admin approval for every adjustment; the defaults in section 3; per-person preferences left to milestone 46; manual runs by default; Go changes accepted; three slices).
- **2026-11-10, milestone 37:** Java parity for rule fields, feedback and overrides, and heuristic Attention Intelligence, built in three slices with a contract file each; merged as PR #14.
- **2026-11-07, milestone 36:** the console starts at sign-in, the API key is "Advanced", sign-up with admin approval (default off), Java gets the same accounts, and both services are published as versioned images from `0.36.0`.
- **2026-11-07, Java parity:** implement the Java service like the Go service, milestone by milestone, with the same guarantees, API, tests and documentation, and a shared contract extended each time.
- **2026-11-07, repository secret:** `API_KEY` added to the GitHub repository secrets; where every secret lives and how to rotate them is in [deployment.md](deployment.md#secrets-and-variables).
- **2026-11-07, documentation cleanup:** keep a few focused, detailed current documents; move superseded ones to [archived/](archived/README.md).

## 8. Keeping this honest
Update sections 2 to 4 with the work. Add questions to section 5 and move them to section 3 or 7 when answered. Log every new finding in section 6 with an ID and where it is tracked. Superseded notes go to the archive, never deleted.
