# Milestone 45: security, edge hardening and the critical double send

Plan: [milestone-45-plan.md](milestone-45-plan.md) (approved by the owner 2026-12-05; owner decisions at the end of that file). One pull request per phase against `master`; each phase stops for review.

**State (2026-12-27): 45a is built and uncommitted in its worktree, awaiting review.** The other phases are not started.

| Finding | Phase | Scope | Services | Status |
|---|---|---|---|---|
| F2 | 45a | Reserve, then deliver, for critical events | Go (plus one console label) | built, awaiting review |
| F2 | 45b | The same | Java | not started |
| F11 | 45c | `TRUSTED_PROXY` | Go and Java | not started |
| F1 | 45d | Inbound rate limits and a new contract file | Go | not started |
| F1 | 45e | Inbound rate limits | Java | not started |
| F6 | 45f | Connect to the address that was checked | Java | not started |
| L1 | 45g | Secret management | Both, compose, k8s, docs | not started |
| F12 | 45h | Console and API on one site | Docs, Pages workflow, a start-up warning | not started |

## Phase 45a: reserve, then deliver, for critical events (Go)

### What was built
- **Reservation before delivery.** A critical event is stored as `sending` with a lease of 2 minutes (`reserved_until`) before it is delivered inline. After a successful send the row is completed with its final decision (`sent`). After a failed send the reservation is released, so the sender's retry is processed as a new event.
- **Four states of an event id,** read by a new `Lookup`: absent, done, in flight (`sending`, lease not expired), stale (`sending`, lease expired).
  - Done gives `200 duplicate`, as before.
  - In flight gives `503` with `Retry-After: 5`. Nothing is sent and nothing is stored.
  - Absent or stale continues. A stale reservation is taken over, and the takeover is logged at warn with the event id.
- **A failed `Reserve` sends anyway.** See the owner decision below.
- **`Reserve` outlives the request.** It runs without the request's cancellation, bounded at 5 seconds, and the release is deferred, so a panic releases too.
- **The send continues after the request** (fix after 45a). The send ignores the cancellation of the request. A 60-second deadline limits it. A caller that disconnects does not lose the alert.
  - `critical-invariant-guard` result: pass with notes.
  - Known limit: Novu can hang with about 6 or more recipients. Then the 60 seconds end before the service tries SMTP. A follow-up can give Novu a separate time limit.
  - Known limit: a disconnect before the send still stops the request, as before. Examples are a disconnect during `Lookup` or during the tenant `Rules.List`.
- **A failed `Complete` also releases.** If the send succeeded but the final write failed, the reservation is released, so the retry sends again. This is the at-least-once rule the runbook already states.
- **Fresh cleanup context.** `Complete` and `Release` run with a new 2-second context. A cancelled request cannot leave a sent alert marked `sending`.
- **Non-critical events.** `Save` replaces a stale reservation with the same rule as `Reserve`. A live reservation is left alone. Delivery of standard events is unchanged.
- **Every entry point.** The reservation is in `pipeline.Handle`, so the GitHub webhook, `POST /api/events`, MCP `publish_event` and `POST /v1/notify` all get it. Console and tenant events both reserve.
- **Visible state.** The console shows `sending` as "Sending now" (one case in `apps/web/src/lib/priority.ts`, one key in the nine language catalogues, other languages fall back). The inbox outcome for `sending` is "Recorded".
- **Wiring.** `pipeline.New` now needs an event store with the reservation methods. `pkg/server` fails at start-up if the store does not have them; there is no fallback to check-then-act.

### Decisions made while building
- **The reservation is a row in `events`, not a new table.** Every existing duplicate check already reads `events`, so the reservation is seen by all of them at once.
- **503, not 200 `duplicate`, while a send is in flight.** A sender that retried during the first attempt must not be told "done". If the first attempt then failed, nobody would retry and the alert would be lost. The 503 makes the sender retry; by then the id is `sent` (200 `duplicate`) or released (sent now).
- **503, not 409.** Common retry policies retry 503 and not 409.
- **Lease of 2 minutes.** It is longer than a whole Go request (the 25-second request timeout plus cleanup). A live attempt is therefore never taken over. A lease that expired under a live attempt would cause a second send, never a lost alert.
- **Database clock for the lease.** `reserved_until` is compared with `NOW()`, so replicas agree. The memory store uses an injected clock.
- **Status `sending`, no `CHECK` constraint.** `decision_status` has no constraint, so none is added.
- **Partial failure is unchanged.** If one channel fails, the whole send fails and the retry sends to every channel again. Per-channel reservations are out of scope.

### Owner decisions during build (2026-12-27)
- **Reserve store errors fail open.** Any `Reserve` error other than "already done" or "held by another send" (read-only database, full disk, statement timeout, rejected payload) does not block the alert: it is logged at warn with the event id, delivered inline, then stored with `Complete` and `Save` as best effort. If that fails too, the request answers as a failed save did before 45a, and a retry sends again. The duplicate guard is lost only while the database refuses writes. A `Reserve` that committed but reported an error, followed by a failed send, keeps its row until the lease passes (retries get `503` until then). The same row is left when that send succeeds and `Complete` then fails: retries get `503` for 2 minutes, then one retry sends again. The alert is not lost, but if no retry comes the row keeps reading "Sending now". This replaces the plan's test `TestReserveErrorSendsNothingAndKeepsRetryPossible`.
- **Correction to the plan's risks.** The plan says the extra round trip adds "no new dependency or failure mode". That was wrong: before 45a only a read came before a critical send, and the reservation is a write, which can fail while reads work. The fail-open rule above is the answer to it. A failed read (`Lookup`) still fails the request, as before.

### Database changes
Appended last in `pkg/db/migrate.go` (owner: `pkg/event`, read by `pkg/pipeline`):

```sql
ALTER TABLE events ADD COLUMN IF NOT EXISTS reserved_until TIMESTAMPTZ
```

- Additive and idempotent. It is `NULL` for every row except a `sending` reservation.
- No index. Reservations are read by primary key.
- A new value of `events.decision_status`: `sending`.
- Java does not name the column, so its inserts write `NULL`. Java still treats any stored id as a duplicate until 45b. Do not run both services on one database between 45a and 45b (see [deployment](../deployment.md)).

### APIs
No new endpoints. The new answers are the `503` rows below. All other answers are unchanged.

| Method and path | New answer |
|---|---|
| `POST /webhooks/github` | `503` with `Retry-After: 5`, body `{"error":"event is being delivered; retry shortly"}`, while a critical event with the same delivery id is being sent |
| `POST /api/events` | the same `503` while a critical event with the same id is being sent |
| `POST /v1/notify` | the same `503` while a critical event with the same key is being sent |
| `POST /api/mcp` (`tools/call publish_event`) | HTTP 200 JSON-RPC, with a tool error whose text is `event is being delivered; retry shortly` |

`/notify` does not go through the pipeline and is unchanged.

### Not done in this phase
- NUL characters (`\u0000`) in payloads, which PostgreSQL refuses, are stripped at ingest in a separate PR. Until then such a critical event is sent on every retry and never stored.
- Java (45b). Until then Java answers `duplicate` to a stored id, including a `sending` one.
- A limit on partial re-sends to channels that already succeeded (out of scope by design).
- The console's hourly summary: a `sending` event is counted under "held back", because `summarizeLastHour` counts every status other than `sent` and `merged` that way. This is not corrected in 45a. See the review checklist.
- Rate limits (45d), trusted proxy (45c) and the rest of the milestone.

### Tests
Test names below were found in the worktree.

- **Event store, memory:** `TestInMemoryRepositoryReservationContract` runs `reservationContract` (absent, in flight, done, release, stale takeover, `Complete` and `Release` touching only `sending` rows, `Save` taking over a stale reservation). `TestInMemoryReservationLeaseUsesTheClock` pins the injected clock.
- **Event store, PostgreSQL (`-tags integration`, not run in this phase):** `TestPostgresReservationContract` runs the same contract; `TestReserveRaceHasOneWinner` runs 20 concurrent reserves on separate connections and expects one winner.
- **Pipeline:** `pkg/pipeline/reservation_test.go`:
  - `TestCriticalConcurrentRedeliverySendsOnce` and `TestTenantCriticalConcurrentRedeliverySendsOnce`: one provider call under concurrent redelivery, console and tenant.
  - `TestCriticalInFlightAnswersInProgressWithoutSending`
  - `TestCriticalFailedSendReleasesForRetry`
  - `TestCriticalCancelledRequestStillReleases`
  - `TestCriticalStaleReservationIsTakenOver`
  - `TestCriticalReserveFailureStillSends`, `TestTenantCriticalReserveFailureStillSends`, `TestCriticalReserveFailureThenSendFailureKeepsRetryPossible`
  - `TestCriticalCompleteFailureReleasesAndResends` and its tenant twin, `TestCriticalCancelledAfterSendStillCompletes`, `TestCriticalCancelDuringReserveDoesNotLockTheEvent`, `TestCriticalPanicInSendReleases`, `TestCriticalFailedReleaseIsTakenOverAfterLease`, `TestTenantCriticalStaleReservationIsTakenOver`
  - `TestStandardConcurrentRedeliveryQueuesOnce`
  - `TestCriticalReservationKeepsTheInvariant`: a critical event under concurrent `Handle` calls, with a classifier spy, a dedup that reports a duplicate, an exhausted budget, muting preferences and overrides that say "never". It is delivered once and inline, never classified, merged, budgeted or queued, and stored as `sent`.
- **Server:** `pkg/server/reservation_test.go`, `TestEntryPointsAnswerInProgressForAnEventBeingSent`: the `503` and `Retry-After: 5` on each entry point in the API table. `TestReserveErrorStillSendsAndAnswersFromTheSave`: the alert is sent on each entry point, and the answer follows the save.
- **Web:** `apps/web/src/lib/events.test.ts`: "Sending now" label and the outcome `recorded`.
- **Contract:** no contract file changed. The in-flight state needs two requests at once, which the sequential contract format cannot express.

Results recorded for this phase:
- `go test ./...` passes (run without `-race`, because the machine has no C compiler; CI runs `-race`).
- `golangci-lint`: 0 issues.
- Total Go coverage 83.8%. `pkg/event` 59.1%, `pkg/db` 48.3%. The PostgreSQL code in both needs the integration run to be covered.
- Web: 239 tests pass; `npm run build` passes.

**Not verified in this phase:**
- The PostgreSQL integration tests (`TestPostgresReservationContract`, `TestReserveRaceHasOneWinner`).
- `-race`.
- The Java build (no Java change in this phase, but the shared database is migrated by this code).
- `govulncheck`. It reports 4 standard library vulnerabilities for the pinned toolchain `go1.26.11`. They are fixed by a separate toolchain PR. **This phase does not claim that `govulncheck` passes.**

### Review checklist
- [ ] The migration only adds (read the last block of `pkg/db/migrate.go`).
- [ ] Complete and Release filter `tenant_id` and touch only `sending` rows.
- [ ] A critical event is sent once under concurrent redelivery, on memory and on PostgreSQL (integration run).
- [ ] A `503` never stores or sends anything.
- [ ] The hourly summary: a critical `sending` event is counted as "held back". Decide whether it should be counted as neither sent nor held back.
- [x] `critical-invariant-guard`: pass with notes; follow-ups applied (reserve context, deferred release, 8 tests); Reserve errors fail open by owner decision. The guard re-check after the fail-open change also passed with notes, and those items are applied (the reservation refusal and failed-save tests, reading `RETURNING` results to the end, and this record).
- [ ] No Java change is needed in 45a, and the deployment note about one database is in place.
