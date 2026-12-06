# Milestone 41 plan: delivery parity in Java (SMS, Novu, SNS, the channels API)

Status: **approved by the owner 2026-12-05.** No code is written before approval. Roadmap entry: "Delivery channels" (`docs/roadmap.md` still numbers it 40; the approved [tenant-api-plan.md](tenant-api-plan.md) renumbers milestones 40 to 49 as 41 to 50). Build order: 41a, 41b, 41c, 41d, with one PR per phase against `master` and a stop for review after each.

**Before starting.** This milestone follows milestone 40 (tenant API). New contract files are numbered from 27, after milestone 40's 19 to 26 (milestones 41 to 43 start after milestone 40 is complete, owner decision 2026-12-05).

## What exists today
- **Go:**
  - `pkg/sms` defines `Gateway` with three gateways: `Mock`, `HTTPGateway` (URL, headers and a JSON body template with `{{to}}` and `{{text}}`) and `SNSGateway` (SigV4 written in house, no AWS SDK). It also has `ValidNumber` (E.164, 7 to 15 digits) and `MaskNumber`.
  - `delivery.SMSProvider` sends one line of at most 320 characters; a bad number is a permanent failure.
  - The dispatcher has a daily cap (`WithDailyCap`, `SMS_DAILY_LIMIT`, default 50, per UTC day). `CountSent` counts every tenant on purpose, and critical events are never capped.
  - `NovuProvider` uses the trigger API with `Authorization: ApiKey`. A 4xx is permanent; 429 and 5xx are retried. `FallbackProvider` makes Novu the primary with SMTP behind it, so exactly one provider owns email.
  - `pkg/channels` provides `Describe` (masked targets) and `Tester` (10-second gap) behind `GET /api/channels` and `POST /api/channels/{id}/test`.
  - `MultiProvider` sends to all providers concurrently.
- **Java:**
  - `Targets` has email, Slack and Teams only.
  - `Providers` has SMTP email and Slack/Teams webhooks, and `all()` sends **sequentially**.
  - The dispatcher has no cap, and `DeliveryStore` has no `countSent`.
  - Rule `channels` already accept `sms` (contract 11), but `NOTIFY_*_CHANNELS=sms` is refused at start and nothing can send a text.
  - There is no channels API and no Novu. `/notify` refuses caller-chosen SMS numbers (contract 07).
- **Contract:** every file runs with one shared environment and no channels, so a file can't configure a channel.

## Guardrails (every phase)
1. **The critical invariant holds.** A critical event goes inline to every configured channel, SMS included, and is never queued, capped or delayed. One failing channel fails the delivery, so the sender retries. A provider never decides anything.
2. **No caller-chosen numbers.** SMS numbers come only from `SMS_RECIPIENTS`. Contract 07 stays as it is.
3. **No secrets in logs or errors.** That covers `SMS_HTTP_HEADERS`, a token in `SMS_HTTP_URL`, `NOVU_API_KEY` and AWS keys. Numbers are masked in logs. Provider errors never repeat a response body or a URL path.
4. **Shared database.** Configure both services' channels alike (a job goes to whichever dispatcher claims it first). The SMS cap counts every tenant. Java never claims tenant jobs (40a-3).
5. **Contract first.** Go is the reference. A Go fault found while writing a contract file is fixed in Go in the same phase.

## Phases
| Phase | Scope | Shared proof |
|---|---|---|
| 41a | SMS in Java (mock and HTTP gateways, daily cap, routes), concurrent fan-out, per-file contract `env` | `27-sms.json`, `providers/sms-http.json` |
| 41b | Novu in Java (trigger API, SMTP fallback) | `providers/novu-trigger.json` |
| 41c | Amazon SNS gateway in Java (SigV4) | `providers/sns-publish.json` |
| 41d | Channels API in Java | `28-channels.json` |
| 41e | Further providers (Courier, Knock, custom) | Not planned until a named need exists |

---

## Phase 41a: SMS in Java

### 1. Goals
- Java texts critical events inline and routed standard and background events through the queue, exactly as Go does. That means the same E.164 check, one-line text of at most 320 characters with `…`, masking, and permanent errors dead-lettered at once.
- Daily cap on queued SMS: `SMS_DAILY_LIMIT`, default 50, `0` turns it off. It counts per UTC day across every tenant and never applies to critical events.
- `NOTIFY_STANDARD_CHANNELS` and `NOTIFY_BACKGROUND_CHANNELS` accept `sms`, with Go's message `(use email, slack, teams or sms)`.
- Java sends to all providers concurrently, as Go's `MultiProvider` does.
- Both contract runners accept a per-file `env`.

### 2. Architecture decisions
- **Gateway:** a new `Ports.SmsGateway` port (`name()`, `send(to, text)`) with `Mock` and `Http` implementations in `infrastructure/SmsGateways` (Go's `pkg/sms`). Pure helpers (`validNumber`, `mask`, `text`) go in `application/Sms`. Text is cut by Unicode code points, as Go cuts runes.
- **Provider:** `Providers.sms(gateway)` behind `NotificationProvider`. `Targets` gains `sms`, and only configuration fills it; `Notify` still refuses `smsRecipients`.
- **Cap:**
  - New `DeliveryStore.countSent(channel, since)` and `Dispatcher.withDailyCap(channel, max)`, checked before sending.
  - Over the cap, the dispatcher throws `PermanentException("daily limit of N sms messages reached")`, Go's words.
  - The PostgreSQL query has **no tenant filter**, a deliberate exception listed in agents.md §4. It says so in a comment and has a test.
- **Concurrent fan-out (critical path):**
  - `Providers.all` sends each provider's work as a task on one bounded daemon thread pool owned by `Providers`, then waits for all of them.
  - Each provider keeps its own 10-second timeout. Failures are joined in provider order, as now.
  - Reviewed with `critical-invariant-guard`.
- **Wiring:**
  - Building the delivery side (gateway, targets, routes, fan-out provider, per-channel map) moves into public static helpers in `Main`, so `Main` stays the only place that builds concrete classes.
  - `ContractTest` calls those helpers when a contract file has `env`, and keeps today's logging provider otherwise.
- **Contract `env`:**
  - A file may carry `"env": { ... }`, applied on top of the shared environment in both runners.
  - Under `CONTRACT_BASE_URL` (replaying against a running service) such files are skipped with a message.
  - The contract README documents the format.
- **Provider fixtures:**
  - `docs/contract/providers/sms-http.json` holds template expansions with exact bytes, including Go's `<` `>` `&` and U+2028 escaping. It also holds 320-code-point truncation and masking cases.
  - Unit tests in both services read it. The HTTP runners ignore the sub-folder: Go globs `*.json` without recursing, and Java filters for `.json` files.
- **Settings (Go's names and defaults):**
  - `SMS_GATEWAY` takes `mock` or `http`. `sns` is refused at start with a clear message until 41c.
  - `SMS_RECIPIENTS` is checked as E.164 at start.
  - `SMS_HTTP_URL` must be http or https.
  - `SMS_HTTP_HEADERS` is `Name=value,...`.
  - `SMS_HTTP_BODY` defaults to `{"to":"{{to}}","text":"{{text}}"}`.
  - `SMS_DAILY_LIMIT` takes 0 to 100000, default 50.
  - Recipients with no gateway give a warning and SMS stays off.
  - The new settings are grouped as a nested `Config.Sms` record.
- **HTTP client:** the JDK client with redirects never followed and a 10-second timeout. Errors read `http gateway returned status N`.
- **Not here:** SNS (41c), channel tests (41d), per-person SMS (milestone 47, Go first).

### 3. Database changes
- Go migration (`pkg/db/migrate.go`, owner `pkg/delivery`), additive and idempotent: `CREATE INDEX IF NOT EXISTS delivery_jobs_sent_idx ON delivery_jobs (channel, updated_at) WHERE status = 'sent'`. It serves `CountSent` in both services; `delivery_jobs` is never purged, so without it every capped send scans every sent row.
- **Java:** nothing. It works without the index.

### 4. APIs
No new endpoint. Changed behaviour only:
- `GET /api/deliveries` can now list `sms` jobs. Statuses are unchanged:
  - 200 `{deliveries, counts}`
  - 400 `limit must be between 1 and 200`
  - 401 `missing or invalid api key`
  - 405 `method not allowed`
  - 503 `api key not configured`
  - 500 `internal error`
- `POST /api/deliveries/{id}/retry` is unchanged: 200; 404 `delivery not found`; 409 `only a dead delivery can be retried`; 401; 405.
- `POST /notify` with `smsRecipients` still answers 400 `invalid notification request: sms recipients are configured on the server and cannot be supplied`.
- `POST /webhooks/github`, `POST /api/events` and `POST /api/mcp` are unchanged. A critical event now also texts `SMS_RECIPIENTS`; if that fails the answer is 500 and the sender retries, as for any channel.

### 5. Folder changes
- **Java:**
  - New: `application/Sms.java`, `infrastructure/SmsGateways.java`.
  - Changed: `application/Ports.java`, `Targets.java`, `Dispatcher.java`; `infrastructure/Providers.java`, `Config.java`, `PostgresDeliveryStore.java`, `MemoryStores.java`; `Main.java`.
  - Tests: `SmsTest`, `SmsGatewaysTest`; additions to `DeliveryTest`, `SacredInvariantTest`, `InfrastructureTest`, `PostgresStoresTest`, `ContractTest`.
- **Go:** `pkg/db/migrate.go` (the index); `pkg/server/contract_test.go` (`env`); a fixture test in `pkg/sms`.
- **Contract:** `docs/contract/27-sms.json`, `docs/contract/providers/sms-http.json`, README (the `env` field, the providers folder).
- **Docs:**
  - New: `docs/milestones/milestone-41.md`.
  - Updated: `java-service.md` (SMS moves to "what it does"), `implementation-sync.md`, `deployment.md` (Java settings), `CHANGELOG.md`, the Java service README.

### 6. Risks
- **Concurrency on the critical path.** The fan-out change could lose an error or a delivery. Mitigation: tests that every provider is called once, failures are joined in order, and a hanging provider doesn't delay the others past its own timeout. Plus a `critical-invariant-guard` review.
- **JSON escaping drift.** Java's JSON writer doesn't escape `<>&` the way Go's does, and the HTTP template body is compared byte for byte. Mitigation: the shared fixture, with those characters in its cases.
- **A secret leaking through the gateway.** Mitigation: errors never include the URL or the body, and a log-capture test asserts no header value, URL query or unmasked number appears.
- **Channel mismatch across two services.** If one service has SMS and the other doesn't, a job can be dead-lettered by the wrong dispatcher. Mitigation: `deployment.md` and the runbook say to configure both alike or run one dispatcher. A real fix (claim only channels you can send) changes both services and is a question below.
- **The cap counts tenant rows.** That is deliberate, and a test with a tenant row inserted by SQL pins it.

### 7. Tests
- **Unit (Java):**
  - Number validation with Go's accepted and refused cases.
  - Masking and text folding, including emoji and combining characters at the 320 boundary.
  - Mock gateway: records messages, logs only masked numbers.
  - HTTP gateway against a local fake server: body bytes equal the fixture, headers sent, a redirect not followed, non-2xx gives `http gateway returned status N`, and nothing of the URL appears in the error.
  - `Providers.sms`: no recipients is a no-op; a bad number is permanent; errors are joined.
  - `Providers.all`: concurrent, joins errors.
  - Dispatcher cap: reached means dead-lettered with Go's message; queued jobs only; the UTC day boundary with an injected clock; `0` is off.
  - Memory `countSent`; every setting and refusal in `Config`.
- **Unit (Go):** the runner's `env` support; `pkg/sms` asserts the same fixture, Go being the reference.
- **Integration:**
  - Go, `-tags integration`: the migration test sees `delivery_jobs_sent_idx`.
  - Java PostgreSQL (`TEST_DATABASE_URL`): `countSent` counts sent rows of the channel since a time, ignores pending and dead, and **counts a tenant row** inserted by SQL.
- **Contract:** `27-sms.json` sets `SMS_GATEWAY=mock`, `SMS_RECIPIENTS=+14155550100` and `NOTIFY_STANDARD_CHANNELS=sms`, then checks:
  - A standard event is queued as one pending `sms` job with no `message` or target in the answer.
  - A rule with `channels: ["sms"]` routes a background event to `sms`.
  - A critical event is sent inline and logged with `direct: true`.
  - The counts are right.
  - It passes on Go before Java code is written.
- **Critical path (`SacredInvariantTest`, plus Go equivalents where missing):**
  - With the daily cap reached, a critical event is still texted inline and never queued.
  - A hanging SMS gateway doesn't delay Slack beyond the gateway's timeout, and the critical delivery then fails loudly (500, recorded `dead`).
  - SMS on a critical event never touches the cap counter.

### 8. Acceptance criteria
- [ ] Java texts critical events inline and queued events through the dispatcher with Go's text, masking and permanent-error rules.
- [ ] The cap stops queued SMS at the limit per UTC day across tenants, and never stops a critical text.
- [ ] `27-sms.json` passes in Go `TestContract` and Java `ContractTest`; all earlier files pass unchanged.
- [ ] The `sms-http.json` fixture passes in both services.
- [ ] The new `SacredInvariantTest` cases pass, with the guard review recorded.
- [ ] Java `mvn clean verify` is green offline and with PostgreSQL and Redis; the Go suite, `go vet` and `gofmt` are clean; coverage is at least 80 percent.
- [ ] No number appears unmasked and no header value or URL query appears in any log (capture test).
- [ ] Docs and CHANGELOG are updated in the same commit.

### Open questions (41a)
1. Keep Java's default `SMS_DAILY_LIMIT=50`, the same as Go? Recommended: yes.
2. Accept the `delivery_jobs_sent_idx` index in this phase?
3. Accept the concurrent fan-out change here, or as its own phase first?
4. Mismatched channels across two services: documentation only (recommended for now), or a later change to both services so each claims only jobs for channels it can send (would narrow finding F5)?

---

## Phase 41b: Novu in Java

### 1. Goals
- With `NOVU_API_KEY` set, Java sends email through Novu's trigger API: one trigger per recipient, with Go's request, header and error rules.
- With SMTP also configured, SMTP is the fallback. Exactly one provider owns email, so nobody is emailed twice.
- Email counts as configured when either SMTP or Novu is set, and its targets are `DEFAULT_NOTIFY_EMAIL`.
- This applies to critical inline sends, queued jobs and `/notify` email.

### 2. Architecture decisions
- **Providers:** `Providers.novu(url, key, workflow)` and `Providers.fallback(primary, fallback)` in `infrastructure`, behind `NotificationProvider`. Nothing else knows Novu exists.
- **Request:**
  - `POST {NOVU_API_URL}/v1/events/trigger` with headers `Authorization: ApiKey <key>` and `Content-Type: application/json`.
  - Body: `{name: <workflow>, to: {subscriberId: <email>, email: <email>}, payload: {title, message, agent, group}}`.
  - 10-second timeout; redirects never followed (a redirect could carry the key); reply read up to 64 KiB and discarded.
- **Errors (Go's words):**
  - Network failure: `novu could not be reached`.
  - 429 or 5xx: `novu is not accepting triggers right now (status N)` (retried).
  - Other 4xx: `novu refused the trigger (status N)` as a `PermanentException`.
- **Fallback:** try the primary; use the fallback only when the primary fails; when both fail, the errors are joined.
- **Settings:** `NOVU_API_KEY`; `NOVU_API_URL` (default `https://api.novu.co`, must be http or https, checked at start); `NOVU_WORKFLOW_ID` (default `attention-orchestration`). Grouped as a nested `Config.Novu`.
- **Fixture:** `docs/contract/providers/novu-trigger.json` holds the input notification, the expected request (method, path, headers, body compared as parsed JSON) and the status-to-outcome table. Both services' unit tests read it.
- **Provider names** (for example `novu>email`) appear only in the log of critical deliveries, which the contract doesn't compare.
- **Not here:** a Novu subscriber per person (40d and 47, Go first); real Novu verification (finding F9, milestone 49).

### 3. Database changes
None. **Java:** nothing.

### 4. APIs
No new or changed endpoint. `POST /notify` email may now go through Novu; its statuses are unchanged (202, 400, 401, 405, 413, 500, 503).

### 5. Folder changes
- **Java:** `infrastructure/Providers.java`, `Config.java`, `Main.java`; tests `NovuProviderTest`, additions to `SacredInvariantTest` and `InfrastructureTest`.
- **Go:** a test in `pkg/delivery` reading the fixture.
- **Contract:** `docs/contract/providers/novu-trigger.json`.
- **Docs:** `milestone-41.md`, `java-service.md`, `deployment.md`, `implementation-sync.md`, `CHANGELOG.md`.

### 6. Risks
- **The key leaking.** Mitigation: no redirects; generic network error text; a log-capture test with a recognisable fake key.
- **Double email.** Mitigation: only one provider in the email slot, with tests that the fallback isn't called when the primary succeeds.
- **Slow Novu delaying a critical alert.** Mitigation: the concurrent fan-out from 41a, plus a test with a fake Novu that hangs.
- **Fixture drift from Go.** Mitigation: Go reads the same fixture.

### 7. Tests
- **Unit (Java), against a local fake HTTP server:**
  - The request matches the fixture; the ApiKey header is sent; one trigger per recipient.
  - No recipients is a no-op.
  - The status table: 2xx is OK; 400, 401, 404 and 422 are permanent; 429, 500 and 503 are retried; a network error is retried.
  - No redirect followed; timeout; the key appears in no error or log.
  - Fallback: primary works and the fallback isn't called; primary fails and the fallback sends; both fail and the errors are joined.
  - Settings: defaults; a bad URL refused at start.
- **Dispatcher:** a Novu 4xx dead-letters at once; a 503 is retried with backoff.
- **Integration:** none needed (no SQL). The existing Java PostgreSQL suite stays green.
- **Contract:** every file passes unchanged in both. The fixture passes in both.
- **Critical path:**
  - A critical email goes through Novu inline.
  - A Novu 4xx on a critical event falls back to SMTP.
  - Both failing fails the critical delivery loudly (500, recorded `dead`).
  - A hanging Novu doesn't delay Slack beyond its own timeout.

### 8. Acceptance criteria
- [ ] Java sends email through Novu with Go's request shape and error rules, and falls back to SMTP only on failure.
- [ ] The fixture passes in both services; all contract files pass in both.
- [ ] The critical-path tests pass, with the guard review recorded.
- [ ] No key in logs or errors.
- [ ] Coverage is at least 80 percent; docs and CHANGELOG are updated.

### Open questions (41b)
1. Are the provider fixtures under `docs/contract/providers/` the right home for outbound behaviour both services must share, or keep it to per-service tests only?

---

## Phase 41c: Amazon SNS gateway in Java

### 1. Goals
`SMS_GATEWAY=sns` works in Java: SNS `Publish` signed with SigV4, written in house (no AWS SDK), using access keys or a session token and `AWS_REGION`, exactly as Go's `pkg/sms/sns.go`.

### 2. Architecture decisions
- `infrastructure/SmsGateways.Sns` ports Go's signer using `javax.crypto` HMAC-SHA256 and `MessageDigest`.
  - The form body, host and `Version` are exactly Go's.
  - `X-Amz-Date` comes from the injected `Clock`; `X-Amz-Security-Token` is sent when a session token is set.
  - Role-based credentials aren't supported, as in Go.
- 10-second timeout, no redirects, errors without the body.
- **Fixture:** `docs/contract/providers/sns-publish.json` fixes the clock, region, fake keys, number and text, and gives the expected canonical request, string to sign, `Authorization` header and body bytes. It also includes AWS's `get-vanilla` test vector, which Go already uses. Both services read it.
- **Settings:** `AWS_REGION` (required with `sns`, refused at start otherwise), `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`. This removes 41a's start-up refusal of `sns`.
- **Not new infrastructure:** SNS is already the one AWS touchpoint (agents.md §7).

### 3. Database changes
None. **Java:** nothing.

### 4. APIs
None.

### 5. Folder changes
- **Java:** `infrastructure/SmsGateways.java`, `Config.java`; test `SnsGatewayTest`.
- **Go:** a fixture test in `pkg/sms`.
- **Contract:** `providers/sns-publish.json`.
- **Docs:** `milestone-41.md`, `java-service.md`, `deployment.md`, `CHANGELOG.md`.

### 6. Risks
- **Signing mistakes.** Mitigation: the AWS vector plus a byte-for-byte fixture shared with Go.
- **Secret key exposure.** Mitigation: a log and error capture test.
- **Never run against real SNS (finding F9).** Recorded as not verified; real-service checks are milestone 49.

### 7. Tests
- **Unit:** the SigV4 vector; fixture equality; a fake SNS server's status table; session token header; a missing region refused at start; no key in logs or errors.
- **Integration:** none (no SQL).
- **Contract:** all files unchanged; the fixture passes in both.
- **Critical path:** a critical event is texted inline through the SNS gateway against the fake. An SNS failure fails the critical delivery loudly.

### 8. Acceptance criteria
- [ ] The SNS request is identical to Go's for the fixture, and the AWS vector passes in both.
- [ ] Starting with `sns` works with valid settings and refuses incomplete ones.
- [ ] Critical-path tests, coverage at least 80 percent, docs updated.

### Open questions (41c)
1. Is SNS in Java wanted now? It has never been checked against real SNS in either service. Building it keeps the gateway list identical; skipping it leaves `sns` refused in Java until there is demand.

---

## Phase 41d: channels API in Java

### 1. Goals
`GET /api/channels` and `POST /api/channels/{id}/test` in Java, matching Go: masked targets, `receives`, `setup` text, SMS `mode: "mock"`, a 10-second gap between tests of one channel, admin only for tests, and Go's statuses and messages.

### 2. Architecture decisions
- `application/Channels` ports Go's `pkg/channels`:
  - `describe(settings)` returns the channel list with masked targets (email `a***@domain`, webhooks `host/…`, SMS `MaskNumber`).
  - The `Tester` sends one `[TEST] Attention channel check` through that channel only, with an injected clock and the 10-second gap.
- `interfaces/ChannelsApi` decodes, calls one method and encodes. The admin check is `ApiSupport`'s.
- **Go fix in this phase:** `Describe` derives `receives` from the raw setting. It will use the parsed (lower-cased) routes instead, so `NOTIFY_STANDARD_CHANNELS=SMS` shows SMS receiving standard events, which is how it is routed. A Go test goes first.
- **Contract runner:** both runners gain `expect.headers` (case-insensitive names, exact values) for `Retry-After` and `Allow`.
- **Offline contract:**
  - Webhook target `https://localhost/hooks/secret-path`: the host is shown, and a test send is refused as loopback, giving 502.
  - SMTP `127.0.0.1:1`: connection refused, giving 502.
  - SMS `mock`: 200.
- **Not here:** `GET /api/integrations` (Go only, not in the roadmap item); per-person Slack (40d, Go only).

### 3. Database changes
None. **Java:** nothing.

### 4. APIs
All need the API key or a session.
- **`GET /api/channels`** (no body)
  - 200 `{"channels":[{id, name, configured, target?, receives, setup, mode?}]}` in the order email, slack, teams, sms
  - 401 `missing or invalid api key`
  - 405 `method not allowed` with `Allow: GET`
  - 503 `api key not configured`
- **`POST /api/channels/{id}/test`** (no body)
  - 200 `{"ok":true}`
  - 401
  - 403 `admin access required` (a signed-in member), or `missing or invalid csrf token` (a session without the CSRF header)
  - 404 `unknown channel` (an id other than email, slack, teams, sms)
  - 404 `not found` (a path other than `{id}/test`)
  - 405 `method not allowed` with `Allow: POST`
  - 409 `channel is not configured`
  - 429 `a test was just sent; wait a few seconds` with `Retry-After: 10`
  - 502 `the test message could not be delivered; check the service logs` (the cause is only logged)
  - 503 `channel tests are not available` or `api key not configured`

### 5. Folder changes
- **Java:** new `application/Channels.java`, `interfaces/ChannelsApi.java`; changes to `HttpApi.java`, `Main.java`; tests `ChannelsTest`, `ChannelsApiTest`.
- **Go:** `pkg/channels/channels.go` (receives fix) and its test; `pkg/server/contract_test.go` (`headers`).
- **Contract:** `docs/contract/28-channels.json` (with `env`); README (`headers`).
- **Docs:** `milestone-41.md`, `java-service.md`, `implementation-sync.md`, `CHANGELOG.md`.

### 6. Risks
- **A secret path or address in an answer.** Mitigation: exact `target` values in the contract (`localhost/…`, `a***@example.com`, `+14*******00`), and the 502 body is fixed text.
- **The test button flooding a channel.** Mitigation: the per-channel gap, tested with a clock.
- **Network access in the contract.** Mitigation: loopback targets only; nothing leaves the machine.
- **Milestone 40d adds a Slack bot channel to Go's `Describe`.** Mitigation: this file is updated then; see the question.

### 7. Tests
- **Unit (Java):** masking (Go's cases); `receives`; `mode`; `configured` rules (email needs SMTP or Novu plus recipients); the tester's gap, unknown, not configured and send failure; handler statuses including 403 for a member and the CSRF refusal.
- **Unit (Go):** the `receives` fix, first seen to fail.
- **Integration:** none.
- **Contract:** `28-channels.json` covers every status above except 403 and 503, which need a session or an unconfigured key and are tested in each service. It passes on Go first.
- **Critical path:** a channel test never touches the pipeline, the queue or the SMS cap. It is labelled `[TEST]` and records nothing in `delivery_jobs`. Asserted in both services.

### 8. Acceptance criteria
- [ ] Java answers both endpoints exactly as Go, proved by `28-channels.json` in both runners.
- [ ] The Go `receives` fix has its own test and CHANGELOG line.
- [ ] No unmasked target in any answer or log.
- [ ] Coverage at least 80 percent; docs updated; milestone record complete for review.

### Open questions (41d)
1. Accept the Go `receives` fix?
2. When 40d adds Slack direct messages (Go only), should Java's channel list show that channel as not configured (parity of the list) or omit it?

---

## Phase 41e: further providers (not planned)
No phase is planned until a named need exists (for example Courier or Knock). Recipe when one does:
- one class behind `NotificationProvider` in each service, owning a channel slot as Novu does;
- settings with Go's naming;
- a fixture in `docs/contract/providers/`;
- critical-path tests;
- its own approved plan.

**Open question:** is there a provider wanted now?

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
- **41a Q1** `SMS_DAILY_LIMIT` defaults to 50, matching Go (0 disables).
- **41a Q2** Add `delivery_jobs_sent_idx` in 41a.
- **41a Q3** Concurrent fan-out in `Providers.all` is accepted in 41a, backed by `SacredInvariantTest` and a `critical-invariant-guard` review.
- **41a Q4** Mismatched channels across the Go and Java dispatchers: documentation only for now (`deployment.md`, `runbook.md`: align channel settings when both dispatchers run). Filtering `Claim` by configured channels belongs to milestone 46 or 48 if needed.
- **41b Q1** `docs/contract/providers/` approved for shared outbound fixtures (`sms-http.json`, `novu-trigger.json`, `sns-publish.json`, `metrics-render.txt`), outside the HTTP runner's top-level glob.
- **41c Q1** Build 41c (Amazon SNS in Java) now, proved byte for byte by `sns-publish.json`.
- **41d Q1** Go `receives` fix approved: derived from the parsed, lower-cased routes.
- **41d Q2** Tenant Slack DMs are omitted from `/api/channels` in both services; it describes workspace channels only.
- **41e Q1** No further providers now.

### Technical fixes folded in (owner, 2026-12-05)
- **41a, executor lifecycle.** `Providers` is `AutoCloseable`; `Main`'s shutdown hook closes it, and `ContractTest` closes it after each file that has `env`, so repeated runs leak no executor threads.
- **41a, injectable environment.** `Config.fromEnv(Map<String, String>)` (or a lookup function) is what `Main`'s public wiring helpers use, so `ContractTest` overlays a file's `env` without touching JVM-global state (`System.getenv()` is immutable).
