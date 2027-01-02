# Milestone 45: security, edge hardening and the critical double send

Plan: [milestone-45-plan.md](milestone-45-plan.md). The owner approved the plan on 2026-12-05. The owner decisions are at the end of that file.

Each phase has its own pull request against `master`. Each phase stops for review.

**State (2027-01-02): 45a, 45b, 45d, 45f, 45g and 45h are merged. The live move of 45h is an owner action. 45c and 45e are built and await review.** See the table for the other phases.

| Finding | Phase | Scope | Services | Status |
|---|---|---|---|---|
| F2 | 45a | Reserve, then deliver, for critical events | Go (plus one console label) | merged |
| F2 | 45b | The same | Java | merged (PR #92) |
| F11 | 45c | `TRUSTED_PROXY` | Go and Java | built, awaiting review |
| F1 | 45d | Inbound rate limits and a new contract file | Go | merged |
| F1 | 45e | Inbound rate limits | Java | built, awaiting review |
| F6 | 45f | Connect to the address that was checked | Java | merged |
| L1 | 45g | Secret management | Both, compose, k8s, docs | merged (PR #101) |
| F12 | 45h | Console and API on one site | Docs, Pages workflow, a start-up warning | merged (PR #90); not deployed |

## Phase 45a: reserve, then deliver, for critical events (Go)

### What was built
- **Reservation before delivery.** The service stores a critical event with status `sending` before it sends the event inline. The lease is 2 minutes (`reserved_until`). After a successful send, the service completes the row with its final decision (`sent`). After a failed send, the service releases the reservation. The sender's retry is then processed as a new event.
- **Four states of an event id.** The new `Lookup` method reads the state. The states are: absent, done, in flight (`sending`, lease not expired) and stale (`sending`, lease expired).
  - A done event gives `200 duplicate`, as before.
  - An event in flight gives `503` with `Retry-After: 5`. The service sends nothing and stores nothing.
  - The request continues for an absent event or a stale event. The service takes over a stale reservation. It logs the takeover at warn, with the event id.
- **A failed `Reserve` sends anyway.** See the owner decision below.
- **`Reserve` does not stop with the request.** It runs without the request cancellation. It has a limit of 5 seconds. The service defers the release, so a panic also releases the reservation.
- **The send continues after the request** (fix after 45a). The send ignores the cancellation of the request. It has a limit of 60 seconds (`criticalDeliveryTimeout`). A caller that disconnects does not lose the alert.
  - `critical-invariant-guard` result for this fix: pass with notes.
  - Known limit: Novu can hang with about 6 or more recipients. Then the 60 seconds end before the service tries SMTP. A follow-up can give Novu a separate time limit.
  - Known limit: a disconnect before the send still stops the request, as before. Examples are a disconnect during `Lookup` or during the tenant `Rules.List`.
- **A failed `Complete` also releases.** The send succeeded, but the final write failed. The service releases the reservation, so the retry sends again. This is the at-least-once rule that the runbook states.
- **Fresh cleanup context.** `Complete` and `Release` run with a new 2-second context. A cancelled request cannot leave a sent alert with status `sending`.
- **Non-critical events.** `Save` replaces a stale reservation. It uses the same rule as `Reserve`. It leaves a live reservation alone. The delivery of standard events is unchanged.
- **Every entry point.** The reservation is in `pipeline.Handle`. So the GitHub webhook, `POST /api/events`, MCP `publish_event` and `POST /v1/notify` all use it. Console events and tenant events both reserve.
- **Visible state.** The console shows `sending` as "Sending now". The change has one case in `apps/web/src/lib/priority.ts` and one key in the nine language catalogues. Other languages use the fallback. The inbox outcome for `sending` is "Recorded".
- **Wiring.** `pipeline.New` needs an event store with the reservation methods. `pkg/server` fails at start-up if the store does not have them. There is no fallback to check-then-act.

### Decisions made while building
- **The reservation is a row in `events`, not a new table.** Every existing duplicate check already reads `events`. So every check sees the reservation at once.
- **503, not 200 `duplicate`, while a send is in flight.** A sender that retries during the first attempt must not read "done". If the first attempt then fails, no sender retries, and the alert is lost. The `503` makes the sender retry. By then, the id is either `sent` (answers 200 `duplicate`) or released (the retry sends now).
- **503, not 409.** Common retry policies retry `503`. They do not retry `409`.
- **Lease of 2 minutes.** The lease is longer than a whole Go request. A Go request has a 25-second timeout, plus cleanup. So the service never takes over a live attempt. If a lease expired during a live attempt, the event would be sent twice. It would never be lost.
- **Database clock for the lease.** The service compares `reserved_until` with `NOW()`. So all replicas agree. The memory store uses an injected clock.
- **Status `sending`, no `CHECK` constraint.** The column `decision_status` has no constraint. So this phase adds none.
- **Partial failure is unchanged.** If one channel fails, the whole send fails. The retry sends to every channel again. Per-channel reservations are out of scope.

### Owner decisions during build (2026-12-27)
- **Reserve store errors fail open.** A `Reserve` error that is not "already done" or "held by another send" does not block the alert. Examples are a read-only database, a full disk, a statement timeout and a rejected payload. The service logs the error at warn, with the event id. It sends the event inline. Then it stores the event with `Complete` and `Save`, as best effort. If that also fails, the request answers as a failed save did before 45a, and a retry sends again. The duplicate guard is lost only while the database refuses writes.
  - The `Reserve` call commits, but it returns an error. A send then fails. The row keeps its status until the lease passes. Retries get `503` until then.
  - The send succeeds, and then `Complete` fails. The same row stays. Retries get `503` for 2 minutes. After that, one retry sends again. The alert is not lost. If no retry comes, the row keeps the status "Sending now".
  - This replaces the plan's test `TestReserveErrorSendsNothingAndKeepsRetryPossible`.
- **Correction to the plan's risks.** The plan says the extra round trip adds "no new dependency or failure mode". This is wrong. Before 45a, only a read ran before a critical send. The reservation is a write. A write can fail while reads still work. The fail-open rule above handles this case. A failed read (`Lookup`) still fails the request, as before.

### Database changes
The statement is the last one in `pkg/db/migrate.go`. The owning package is `pkg/event`. `pkg/pipeline` reads the column.

```sql
ALTER TABLE events ADD COLUMN IF NOT EXISTS reserved_until TIMESTAMPTZ
```

- The statement is additive and idempotent. The column is `NULL` for every row, except a `sending` reservation.
- The column has no index. The service reads reservations by primary key.
- `events.decision_status` has a new value: `sending`.
- Java does not name the column. Its inserts write `NULL`. Java still treats any stored id as a duplicate until 45b. Do not run both services on one database between 45a and 45b. See [deployment](../deployment.md).

### APIs
There are no new endpoints. The new answers are the `503` rows below. All other answers are unchanged.

| Method and path | New answer |
|---|---|
| `POST /webhooks/github` | `503` with `Retry-After: 5`, body `{"error":"event is being delivered; retry shortly"}`, while a critical event with the same delivery id is being sent |
| `POST /api/events` | the same `503` while a critical event with the same id is being sent |
| `POST /v1/notify` | the same `503` while a critical event with the same key is being sent |
| `POST /api/mcp` (`tools/call publish_event`) | HTTP 200 JSON-RPC response with a tool error. The text is `event is being delivered; retry shortly` |

`/notify` does not use the pipeline. It is unchanged.

### Not done in this phase
- PostgreSQL refuses NUL characters (`\u0000`) in payloads. A separate PR strips them at ingest. Until then, a critical event with a NUL character is sent on every retry, and it is never stored.
- Java (45b). Until then, Java answers `duplicate` for every stored id. This includes a `sending` id.
- A limit on partial re-sends to channels that already succeeded. This is out of scope by design.
- The hourly summary in the console counts a `sending` event as "held back". The function `summarizeLastHour` counts every status other than `sent` and `merged` this way. 45a does not correct this. See the review checklist.
- Rate limits (45d), trusted proxy (45c) and the other phases of the milestone.

### Tests
Test names below were found in the worktree.

- **Event store, memory:** `TestInMemoryRepositoryReservationContract` runs `reservationContract`. The contract checks these rules: absent, in flight, done, release, stale takeover. `Complete` and `Release` change only `sending` rows. `Save` takes over a stale reservation. `TestInMemoryReservationLeaseUsesTheClock` checks the injected clock.
- **Event store, PostgreSQL (`-tags integration`, not run in this phase):** `TestPostgresReservationContract` runs the same contract. `TestReserveRaceHasOneWinner` runs 20 concurrent reserves on separate connections. It expects one winner.
- **Pipeline:** `pkg/pipeline/reservation_test.go`:
  - `TestCriticalConcurrentRedeliverySendsOnce` and `TestTenantCriticalConcurrentRedeliverySendsOnce`: one provider call under concurrent redelivery, for console and tenant events.
  - `TestCriticalInFlightAnswersInProgressWithoutSending`
  - `TestCriticalFailedSendReleasesForRetry`
  - `TestCriticalCancelledRequestStillReleases`
  - `TestCriticalStaleReservationIsTakenOver`
  - `TestCriticalReserveFailureStillSends`, `TestTenantCriticalReserveFailureStillSends`, `TestCriticalReserveFailureThenSendFailureKeepsRetryPossible`
  - `TestCriticalCompleteFailureReleasesAndResends` and its tenant version, `TestCriticalCancelledAfterSendStillCompletes`, `TestCriticalCancelDuringReserveDoesNotLockTheEvent`, `TestCriticalPanicInSendReleases`, `TestCriticalFailedReleaseIsTakenOverAfterLease`, `TestTenantCriticalStaleReservationIsTakenOver`
  - `TestCriticalCancelDuringReserveDoesNotLockTheEvent` expects one provider send. A cancel during `Reserve` no longer stops the send.
- **Hang-up fix:** `pkg/pipeline/hangup_test.go`: `TestCriticalEmailFallsBackWhenTheCallerHangsUp`, `TestTenantCriticalEmailFallsBackWhenTheCallerHangsUp`, `TestCriticalDeliveryDeadlineBoundsAHangingProvider`. `pkg/server/hangup_test.go`: `TestCriticalWebhookIsDeliveredWhenTheClientDisconnects`.
  - `TestStandardConcurrentRedeliveryQueuesOnce`
  - `TestCriticalReservationKeepsTheInvariant`: a critical event under concurrent `Handle` calls. The test uses a classifier spy, a dedup that reports a duplicate, an exhausted budget, muting preferences and overrides that say "never". The event is sent once, and inline. It is never classified, merged, budgeted or queued. Its status is `sent`.
- **Server:** `pkg/server/reservation_test.go`. `TestEntryPointsAnswerInProgressForAnEventBeingSent` checks the `503` and `Retry-After: 5` on each entry point in the API table. `TestReserveErrorStillSendsAndAnswersFromTheSave` checks that the alert is sent on each entry point. The answer follows the save.
- **Web:** `apps/web/src/lib/events.test.ts` checks the "Sending now" label and the outcome `recorded`.
- **Contract:** no contract file changed. The in-flight state needs two requests at the same time. The sequential contract format cannot express this.

Results recorded for this phase:
- `go test ./...` passes. The run does not use `-race`, because the machine has no C compiler. CI runs `-race`.
- `golangci-lint`: 0 issues.
- Total Go coverage is 83.8%. `pkg/event` has 59.1%, and `pkg/db` has 48.3%. The PostgreSQL code in both packages needs the integration run for coverage.
- Web: 239 tests pass. `npm run build` passes.

**Not verified in this phase:**
- The PostgreSQL integration tests (`TestPostgresReservationContract`, `TestReserveRaceHasOneWinner`).
- `-race`.
- The Java build. Java has no change in this phase. This code still migrates the shared database.
- `govulncheck`. It reports 4 standard library vulnerabilities for the pinned toolchain `go1.26.11`. A separate toolchain PR fixes them. **This phase does not claim that `govulncheck` passes.**

### Review checklist
- [ ] The migration only adds (read the last block of `pkg/db/migrate.go`).
- [ ] Complete and Release filter `tenant_id` and touch only `sending` rows.
- [ ] A critical event is sent once under concurrent redelivery, on memory and on PostgreSQL (integration run).
- [ ] A `503` never stores or sends anything.
- [ ] The hourly summary counts a critical `sending` event as "held back". Decide if it should count as neither sent nor held back.
- [x] `critical-invariant-guard`: pass with notes. The follow-ups are applied: reserve context, deferred release and 8 tests. Reserve errors fail open by owner decision. The guard checked the fail-open change again. It passed with notes, and those notes are applied: the reservation refusal and failed-save tests, reading `RETURNING` results to the end, and this record.
- [ ] No Java change is needed in 45a. The deployment note about one database is in place.

## Phase 45b: reserve, then deliver, for critical events (Java)

### What was built
- **Ports.** `EventRepository` has four new methods: `lookup`, `reserve`, `complete` and `release`. `PostgresEventRepository` uses the SQL of the Go service. `InMemoryEventRepository` is synchronized and uses an injected clock.
- **Pipeline.** `Pipeline` follows the flow of the Go service. The lease is 2 minutes. The status is `sending`.
  - A done event gives `200 duplicate`. An event in flight gives `503` with `Retry-After: 5`.
  - A failed send or a failed `complete` releases the reservation and the dedup entry.
  - A failed `reserve` sends the alert anyway, as in Go.
- **Save.** `save` replaces a stale reservation. It leaves a live reservation alone.
- **Entry points.** `POST /webhooks/github`, `POST /api/events` and MCP `publish_event` give the answers of the Go service. `/notify` does not use the pipeline.
- **Start.** The service waits for `events.reserved_until`. It refuses to start on a schema from before 45a.
- **Time limits.** The whole reservation has a limit of 5 seconds. `complete` and `release` have a query limit of 2 seconds.
  - The reservation runs on a separate thread, and the request stops waiting after 5 seconds. This covers the pool, the socket write and the answer.
  - The reservation connection has a network timeout of 10 seconds. It frees a connection that was given up on.
  - A write that was given up on can still commit later. The `complete` and `save` steps after the send cover this.
- **Tenants.** `complete` and `release` change only rows of tenant `default`. `lookup` and `reserve` see every tenant, because an id is unique.

### Differences from the Go service
- Go sends a critical event under a limit of 60 seconds that ignores the request. Java has no request cancellation, and it has no overall limit. Each channel has its own limit.

### Database changes and APIs
The service makes no schema change. It uses the column from 45a. The new answers are the `503` answers of 45a on the three Java entry points.

No contract file changed. The in-flight state needs two requests at the same time, and a contract file cannot express this.

### Tests
- `CriticalReservationTest`: concurrent redelivery sends once, in flight, failed send and retry, stale takeover, failed `reserve`, failed `complete`, failed `release`, the sacred invariant and a standard event.
- `ReservationContract`: the store rules. `InMemoryReservationTest` runs it on the memory store. `PostgresReservationTest` runs it on PostgreSQL.
- `PostgresReservationTest`: a race with one winner, the database clock, rows written as Go writes them, another tenant's row and the old schema.
- `HttpApiTest`, `AgentApiTest` and `McpApiTest`: the `503` or the tool error on each entry point.
- Added after the guard review:
  - `CriticalReservationTest.aSendThatOutlivesItsLeaseNeverLosesTheAlert`
  - `CriticalReservationTest.aFailedLookupAnswersAnErrorAndTheRetrySends`
  - `PostgresReserveDeadlineTest.aReserveThatHangsStillSendsTheAlert` (needs no database)
  - `PostgresReservationTest.concurrentPipelinesOnOneDatabaseSendOnce`
  - `PostgresReservationTest.aReadOnlyDatabaseStillSendsTheAlert`

Results:
- `mvn -B clean verify` with no database: 578 tests, 0 failures, 5 skipped, 91.9 percent of lines.
- With PostgreSQL 16 and Redis 7 (schema from the Go `cmd/migrate`): 629 tests, 0 failures, 0 skipped. The coverage gate passes.
- A manual run of both services on one database, with a slow test SMTP server (before the later merges of `master`):
  - The requests used 7 event ids, and both services received repeats at the same time.
  - The SMTP server got 7 messages. Each repeat during a send got `503`. Each later repeat got `200 duplicate`.

Not verified: a send through a real email, Slack or SMS provider.

### Guard review
The `critical-invariant-guard` result is **holds**. One finding was that a hung database could block the reservation longer than 5 seconds. The time limit above fixes it.

**Accepted exception.** A crash during a send delays the alert by up to the 2-minute lease. The alert then depends on a retry from the sender. GitHub does not send a failed webhook again automatically. The Python SDK never retries.

**Known limit.** The `lookup` read before the reservation had no time limit. The [fix after 45b](#fix-after-45b-bounds-and-write-order) removes this limit.

### Review checklist
- [ ] A critical event is sent once under concurrent redelivery.
- [ ] A `503` never stores or sends anything.
- [ ] Java obeys a reservation that Go holds, and it takes over a stale one.
- [ ] Java has no DDL in `src/main`.

## Fix after 45b: bounds and write order

The owner approved this fix on 2026-12-28. It has one pull request for Go and Java.

### Changes
- **Java read limit.** `lookup` and `exists` in `PostgresEventRepository` now have the same limits as the reservation. The request waits 5 seconds. The statement limit is 5 seconds. The network limit is 10 seconds.
- **Java `save` limit.** `save` has a statement limit of 5 seconds and a network limit of 10 seconds. It now runs first after a failed reservation, when the database can be unhealthy.
- **Write order (Go and Java).** After a failed reservation, the service runs `save`, then `complete`. A late reservation commit then finds a stored event, or `complete` finishes the reservation.
- **Go read limit.** No change. `REQUEST_TIMEOUT` (default 25 seconds) limited `Lookup`. The follow-ups below add a limit of 5 seconds.

### Behaviour
- A read that gives no answer is an error. The service sends nothing and stores nothing. The sender retries. Java stops the read after 5 seconds. Go stopped it at the request timeout, 25 seconds by default. The follow-ups below change this behaviour.
- If `save` succeeds and `complete` fails, the event stays stored as `sent`. The request answers with an error. A retry answers `200 duplicate`.

### Tests
- Go: `TestCriticalLateReservationCommitStillEndsSent`.
- Java: `CriticalReservationTest.aLateReservationCommitStillEndsAsSent`.
- Java: `PostgresReserveDeadlineTest.aPoolThatNeverAnswersStillSendsTheAlert`. The pool answers the duplicate read and then gives no answer.
- Java: `PostgresReserveDeadlineTest.aLookupThatHangsAnswersAnErrorInTime`.
- Java: `aReserveThatHangsStillSendsTheAlert` now also checks that the wait is 5 seconds or more.

### Open questions
- A database that gives no answer to the duplicate read still delays a critical alert until a retry. Should a critical event pass a failed read and rely on the reservation? This changes Go and Java.
- The test `aFailedUnreservedSendDoesNotBlockTheRetry` needs an owner design decision. It is not built.

The owner answered the first question on 2026-12-28 (decision A1 below). The second question has [design options](#design-options-abandoned-reservation-a2).

## Follow-ups: failed duplicate read and limits

One pull request for Go and Java (`fix/critical-reserve-followups`).

### Owner decisions (2026-12-28)
- **A1.** A failed duplicate read of a `critical` event does not stop the alert, in both services. The service goes on to the reservation. Go gets a read limit of 5 seconds.
- **A3.** Make the follow-ups of the check: documentation fix, more tests and a network limit for Java `complete` and `release`.
- **A4.** The behaviour of an abandoned reservation is accepted until A2 is decided.
- **A2.** Not decided. The design options are below.

### Changes
- **Go and Java pipeline.** A failed `lookup` is held until policy gives the class. A `critical` event then continues. The service writes a warn log with `event_id` only. Other events answer the error before dedup, so they leave no dedup entry.
- **Go read limit.** The constant `lookupTimeout` is 5 seconds.
- **Java limits.** `complete` and `release` use a connection with a network limit of 10 seconds.
- **Documentation.** The text "as in Go" about the read limit was wrong. The text now gives the two values.

### Behaviour of a critical event with a failed read
| The reservation | Result |
|---|---|
| succeeds | The service sends the alert once. |
| finds the event done | `200 duplicate`. The service sends nothing. |
| finds the event in flight | `503`. The service sends nothing. |
| also fails | The service sends the alert without the duplicate guard. A repeat of a done or in-flight event can send again. |

- With a database that answers nothing, the send starts after about 10 seconds: 5 for the read and 5 for the reservation.
- A tenant event also needs its tenant rules. If that read fails, the request fails, as before. Without the rules, the class is not known.
- If the read fails, the service does not write the "took over a reservation" warn log.

### Known limits
- In Go, the limit uses the request context. The `lib/pq` driver sends a cancel request to the server. If the network loses all packets, the read can stay open longer than 5 seconds. `Reserve` has the same limit. Java stops its wait in all cases.

### Database changes and APIs
None. No contract file changed. A contract file cannot make a database read fail.

### Tests
- Go: `TestCriticalFailedLookupSendsTheAlertOnce`, `TestCriticalFailedLookupWithAHeldReservationSendsNothing`, `TestTenantFailedLookup` and `TestCriticalHungLookupStillSendsTheAlert`.
- Java, `CriticalReservationTest`:
  - `aFailedLookupOfACriticalEventSendsItOnce`. It replaces `aFailedLookupAnswersAnErrorAndTheRetrySends`.
  - `aFailedLookupWithAHeldReservationSendsNothing` and `aFailedLookupOfAStandardEventAnswersAnError`.
  - `aFailedSaveAfterAFailedReserveAnswersAnError` and `aFailedCompleteAfterSaveKeepsTheEventSent`.
- Java, `PostgresReserveDeadlineTest`:
  - `aPoolThatAnswersNothingStillSendsTheAlert` and `aLookupThatHangsAnswersAStandardEventWithAnError`. They replace `aLookupThatHangsAnswersAnErrorInTime`.
  - `aLookupWhoseStatementNeverAnswersIsBounded`, `saveHasAStatementAndNetworkLimit` and `completeAndReleaseHaveAStatementAndNetworkLimit`.

Results:
- `gofmt`, `go vet -tags integration ./...` and `go test ./...` pass, without `-race`. The coverage of `pkg/pipeline` is 97.5%.
- `mvn -B clean verify` with no database: 604 tests, 0 failures, 5 skipped, 92.0 percent of lines.
- One earlier run had one error: a 1-second HTTP time-out in `SacredInvariantTest.aScrapeStuckOnTheQueueDoesNotDelayACriticalEvent`. Two later runs passed.
- Not run locally: the PostgreSQL and Redis tests. CI runs them.
- The `critical-invariant-guard` subagent did not run.

## Design options: abandoned reservation (A2)

Status: decided on 2027-01-01 (owner decision A5: option 2). Built: see [the fix record](#fix-abandoned-reservation-owner-decisions-a5-a6-cg5).

### Problem
The service stops its wait for `Reserve` after 5 seconds. Then it sends the alert without the guard. The abandoned write can still commit later. It writes a row with the status `sending` and a lease of 2 minutes. No request owns this row.

- **Send fails.** A retry gets `503` until the lease ends.
- **`save` times out.** A sent alert can stay as `sending`. After the lease, a retry sends it a second time. If no row exists, the retry also sends a second time.

### Option 1: keep the behaviour
- **Behaviour.** No change.
- **Risk to the invariant.** A retry that arrives only during the lease does not send. A sender with no later retry loses the alert.
- **Double-send risk.** After a `save` time-out, one more send for each retry.
- **Effort.** None.
- **Tests.** The current tests.

### Option 2: commit only while the caller waits
- **Behaviour.** `Reserve` runs in a transaction. It commits only if the caller still waits. If not, it rolls back. Java sets one atomic flag, so only the caller or the writer wins. Go checks the context before `Commit`.
- **Risk to the invariant.** Low. The service sends as before. A `COMMIT` that gets no answer can still succeed, so a small window stays.
- **Double-send risk.** No sent alert stays as `sending`, except in that window. A `save` time-out still gives one more send on a retry.
- **Effort.** Small. No schema change. Two more round trips before each critical send.
- **Tests.** `aFailedUnreservedSendDoesNotBlockTheRetry` and `TestUncommittedReservationThenSaveEndsSent`, on a driver that answers late. An integration test on PostgreSQL proves the rollback.

### Option 3: reservation token and background repair
- **Behaviour.** Each reservation writes a random token. After an unreserved send, the service repeats the repair until the lease ends. A failed send deletes the row with its token. A successful send stores the event as `sent`.
- **Risk to the invariant.** Medium. New code deletes rows. An error in the token check can delete a live reservation.
- **Double-send risk.** Lower for a `save` time-out, because the repair stores the event. A process that stops loses the repair.
- **Effort.** Large. The Go migration adds a column first. Then Go and Java change.
- **Tests.** `aFailedUnreservedSendDoesNotBlockTheRetry`, the store contract for the token, and tests of the repair with an injected clock.

### Option 4: shorter lease
- **Behaviour.** The lease becomes 90 seconds. The abandoned row still blocks, for a shorter time.
- **Risk to the invariant.** Low. The lease must stay longer than the reservation, the send and the writes together. Java has no overall send limit, so it needs one first.
- **Double-send risk.** Higher for a slow send.
- **Effort.** Small.
- **Tests.** The stale takeover tests with the new value.

### Recommendation
Use option 2. It removes the cause and needs no schema change. Accept the second send after a `save` time-out, because a second alert is better than a lost alert. Use option 3 only if logs show that this second send occurs.

## Fix: abandoned reservation (owner decisions A5, A6, CG5)

Branch `fix/critical-reserve-commit-guard`. This builds option 2 of the design above.

### What was built
- **Commit only while the caller waits.**
  - Go: `PostgresRepository.Reserve` runs in a transaction (`BeginTx`). It checks the context before `Commit`. If the context ended, the transaction rolls back and no row stays. A repository on an executor without `BeginTx` keeps the single statement.
  - Java: `PostgresEventRepository.reserve` runs in a transaction. The new class `ReserveCommitGuard` holds one atomic state. The writer moves `PENDING` to `COMMITTING` before the commit. The caller moves `PENDING` to `ABANDONED` when it stops its wait. Only one side wins. After `ABANDONED` the writer rolls back.
- **Idle limit.** The transaction runs `SET LOCAL idle_in_transaction_session_timeout` with 5 seconds in both services.
- **Deep copy.** The abandoned call reads `Event.Clone` (Go) or `Event.deepCopy` (Java). The copy shares no pointer, map or list with the event that the send changes.
- **`boundedCall` (A6).** `pkg/pipeline/bounded.go` runs a call and waits for it a maximum of the limit. The duplicate read (`lookupTimeout`) and `Reserve` (`reserveTimeout`) use it. A driver that ignores its context no longer holds the request. The limit is 5 seconds, the same as Java.
- **CG5.** `TestCriticalFailedLookupAndFailedReserveStillSends`: the read and the reservation both fail. One inline send happens. The event does not reach AI.

### Critical events
The fix changes only the guard before the send. A `critical` event still skips AI, dedup merge and suppression. It is still delivered inline. If the reservation fails or times out, the service still sends without the guard.

### Tests
- Go: `TestBoundedCall*`, `TestCriticalReserveThatIgnoresItsContextStillSendsTheAlert`, `TestCriticalLookupThatIgnoresItsContextStillSendsTheAlert`, `TestAbandonedReserveGetsACopyOfTheEvent`, `TestCriticalFailedLookupAndFailedReserveStillSends`, `TestClone*`. Integration: `TestAbandonedReserveLeavesNoRow`, `TestReserveTransactionHasAnIdleTimeout`.
- Java: `ReserveCommitGuardTest`, `EventDeepCopyTest`, `PostgresReserveDeadlineTest.anAbandonedReservationRollsBackAndNeverCommits` and `aReservationThatTheCallerWaitsForCommits`.
- Added after the invariant review (each test was checked by a mutation: the test fails when the behaviour it pins is broken):
  - Go `pkg/pipeline`: `TestCriticalCommitWithNoAnswerSendsOnceAndIsNotResent` (one send; a retry in the window gets `ErrDeliveryInProgress`; a retry after the send gets `ErrDuplicateDelivery`; the row ends `Done`), `TestCriticalBoundedLookupAndReserveStayUnderTenSeconds` (read and reservation both stuck: one send, 10 to 13 seconds), `TestBoundedCallPanicFailsOpenForCritical` (a panic in `Reserve` still sends once), `TestTenantCriticalReserveThatIgnoresItsContextStillSends` (the tenant path of `POST /v1/notify`; no earlier test had a stuck `Reserve` on this path).
  - Go `pkg/pipeline`, integration build tag: `TestLateReserveAfterSendCannotLeaveSending` (PostgreSQL; a reservation that lands after `Save` and `Complete` cannot turn the row back into `sending`).
  - Go `pkg/event`: `TestCloneSharesNoTypedSlicesOrMaps`. `Event.Clone` now copies `[]string`, `map[string]string` and `[]map[string]any` (with `reflect`).
  - Java `PostgresReserveDeadlineTest`: `aTimeoutWhileCommittingStillSendsOnce` (commit with no answer: `PortException` after 5 seconds, guard `COMMITTING`, one send, order `send`, `save`, `complete`, no rollback) and `theReserveCallThrowsPortExceptionAfterFiveSecondsWhileCommitting`.
  - Java `Event.deepCopy` needs no `reflect`: a payload holds only maps, lists and scalars, so no raw array or typed collection can reach it. A comment says so.

### Database changes
None.

### Known limit
A `COMMIT` that was sent and got no answer can still succeed. Then a `sending` row can exist. The pipeline runs `Save` and `Complete` after the send, so the row ends as `sent`. If the process stops, the row ends after the lease.

## Phase 45d: inbound rate limits (Go)

### What was built
- **`pkg/ratelimit`.** A `Limiter` interface and a `MemoryLimiter` of token buckets with an injected clock. A bucket holds one minute of requests and refills continuously. The limiter holds a maximum of 10,000 buckets.
- **Setting `RATE_LIMIT_PER_MINUTE`.** Default `600`. `0` turns the limit off. The maximum is `1000000`.
- **Buckets.** The key is `<group>|<principal>`. The groups are `webhook`, `events`, `notify`, `mcp`, `traces`, `v1-notify` and `v1-writes`. The principals are `service`, `user:<id>`, `github` and `anonymous`.
- **Order.** The limiter runs after authentication and before the body is decoded. For the webhook, it runs after the signature check.
- **Answer.** `429`, `Retry-After` in seconds (rounded up), body `{"error":"rate limit exceeded"}`.
- **Log and metric.** One info line for each bucket each minute, with `route` and `principal_kind`. The metric is `http_rate_limited_total{route}`.

### Critical events
- The limiter reads only the caller. It does not read the body. Thus it cannot treat a critical event differently.
- A refused request was never received. The service stores, merges, budgets and holds nothing.
- Each group has its own bucket. A flood on `/api/events` does not stop the GitHub webhook.
- A caller over its own limit gets `429` for a critical event too (owner decision, question F1-5).
- `TestCriticalEventWithinItsLimitIsDeliveredInlineDuringAFlood` proves the inline send during a flood.

### Decisions made while building
- **The limiter fails open.** If `Allow` returns an error, the request continues. The memory limiter returns no error.
- **The `v1-writes` group** has the `POST`, `PUT` and `DELETE` requests of `/v1/rules`, `/v1/tenants/*`, `/v1/feedback` and `/v1/learning/*`. `GET` requests are not limited.
- **The metric has no series before the first refusal.** Thus the shared metrics fixture does not change, and Java needs no change.
- **Contract number 33.** The owner decision says to use a number after 32.
- **Java skips the file with `goOnly`.** This is the existing mechanism, so no Java code changes. The contract format already had `env` and `headers`. This phase adds only the header value `"*"`.
- **Eviction.** The limiter removes full buckets first. If all 10,000 are in use, it removes all of them, as `auth.Limiter` does.

### Database changes
None.

### APIs
No new endpoints. Each route in a group can now answer `429`. `pkg/apidocs/openapi.yaml` has the answer.

### Known limits
- Each replica has its own count. A shared Redis limiter is milestone 48.
- All holders of the API key share one bucket for each group. Per-tenant keys are milestone 50.
- GitHub does not send a refused delivery again. The operator must redeliver it. See the [runbook](../runbook.md).
- The `/v1/notify` client of an app can treat `429` differently from `503`. Examine the client of Taskify before a high load.
- The action links (`/v1/actions/{token}`), `/feedback` and the other console routes have no limit. The plan does not name them.

### Tests
- `pkg/ratelimit`: burst, refill, rounding of `Retry-After`, report once each minute, bucket cap, concurrent requests.
- `pkg/server/rate_limit_test.go`: each route and group, `401` before `429`, no body read, nothing stored or budgeted, one bucket for each caller, log and metric, fail open, and the critical test.
  - `TestABrokenLimiterDeliversACriticalEventInline`: the limiter returns an error, and the critical webhook is still sent inline.
  - `TestCriticalEventOnItsLastTokenIsDeliveredInlineOnEveryIngestRoute`: a critical event that uses the last token is sent inline, on `/api/events` and on `/v1/notify`.
- Contract file `33-rate-limits.json`: Go passes. Java skips it.

Results for this phase:
- `gofmt`, `go vet -tags integration` and `golangci-lint` v2.15.0 report nothing. `govulncheck` finds no vulnerability that the code calls.
- `go test ./...` passes without `-race`, because the machine has no C compiler. CI runs `-race`. Total coverage is 84.2%.
- The integration tests pass with `-p 1`. In one parallel run, `TestPostgresStoresACriticalEventThatCarriedNULCharacters` failed because the database canceled a statement. This phase does not change `pkg/pipeline`.
- Java `ContractTest`: 32 tests, 0 failures, 11 skipped.

### Review checklist
- [ ] The default of 600 is correct for your senders.
- [ ] A critical webhook is `sent` while `/api/events` is over its limit.
- [ ] No log line has a key, an email address or a path id.
- [x] `critical-invariant-guard` result: holds. The exception is the case that the owner accepted (question F1-5): a critical event from a caller over its own limit gets `429`.

## Phase 45f: Java connects to the address it checked (F6)

### What was built
- **`PinnedWebhookPoster`** (package `infrastructure`, plain JDK). It finds the host address one time. It refuses the host if one address is not public. It tries the addresses in order (decision H11).
- **TLS.** The service sets the host name for SNI and for the certificate check.
- **One request.** The service sends one `POST` with `Connection: close`. It reads only the status. Only a 2xx status is success. It follows no redirect and uses no proxy.
- **Time limit.** One limit of 10 seconds covers the connection, TLS, the request and the status. A server that answers slowly cannot extend it.
- **Errors.** No error contains the URL, and no error keeps a cause.
- **Scope.** Only the Slack and Teams provider uses the poster. Novu, SNS, the SMS gateway and the span export are unchanged.

### Decisions made while building
- **IPv6 unique local addresses (`fc00::/7`) are refused.** The old Java check did not include them. The Go check does.
- **Interim replies (1xx) are passed over.** The JDK client and the Go client do the same. A `101` reply is a failure.
- **H11 (owner): try the checked addresses in order, with one time limit for all tries.** The first version of 45f tried only the first address.
  - Only a failed TCP connection moves to the next address. A TLS error, a write error, a bad reply or a non-2xx status ends the post.
  - Each try gets an equal part of the time that is left, but not less than 2 seconds if that much is left. The Go dialer uses the same rule.
  - When the time limit ends, Java tries no more addresses. It reports the error of the first address.

### Differences from the Go service
- The Java service refuses the host if one address is not public. Go refuses only that address and tries the next one.
- The Java service tries the addresses one after the other. For a host with IPv4 and IPv6 addresses, Go can start the other family after 300 ms.
- The order of the addresses comes from the resolver of each platform. It can differ between Java and Go.
- The Java time limit starts after the DNS lookup. The Go time limit includes the DNS lookup.
- The Java service sends no credentials from the URL. The JDK client did not send them before.
- The `User-Agent` value is `Java-http-client/<version>`, as the JDK client sent. Go sends `Go-http-client/1.1`.

### Known limits of the address order
- A retry can repeat a post when the reply is late. The receiver can have the body before Java reports the failure.
- The first address no longer gets the full 10 seconds when the host has more addresses.
- With six or more silent addresses, the 2 second minimum uses all of the time limit. Java does not try the remaining addresses.

### Open points
- Java refuses the whole host if one address is private. Go skips only that address. Java keeps the stricter rule. The owner can change this later.

### Changes of behaviour for Java operators
- JVM proxy properties, such as `https.proxyHost`, no longer apply to webhooks.
- The service now refuses a host that has a record in `fc00::/7`.

### Database changes and APIs
None. No contract file changed.

### Tests
- `PinnedWebhookPosterTest` uses local fake servers and an injected resolver.
  - `aDnsAnswerThatChangesAfterTheCheckIsNeverUsed`: one lookup, and the connection goes to the checked address.
  - `anAddressThatRefusesTheConnectionPassesToTheNextOne`: the second address gets the body one time.
  - `noAddressIsTriedAfterTheTimeLimitEnds`, `theShareOfOneAddressIsNotLessThanTwoSeconds` and `silentAddressesTogetherStayInsideTheTimeout`: the time limit.
  - `aSlowConnectLeavesOnlyTheRestOfTheBudgetForTheExchange`: the connect and the exchange share one time limit.
  - `afterAConnectionNoOtherAddressIsTried`: a bad reply and a `500` status. `afterAFailedTlsHandshakeNoOtherAddressIsTried`: a failed TLS handshake.
  - `SacredInvariantTest.aCriticalEventPassesToTheNextWebhookAddressInlineAndIsPostedOneTime`: a critical event is posted one time, inline.
  - `anAddressThatIsNotPublicIsRefusedBeforeAnyConnection`: no connection is attempted.
  - `tlsChecksTheCertificateAgainstTheHostNameNotTheAddress`: a wrong name and an unknown certificate are refused.
  - Other tests check the request, the status codes, bad replies, the time limit and bad URLs.
- `SacredInvariantTest`: a critical event is posted inline to the checked address. A blocked address fails the delivery.
  - `aFailedCriticalWebhookPostIsNotSavedAndTheRetrySends`: a failed post stores no event, and the retry sends.
- `aStalledTlsHandshakeFailsWithinTheTimeout` and `aBlockedWriteFailsWithinTheTimeout` check the time limit.
- The test keystore `src/test/resources/hooks-test.p12` is **test data**. It holds a self-signed certificate for `hooks.test`. Its password is `test-only`. Milestone 45g must allow it in `gitleaks`.

Result: `mvn clean verify` passes with 508 tests and 5 skipped. Line coverage is 91.5 percent.

### Not verified
- The PostgreSQL and Redis tests. This phase changes no store.
- A post to a real Slack or Teams webhook. Do one channel test after the deployment.

## Phase 45e: inbound rate limits (Java)

### What was built
- **`application/RateLimiter`.** Token buckets with an injected `Clock`. It has the same rules as `pkg/ratelimit` in Go. A bucket holds one minute of requests and refills continuously. The limiter holds a maximum of 10,000 buckets, and it removes full buckets first. One lock guards the map. The work under the lock does no I/O.
- **Setting `RATE_LIMIT_PER_MINUTE`.** Default `600`, `0` turns the limit off, maximum `1000000`. A bad value stops the start. It has the same name and range as in Go.
- **Placement.** `ApiSupport.allowed` runs after authentication. On the agent routes, the body is not read yet. The webhook reads the body for the signature check first, so the limiter runs after the signature check and the body read (`HttpApi.webhook`). The limiter itself never looks at the body. The handlers are `HttpApi.webhook`, `AgentApi.events` (both `GET` and `POST`), `AgentApi.traces`, `NotifyApi` and `McpApi`.
- **Groups and callers.** The groups are `webhook`, `events`, `notify`, `mcp` and `traces`. The key is `<group>|<caller>`. The callers are `service`, `user:<id>`, `github` and `anonymous`. Java has no `/v1/`, so it has no `v1-notify` and no `v1-writes` group.
- **Answer.** `429`, `Retry-After` in seconds (rounded up) and the body `{"error":"rate limit exceeded"}`. It is the same as in Go.
- **Log.** One info line for each bucket each minute, with `route` (the group) and `principal_kind`. It has no key and no address. Java has no metric for it (milestone 42 has no counter for this).
- **Not limited.** `/health`, `/healthz`, `/metrics`, `/events` (the console list) and the sign-in routes.

### Critical events
- The limiter reads only the caller. It does not look at the body. Thus it cannot treat a critical event differently.
- A refused request was not processed. The service stores, merges, budgets and holds nothing.
- Each group has its own bucket. A flood on `/api/events` does not stop the GitHub webhook.
- A caller over its own limit gets `429` for a critical event too (owner decision, question F1-5).

### Open owner question: a shared bucket (F1-6)
- All agents that share one API key share one bucket for each route group (`group|service`). The `github` webhook bucket is shared by all sources.
- One runaway caller can thus cause a `429` for the critical alert of another caller. Question F1-5 covers only a caller over its own limit.
- Options: key the bucket by agent or by source, or exempt the critical routes.
- This risk is the same in Go. No code changed. The owner decides.

### Contract
- File `33-rate-limits.json` now runs in both services. The file-level `goOnly` is removed.
- The seven `/v1` steps at the end of the file have `"goOnly": true`. Go replays them, and Java reports them as skipped.
- Java's runner supports the header value `"*"`. It already had `env` and `headers`.

### Differences from the Go service
- Java has no `/v1/` groups (see above).
- Java has no metric `http_rate_limited_total`.
- On `/api/events`, the limiter runs before the `405` answer, as in Go. A `GET` is authenticated twice, because the list handler authenticates too. This costs one extra session lookup.

### Database changes
None.

### Tests
- `RateLimiterTest` (10): burst, continuous refill, a refused request takes no token, rounding of `Retry-After`, one bucket per key, one report each minute, the bucket cap, full buckets first, 16 threads, a bad limit.
- `RateLimitApiTest` (13): every group answers `429`, the exact `Retry-After`, `401` before `429`, `/health` and `/metrics` never limited, `/events` not limited, own bucket for each group, the webhook after the signature check, no body read and nothing stored or sent, `0` turns the limit off, and the setting check.
- `RateLimitApiTest` (3 more tests, added after the guard review): `criticalEventWithinItsLimitIsDeliveredInlineDuringAFlood`, `criticalEventOnItsLastTokenIsDeliveredInlineOnEveryIngestRoute` and `refusedCriticalEventIsDeliveredOnRetryAfterTheWait`.
- `SacredInvariantTest.aFloodOnAgentEventsDoesNotStopACriticalWebhook`: a flood on `/api/events` gets `429`. The critical webhook answers `202` and is sent inline. The classifier is not called for it.
- `ContractTest`: file 33 passes in Java.

Results:
- `mvn -B clean verify` in Docker, with no database: 706 tests, 0 failures, 6 skipped, 91.9 percent of lines. The coverage gate passes.
- Not run: the PostgreSQL and Redis tests. This phase changes no store. CI runs them.

### Review checklist
- [ ] The default of 600 is correct for your senders.
- [ ] A critical webhook is `sent` while `/api/events` is over its limit.
- [ ] No log line has a key, an email address or a path id.
- [ ] Java has no DDL in `src/main`.

## Phase 45h: console and API on one site (F12)

Branch `docs/m45h-one-site`. The repository part is built. The live move is an owner action, so F12 is "ready, not deployed".

### What was built
- **Pages workflow.** `.github/workflows/pages.yml` sets `VITE_BASE` from the new repository variable `CONSOLE_BASE_PATH`. Without the variable, the value is `/<repository>/console/`, as before. On a custom domain, set it to `/console/`. The job names `build` and `deploy` did not change.
- **Start-up warning (Go).** `initAuth` in `pkg/server/auth_setup.go` logs one warning when `AUTH_COOKIE_SAMESITE=none`. The message is a constant. It has one attribute, `guide=docs/deployment.md#console-and-api-on-one-site`.
- **Start-up warning (Java).** `Config.startupWarnings()` gives the same text, and `Main` logs it. Java has no CORS, so the console still uses Go. The plan asks for the warning in both services.
- **Docs.** `deployment.md` has the new section "Console and API on one site" with the owner steps and the browser check. The secrets table, the deployment log and the Render example also changed. `runbook.md`, `frontend.md`, `configuration.md`, `manual/environment.md` and `implementation-sync.md` point to the new section.

### Decisions made while building
- **The documentation moves with the console.** A GitHub Pages custom domain applies to the full Pages site. So `console.<domain>` serves the documentation at `/` and the console at `/console/`. That is why `CONSOLE_BASE_PATH` is `/console/`, not `/`.
- **The warning contains no value.** It names the setting and the fix. It does not contain an origin, a secret or a cookie.
- **`site_url` in `mkdocs.yml` does not change yet.** It changes in the same commit that records the move (owner step 27).

### Database changes and APIs
None. No contract file changed. No service setting was added.

### Tests
- Go: `TestInitAuthWarnsWhenSameSiteIsNone` checks one `WARN` line with the guide. Then it signs in and sets the session cookie. It checks that the logs contain no API key, no `AUTH_SECRET`, no bootstrap password and no session token.
- Go: `TestInitAuthDoesNotWarnForSameSiteSettings` checks that `lax` and `strict` give no warning.
- Java: `AccountsTest.crossSiteCookieWarnsAtStartUpWithoutSecrets` checks the warning for `none`, no warning for empty, `lax` and `strict`, and no secret in the text.
- Build: the console builds with `VITE_BASE=/console/` and with `VITE_BASE=/agentic-notification/console/`. The script paths in `dist/index.html` start with the base.
- Critical path: not touched.

### Owner actions
The owner does these steps. They change DNS and live hosts. The full steps are in [deployment.md, "Console and API on one site"](../deployment.md#console-and-api-on-one-site).

1. Get the domain, and add the `CNAME` records for `console.<domain>` and `api.<domain>`.
2. Verify the domain for GitHub Pages, set the custom domain `console.<domain>`, and enforce HTTPS.
3. Add the repository variable `CONSOLE_BASE_PATH=/console/`, and set `BACKEND_URL=https://api.<domain>`.
4. Add the Render custom domain `api.<domain>`.
5. Set `CORS_ALLOWED_ORIGINS`, `PUBLIC_URL` and `CONSOLE_URL` on Render.
6. Run the Pages workflow.
7. Set `AUTH_COOKIE_SAMESITE=lax` on Render, or remove it.
8. Do the browser check in Chrome, Firefox and Safari, and write the results below.
9. Close F12 in `implementation-sync.md`, and change `site_url` in `mkdocs.yml`.

### Browser check
Not done. Write one row for each browser after the move.

| Browser | Version | Sign in | Reload stays signed in | Cookie is `SameSite=Lax; Secure` | Sign out | Date |
|---|---|---|---|---|---|---|
| Chrome | | | | | | |
| Firefox | | | | | | |
| Safari | | | | | | |

### Review checklist
- [ ] Without `CONSOLE_BASE_PATH`, the Pages build is the same as before.
- [ ] The warning has no value, secret or cookie in it, in Go and in Java.
- [ ] `lax` and `strict` give no warning.
- [ ] The owner steps keep `AUTH_COOKIE_SAMESITE=none` until the new console is live (step 17), and say that the console does not work from step 6 until step 19.
- [ ] With the console and the API on one site and `AUTH_COOKIE_SAMESITE=lax`, sign-in persists in Chrome, Firefox and Safari (owner, recorded above).
- [ ] `AUTH_COOKIE_SAMESITE=none` is removed from Render (owner).

## Phase 45g: secret management (L1)

### What was built
- **`<NAME>_FILE`** for each secret setting. Go reads 20 settings, and Java reads 14. `cmd/mcp-server` reads `AGENTPULSE_API_KEY_FILE`. The list is in [configuration.md](../configuration.md#secrets-from-files-milestone-45g).
- **Start-up refusals:** `change-me`, both forms of one setting, a file that cannot be read, an empty file, and a `DATABASE_URL` or `REDIS_URL` that does not parse.
- **Start-up warnings:** a published local default, and an `API_KEY` with fewer than 32 characters.
- **Compose:** each secret is `${NAME:-default}`. The defaults did not change. `deploy/env.example` lists the names.
- **Kubernetes:** `k8s/secret.example.yaml` shows the `_FILE` mount. The Secret already holds `SMTP_PASSWORD` (milestone 46d), so no manifest changed.
- **Docs:** the secret table with rotation steps in [deployment.md](../deployment.md#secrets-and-variables).

### Decisions made while building
- **A URL check for `DATABASE_URL` and `REDIS_URL`.** The URL parser of a driver shows a bad URL, with its password, in its error. The check stops the start first.
- **An empty variable counts as unset.** So `API_KEY=` with `API_KEY_FILE` is permitted.
- **A secret file has a limit of 64 KiB.**
- **Compose does not take `DATABASE_URL` from the shell.** It takes only `POSTGRES_PASSWORD`. So a production URL in your shell or `.env` cannot reach the local containers.
- **gitleaks is already in CI** (milestone 49h). This phase adds no job.

### Owner decisions (2026-12-28)
- **F1:** keep the `_FILE` form of `ACTIONS_CALLBACK_SECRET`.
- **F2:** `AWS_ACCESS_KEY_ID` has a `_FILE` form, in Go and in Java.
- **F3:** `AGENTPULSE_API_KEY` of `cmd/mcp-server` has a `_FILE` form. The MCP server also refuses `change-me`.
- **F4:** the Compose default `SMTP_PASSWORD=password` gives the same start-up warning as the other published local defaults, in Go and in Java.

### Database changes
None.

### API changes
None.

### Tests
- Go: `TestNewBackendReadsTheKeyFromAFile`, `TestEverySecretSettingAcceptsAFile`, `TestLoadConfigReadsSecretFiles`, `TestSecretFileTrimsOnlyOneNewline`, `TestSecretRefusesBadSettingsWithoutTheValue`, `TestSecretWarnings`, `TestNewServerWarnsOnLocalDefaultSecretsWithoutTheValue`.
- Java: `SecretSettingTest`.
- Critical path: not touched.

### Owner actions
1. Rotate the Neon password and the Slack webhook that were shared on 2026-11-07, if you did not do it.
2. Before the next rollout, make sure that no live secret is `change-me`, and that no setting has both forms.
3. If the live `API_KEY` has fewer than 32 characters, make a longer one.

## Phase 45c: trusted proxy (F11), Go and Java

### What was built
- **Setting `TRUSTED_PROXY`.** A comma-separated list of IP addresses or CIDR ranges, IPv4 or IPv6. The default is empty. A bad entry stops the start. The message names the position of the entry, not its text.
- **One rule in each service.** Go: `resolveClientAddress` in `pkg/server/client_address.go`. Java: `interfaces/ClientAddress`, with the address parser in `infrastructure/IpRange`.
  - An untrusted peer is the client, whatever the header says.
  - For a trusted peer, the service reads all `X-Forwarded-For` lines from right to left and skips trusted entries.
  - An entry that is not an IP address stops the search, and the peer is the client.
  - If all entries are trusted, the leftmost entry is the client.
- **Where it is used.** The sign-in limit, the sign-up limit, the limits for password reset and email verification (C3), the audit trail and the log line for a rejected webhook. In Java, this includes the audit lines of overrides, digests and learning.

### Critical events
This phase does not change the pipeline. The pipeline does not read the client address.

### Decisions made while building
- **The rate limiter does not change.** The buckets of 45d have a caller, not an address, as the plan says.
- **IPv4-mapped entries are refused in the setting.** An IPv4 proxy is written in IPv4 form. In the header, a mapped address counts as IPv4.
- **Zones are refused** in the setting and in the header.
- **Empty entries in the setting are ignored**, as in the other lists.
- **The log line for a rejected webhook** shows the address and port of the connection, as before. It shows the client address only when that address comes from the header.
- **An IPv6 address from the header** has the short form of RFC 5952 in both services.
- **Java has no address parser that does not use DNS.** `IpRange` has a strict parser that accepts what Go accepts.

### Database changes
None.

### APIs
No new endpoints and no new status codes.

### Known limits
- A range that is too wide, but not of length 0, is accepted. For example, `0.0.0.0/1` trusts half of all IPv4 addresses.
- The service reads `X-Forwarded-For` only. It does not read `Forwarded` or `X-Real-IP`.
- `X-Forwarded-Proto` is read from all peers, as before.

### Tests
- The fixture `docs/contract/fixtures/client-address.json` runs in Go (`TestClientAddressFixture`) and in Java (`ClientAddressTest`). It also holds the bad setting values.
- Server tests in both services: a spoofed header does not change the lock key, and two clients behind a trusted proxy lock independently.
- Go also tests the sign-up limit, the audit address and the webhook log line.

### Owner decisions (2026-12-28)
- **M1:** refuse `0.0.0.0/0` and `::/0` in `TRUSTED_PROXY` at start, in both services. The services refuse each range of length 0. The error names the setting and the position of the entry. The fixture holds the cases (`trustAllSettings`).
- **C3:** the 47a limits use the client address. This PR builds it, because 47a was on `master` before 45c. It applies to `/api/auth/password-reset`, `/api/auth/password-reset/confirm`, `/api/auth/verify-email` and `/api/auth/verify-email/resend`. Java does not have these routes. Test: `TestAccountLinkLimitsUseTheClientAddress`.

### Owner actions
- At rollout, log one peer address in production. Then set `TRUSTED_PROXY` on Render to the range of the Render proxy. See [trusted proxy](../deployment.md#trusted-proxy).
