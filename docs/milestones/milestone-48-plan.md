# Milestone 48 plan: Queue and scale

Status: **approved by the owner 2026-12-05.** One PR per phase against `master` (branch `feature/m48<x>-<slug>`), stopping after each. This is roadmap milestone 47 in the old numbering ([tenant API plan](tenant-api-plan.md), decision 1).

Roadmap scope: NATS only if polling stops being enough; share the circuit breaker across replicas. Acceptance: several replicas of Go and Java on one database and one broker behave as one service, and the invariant tests still pass.

Convention: every endpoint can also answer 500 and 405; protected routes answer 401 without auth.

## Where this starts (checked in the code)
- **Queues live in PostgreSQL and are polled.**
  - The dispatcher (both services) runs every 2 s, claims 20 jobs with `FOR UPDATE SKIP LOCKED` under a 2-minute lease, and sends them one at a time with a 30 s timeout.
  - The Go attention worker runs every 2 s, claims 25 events under a 1-minute lease, and may spend up to 5 s on a model call per event.
  - Delayed events are released by a plain list, without a claim.
- **Redis is optional.** Both services share dedup keys and the attention budget through one Lua sliding window (`budget.Store.Slide`, which already takes the limit per call).
- **Workarounds for two services on one database:** `DISPATCHER_ENABLED=false` on one service, and one digest schedule and one learning schedule per database.
- **NATS is not used** (finding F4). The tuning snapshot already reloads every 30 s from the database, so learned adjustments are consistent across replicas. That is the pattern 48c copies.

### Per-process state with several replicas
| State | Where | Today with N replicas |
|---|---|---|
| Rules | Go `pkg/rules` into `policy.Engine.SetRules`; Java `RulesService` | An edit applies on the replica that made it; the others pick it up at restart |
| Overrides cache | Go `pkg/overrides` ("the cache is per process"); Java | Same |
| Workspace preferences | Go `preferences.Service` | Same (Java has none) |
| Model circuit breaker and call cap | Go `attention/llm.Model` | Each replica discovers a dead model on its own, and the spend cap becomes N × `ATTENTION_MAX_CALLS_PER_MIN` |
| Sign-in lock-out | Go `auth.Limiter`; Java `Accounts.Limiter` | N × 5 tries per account |
| Channel test gap | Go `pkg/channels` | Per replica |
| Tenant rule limit (1000) | Go `rules.TenantService` mutex | Can be exceeded by up to N−1 rules |
| Live updates | Go `pkg/stream` | A console hears only the replica it is connected to |
| Workspace digest | Go `Generator` mutex and `Scheduler`; Java `Digests` | N digests per interval, with overlapping windows |
| Learning schedule | both | N runs per interval, one at a time |
| Retention | both | Repeated deletes (harmless) |

### New finding (proposed F16, medium): leases shorter than the work they cover
- **Dispatcher, both services:** 20 jobs × a 30 s timeout is up to 10 minutes of work under a 2-minute lease. With a slow provider, another replica, or the other service, reclaims the unsent jobs and sends them, and then the first sends them too: **duplicate standard and background messages.** Critical events are never queued, so they are not affected.
- **Go attention worker:** 25 events × 5 s is 125 s under a 60 s lease, so an event can be decided twice and take the budget twice.
- Fixed in 48b. **[D6]** The fix could be pulled forward as a standalone `fix/` PR.

## Guardrails (every phase)
1. **The sacred invariant.** Critical events are never queued or polled for, never pass through shared limits or a broker, and are delivered inline. Every phase that touches the dispatcher, the worker, the pipeline or a shared limit adds a test proving a critical event is delivered inline and on time while the new part is slow, failing or saturated.
2. **Fail safe, never silent.** If Redis or the lease table fails, behaviour falls back to today's per-process version, or one scheduled run is skipped. An event is never dropped or held because of it.
3. **No new infrastructure** unless phase 48h's numbers call for it and the owner approves a separate plan.
4. Where both services have the part, both change together, and Java's changes are listed per phase.

## Phases
| Phase | Scope | Services | Depends on | Owner |
|---|---|---|---|---|
| 48a | Measure: queue metrics, a load generator, a baseline, the NATS gate | Go tools; both measured | 42 (metrics) | D1 |
| 48b | Lease safety and bounded send concurrency (F16) | both | 48a | D6 |
| 48c | Configuration refresh across replicas | both | | D2 |
| 48d | One schedule per cluster (digest, learning, retention) | both | | |
| 48e | Shared limits through Redis | Go; Java lock-out | 45 (F1) | D3 |
| 48f | Live updates across replicas | Go | | |
| 48g | Multi-replica acceptance suite | both | 48b to 48f | D4 |
| 48h | The NATS decision, with numbers | record only | 48g | D5, **[owner-only]** |

---

## Phase 48a: measure

### 1. Goals
- Know throughput and queue wait before changing anything, with a one-command benchmark that later phases rerun.
- Write down the NATS gate for the owner to confirm.

### 2. Architecture decisions
- **Measure from the database as well as from metrics,** so Java is measured without Java metrics:
  - queue wait, from due to claimed (`lease_until − lease − next_attempt_at` on the first attempt);
  - due to sent (`updated_at` of sent jobs);
  - claim statement time and its share of database time (`pg_stat_statements`).
- **Go metrics,** with names reconciled with milestone 42's if it added any, and labels from closed sets only: `delivery_queue_wait_seconds` and `delivery_send_seconds` (by channel), `delivery_claim_seconds`, `delivery_jobs_claimed_total` and `attention_work_wait_seconds`.
- **`cmd/loadgen`,** standard library only:
  - An open-model fixed arrival rate, so slow answers can't hide latency.
  - A mix of signed webhooks and `/api/events` with chosen critical, standard and background shares, sent round-robin to several targets.
  - Latency percentiles, then the database read, written as a JSON report.
  - Targets other than localhost or private addresses are refused unless `-allow-remote` is given **[owner-only to use against deployed systems]**.
- **`loadgen sink`:** a minimal SMTP server with a configurable delay, so delivery has a realistic provider without real accounts or the webhook SSRF guard. SMS uses the existing `mock` gateway.
- **`deploy/bench/docker-compose.bench.yml`:** PostgreSQL 16 with `pg_stat_statements`, Redis 7, `go-1` to `go-3`, `java-1`, the sink and the load generator. No host ports except PostgreSQL, for reading results.
- **The gate** (judged in 48h). All measures come from a 15-minute steady run at the target load, with the sink delay at 100 ms.

  | Gate | Measure | NATS may be worth it when |
  |---|---|---|
  | G1 | Standard jobs' queue wait, due to claimed | p95 above 5 s or p99 above 15 s while send workers are not all busy |
  | G2 | Claim statement time | p99 above 50 ms |
  | G3 | Share of database time spent claiming and polling | above 25 % |
  | G4 | Idle polling cost, all replicas, no load | above 5 % CPU of the smallest supported database |
  | G5 | Dead rows in `delivery_jobs` or `events` | dead/live above 0.2 while autovacuum is continuously busy |
  | G6 | Scaling | a fourth replica adds less than half of one replica's sends per second, with the database not saturated |
  | G7 | Product need | events must reach a consumer other than this service (fan-out), or delivery must cross regions |

  Not reasons for NATS: critical latency (critical events are inline and never queued), or polling delays on standard events below G1.

  Cheaper fixes come first, in this order: more send workers (48b), batch size and interval, `delivery_jobs` index and autovacuum settings, and a `LISTEN/NOTIFY` wake-up to cut idle polling (no new infrastructure).
- **Critical path:** the load includes critical events, and their answer latency is reported separately. The pipeline is not changed.

### 3. Database changes
None. `pg_stat_statements` is enabled only in the bench Compose file (a server flag, plus `CREATE EXTENSION IF NOT EXISTS` run by the bench script), never by the migration.

### 4. APIs
None new; `/metrics` gains the series above.

### 5. Folder changes
- `go-server/notification-service/cmd/loadgen/` (main, sink, report, README); metrics hooks in `pkg/delivery`, `pkg/attention` and `pkg/metrics`; `deploy/bench/` (Compose file, `run.sh`, README).
- Docs: milestone record (baseline numbers and hardware), `runbook.md` (new metrics), CHANGELOG.

### 6. Risks
- **Measuring the laptop, not the system.** Mitigation: record the hardware, run three times, and compare before and after rather than absolute numbers.
- **Coordinated omission.** Mitigation: the open arrival model.
- **Accidental load on a real system.** Mitigation: remote targets refused by default.
- **The sink is not a real provider.** Mitigation: a delay setting here; real providers in 49c.

### 7. Tests
- **Unit:** rate scheduler accuracy, percentiles, the report, the target check, the sink protocol; metric names and label sets.
- **Integration:** none.
- **Contract:** none.
- **Critical path:** the invariant suites run unchanged, and the report asserts no critical rows in `delivery_jobs` other than `direct` log rows.

### 8. Acceptance criteria
- [ ] One command runs the benchmark.
- [ ] A baseline is recorded at 1 and 3 Go replicas plus 1 Java: sends per second, queue wait p50, p95 and p99, claim p99, share of database time, and critical answer p50 and p99.
- [ ] The gate thresholds are written in the record for the owner to confirm (D1, D5).

---

## Phase 48b: lease safety and bounded send concurrency (both services)

### 1. Goals
- A job or event is handled by one worker at a time.
- A slow provider no longer blocks a replica's whole batch, and throughput grows with replicas.

### 2. Architecture decisions
- **Dispatcher, both services:** claim at most `DELIVERY_WORKERS` jobs (default 4, range 1 to 32) and send them concurrently. The worst case per claim is then one 30 s send, inside the 2-minute lease.
- **Fencing without a schema change.** `Complete` and `Fail` only change a job still leased with the `lease_until` that this worker claimed (`WHERE id = $1 AND status = 'sending' AND lease_until = $2`). A stale worker's late result is ignored and logged (`delivery result ignored: lease lost`). `Store.Complete` and `Fail` gain the claimed lease argument, in memory, PostgreSQL and Java.
- **Channels with a daily cap** (SMS) are sent by one worker at a time per replica, so concurrency doesn't overshoot the cap. Across replicas the cap can still be exceeded by up to N−1 messages, as today, and this is documented.
- **Go attention worker:** the batch is bounded by the lease (`lease / (ATTENTION_TIMEOUT + margin)`, at least 1), with `UpdateDecision` fenced by `attention_lease_until`. A new `ClaimDelayed` (SKIP LOCKED) means a delayed event is released once and spends the budget once. Java has no async worker.
- **Critical path:** critical events are never queued. They exist in `delivery_jobs` only as `direct` log rows with status `sent`, which a claim never matches.

### 3. Database changes
None.

### 4. APIs
None. New setting `DELIVERY_WORKERS` in both services.

### 5. Folder changes
- Go: `pkg/delivery` (worker pool, fencing in memory and PostgreSQL, the store contract test), `pkg/event` (`ClaimDelayed`, fencing), `pkg/attention/worker.go`, `pkg/config`.
- Java: `application/Dispatcher.java`, `infrastructure/PostgresDeliveryStore.java`, `MemoryStores`, `Config`.
- Docs: `pkg/delivery/README.md`, `deployment.md`, `java-service.md`, `implementation-sync.md` (F16 closed), record, CHANGELOG.

### 6. Risks
- **Concurrency bugs.** Mitigation: `-race` in CI and the store contract run on both stores.
- **Providers rate-limiting us harder.** Mitigation: a small default (4), and a provider 429 retried with the existing backoff.
- **A stale success being ignored** may still let the reclaiming worker send again. Mitigation: the claim size makes this impossible within the lease; fencing only stops bad bookkeeping.

### 7. Tests
- **Unit:** claim size equals workers; concurrent sends; a stale completion is ignored; capped channels are serialised; the worker's batch bound.
- **Integration (`-tags integration`):** two dispatchers on one PostgreSQL, 20 jobs and a provider that blocks for 40 s: each job is sent exactly once (seen to fail before the fix). Java's PostgreSQL equivalent. Two workers with a slow classifier decide each event once and take the budget once. A delayed release is claimed once.
- **Contract:** none (no HTTP change).
- **Critical path:** with every send worker blocked by a hanging provider, a critical event is still delivered inline within its timeout, in both services.

### 8. Acceptance criteria
- [ ] No duplicate sends in the two-dispatcher test.
- [ ] A 48a rerun records the throughput change at 1 and 3 replicas.
- [ ] The invariant suites pass in both services.

---

## Phase 48c: configuration refresh across replicas (both services)

### 1. Goals
- A rule, override or workspace preference changed through any replica of either service is applied by every replica within `CONFIG_REFRESH_INTERVAL` (default 10 s), without a restart.

### 2. Architecture decisions
- **Copy the tuning precedent** (`KeepSnapshotFresh`): a reload loop per cache with `KeepFresh(ctx, every)` on the rules, overrides and preferences services. A reload compares a content hash and swaps only when something changed. The replica that made a change still applies it at once, as today.
- **A failure keeps the last good set.** A store result without the seeded locked rules counts as suspect and is ignored with a warning, because the store always holds them after seeding. So a reload can never remove a locked critical rule.
- **Java does the same** for its rules and overrides caches.
- **Why not `LISTEN/NOTIFY` or triggers:** polling matches the existing pattern, works through connection poolers (the Neon pooler lesson), and needs no schema change. The alternatives remain if the interval must drop below a few seconds.
- **Critical path:** locked critical rules are in every replica's file or defaults and are never removed. A newly created critical rule reaches the other replicas within the interval; this is documented [D2].

### 3. Database changes
None.

### 4. APIs
None. New setting `CONFIG_REFRESH_INTERVAL` (both services; default `10s`, `0` turns it off, minimum `1s`).

### 5. Folder changes
- Go: `pkg/rules`, `pkg/overrides`, `pkg/preferences` (`KeepFresh`), wiring in `pkg/server`, `pkg/config`.
- Java: `RulesService`, `Overrides`, `Config`, `Main`.
- Docs: `java-service.md` (the "only the service that changed a rule reloads" note goes), `pkg/overrides/README.md`, `deployment.md`, CHANGELOG.

### 6. Risks
- **A bad read emptying the rules.** Mitigation: keep the last good set, the suspect-result guard, and a test.
- **Database load.** Mitigation: three small queries per interval per replica; measured with 48a.

### 7. Tests
- **Unit:** swap on change; no swap when unchanged; a failure keeps the last good set; an empty result keeps the locked critical rules.
- **Integration (`-tags integration`):** a rule created through Java is used by Go's engine after a refresh, and the reverse. A "never" override created through Go stops a standard event on Java.
- **Contract:** none.
- **Critical path:** after a failed reload, a critical event is still critical and delivered inline, in both services.

### 8. Acceptance criteria
- [ ] With two Go replicas and one Java on one database, an edit made on any of them decides events on the others within the interval (injected clock and short interval).

---

## Phase 48d: one schedule per cluster (both services)

### 1. Goals
- The workspace digest, learning runs and retention run once per interval across all replicas of both services, and a manual digest cannot race the schedule.

### 2. Architecture decisions
- **A lease row per schedule,** taken with one statement:
  ```sql
  INSERT INTO schedule_leases (name, holder, lease_until, last_run_at) VALUES ($1, $2, $3, $4)
  ON CONFLICT (name) DO UPDATE SET holder = EXCLUDED.holder, lease_until = EXCLUDED.lease_until, last_run_at = EXCLUDED.last_run_at
  WHERE schedule_leases.lease_until < $4 AND schedule_leases.last_run_at <= $5
  RETURNING name
  ```
  `$4` is now and `$5` is now minus the interval. Unlike a session advisory lock this works through poolers, and no transaction is held open while a summary is written. The holder releases the lease when done.
- **Names:** `digest:workspace`, `learning:train`, `retention`, shared by Go and Java.
- **A manual `POST /api/digests/generate`** takes `digest:workspace` with a zero interval. If the lease is held, it answers 409.
- Without a database, a memory store always acquires, under a mutex.
- After 48d, the documented rule "one digest and one learning schedule per database" no longer applies.
- **Critical path:** digests never contain critical events (unchanged), and a lease failure skips one run and never touches ingestion.

### 3. Database changes
```sql
-- One run per interval across every replica of both services (milestone 48d). See pkg/schedule.
CREATE TABLE IF NOT EXISTS schedule_leases (
    name        TEXT PRIMARY KEY,
    holder      TEXT NOT NULL DEFAULT '',
    lease_until TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_run_at TIMESTAMPTZ NOT NULL DEFAULT 'epoch',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```
**Java:** uses the table through a new `ScheduleLeases` repository, and its start-up schema check waits for `schedule_leases`. Upgrade Go first.

### 4. APIs (both services)
| Method and path | Change | Answers |
|---|---|---|
| `POST /api/digests/generate` | can be refused while a digest is being made | 201 or 200 as today; adds 409 `a digest is being made; try again in a minute`; 403 not admin |

### 5. Folder changes
- Go: new `pkg/schedule` (store interface, memory and PostgreSQL implementations, contract test, README); `pkg/attention` (scheduler and manual generate), `pkg/learning` (schedule), `pkg/server/retention.go`, `pkg/db/migrate.go`.
- Java: `application/Digests.java`, `Tuning.java`, new `infrastructure/ScheduleLeases.java`, the schema check.
- Docs: `java-service.md`, `deployment.md` (the two-service rules simplified), record, CHANGELOG.

### 6. Risks
- **A crashed holder blocks the schedule.** Mitigation: the lease expires (it is longer than one run).
- **Clock skew between replicas.** Mitigation: all times come from the database's `NOW()`, not the replica's clock.

### 7. Tests
- **Unit:** the store contract (memory): one of two concurrent acquirers wins; re-acquire after the interval; expiry after a crash; only the holder can release.
- **Integration:** the same contract on PostgreSQL. Go and Java schedulers at a 1 s interval for 10 s write the expected number of digests (±1), with no overlapping windows.
- **Contract:** none (concurrency isn't expressible in the shared files); a Go and a Java test for the 409.
- **Critical path:** digests never include a critical event; a lease-store error doesn't affect ingestion or a critical delivery.

### 8. Acceptance criteria
- [ ] One workspace digest per interval with 3 Go and 1 Java replica, and no setting needed on the others.

---

## Phase 48e: shared limits through Redis (Go; Java lock-out)

### 1. Goals
- Limits meant per deployment hold per deployment with several replicas: the model breaker and call cap (a spend control), the sign-in lock-out (shared between Go and Java), channel test sends, and any inbound limits milestone 45 built per process.

### 2. Architecture decisions
- **Reuse, don't add.** Window counters use the existing `budget.Store.Slide` (the same atomic Lua sliding window) with their own key prefixes. Budget keys and script are unchanged.
  - Model call cap: `ratelimit:model:<model>`, limited by `ATTENTION_MAX_CALLS_PER_MIN`, now per deployment.
  - Sign-in: `ratelimit:signin:acct:<sha256(email)>` and `ratelimit:signin:ip:<ip>`, with no address stored in Redis.
  - Channel tests: `ratelimit:channeltest:<channel>`.
- **Shared breaker:** `attention:breaker:<model>` holds failures in a row and `openUntil`, with a TTL. The in-process breaker stays as the fallback.
- **On any Redis error, fall back to the per-process limit, never to unlimited.**
- **Java:** the sign-in lock-out uses the same keys and script through Jedis (Java already runs Go's budget script), so a lock-out is shared across both services. Java has no model and no channel tests.
- **Milestone 45 (F1):** if its inbound limits were built per process, they move onto the same counters here.
- **Critical path:** the breaker and call cap apply only to Layer 2 calls, which never see critical events. The sign-in and channel-test limits don't touch the pipeline. Inbound limits keep 45's rule: a key within its limit is never slowed.

### 3. Database changes
None. The Redis keys are documented in `deployment.md`.

### 4. APIs
| Method and path | Change | Answers |
|---|---|---|
| `GET /api/attention/status` (Go) | adds `shared: true|false` | 200; 403 not admin |
Sign-in and channel-test answers are unchanged (403 locked, 429 too soon), now counted per deployment.

### 5. Folder changes
- Go: `pkg/attention/llm` (breaker and call-cap stores), `pkg/auth` (limiter store), `pkg/channels` (gap store), `pkg/budget` (exported `Slide` use), wiring in `pkg/server`.
- Java: `application/Accounts.java` (the limiter behind a port), `infrastructure/JedisKeyStore.java`.
- Docs: `deployment.md`, `runbook.md` ("lock-out shared across services"), CHANGELOG.

### 6. Risks
- **A Redis outage removing protection.** Mitigation: the per-process fallback, tested.
- **Key collisions with budget or dedup.** Mitigation: separate prefixes, and a test listing every prefix.
- **Personal data in Redis.** Mitigation: emails hashed, and keys expire with their window.

### 7. Tests
- **Unit:** breaker shared across two `Model` instances on one fake store; call cap per deployment; fallback on store error.
- **Integration (Redis, `TEST_REDIS_URL`):** three failed sign-ins on Go and two on Java lock the account on both. Two Go instances share one breaker.
- **Contract:** none.
- **Critical path:** with the shared breaker open and Redis down, a critical event's inline delivery latency is unchanged.

### 8. Acceptance criteria
- [ ] With 3 replicas, model calls never exceed the cap for the deployment.
- [ ] A dead model is skipped by every replica after the threshold.
- [ ] Lock-out is shared across Go and Java.

---

## Phase 48f: live updates across replicas (Go)

### 1. Goals
- A console connected to one replica hears about events decided on any replica.

### 2. Architecture decisions
- `stream.Broker` gets a `Bus` interface (`Publish`, `Subscribe`). When `REDIS_URL` is set, a Redis pub/sub channel `stream:default` (the tenant in the name, for milestone 50) carries the cue messages (`event` with id and class, and `inbox`), and each replica subscribes once and fans out locally. Without Redis, everything stays in process as today.
- **Why Redis pub/sub:** Redis is already required for several replicas, the cues are fire-and-forget, and the console still polls as a fallback, so a lost cue is harmless. `LISTEN/NOTIFY` needs a dedicated connection that poolers break.
- Publishing happens after the save, through a non-blocking bounded buffer.
- **Critical path:** the critical answer never waits for a publish.

### 3. Database changes
None.

### 4. APIs
`GET /api/stream` unchanged.

### 5. Folder changes
`pkg/stream` (`Bus`, Redis implementation, README), wiring in `pkg/server`; docs: `deployment.md`, CHANGELOG.

### 6. Risks
- **Subscriber reconnect storms.** Mitigation: backoff on reconnect, and one subscription per replica.
- **Messages carrying data.** Mitigation: cues only, as today (tested).

### 7. Tests
- **Unit:** the bus fake; a full buffer drops the oldest message.
- **Integration (Redis):** a publish on instance A reaches a stream client on instance B.
- **Contract:** none.
- **Critical path:** with Redis hanging, a critical event's answer is not delayed.

### 8. Acceptance criteria
- [ ] A console on `go-1` shows an event ingested on `go-3` within 2 s.

---

## Phase 48g: multi-replica acceptance (both services)

### 1. Goals
- Prove the roadmap's acceptance: several replicas of Go and Java on one database and one Redis behave as one service, and the invariants hold.

### 2. Architecture decisions
- The 48a bench Compose with 3 Go, 2 Java, PostgreSQL, Redis and the sink, plus `loadgen -scenario acceptance`. Each scenario sends to random replicas and checks results through the API, the sink's counts and the database:
  1. A critical event sent to each replica is delivered inline, once per channel per send, before the answer, and is never pending in `delivery_jobs`.
  2. The same webhook redelivered concurrently to two replicas sends once (after milestone 45's F2 fix).
  3. Standard duplicates across replicas are merged (Redis dedup).
  4. The budget is shared: one event over the limit on any replica is `budget_exceeded`.
  5. A rule created on Java is applied by Go within the refresh interval, and an override created on Go applies on Java.
  6. Every queued job is sent exactly once under load with a slow sink.
  7. One workspace digest is made per interval.
  8. A live cue from one replica reaches a stream on another.
  9. The sign-in lock-out is shared.
  10. A replica killed in the middle of a batch: its leased jobs are sent once by others after the lease ends.
- CI **[D4]:** a new `multi-replica.yml` workflow, nightly and on manual dispatch. It doesn't run on every PR, to save CI minutes.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
`cmd/loadgen` (acceptance scenarios), `deploy/bench/`, `.github/workflows/multi-replica.yml`; docs: `deployment.md` ("Running several replicas": Redis required, both services configured alike), `architecture.md` section 20.2, `implementation-sync.md`, record, CHANGELOG.

### 6. Risks
- **Flaky timing-based checks.** Mitigation: assertions on counts with bounded waits, not sleeps; three consecutive green runs required.
- **CI cost.** Mitigation: nightly and manual only (D4).

### 7. Tests
- **Unit:** the scenario checks against a fake service.
- **Integration:** the suite itself.
- **Contract:** both services' contract suites run against a replica in the bench topology.
- **Critical path:** scenarios 1, 2 and 10, plus both services' invariant suites.

### 8. Acceptance criteria
- [ ] All ten scenarios pass three runs in a row, locally and in the nightly workflow.

---

## Phase 48h: the NATS decision (record only)

### 1. Goals
- Decide on NATS with numbers.

### 2. Architecture decisions
- Rerun 48a at the target load (D1) after 48b to 48g and compare against G1 to G7. If a gate is crossed, apply the cheaper fixes in 48a's order and measure again.
- Only if a gate is still crossed, or G7 becomes real (for example, hosted customers subscribing to their own event stream in milestone 50), propose NATS JetStream in a separate plan **[owner-only: new infrastructure]**. That plan would keep:
  - PostgreSQL as the source of truth, with a transactional outbox; NATS carries only "work available" or job ids.
  - Critical events inline, never through NATS.
  - New dependencies `nats.go` and the Java client, Compose, Kubernetes and AWS hosting. There is no AWS-managed NATS, so it would be self-run or a hosted provider, which costs money.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
Docs only: the decision with its numbers in the milestone record, `implementation-sync.md` (F4 closed, or a plan linked), `roadmap.md`, `architecture.md` section 14 (Messaging).

### 6. Risks
- **Deciding on unrepresentative numbers.** Mitigation: the target load agreed in advance (D1), three runs, hardware recorded.

### 7. Tests
- **Unit, integration and contract:** none (decision only).
- **Critical path:** the benchmark reruns report critical answer latency.

### 8. Acceptance criteria
- [ ] The decision is recorded with numbers and approved by the owner.

---

## Open questions and decisions for the owner
| # | Question | Recommendation |
|---|---|---|
| D1 | Target load for acceptance and the gate? | Reference set-up: 3 Go replicas, 1 Java, PostgreSQL 16 on 2 vCPU and 4 GB, Redis 7. Load: 50 events/s sustained, 500 events/s for 60 s bursts; 1 % critical, 60 % standard, 39 % background; providers faked at 100 ms |
| D2 | A 10 s default refresh interval, accepting that a new critical rule reaches other replicas within it? | Yes |
| D3 | Redis required for more than one replica (already advised), with per-process fallback on failure? | Yes |
| D4 | Run the multi-replica suite nightly and on demand, rather than on every PR? | Nightly and manual |
| D5 | NATS only through a separate approved plan, and only if the gate says so? **[owner-only]** | Yes |
| D6 | Pull the F16 lease fix (48b) forward as a standalone `fix/` PR? | Yes, if duplicates are seen today |

---

## Owner decisions (2026-12-05)
All recommendations in the open questions above were accepted, with these explicit choices.

- **Accepted as recommended:** D1 the reference load target (3 Go replicas, 1 Java, PostgreSQL 16 on 2 vCPUs and 4 GB, Redis 7; 50 events/s sustained, 500 events/s for 60-second bursts; 1 percent critical, 60 percent standard, 39 percent background; providers faked at 100 ms); D2 10-second rule refresh; D3 Redis required for more than one replica, with a per-process fallback; D4 multi-replica suite nightly and on demand; D5 NATS only through a separate approved plan, and only if the load gate shows it is needed.
- **D6 (F16 lease fix, 48b):** stays in 48b unless duplicate sends under load show up in practice; then it is pulled forward as a standalone `fix/` PR.
