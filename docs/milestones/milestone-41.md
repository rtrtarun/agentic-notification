# Milestone 41: delivery parity in Java

Plan: [milestone-41-plan.md](milestone-41-plan.md) (approved 2026-12-05). Phases 41a to 41d, one PR each.

| Phase | Scope | Status |
|---|---|---|
| 41a | SMS in Java (mock and HTTP gateways, daily cap, routes), concurrent fan-out | built, awaiting review |
| 41b | Novu in Java (trigger API, SMTP fallback), closeable fan-out, Go retry fix | built, awaiting review |
| 41c | Amazon SNS gateway in Java | not started |
| 41d | Channels API in Java | not started |

**Contract numbering.** The plan names the 41d file `28-channels.json`. It is `29-channels.json` instead, because 41a took 28 (`28-sms.json`; the plan's `27` is the tenant feed).

## Phase 41a: what was built

**Behaviour.** The Java service sends text messages as Go does.
- A critical event is texted inline to every number in `SMS_RECIPIENTS`, next to the other channels. It is never queued and never capped. If the gateway fails, the delivery fails and the sender retries.
- A standard or background event routed to `sms` is queued as an `sms` job. The dispatcher sends it, and dead-letters a bad number at once.
- `SMS_DAILY_LIMIT` (default 50, `0` is off) stops queued texts for the rest of the UTC day. The count covers every tenant. The dead job says `daily limit of N sms messages reached`.
- Numbers come from configuration only. `POST /notify` still refuses `smsRecipients`.
- Providers now send at the same time (`Providers.all`), and failures are joined in provider order.

**Code (Java).** `application/Sms` (number check, mask, text), `Ports.SmsGateway`, `infrastructure/SmsGateways` (`Mock`, `Http`), `Providers.sms`, `Targets.sms`, `DeliveryStore.countSent`, `Dispatcher.withDailyCap`, `Config.Sms`, `Main.channels` (the contract test builds the delivery side through it).

**Code (Go).** Only the additive index and the fixture tests. The Go runner already applied a file's `env`.

**Database changes.** `CREATE INDEX IF NOT EXISTS delivery_jobs_sent_idx ON delivery_jobs (channel, updated_at) WHERE status = 'sent'` in `pkg/db/migrate.go` (owner `pkg/delivery`). Additive and idempotent. Java adds nothing. `countSent` has no tenant filter on purpose (agents.md section 4).

**Shared proof.**
- `docs/contract/28-sms.json`: queued standard text, inline critical text logged as direct, no message or number in the answers, `smsRecipients` still refused. The plan called it 27, but 27 is the tenant feed.
- `docs/contract/providers/sms-http.json`: HTTP body bytes (including Go's `\u003c`, `\u0026` and U+2028 escaping), text folding and the 320-code-point cut, masking. Read by `pkg/sms`, `pkg/delivery` and Java `SmsTest` and `SmsGatewaysTest`.
- Both contract runners apply a file's `env`; Java skips such files under `CONTRACT_BASE_URL`.

**Tests.** Java: `SmsTest`, `SmsGatewaysTest` (gateways against a fake server, provider, fan-out, cap with an injected clock), `SmsConfigTest`, `SmsCriticalPathTest` (critical text inline with the cap reached, a failing gateway, a hanging gateway), a PostgreSQL `countSent` test in `PostgresStoresTest` (skipped without `TEST_DATABASE_URL`). Go: fixture tests, and the migration test lists the new index.

**Not done in this phase.** The PostgreSQL integration tests did not run on the owner's machine (the local Compose database refused the login), so CI is the first run of `countSent` and the new Go migration check. The `critical-invariant-guard` review is not recorded yet. The log-capture test for secrets is covered only by the error-text assertions in `SmsGatewaysTest`.

## Review checklist (41a)
- [ ] Critical text is inline, uncapped, and a failing gateway fails the delivery.
- [ ] `28-sms.json` and `providers/sms-http.json` pass in Go and Java.
- [ ] The index and `countSent` pass in CI against PostgreSQL.
- [ ] Open questions in the plan: default limit 50 (kept), the index (included), concurrent fan-out (included here), mismatched channels across two services (documented only).

## Phase 41b: what was built

**Behaviour.** The Java service sends email through Novu as Go does.
- With `NOVU_API_KEY` set, each email is one Novu trigger per recipient, to `POST {NOVU_API_URL}/v1/events/trigger`, with `Authorization: ApiKey <key>`.
- Status rules as Go: 2xx is sent; 429 and 5xx are retried; 3xx and other 4xx are permanent (dead at once); a network error is retried. The reply body is read up to 64 KiB and discarded. Redirects are never followed, and the request times out after 10 seconds.
- SMTP, when also configured, is the fallback. It runs only when Novu fails. Exactly one provider owns email: `novu>email`, `novu` or `email`. Nobody is emailed twice.
- If both fail, the errors are joined. The send is permanent only when every failure is permanent, as in Go.
- Critical email goes through Novu inline, like the other critical channels. A Novu refusal falls back to SMTP; if both fail, the critical delivery fails and is recorded `dead`.
- `NOVU_API_URL` (default `https://api.novu.co`) must be http or https; the service refuses to start otherwise. `NOVU_WORKFLOW_ID` defaults to `attention-orchestration`. The key is hidden in `Config.Novu.toString`.

**Code (Java).** `infrastructure/Providers` (`novu`, `fallback`, the shared status rules), `infrastructure/Config` (nested `Config.Novu`; email is configured by SMTP or Novu), `Main` (wires the email provider as one owner). `Providers.all` now returns a closeable `FanOut`, and the channels are closeable. The service closes them at shutdown, and `ContractTest` closes them too. This is the owner's fix from 41a: before, the fan-out's executor threads were never shut down.

**Code (Go).** A retry fix in `pkg/delivery/novu.go`, found while the fixture was written (plan guardrail 5: Go is the reference, and a Go fault is fixed in Go in the same phase). `NovuProvider.Send` and `FallbackProvider.Send` joined errors with `errors.Join`, so one permanent failure next to a retryable one (recipient A rejected with 400, recipient B with 503; or a bad Novu key while SMTP is briefly down) made the whole email job permanent. The new `joinFailures` makes the joined error permanent only when every failure is permanent. The permanent parts keep their text only.

**Consequence of the Go fix.** A retry of a mixed result can re-send to recipients who already succeeded. Go's `SMSProvider` and `MultiProvider` still use plain `errors.Join` (a mixed result is permanent). Not changed in this phase; a follow-up.

**Divergences from Go (recorded, not fixed).**
- Java refuses a `NOVU_API_URL` host that `java.net.URI` cannot parse (for example an underscore in a Compose service name). Go accepts it.
- In a mixed failure, Go's text keeps the `permanent delivery failure: ` prefix on the permanent part. Java's does not. The contract compares the status outcome, not this text.

**Shared proof.**
- `docs/contract/providers/novu-trigger.json`: the input notification; the expected request (method, path, headers, and each body compared as parsed JSON, one per recipient); the status-to-outcome table (200, 201, 202, 302, 307, 400, 401, 403, 404, 422, 429, 500, 503); a network error; a per-recipient multi-recipient case; the fallback case. Read by `pkg/delivery/novu_fixture_test.go` (Go) and `NovuProviderTest` (Java). No contract file (`NN-*.json`) is added, so the HTTP runners ignore it, as they do `sms-http.json`.
- The plan's open question 1 (should provider fixtures live under `docs/contract/providers/`) is answered by this placement. The owner should confirm it.

**Database changes.** None. Java adds nothing.

**APIs.** None new or changed. `POST /notify` email may now go through Novu. Its statuses are unchanged.

**Tests.**
- Java `NovuProviderTest` (17 tests, against a fake HTTP server, with an injected timeout):
  - the requests match the fixture, one per recipient, in order;
  - every reply status gets the fixture's outcome, and a redirect is not followed;
  - a network failure can be retried;
  - multi-recipient: every recipient is tried; permanent only if every failure is;
  - fallback: the fallback runs only when the primary fails; an interrupted send does not start it;
  - no recipients is a no-op; missing text is sent empty;
  - a hanging Novu times out and can be retried;
  - a stalled or huge reply body does not change the status decision;
  - neither the key nor a recipient reaches an error or a log (a log-capture test with a recognisable fake key);
  - settings: Novu off by default with Go's defaults; a key alone configures email; a non-http address stops the start; exactly one provider owns email;
  - the dispatcher dead-letters a refused trigger at once and retries an unavailable Novu.
- Java `SacredInvariantTest`, five new critical cases (the fifth is from the guard fix below): a critical email goes through Novu inline and the fallback stays idle; a Novu refusal falls back to SMTP for a critical email; both failing fails the critical delivery loudly and records it `dead`; a hanging Novu does not delay the critical Slack alert.
- Go `pkg/delivery/novu_fixture_test.go` (four tests: request, outcomes, multi-recipient, fallback) reads the fixture. The mixed-failure rule is checked through the fixture's multi-recipient and fallback cases. There is no direct unit test of `joinFailures`.
- Results: Java full suite 455 tests (by the surefire reports; Maven's summary says 446 run, 5 skipped), 0 failures, 14 skipped (the PostgreSQL tests, without `TEST_DATABASE_URL`). Java line coverage 90.8%. Go `pkg/delivery` tests pass, coverage 82.9%, golangci-lint 0 issues.
- Not run: `go test -race` and the integration tests (`-tags integration`). `govulncheck` is not claimed.
- Not in the plan's folder list: the plan named `InfrastructureTest`, which is unchanged. The settings tests are in `NovuProviderTest` instead.

**Not done in this phase.**
- Real Novu is not verified. All proof is against fakes; try one test recipient before relying on it (finding F9, milestone 49).
- The Go `SMSProvider` and `MultiProvider` join fix (see above).
- The request context: a client that hangs up during a hanging Novu cancels a Go critical send before the SMTP fallback (found by the guard; predates this phase). The fix and its test, `TestCriticalEmailFallsBackWhenTheCallerHangsUp`, are in their own PR (`fix/critical-send-survives-hangup`). The skipped placeholder that stood here was removed so the two branches do not define the same test.
- A Novu subscriber per person (milestones 40d and 47; Go first).

**Fix from the guard review (critical delivery could queue).** `Providers.all` sent on a fixed pool with one thread per provider and an unbounded queue, shared by `/notify` and critical delivery. A few `/notify` calls waiting on a hanging Novu could fill it, so a later critical Slack alert waited behind them. The fan-out now uses a cached thread pool, which never queues a send behind another; because each sender waits for its own sends, the threads are bounded by concurrent senders times providers. Three tests were added: `SacredInvariantTest.aHangingNovuDoesNotDelayALaterCriticalSlackAlert` (it failed before the fix), and in `NovuProviderTest` `whenNovuHangsACriticalEmailFallsBackToSmtp` and `closingTheFanOutLetsAnInFlightSendFinish`. After the fix, the Java figures are 455 tests (by the surefire reports), 0 failures, 14 skipped, 90.8% line coverage.

## Review checklist (41b)
- [ ] Java sends email through Novu with Go's request shape and status rules; SMTP is only the fallback, and exactly one provider sends each email (`NovuProviderTest`).
- [ ] `providers/novu-trigger.json` passes in Go (`novu_fixture_test.go`) and Java (`NovuProviderTest`).
- [ ] All contract files pass unchanged in both runners. Not separately recorded for this phase; the Java suite runs `ContractTest`.
- [ ] Critical email is inline through Novu, falls back to SMTP on refusal, and fails loudly when both fail (`SacredInvariantTest`).
- [ ] No key or recipient in errors or logs.
- [ ] Coverage at least 80 percent: Java 90.8% lines; Go `pkg/delivery` 82.9%.
- [ ] The Go retry fix is accepted, including the known re-send to recipients who already succeeded.
- [x] Guard review: first run failed (the fixed fan-out pool, fixed above); re-run passed with notes: Novu tries recipients one after another (N × 10 s before the fallback, as in Go), and the 16-thread HTTP pool is shared by `/notify` and critical ingest (not part of this phase).
- [ ] Real Novu checked with one test recipient (not done).
- [ ] Docs and CHANGELOG updated (this commit).
