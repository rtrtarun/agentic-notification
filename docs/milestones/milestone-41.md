# Milestone 41: delivery parity in Java

Plan: [milestone-41-plan.md](milestone-41-plan.md) (approved 2026-12-05). Phases 41a to 41d, one PR each.

| Phase | Scope | Status |
|---|---|---|
| 41a | SMS in Java (mock and HTTP gateways, daily cap, routes), concurrent fan-out | built, awaiting review |
| 41b | Novu in Java (trigger API, SMTP fallback), closeable fan-out, Go retry fix | built, awaiting review |
| 41c | Amazon SNS gateway in Java | built, awaiting review |
| 41d | Channels API in Java | built, awaiting review |

Milestone 41 is complete in code. All four phases await review. The owner's review decides when the milestone is done.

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

## Phase 41c: what was built

**Behaviour.** The Java service sends text messages through Amazon SNS. Set `SMS_GATEWAY=sns` to use it. The Go service does the same.
- Each text is one SNS `Publish` request to `AWS_REGION`. The request is signed with AWS Signature Version 4 from the access key.
- When `AWS_SESSION_TOKEN` is set, the service sends the header `X-Amz-Security-Token`.
- Role-based credentials are not supported. Go does not support them either.
- A 2xx status is sent. Every other status is retried, with the error `sns gateway returned status N`:
  - 3xx: the redirect is never followed.
  - 4xx and 5xx: the send is retried.
- A network error is retried.
- A bad number is permanent. The service sends no request for it.
- With `SMS_GATEWAY=sns`, the service needs `AWS_REGION`, `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. Without them, the service refuses to start. The error is `sns needs AWS_REGION, AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY`.
- The service uses the values as written. It does not trim them.
- A region that makes no valid host makes the service refuse to start.
- An access key, secret key or session token with a character outside printable ASCII makes the service refuse to start. The error names the setting, not the value.
- The start-up refusal of `sns` from 41a is removed.
- Per-number text errors are joined with a newline for every gateway. 41a used `; `. Go's `errors.Join` also uses a newline.

**Code (Java).**
- `infrastructure/SmsGateways.Sns` has these parts:
  - The signer uses `javax.crypto` HMAC-SHA256 and `MessageDigest`.
  - The form encoder matches Go's. `java.net.URLEncoder` differs on `*` and `~`, so the service does not use it.
  - The call has a 10-second timeout. Redirects are never followed. Errors never contain the URL or the body.
- `infrastructure/Config`: `Config.Aws` is part of `Config.Sms`. Its `toString` hides the keys and the token.
- `Main.smsGateway` creates `sns` with the system UTC clock. The test constructor takes a clock, the signed endpoint, the address that receives the request and a timeout.
- `infrastructure/Providers`: per-number errors are joined with newlines.

**Code (Go).** No production change. Two fixture test files in `pkg/sms`: `sns_fixture_test.go` and `sns_outcome_test.go`.

**Database changes.** None. Java adds no table.

**APIs.** None.

**Shared proof.** `docs/contract/providers/sns-publish.json` is new. It fixes the clock, the region, the fake keys, the number and the text. It holds:
- `cases[]`: no token, a session token, and form-encoding edge characters. Each case has the request bytes, the canonical request, the string to sign and the signature. An independent Python SigV4 implementation cross-checked the signatures. It is not in the repository.
- `sigv4Vector`: AWS's `get-vanilla` test vector, which Go already uses.
- `outcomes[]`: the table from reply status to outcome.
- `networkError`, `invalidNumber` and `settings[]`.

Go's `pkg/sms` tests and Java's `SnsGatewayTest` read the file.

**Tests.**
- Java `SnsGatewayTest` (14 tests, against a fake HTTP server):
  - the AWS vector, and every fixture case, byte for byte;
  - a non-default port is signed as the host that is sent, and a lone surrogate is sent as U+FFFD;
  - every status in the shared table, with a redirect not followed;
  - a hanging SNS times out and fails the send (`aHangingSnsTimesOutAndFailsTheSend`);
  - a reply body that never ends does not hold the send (`aReplyBodyThatNeverEndsDoesNotHoldTheSend`);
  - several numbers are all tried, and their errors are joined by a line;
  - a bad number is permanent, and nothing is requested;
  - the settings table is accepted or refused, and the AWS values are not trimmed;
  - a region with no valid host stops the start (`theServiceDoesNotStartWithARegionThatMakesNoAddress`, through `Main.channels`);
  - a key or token with a control character is refused at start, and the error does not show the value;
  - no key, token or number reaches an error or a log.
- Java `SacredInvariantTest` (23 tests). One new case: a critical text is sent inline through the fake SNS. A 500 fails the delivery and records a dead direct job.
- Go `pkg/sms`: `sns_fixture_test.go` (request, vector, settings and failures) and `sns_outcome_test.go` (outcomes).
- Results: the Maven summary of the Java build shows 461 tests, 0 failures and 5 skipped. Line coverage is 90.9%. The Go `pkg/sms` results are not recorded in this phase record. The review checklist asks for the run.

**Guard review.** The `critical-invariant-guard` review result is pass with notes. The follow-ups are applied:
- The reply timeout of the `Sns` gateway is package-private, so tests can shorten it.
- Two tests prove that a hanging SNS fails the send, and that a reply body that never ends does not hold it.
- A start-up test proves the region refusal through `Main.channels`.
- `Config.load` refuses an AWS key or token with a character outside printable ASCII, only with `SMS_GATEWAY=sns`.

The guard notes that are not fixed:
- `Providers.sms` sends a text to each number in turn. With a hanging SNS, the send takes N × 10 seconds. This dates from 41a.
- `SMS_GATEWAY=sns` without `SMS_RECIPIENTS` gives no warning. This applies to every gateway and predates 41c.

**Divergences from Go (recorded, not fixed).**
- A bad number's error has no `permanent delivery failure: ` prefix (as in 41a). The contract compares the status outcome, not this text.
- A network error reads `send sns: <exception class>`, so the address does not leak. Go wraps the error text.
- A header value that the JDK refuses gives `send sns: invalid request header`.
- A region that makes no valid host stops the start. Go fails each send.
- Java refuses to start with a key or token that has a character outside printable ASCII. Go does not make this check. The error names the setting, not the value.

**Open question answered.** The plan asked whether Java needs SNS now. It is built now, so the gateway list matches Go. It is not checked against real SNS in either service.

**Not done in this phase.**
- Real SNS is not verified in either service (finding F9, milestone 49).
- The owner checks account limits, such as the SMS sandbox.
- Role-based credentials (instance roles, web identity) are not supported in either service.

## Review checklist (41c)
- [ ] The SNS request is identical to Go's for every fixture case. The AWS vector passes in both (`SnsGatewayTest`, `sns_fixture_test.go`).
- [ ] The status rules match `providers/sns-publish.json` in both services (`SnsGatewayTest`, `sns_outcome_test.go`).
- [ ] `sns` starts with valid settings and refuses to start with incomplete ones (`SnsGatewayTest`, `Config`).
- [ ] No key, token or number in errors or logs (`SnsGatewayTest`).
- [ ] A critical text is sent inline through the gateway. A failing gateway fails the delivery (`SacredInvariantTest`).
- [ ] Coverage is at least 80 percent: Java 90.9% lines. The Go `pkg/sms` run is not recorded.
- [x] Guard review: pass with notes; follow-ups applied.
- [ ] Real SNS checked with one test text (not done; F9).
- [ ] Docs and CHANGELOG updated (this commit).

## Phase 41d: what was built

**Behaviour.** The Java service serves the channels API, as Go does.
- `GET /api/channels` lists `email`, `slack`, `teams` and `sms`, in that order. Each entry has `id`, `name`, `configured`, a masked `target`, `receives`, `setup` and, for SMS, `mode`.
- `POST /api/channels/{id}/test` sends one test message through that channel only. The title is `[TEST] Attention channel check`. The text is `[TEST] This is a test message from the Attention console. No action is needed.` Webhooks do not post the title, so the text carries the label in both services.
- A test needs an admin or the API key. A session without the CSRF header is refused.
- A channel accepts one test each 10 seconds. A test inside that gap gets 429 and `Retry-After: 10`.
- A test does not use the pipeline, the queue or the SMS daily cap. It stores no event and writes no `delivery_jobs` row.
- Masking follows Go's rules. An email keeps its first character and its domain. A webhook shows only its host and `/…`. SMS uses the number mask.

**Statuses.**
- `GET /api/channels`:
  - 200 with the channel list.
  - 401 `missing or invalid api key`.
  - 405 `method not allowed`, with `Allow: GET`.
  - 503 `api key not configured`.
- `POST /api/channels/{id}/test`:
  - 200 `{"ok":true}`.
  - 401.
  - 403 `admin access required`, or `missing or invalid csrf token`.
  - 404 `unknown channel` for an id other than the four, or `not found` for another path.
  - 405 `method not allowed`, with `Allow: POST`.
  - 409 `channel is not configured`.
  - 429 `a test was just sent; wait a few seconds`, with `Retry-After: 10`.
  - 502 `the test message could not be delivered; check the service logs`. The cause is only logged.
  - 503 `channel tests are not available`, or `api key not configured`.

**Code (Java).**
- `application/Channels`:
  - `describe` builds the channel list and masks each target.
  - `Tester` sends one test. It takes a clock and enforces the 10-second gap.
- `interfaces/ChannelsApi` decodes the request, calls one method and encodes the answer.
- `interfaces/HttpApi` adds the two routes. `Main` builds the channel list from the configuration.
- Leak fixes, found while writing the contract:
  - Webhook, Slack and Teams errors read `post webhook: <exception class>` or `build webhook request: invalid URL`. The URL is not in them.
  - SMTP errors mask the addresses and drop the cause.
  - A request header that the SMS HTTP gateway refuses gives a fixed message.

**Code (Go).**
- `pkg/server/channels_handlers.go`: `channelSettings` passes the parsed route table (`s.routes`) to `Describe`, not the raw settings.
- `pkg/delivery/webhook_provider.go`: the error keeps only the cause. The parse error is replaced by a fixed text, and the `url.Error` wrapper is removed.
- `pkg/server/contract_test.go`: the runner examines `expect.headers`.
- `pkg/channels/README.md`: updated for the route table and the Slack bot.

**Shared proof.** `docs/contract/29-channels.json` is new. Its `env` sets:
- the Slack webhook to `https://localhost/hooks/secret-path`. A test send to loopback is refused and gives 502;
- Teams empty;
- SMTP to `127.0.0.1:1`, which refuses the connection and gives 502;
- SMS to `mock`;
- standard events to `SMS`, and background events to `Slack, Email`.

The steps are: 401; the 200 list; 405 with `Allow: GET`; 405 with `Allow: POST`; 404 for an unknown path; 404 for an unknown channel; 409; 200 for the SMS test; 429 with `Retry-After: 10`; 502 with the fixed text; and an empty `/api/deliveries`. Both runners pass the file. The file uses loopback targets only.

**Database changes.** None. Java adds no table and no DDL.

**APIs.** The two channel endpoints, as above. No other route changes.

**Tests.**
- Go:
  - `TestChannelsReceivesFollowsTheParsedRoutes`. Written first; it failed before the fix.
  - `TestWebhookProviderErrorsNeverNameTheURL`.
  - The channels handler test shows that `Describe` lists no tenant Slack direct messages, with `SLACK_BOT_TOKEN` set.
  - `TestContract` runs `29-channels.json`.
- Java:
  - `ChannelsTest` (7 tests): the channel list and the tester.
  - `ChannelsApiTest` (5 tests): the statuses. A channel test leaves `delivery_jobs` empty, sends no SMS and stores no event. A log capture shows that a secret path does not reach the log.
  - `ProviderSecretsTest` (3 tests): the provider error text.
  - `ContractTest` runs `29-channels.json`.
- Results:
  - Java: `mvn clean verify` shows 479 tests, 0 failures and 5 skipped. Line coverage is 91.1%.
  - Go: total coverage 84.1%. `pkg/server` 86.0%, `pkg/delivery` 83.2%, `pkg/channels` 94.5%.
  - The Go `-race` run is not recorded in this phase.

**Guard review.** The `critical-invariant-guard` review result is pass with notes. The follow-ups are applied:
- The channel test text carries the `[TEST]` label in both services. Before, only the title had it, and webhooks do not post the title. Tests: `TestChannelTestIsLabelledOnEveryChannel` (Go; it failed before the fix). Java: `ChannelsTest.slackAndTeamsPostAMessageLabelledAsATest` checks the Slack and Teams text. It posts through the Java webhook provider to a local server, so it checks the webhook text.
- Go logged raw SMTP errors at the channel test, `/notify`, the critical webhook, agent event and MCP log sites. These sites now log `delivery.RedactError(err)`. `RedactError` also masks dotless domains, such as `user@localhost`. Tests: `TestChannelTestFailureLogsNoAddress` (Go; it failed before the fix) and the `localhost` case in `TestRedactErrorMasksEmailAddresses`.
- Go tests added for behaviour that already held: `TestChannelTestNeedsAdminAndCSRF` and `TestChannelTestStoresNoEventAndQueuesNothing`.
- Java `maskAddresses` replaces the known addresses longest first, so `bob@x.com` does not half-mask `jimbob@x.com`. Test: `ProviderSecretsTest.aShorterAddressNeverHalfMasksALongerOne`.

**Divergences from Go (recorded, not fixed).**
- Java keeps the first character of an email. Go keeps the first byte. The two differ only when the first letter is not ASCII.
- Java reads the webhook host by hand. For a rare malformed URL, Java shows `host/…` as the target, and Go shows `configured`.

**Not done in this phase.**
- No real channel is tested. The contract uses loopback targets only. Real Slack, Teams, SMTP, Novu and SMS are not verified in either service (F9).
- Slack direct messages to app users (40d) are not listed in either service.
- `GET /api/integrations` is not built. It is outside the 41d scope.

**Open questions (41d).**
1. Accept the Go `receives` fix? It is built and listed in the CHANGELOG. The owner decides on review.
2. Slack direct messages (40d): should the list show that channel as not configured, or omit it? Both services omit it now. 40d decides.

## Review checklist (41d)
- [ ] Java answers both endpoints as Go. `29-channels.json` passes in `ContractTest` and `TestContract`.
- [ ] The Go `receives` fix has its own test and CHANGELOG line (`TestChannelsReceivesFollowsTheParsedRoutes`).
- [ ] No webhook URL, webhook path or recipient address in an error or a log, in either service (`TestWebhookProviderErrorsNeverNameTheURL`, `ChannelsApiTest`, `ProviderSecretsTest`).
- [ ] A channel test leaves no delivery job, sends no SMS and stores no event (`ChannelsApiTest`).
- [ ] Coverage is at least 80 percent: Java 91.1% lines; Go total 84.1%.
- [x] Guard review: pass with notes; follow-ups applied.
- [ ] Real channel checked with one test message (not done; F9).
- [ ] Docs and CHANGELOG updated (this commit).
