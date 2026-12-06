# Milestone 45 plan: Security, edge hardening and the critical double send

Status: **approved by the owner 2026-12-05.** One pull request per phase against `master`, stopping after each.

Numbering: this is the roadmap's milestone 44, renumbered by the approved [tenant API plan](tenant-api-plan.md). It covers findings F2, F1, F11, F12, F6 and L1 from [implementation-sync.md](../implementation-sync.md#6-audit-findings).

**Scheduling.** 45a (F2 in Go) must start only after 40a-4 (`POST /v1/notify`) is merged. Both change `pipeline.handle` and the event store's `Save`: 40a-4 adds the tenant, recipient, idempotency and in-app columns to the insert, and recipient-aware critical delivery. The owner moved F2 here so the critical path is fixed before anything else hardens. 45a and 45b can therefore run straight after slice 40a, ahead of milestones 41 to 44, if the owner wants (question F2-5).

## What exists today (from the code)
- **F2:**
  - Go's `pipeline.handle` calls `eventRepo.Exists`, evaluates policy and dedup, and delivers a critical event inline (`deliverCritical`, every provider at once through `MultiProvider`). Only then does it `Save` (`INSERT ... ON CONFLICT (id) DO NOTHING`).
  - Two concurrent requests for one id both pass `Exists`, so both send.
  - Java's `Pipeline.handleTraced` has the same gap: `exists`, then `deliverCritical` with providers one after another (`Providers.all`), then `save`.
  - Non-critical events can't be sent twice, because delivery jobs are unique on `(event_id, channel)`.
- **F1:** limiters exist only for sign-in (per account and per address), sign-up (per address per hour), channel tests, preference writes, model calls and the SMS daily cap. `/webhooks/github`, `/api/events`, `/notify`, `/api/mcp` and `/api/traces` have none.
- **F11:**
  - The client address is the socket peer: Go `clientIP` in `pkg/server/auth_handlers.go`, Java `AuthApi.clientIp`. It is used for the sign-in and sign-up limits, the audit trail (Go) and a log line when a webhook signature is rejected.
  - Behind a proxy, everyone shares one address.
  - Both services read `X-Forwarded-Proto` from anyone, only to decide the cookie's `Secure` flag.
- **F12:**
  - The console is on GitHub Pages (`github.io`) and the API on Render (`onrender.com`): two different sites. So the session cookie needs `AUTH_COOKIE_SAMESITE=none`, which is set on Render.
  - Safari and strict privacy settings still block that cookie.
  - The console uses a hash router and `credentials: 'include'`. `pages.yml` builds with `VITE_BASE=/<repository>/`.
- **F6:** Java's `Providers.refusePrivate` resolves the host and checks the addresses, then the JDK `HttpClient` resolves again to connect, so a DNS answer that changes in between isn't caught. Go checks the address at dial time (`net.Dialer.Control`).
- **L1:**
  - The compose files hardcode `API_KEY=local-dev-key`, `GITHUB_WEBHOOK_SECRET=local-dev-webhook-secret` and `SMTP_PASSWORD=password`.
  - The Java Kubernetes ConfigMap and Deployment hold `SMTP_PASSWORD: "password"`.
  - `env.txt` is ignored only through the owner's local `.git/info/exclude`, not `.gitignore`.
  - There is no way to read a secret from a mounted file.

## Guardrails
1. **The sacred invariant holds.** F2 is the only change on the critical path. Critical events still never reach AI and are never merged, suppressed, delayed, budgeted or queued. They are delivered inline by the same code, inside the request. Every phase says how critical events bypass what it adds.
2. **Go first, then Java.** Any behaviour the two services share is pinned by a contract file, or by a shared fixture where a contract file can't express it.
3. **Nothing changes for an existing deployment** unless it sets a new setting. The exceptions, both stated: F2's new 503 for a delivery in progress, and F1's limits if they are on by default (question F1-1).
4. **No secrets in logs.** No key, token, address or secret appears in logs, spans or errors.

## Phases
| Phase | Finding | Scope | Services | Branch |
|---|---|---|---|---|
| 45a | F2 | Reserve, then deliver, for critical events | Go (plus one console label) | `feature/m45a-critical-reserve` |
| 45b | F2 | The same | Java | `feature/m45b-java-critical-reserve` |
| 45c | F11 | `TRUSTED_PROXY` | Go and Java | `feature/m45c-trusted-proxy` |
| 45d | F1 | Inbound rate limits and a new contract file | Go (Java skips the file) | `feature/m45d-rate-limits` |
| 45e | F1 | Inbound rate limits | Java | `feature/m45e-java-rate-limits` |
| 45f | F6 | Connect to the address that was checked | Java | `feature/m45f-java-ssrf-pin` |
| 45g | L1 | Secret management | Both, compose, k8s, docs | `chore/m45g-secrets` |
| 45h | F12 | Console and API on one site | Docs, Pages workflow, a start-up warning | `docs/m45h-one-site` |

---

## Phase 45a: reserve, then deliver, for critical events (Go)

### 1. Goals
- Concurrent deliveries of one critical event send it **once**.
- A failed send still lets the sender's retry send it.
- A process that crashes mid-send never loses the alert: the next retry after a lease sends it.
- A request that arrives while the same id is being sent is told to retry (503 with `Retry-After`), never told it is done.
- Delivery stays inline. Everything else about the critical path is unchanged.

### 2. Architecture decisions
- **Reserve in `events`, not in a new table.** The event row is the one record, in both services, of "this id was processed", and both already check it (`Exists`, `exists`). A reservation there is seen by every existing check at once, including Java's before 45b. A separate table would need a second check everywhere.
- **Four states, read by a new `Lookup(ctx, id)`:**
  - absent
  - done (any status other than `sending`)
  - in flight (`sending`, lease not expired)
  - stale (`sending`, lease expired)
- **Flow for a critical event:**
  1. `Lookup`. Done gives `ErrDuplicateDelivery` (200 `duplicate`, as today). In flight gives a new `ErrDeliveryInProgress`. Absent or stale continues.
  2. Policy and dedup run as today. Dedup tags the event and never merges a critical one.
  3. `Reserve(ctx, evt, lease)` atomically inserts the full event with `decision_status = 'sending'` and `reserved_until = NOW() + lease`, or takes over a stale reservation:
     ```sql
     INSERT INTO events (...) VALUES (...)
     ON CONFLICT (id) DO UPDATE SET ...
       WHERE events.decision_status = 'sending' AND events.reserved_until < NOW()
     RETURNING id
     ```
     If no row comes back, the store reads the row: done gives a duplicate, in flight gives in progress.
  4. Deliver exactly as today: `deliverCritical`, every channel at once, then `RecordDirect`.
  5. On success, `Complete`:
     ```sql
     UPDATE events SET decision_status = 'sent', reserved_until = NULL, ...
       WHERE id = $1 AND decision_status = 'sending'
     ```
     On failure, `Release`:
     ```sql
     DELETE FROM events WHERE id = $1 AND decision_status = 'sending'
     ```
     followed by `forgetDedup`, as today. Today a failed critical event isn't stored, so the retry is processed fresh; `Release` keeps that. Both `Complete` and `Release` run with a fresh, bounded context, as `forgetDedup` does, so a cancelled request can't skip them.
- **While a send is in flight the answer is 503 with `Retry-After: 5`**, body `{"error":"event is being delivered; retry shortly"}`.
  - Why not 200 `duplicate`: a sender that timed out and retried while the first attempt was still sending must not be told "done". If the first attempt then failed, nobody would retry and the alert would be lost.
  - A 503 makes the sender retry. By then the id is either sent (200 `duplicate`) or released (sent now).
  - 503 rather than 409, because common retry policies retry 503 and not 409 (question F2-1).
- **Lease: 2 minutes, as a named constant.**
  - It is longer than a whole Go request (25-second `REQUEST_TIMEOUT` plus 2 seconds of cleanup) and Java's sequential channels (10 seconds each), so a live attempt is never taken over.
  - After a crash, the first retry after 2 minutes sends the alert.
  - If a lease ever expired under a live attempt, the result would be a second send, never a lost alert.
  - The database clock (`NOW()`) is used, so replicas and both services agree. The memory store uses an injected clock.
- **Non-critical events are unchanged, with one exception.** `Save` also takes over a stale reservation (the same `ON CONFLICT ... WHERE` clause), so an id whose critical attempt crashed is still stored if the rules now class it standard. Their delivery was already sent once only (`UNIQUE (event_id, channel)`); a new test pins it.
- **Interface next to its consumer.** A small `Reserver` interface in `pkg/pipeline` with `Lookup`, `Reserve`, `Complete` and `Release`.
  - Implemented by `event.InMemoryRepository` (one mutex, the existing event slice) and `event.PostgresRepository` (the only place with SQL).
  - Wired in `pkg/server/server.go` by checking that the event repository implements it. Start-up fails if it doesn't; there is no silent fallback to check-then-act.
- **Every entry point is covered**, because they all call `pipeline.Handle`:
  - `/webhooks/github`
  - `POST /api/events`
  - MCP `publish_event`
  - `/v1/notify` (40a-4)
- **Visible, not hidden.**
  - A `sending` row shows in `/events` and the inbox; a stuck one tells an operator that a critical send crashed.
  - The console shows `sending` as "Sending now": one new case in `apps/web/src/lib/priority.ts` and one translation key, with other languages falling back as they do today.
  - Taking over a stale reservation is logged at warn with `event_id`.
- **Unchanged:**
  - The critical message, its channels and its inline delivery.
  - The partial-failure rule: if any channel fails, the whole send fails and the retry sends to every channel again. Per-channel reservations are out of scope.
  - Dedup tagging.
  - The database being consulted before a critical send, which it already is (`Exists` at the top of `handle`).

### 3. Database changes
- Add to `pkg/db/migrate.go`, with a comment naming `pkg/event` and `pkg/pipeline`:
  ```sql
  ALTER TABLE events ADD COLUMN IF NOT EXISTS reserved_until TIMESTAMPTZ
  ```
- A new `decision_status` value, `sending`. The column has no `CHECK` constraint, and none is added.
- No index: reservations are read by primary key.
- **Java must do nothing in 45a.**
  - Its inserts don't name the column, so they write NULL.
  - It reads `decision_status` as a plain string, so `sending` rows are harmless in its lists.
  - Until 45b, its `exists` treats any `sending` row as a duplicate (see risks).

### 4. APIs
No new endpoints. New answers are in bold; every other answer is unchanged.

| Method and path | Request | Statuses |
|---|---|---|
| `POST /webhooks/github` | unchanged | 202 accepted; 200 `duplicate`; 400 (bad event header or body); 401 `invalid signature`; 405; 413; 500 (send or save failed, so the sender retries); 503 `webhook secret not configured`; **503 with `Retry-After: 5`, `event is being delivered; retry shortly`** |
| `POST /api/events` | unchanged | 202; 200 `duplicate`; 400; 401; 405; 413; 500; **503 with `Retry-After: 5`, in progress** |
| `POST /api/mcp` (`tools/call publish_event`) | unchanged | HTTP 200 JSON-RPC as today; **the tool result is an error with the text `event is being delivered; retry shortly`** |
| `POST /v1/notify` (from 40a-4) | unchanged | as built in 40a-4 (202; 200 `duplicate`; 400; 401; 413; 429 or 503 with `Retry-After`); **503 with `Retry-After: 5`, in progress** |

### 5. Folder changes
- **Go:**
  - `pkg/event`: `repository.go` (memory `Lookup`, `Reserve`, `Complete`, `Release`; `Save` takes over a stale reservation), `postgres_repository.go`, the new `reservation_contract_test.go`, `postgres_integration_test.go`, README.
  - `pkg/pipeline`: `pipeline.go` (`Reserver`, `ErrDeliveryInProgress`, the flow, the lease constant), tests, README.
  - `pkg/server`: `handlers.go`, `agent_handlers.go`, `mcp_handlers.go` and the 40a-4 notify handler (mapping the new error), `server.go` (wiring), tests.
  - `pkg/db/migrate.go`.
- **Web:** `apps/web/src/lib/priority.ts`, the English translation file, and a Vitest test.
- **Docs, in the same commit:**
  - `architecture.md`: section 17, the state machine with `Reserved` and `Sending`, and section 20.3, the failure table.
  - `implementation-sync.md`: F2 becomes "fixed in Go, Java in 45b".
  - The milestone record, `CHANGELOG.md` and the package READMEs.

### 6. Risks
- **A stuck reservation hides a critical alert.** Mitigation:
  - The lease and takeover; the first retry after 2 minutes sends it.
  - The row is visible in the console as "Sending now".
  - A warn log on takeover.
- **A sender that never retries gets a 503.** This only happens while another attempt of the same id is in flight, and that attempt's own sender gets the real outcome. Mitigation: documented in the runbook and in the GitHub webhook notes.
- **One more database round trip before a critical send.** Mitigation: it is one insert by primary key, and the database is already consulted on this path (`Exists`), so there is no new dependency or failure mode.
- **Conflicts with 40a-4.** Mitigation: 45a starts only after 40a-4 is merged, and the reservation insert writes whatever columns 40a-4's `Save` writes.
- **Java on a shared database before 45b.** Java answers `duplicate` to a reserved id. If a Go process crashed mid-send and the retry then reaches Java, Java would answer `duplicate` to a stale reservation. Mitigation:
  - 45b follows directly.
  - The deployment guide says not to run both services on one database between the two phases.
- **A lease shorter than a real send.** The worst case is a second send, never a lost alert. Mitigation: 2 minutes is well above both services' worst case.
- **Partial failure re-sends to channels that succeeded.** Mitigation: none in this phase; it is today's behaviour, stated as out of scope.

### 7. Tests
- **Unit (memory):**
  - `reservationContract(t, Reserver)`:
    - absent, then reserve, gives in flight; a second reserve gives in flight
    - complete gives done; a reserve after that gives done
    - release gives absent
    - an expired lease (injected clock) gives stale, and reserve takes it over
    - `Complete` and `Release` touch only `sending` rows
    - `Save` takes over a stale reservation and leaves a live one alone
  - In `pkg/pipeline`:
    - `TestCriticalConcurrentRedeliverySendsOnce`: 10 goroutines and a provider that blocks on a barrier; exactly one `Send`, the others in progress or duplicate.
    - `TestCriticalFailedSendReleasesForRetry`
    - `TestCriticalStaleReservationIsTakenOver`
    - `TestCriticalInFlightAnswersInProgressWithoutSending`
    - `TestStandardConcurrentRedeliveryQueuesOnce`
    - `TestReserveErrorSendsNothingAndKeepsRetryPossible`
  - Server tests: a 503 with `Retry-After` for each entry point in the API table.
- **Integration (`-tags integration`, `dbtest.Open` with unique ids):**
  - The same `reservationContract` on PostgreSQL.
  - `TestReserveRaceHasOneWinner`: 20 goroutines on separate pooled connections, exactly one reserved.
  - The lease uses `NOW()`.
- **Contract:** no file changes. The in-progress state needs two requests at once, which the sequential format can't express. Every existing file must pass unchanged in both services.
- **Critical path:** `TestCriticalReservationKeepsTheInvariant`. A critical event is run with a classifier spy, a dedup that says "duplicate", an exhausted budget, preferences that mute everything, overrides that say "never" and async attention on, under 10 concurrent `Handle` calls. It must be:
  - delivered once and inline (before `Handle` returns)
  - never classified, merged, budgeted or queued
  - stored with the status `sent`

  The existing invariant suite passes unchanged, and the `critical-invariant-guard` subagent reports "holds".

### 8. Acceptance criteria
- [ ] 10 concurrent deliveries of one critical event make exactly one provider call, on memory and on PostgreSQL.
- [ ] A failed send answers 500, and the retry sends and is stored as `sent`.
- [ ] A reservation left by a crash is taken over after the lease, and the alert is sent.
- [ ] A request during an in-flight send answers 503 with `Retry-After`, sends nothing and stores nothing.
- [ ] Every invariant test and every contract file passes unchanged, and `critical-invariant-guard` says "holds".
- [ ] CI's `java-service` job (Java build and contract suite) is green against the 45a-migrated database.
- [ ] Docs are updated in the same commit (architecture sections 17 and 20.3, `implementation-sync.md`, READMEs, `CHANGELOG.md`).

---

## Phase 45b: reserve, then deliver, for critical events (Java)

### 1. Goals
- Java has Go's F2 behaviour exactly, on its own and against a database shared with Go.

### 2. Architecture decisions
- **Ports:** `Ports.EventRepository` gains `lookup`, `reserve`, `complete` and `release`.
  - `PostgresEventRepository` uses the same SQL semantics as Go.
  - `InMemoryEventRepository` is synchronized.
- **Pipeline:** `Pipeline.handleTraced` follows Go's flow. A new `DeliveryInProgressException` is mapped to:
  - 503 with `Retry-After: 5` in `HttpApi` (webhook) and `AgentApi`
  - the same tool error text in `McpApi`
- **Lease:** the same 2-minute constant. Java sends channels one after another with no overall deadline; its worst case (10 seconds per webhook URL) stays well inside it.
- **Start-up check:** Java's existing schema wait extends to `events.reserved_until`, so a Java deploy against a pre-45a schema refuses to start. Upgrade order stays Go first.
- **Parity proof:** a contract file can't express two requests at once, so parity is proven by mirrored tests plus one shared-database test with rows written as Go writes them.

### 3. Database changes
None; the column comes from 45a. Java never migrates.

### 4. APIs
Java's `POST /webhooks/github`, `POST /api/events` and `POST /api/mcp` gain Go's 503 in-progress answer (table in 45a). Every other status is unchanged.

### 5. Folder changes
- **Java:**
  - `application/Pipeline.java`, `application/Ports.java`
  - `infrastructure/PostgresEventRepository.java`, `infrastructure/InMemoryEventRepository.java`, `infrastructure/Database.java` (the schema check)
  - `interfaces/HttpApi.java`, `interfaces/AgentApi.java`, `interfaces/McpApi.java`
  - tests
- **Docs:** `java-service.md`, `implementation-sync.md` (F2 closed), the milestone record, `CHANGELOG.md`.

### 6. Risks
- **Java's sequential sends outlast the lease.** Mitigation: the lease is far above the worst case. If it ever expired, the result would be a second send, never a lost alert.
- **Java's and Go's SQL drift.** Mitigation: the shared-database test.

### 7. Tests
- **Unit:** `SacredInvariantTest` gains the concurrency, failure-and-retry, stale-takeover and in-flight cases from 45a.
- **Store:** an in-memory reservation contract.
- **PostgreSQL (with `TEST_DATABASE_URL`):**
  - A reservation race with one winner.
  - Rows inserted with plain SQL exactly as Go writes them:
    - `sending` with a future lease: Java answers in progress and sends nothing.
    - `sending` with a past lease: Java takes over and sends.
    - `sent`: Java answers `duplicate`.
- **Contract:** every file passes unchanged.
- **Critical path:** the Java twin of `TestCriticalReservationKeepsTheInvariant`.

### 8. Acceptance criteria
- [ ] Java sends a concurrent critical event once, retries after a failure, takes over a stale reservation, and answers 503 while one is in flight.
- [ ] On a shared database, a reservation made by Go is honoured by Java (tested).
- [ ] Java refuses to start on a pre-45a schema.
- [ ] `mvn verify` is green offline and with PostgreSQL and Redis, and coverage holds.
- [ ] F2 is marked closed, with the tests named.

---

## Phase 45c: trusted proxy (F11), Go and Java

### 1. Goals
- Behind a configured proxy, the per-address sign-in and sign-up limits and the audit trail see the real client address.
- An `X-Forwarded-For` sent by anyone other than that proxy is ignored.

### 2. Architecture decisions
- **Setting `TRUSTED_PROXY`:** a comma-separated list of IP addresses or CIDR ranges, IPv4 or IPv6. Empty by default, which keeps today's behaviour. An invalid entry stops start-up, naming its position.
- **One rule, written once in each service** (Go `clientAddress` in `pkg/server`, Java `interfaces/ClientAddress`):
  - If the peer is not trusted, the address is the peer.
  - If the peer is trusted, read every `X-Forwarded-For` line, joined in order, and walk the entries from right to left:
    - Skip trusted entries.
    - Return the first untrusted one.
    - An entry that isn't an IP address (after removing an optional port and IPv6 brackets) stops the walk, and the peer is used.
    - No header means the peer.
    - If every entry is trusted, return the leftmost.
- **Where it is used:**
  - the sign-in per-address limit
  - the sign-up per-address limit
  - the audit trail's `ip`
  - the rejected-webhook log line

  F1's limits are per credential, not per address, so they don't use it.
- **`X-Forwarded-Proto` is unchanged.** It only ever makes the cookie stricter (question F11-2).
- **Proof without a contract file.** The two contract runners see different peers (Go's `httptest` uses 192.0.2.1; Java uses a real socket on 127.0.0.1), and Java has no `/api/audit`. So a shared fixture, `docs/contract/fixtures/client-address.json` (peer, header lines, trusted list, expected address), is read by Go and Java unit tests. The runners don't read subfolders.

### 3. Database changes
None. Java: the same code in Java, in this phase.

### 4. APIs
No new endpoints. `POST /api/auth/login` and `POST /api/auth/signup` keep every status they have today (including their 429 with `Retry-After`). Only the address their limits count changes, and only when `TRUSTED_PROXY` is set.

### 5. Folder changes
- **Go:** `pkg/config` (`TRUSTED_PROXY`), `pkg/server/client_address.go` with tests, and `auth_handlers.go` and `webhook_auth.go` using it.
- **Java:** `infrastructure/Config.java`, `interfaces/ClientAddress.java`, `interfaces/AuthApi.java`, `interfaces/HttpApi.java`, tests.
- **Shared:** `docs/contract/fixtures/client-address.json`, and a note in `docs/contract/README.md`.
- **Docs:** `deployment.md` (the setting and Render's proxy range), `runbook.md`, `java-service.md`, `implementation-sync.md` (F11 closed), `CHANGELOG.md`.

### 6. Risks
- **A wrong range on Render trusts too much or too little.** Mitigation: the documentation tells the operator to log the peer address once and set the narrowest range. Too narrow only restores today's behaviour.
- **The header is spoofed from outside.** Mitigation: it's ignored unless the peer is trusted (fixture cases).
- **IPv6 or ports in the header.** Mitigation: fixture cases.

### 7. Tests
- **Unit:** both services run every fixture case, and both test that a bad `TRUSTED_PROXY` refuses to start.
- **Server, both services:**
  - With no trusted proxy, a spoofed `X-Forwarded-For` doesn't change the lock-out key: failures from "two clients" still lock the one peer.
  - With the peer trusted, two clients behind it lock independently.
- **Integration:** none needed.
- **Contract:** every file unchanged.
- **Critical path:** none touched. The invariant suites run unchanged, and the code isn't reachable from the pipeline.

### 8. Acceptance criteria
- [ ] The same fixture passes in Go and Java.
- [ ] A spoofed header from an untrusted peer has no effect.
- [ ] Two people behind one trusted proxy have separate per-address limits.
- [ ] With `TRUSTED_PROXY` unset, behaviour is identical to today.
- [ ] Docs and `CHANGELOG.md` are updated.

---

## Phase 45d: inbound rate limits (F1), Go and the contract file

### 1. Goals
- Per-credential limits on `/webhooks/github`, `/api/events`, `/notify`, `/api/mcp` and `/api/traces` (and `/v1/notify`, question F1-2), answering 429 with `Retry-After` when exceeded.
- A flood is limited, and a critical event from a credential within its limit is unaffected.
- A new contract file, run against Go. Java's contract runner skips it until 45e.

### 2. Architecture decisions
- **New package `pkg/ratelimit`:**
  - A `Limiter` interface, `Allow(ctx, key) (Result{Allowed, RetryAfter}, error)`.
  - A `MemoryLimiter` of token buckets with an injected clock. The number of buckets is bounded at 10,000, dropping full, idle ones first, like `auth.Limiter`.
  - It is in process: with several replicas, each keeps its own count, as sign-in does today (question F1-4).
- **Setting `RATE_LIMIT_PER_MINUTE`:** proposed default 600, with `0` turning it off. A bucket holds a full minute's worth and refills continuously. The same name and default in both services (question F1-1).
- **Buckets per endpoint group and per credential.** The key is `<group>|<principal>`.
  - Groups: `webhook`, `events` (all methods of `/api/events`), `notify`, `mcp`, `traces` (`/api/traces` and `/api/traces/{id}`), and `v1-notify` if approved.
  - Principals:
    - `service`: the API key holder (one key per deployment today; a key id once per-tenant keys arrive in milestone 50)
    - `user:<id>`: a signed-in person
    - `github`: a signed webhook
    - `anonymous`: only with `ALLOW_UNAUTHENTICATED_API`
- **Order.** The limiter runs after authentication (so a wrong key is a 401 and uses no tokens) and before the body is decoded. For the webhook, it runs after the signature check.
- **The 429 answer:** body `{"error":"rate limit exceeded"}` and `Retry-After` set to the seconds until the next token, rounded up. The same in both services.
- **Logging and metrics.** One info log per bucket per minute (`route`, `principal_kind`; never the key or an email). A Go metric, `http_rate_limited_total{route}`. Java gets metrics in milestone 42.
- **How critical events bypass it**, and what the owner should confirm:
  - The limiter runs before any event exists. It reads only the credential, never the body, so it can't treat a critical event differently.
  - A 429 means the event was never received: nothing stored, deduplicated, budgeted or held. The sender keeps it and retries after `Retry-After`. Nothing that was accepted is ever delayed or dropped by the limiter.
  - Buckets are per endpoint group, so a runaway agent on `/api/events` or a script on `/notify` can't use up the GitHub webhook's bucket: a security advisory still goes through inline.
  - As the roadmap's acceptance criterion accepts, a critical event sent by a credential that is itself over its limit gets 429 like any other request (question F1-5).
- **Contract runner extensions (Go in this phase, Java in 45e):**
  - A file-level `env`, applied over the shared contract environment.
  - `expect.headers`: a header name mapped to an exact value, or `"*"` for "present".
  - Java's runner skips this one file until 45e, as 38b did. Files with `env` are skipped under `CONTRACT_BASE_URL`, because a running service can't take new settings.

### 3. Database changes
None. Java: nothing in this phase.

### 4. APIs
No new endpoints. Each limited endpoint gains **429**, with `Retry-After` and `{"error":"rate limit exceeded"}`. Every other status is unchanged.

| Method and path | Statuses |
|---|---|
| `POST /webhooks/github` | 202; 200 `duplicate`; 400; 401; 405; 413; **429**; 500; 503 |
| `GET` and `POST /api/events` | as today, plus **429** |
| `POST /notify` | 202; 400; 401; 405; 413; **429**; 500 |
| `POST /api/mcp` | as today, plus **429** (an HTTP 429 before any JSON-RPC parsing) |
| `GET /api/traces`, `GET /api/traces/{id}` | 200; 400; 401; 404; **429** |
| `POST /v1/notify` (if approved) | as built, plus **429** from the limiter |

Never limited: `/health`, `/healthz`, `/metrics`, and the sign-in and sign-up routes, which keep their own limits.

### 5. Folder changes
- **Go:**
  - The new `pkg/ratelimit` (`ratelimit.go`, `memory.go`, tests, README).
  - `pkg/config` (the setting).
  - `pkg/server`: a `rateLimited(group, h)` middleware applied in `handlers.go` for the in-scope routes, the metric, and tests.
  - `pkg/server/contract_test.go` (`env`, `expect.headers`).
- **Contract:** `docs/contract/NN-rate-limits.json`, using the next free number (19 to 22 are reserved for 40a-5), and `docs/contract/README.md` documenting the two new fields.
- **Java:** a skip entry in `ContractTest` for that file only.
- **Docs:** `deployment.md` (the setting), `runbook.md` ("callers get 429"), `architecture.md` section 20.1, `implementation-sync.md` (F1 Go done), `CHANGELOG.md`.

### 6. Risks
- **Legitimate bursts get limited.** Mitigation: a generous default, the setting, per-group buckets, and `Retry-After`. Existing tests that send more than the default set the limit to 0.
- **Limits are per replica.** The effective limit is the limit times the number of replicas. Mitigation: documented, with a Redis-shared limiter left to milestone 48 (queue and scale) unless the owner wants it now.
- **A shared API key means one bucket for every caller.** Mitigation: documented. Per-tenant keys (milestone 50) give each its own bucket.
- **The log is flooded during a flood.** Mitigation: one line per bucket per minute.

### 7. Tests
- **Unit (`pkg/ratelimit`):**
  - Refill with an injected clock.
  - The burst size, the `RetryAfter` rounding, and the bucket cap with eviction.
- **Server:**
  - The order: 401 before 429.
  - The limiter never reads the body: a body-reader spy.
  - A limited request creates no event, no dedup entry and no budget charge.
  - `/health` is never limited.
  - Each group has its own bucket.
- **Contract (`NN-rate-limits.json`, `env: {"RATE_LIMIT_PER_MINUTE": "2"}`):**
  - `/health` three times answers 200.
  - Two valid `/api/events` answer 202, and the third answers 429 with `Retry-After` present and the exact body.
  - A wrong key answers 401.
  - `/notify`, `/api/traces` and `/api/mcp` (`ping`) each answer twice, then 429.
- **Critical path (contract step and Go test):** after `/api/events` is exhausted, a signed `security_advisory` webhook answers 202, `critical`, status `sent`. A Go test does the same with a delivery spy, proving the send happened inline during the request.

### 8. Acceptance criteria
- [ ] Every endpoint in the table answers 429 with `Retry-After` past its limit.
- [ ] `/health` is never limited, and a wrong key is a 401.
- [ ] A flood on one group doesn't stop a critical webhook, which is still delivered inline (contract step and test).
- [ ] The contract file passes in Go, and every other file is unchanged.
- [ ] `critical-invariant-guard` says "holds", and docs and `CHANGELOG.md` are updated.

---

## Phase 45e: inbound rate limits (F1), Java

### 1. Goals
- Java has Go's limits and answers exactly. The contract file from 45d passes in Java, and its skip is removed.

### 2. Architecture decisions
- **`application/RateLimiter.java`:** token buckets with an injected `Clock` and the same cap and eviction rule as Go.
- **`Config`:** `RATE_LIMIT_PER_MINUTE`, with Go's default.
- **Placement:** checks in the in-scope handlers, right after their own authentication call and before the body is read: `HttpApi.webhook` after the signature check, `AgentApi.events`, `AgentApi.traces`, `NotifyApi`, `McpApi`.
- **Contract runner:** Java's `ContractTest` gains `env` (merged into `Config.load`) and `expect.headers`, and the skip is removed.

### 3. Database changes
None.

### 4. APIs
The same as 45d, for Java's routes. Java has no `/v1/`.

### 5. Folder changes
- **Java:** `application/RateLimiter.java`, `infrastructure/Config.java`, `interfaces/HttpApi.java`, `interfaces/AgentApi.java`, `interfaces/NotifyApi.java`, `interfaces/McpApi.java`, `Main.java`, `ContractTest.java`, tests.
- **Docs:** `java-service.md`, `implementation-sync.md` (F1 closed), `CHANGELOG.md`.

### 6. Risks
- **A handler is missed.** Mitigation: the contract file covers every group.
- **Lock contention on 16 threads.** Mitigation: one lock per bucket map, guarding work that is quick and does no I/O.

### 7. Tests
- **Unit:** `RateLimiterTest`.
- **API:** order and bucket tests mirroring Go's.
- **Contract:** the 45d file passes in Java.
- **Critical path:** a `SacredInvariantTest` case where a flooded `/api/events` doesn't stop a critical webhook, which is delivered inline.

### 8. Acceptance criteria
- [ ] The rate-limit contract file passes in both services, with no skip left.
- [ ] `mvn verify` is green, and coverage holds.
- [ ] F1 is marked closed, and docs are updated.

---

## Phase 45f: Java connects to the address it checked (F6)

### 1. Goals
- Java's Slack and Teams webhook posts connect to exactly the address that passed the private-address check. A host whose DNS answer changes between the check and the connection is refused, as in Go.

### 2. Architecture decisions
- **Why the JDK `HttpClient` can't do it.** It has no dial hook. Java 17 has no resolver plug-in (Java 18 added one), and connecting to an IP literal breaks TLS host-name checks.
- **Proposed: a small hand-written poster, `infrastructure/PinnedWebhookPoster`:**
  1. Resolve once through an injected `Resolver`.
  2. Refuse if any address is loopback, private, link-local, any-local or multicast (today's rule).
  3. Open a `Socket` to the first checked address, with the connect timeout.
  4. For https, wrap the socket with `SSLSocketFactory.createSocket(socket, host, port, true)`, setting the SNI host name and the `HTTPS` endpoint identification, so the certificate is checked against the host name.
  5. Write one HTTP/1.1 `POST` with `Host`, `Content-Type`, `Content-Length` and `Connection: close`.
  6. Read only the status line, with a read timeout.
  7. Only a 2xx counts as success: a redirect is a failure and is never followed, as today.
- **Plain JDK.** No new dependency, about 150 lines.
- **Only `Providers.webhook` uses it.** Java has no Novu and no callbacks. The OTLP exporter's URL is set by the operator and stays on `HttpClient`.
- **Errors stay redacted.** No URL path appears in an error (`Delivery.redact`), as today.

### 3. Database changes
None.

### 4. APIs
None. `POST /notify` keeps 202, 400 (host not in the allow-list), 401, 413 and 500.

### 5. Folder changes
- **Java:** `infrastructure/PinnedWebhookPoster.java`, `infrastructure/Providers.java`, tests, and a test-only keystore under `src/test/resources` with a self-signed certificate for `hooks.test` (clearly marked as test data).
- **Docs:** `java-service.md` (remove the F6 known behaviour), `architecture.md` section 20.1, `implementation-sync.md` (F6 closed, and the decision row "Java SSRF check resolves and refuses private addresses just before connecting" updated), `CHANGELOG.md`.

### 6. Risks
- **A hand-written HTTP client gets HTTP wrong.** Mitigation: the scope is one request shape and the status line only. Tests run against a local HTTP server and a local TLS server.
- **TLS host-name checking is wrong.** Mitigation: a test where a certificate for another name is refused.
- **Proxies.** Webhooks never used a proxy (Go sets `Proxy: nil`), so nothing changes.

### 7. Tests
- **Unit:**
  - The resolver answers 127.0.0.1: refused, and no connection is attempted (a connector spy).
  - **DNS changes between check and connect:** the resolver answers 203.0.113.10, then 127.0.0.1 on any later call. The connection goes to 203.0.113.10, and the resolver was called exactly once.
  - Against a local server (blocking off, the resolver mapping `hooks.test` to 127.0.0.1): the body and `Host` are right, 2xx succeeds, 500 fails, 302 fails, and a hang fails within the timeout.
  - TLS: the right name succeeds, a wrong name is refused.
- **Contract:** every file unchanged.
- **Critical path:** `SacredInvariantTest` still passes. A critical event with a Slack target is delivered inline through the pinned poster, and a blocked address fails the critical send loudly (500, the sender retries), as today.

### 8. Acceptance criteria
- [ ] The "DNS changes" test passes.
- [ ] No webhook connection goes to an address that wasn't checked.
- [ ] Every existing provider and invariant test passes.
- [ ] F6 is closed in `implementation-sync.md`, and docs are updated.

---

## Phase 45g: secret management (L1)

### 1. Goals
- Local defaults are clearly local and can be overridden.
- Deployments can read secrets from mounted files.
- No secret sits in a committed ConfigMap or Deployment.
- `env.txt` is ignored for everyone.
- The deployment guide names where every secret lives and how to rotate it.

### 2. Architecture decisions
- **`.gitignore` gains `env.txt`.** Today only the owner's local `.git/info/exclude` ignores it, so a fresh clone wouldn't.
- **Compose:**
  - Every secret becomes `${API_KEY:-local-dev-key}`-style, under a comment block marking it local only.
  - A committed `deploy/env.example` lists the names with placeholders. It is not named `.env*`, which is git-ignored and must never be committed.
- **Secrets from files, in both services.** Any secret setting may be given as `<NAME>_FILE`, a path to a file holding the value (the Docker and Kubernetes secret-mount convention).
  - Covered settings: `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL`, `REDIS_URL`, `SMTP_PASSWORD`, `NOVU_API_KEY`, `ANTHROPIC_API_KEY`, `AUTH_BOOTSTRAP_PASSWORD`, `AUTH_SECRET`, `OIDC_CLIENT_SECRET`, `OTEL_EXPORTER_OTLP_HEADERS`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, `SMS_HTTP_HEADERS`, `SLACK_WEBHOOK_URL`, `TEAMS_WEBHOOK_URL`, and milestone 40's `ACTIONS_SIGNING_SECRET` and `SLACK_BOT_TOKEN` where they exist. Java covers the ones it reads.
  - One trailing newline is trimmed.
  - Setting both forms, or naming an unreadable file, stops start-up, naming the setting but never the value.
- **Placeholder values (question L1-1).** The service refuses to start on `change-me` (the Kubernetes example placeholder), and warns at start on the published local defaults (`local-dev-key`, `local-dev-webhook-secret`, `contract-key`) and on an `API_KEY` shorter than 32 characters.
- **Kubernetes:** the Java ConfigMap's and Deployment's `SMTP_PASSWORD` move to the Secret. `secret.example.yaml` shows the `_FILE` mount alternative. The layout itself is reconciled in milestone 46d.
- **No new infrastructure.** Each platform's own secret store (Render environment, Kubernetes Secret, Docker secrets) is enough. Vault or AWS Secrets Manager would be a later decision.

### 3. Database changes
None. Java: `_FILE` support in `Config.load` (this phase).

### 4. APIs
None. Start-up behaviour changes: a start can fail on `change-me`, on both forms of one setting, or on an unreadable `_FILE`.

### 5. Folder changes
- **Root and deploy:** `.gitignore`, `docker-compose.yml`, `deploy/docker-compose.local.yml`, `go-server/notification-service/docker-compose.yml`, the new `deploy/env.example`.
- **Go:** `pkg/config` (`_FILE`, placeholder checks) and tests.
- **Java:** `infrastructure/Config.java` and tests.
- **Kubernetes:** `java-server/notification-service/k8s/*`, `k8s/secret.example.yaml`.
- **Docs:** `deployment.md` ("Secrets and variables" as a full table: name, used by Go or Java, where it lives locally, on Render, in GitHub and in Kubernetes, and how to rotate it), `runbook.md`, `CONTRIBUTING.md`, `implementation-sync.md` (L1 closed), `CHANGELOG.md`, agents.md section 4 (the `env.txt` landmine now backed by `.gitignore`).

### 6. Risks
- **A deployment that uses a local default fails to start.** Mitigation: only `change-me` is refused; local defaults only warn (question L1-1). Upgrade notes go in the release note.
- **Compose behaviour changes for developers.** Mitigation: the defaults are unchanged; they can now be overridden.
- **A secret leaks through an error.** Mitigation: tests assert that start-up errors name the setting, never the value.

### 7. Tests
- **Unit, both services:**
  - `_FILE` read with the newline trimmed.
  - Both forms set stops start-up.
  - An unreadable file stops start-up.
  - `change-me` is refused.
  - A local default warns.
  - No value appears in any error or log (a log capture).
- **Integration and contract:** unchanged. The contract environment uses `contract-key`, which only warns.
- **Critical path:** none touched. Invariant suites run unchanged.

### 8. Acceptance criteria
- [ ] `git check-ignore env.txt` matches through `.gitignore`.
- [ ] No secret value is committed in any ConfigMap or Deployment.
- [ ] Both services accept `_FILE` for every listed setting.
- [ ] The deployment guide's table lists every secret with where it lives and how to rotate it.
- [ ] CI is green.

---

## Phase 45h: console and API on one site (F12)

### 1. Goals
- Sign-in works with `AUTH_COOKIE_SAMESITE=lax` in every browser, including Safari, because the console and the API are on one site (for example `console.<domain>` and `api.<domain>`).
- The live deployment is moved and verified in browsers.

### 2. Architecture decisions
- **Same site, not same origin.**
  - A cookie with `SameSite=Lax` set by `api.<domain>` is sent on fetches from `console.<domain>`, because the two are the same site.
  - Browsers that block third-party cookies treat it as first-party.
  - CORS with credentials for an exact origin already works (`originExact`). No service code is needed for sessions.
- **Pages workflow:** `VITE_BASE` comes from a new repository variable `CONSOLE_BASE_PATH`, defaulting to today's `/<repository>/`, because a custom domain serves from `/`.
- **A start-up warning in both services** when `AUTH_COOKIE_SAMESITE=none`, pointing to the one-site guide.
- **Owner actions, outside the repository:**
  - The domain and its DNS.
  - The GitHub Pages custom domain with HTTPS enforced.
  - The Render custom domain.
  - The Render variables: `CORS_ALLOWED_ORIGINS=https://console.<domain>`, `AUTH_COOKIE_SAMESITE=lax`, `CONSOLE_URL` and `PUBLIC_URL`.
  - The GitHub variable `BACKEND_URL=https://api.<domain>`.
- **An alternative for self-hosters (question F12-2):** the Go service serves the built console under `/console/`, which gives one origin with no domain needed. It is not proposed as part of this phase.

### 3. Database changes
None. Java: the same start-up warning (Java has no CORS, so the console still uses Go).

### 4. APIs
None.

### 5. Folder changes
- **`.github/workflows/pages.yml`:** the `VITE_BASE` variable.
- **Go and Java config:** the warning, with tests.
- **Docs:** `deployment.md` (a "one site" section, the worked Render example, the secrets table rows for `AUTH_COOKIE_SAMESITE` and `CORS_ALLOWED_ORIGINS`, and the deployment log), `runbook.md` ("people can't stay signed in"), `frontend.md`, `implementation-sync.md` (F12 closed when verified), `CHANGELOG.md`.

### 6. Risks
- **The domain isn't available yet.** Mitigation: the phase can merge the docs and workflow change, with F12 marked "ready, not deployed" until the owner moves DNS.
- **Old bookmarks point at `github.io`.** Mitigation: Pages redirects to the custom domain once it is set.
- **The console build breaks under a new base path.** Mitigation: the hash router is unaffected, and a local build is checked with `VITE_BASE=/`.

### 7. Tests
- **Unit:** the warning in both services.
- **Build:** the console builds with `VITE_BASE=/` and with the default.
- **Manual, recorded in the milestone record:** sign in, reload, use the console and sign out in Chrome, Firefox and Safari with `AUTH_COOKIE_SAMESITE=lax`.
- **Critical path:** none touched.

### 8. Acceptance criteria
- [ ] With the console and API on one site and `AUTH_COOKIE_SAMESITE=lax`, sign-in persists in Chrome, Firefox and Safari (recorded).
- [ ] `AUTH_COOKIE_SAMESITE=none` is removed from Render.
- [ ] The deployment guide's steps reproduce it.

---

## Not in this milestone
- Per-tenant API keys and per-tenant buckets (milestone 50).
- A Redis-shared rate limiter (milestone 48, unless the owner wants it now).
- Moving critical delivery out of the request (F3, open question 2 in `implementation-sync.md`).
- Per-channel reservations for partial failures.
- Vault or a cloud secret manager.

## Open questions for the owner
**F2 (45a, 45b)**
1. While a send is in flight: 503 with `Retry-After` (proposed), or 409?
2. Lease: 2 minutes as a constant (proposed), or a setting?
3. Status name: `sending` (proposed)? The roadmap says "pending", which reads like the attention worker's `attention_state = 'pending'`.
4. A failed critical send: delete the reservation (proposed; today nothing is stored), or keep a `failed` row as a record? The direct-delivery log already records the failure.
5. Schedule: run 45a and 45b right after slice 40a (ahead of milestones 41 to 44), or in roadmap order?
6. Between 45a and 45b, should the guide say "don't run both services on one database"? Proposed yes.

**F11 (45c)**
1. Setting format: a list of IPs or CIDR ranges (proposed), or a hop count?
2. `X-Forwarded-Proto`: leave as is (proposed; it only makes the cookie stricter), or honour it only from a trusted proxy?
3. Render's proxy range: confirm it from one logged peer address in production.

**F1 (45d, 45e)**
1. Default: on, at 600 per minute per credential per endpoint group (proposed), or off by default?
2. Include `/v1/notify` as its own group (proposed yes)? What about other `/v1/` writes?
3. Per-tenant buckets for `/v1/notify` now, or when per-tenant keys arrive (milestone 50, proposed)?
4. In-process buckets (proposed), or shared through Redis when `REDIS_URL` is set?
5. Exempt the GitHub webhook from limits? Proposed no: its own bucket is enough.
6. The contract format extension (file-level `env`, `expect.headers`): acceptable?

**F6 (45f)**
1. A hand-written pinned HTTP/1.1 poster (proposed), or upgrade Java to 21 and use the resolver plug-in, or add an HTTP library?
2. A committed self-signed test keystore for `hooks.test`: acceptable?

**L1 (45g)**
1. Placeholders: refuse `change-me` and warn on local defaults (proposed), or refuse local defaults unless `ALLOW_LOCAL_DEFAULTS=true`?
2. `<NAME>_FILE` for every secret setting in both services (proposed)?
3. Add a secret scanner (for example gitleaks) to CI?
4. Owner action: rotate the Neon password and Slack webhook flagged on 2026-11-07, if not done.

**F12 (45h)**
1. Which domain, and which names (`console.` and `api.` proposed)?
2. Should the Go service also serve the console under `/console/` for self-hosters, now or later?
3. Once moved, keep `github.io` only as a redirect?

---

## Owner decisions (2026-12-05)
All recommendations in the open questions above were accepted, with these explicit choices.

- **Order (A):** 45a and 45b (F2) are built right after slice 40a is complete, ahead of milestones 41 to 44. The rest of milestone 45 follows the roadmap order.
- **F2:** in-flight answer is `503` with `Retry-After: 5`; fixed 2-minute lease; status `sending`; a failed critical send releases the reservation; the deployment guide says not to run both services on one database between 45a and 45b.
- **F11:** the setting is a comma-separated list of IP addresses or CIDR ranges; `X-Forwarded-Proto` stays as it is. **Owner action:** log one peer address in production and supply the exact Render proxy range at rollout.
- **F1:** on by default at 600 requests per minute per credential per group (`0` disables). Groups: `v1-notify` for `/v1/notify`, and `v1-writes` for the other mutating `/v1/` routes (`/v1/rules`, `/v1/tenants/*`, `/v1/feedback`, `/v1/learning/*`). Per-tenant buckets wait for milestone 50. In-process buckets now (a Redis limiter is in milestone 48). The GitHub webhook is not exempt. The contract format gains a per-file `env` and `expect.headers`, reusing the helpers from 41a and 41d if those land first (new contract files take the next free number after 32).
- **F6:** a hand-written `PinnedWebhookPoster` and a committed self-signed test keystore for `hooks.test` under `src/test/resources`.
- **L1:** refuse `change-me`, warn on the local defaults (`local-dev-key`, `local-dev-webhook-secret`, `contract-key`); `<NAME>_FILE` for every secret setting in both services (empty or whitespace-only files refused); add `gitleaks` in 45g (allowlisting the test keystore and the contract dummy keys), with Trivy and ZAP following in milestone 49. **Owner actions:** rotate the Neon password and the Slack webhook flagged on 2026-11-07. `env.txt` is now in `.gitignore` (PR #35).
- **F12:** documented pattern `console.<domain>` and `api.<domain>`; **owner action:** supply the domain at cutover. The Go service does not serve the console under `/console/` in this milestone. `github.io` stays as a redirect once moved.
