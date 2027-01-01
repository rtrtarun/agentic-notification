# delivery

Layer 3: sends notifications. Nothing here decides *whether* to interrupt someone.

## Providers (send one request)
- `Provider` — interface (`Send`, `Name`). Swap in another vendor behind it.
- `SMTPProvider` — email. Recipients are parsed (no CR/LF), subject and sender are flattened to one line.
- `WebhookProvider` — Slack and Teams POST. `NewWebhookProvider(true)` refuses loopback, private and link-local addresses at dial time (SSRF and DNS-rebinding defence) and never follows redirects.
- `SMSProvider` — short text through an `sms.Gateway` (see `pkg/sms`). Bad numbers are a permanent error.
- `NovuProvider` — email through the Novu trigger API. A 2xx reply counts only when `data.acknowledged` is true and `data.status` is `processed`. Another status is a failed send that the queue tries again. Its error holds the status word only.
- `FallbackProvider` — Novu first, then SMTP if Novu fails. It keeps `SMTPReserve` (15 seconds) of the request deadline for SMTP. Novu and all its recipients share the rest, so a hanging Novu cannot stop SMTP. If Novu fails for some recipients only, SMTP sends to all of them, and a recipient that Novu accepted can get a second email.
- `MultiProvider` — runs providers concurrently and joins their errors, so one failing channel never blocks a critical alert on another. Used for critical events, inline.
- `Service` — thin wrapper used by the pipeline.

## Live checks (milestone 49c)
`live_test.go` has the build tag `live`. It sends real messages through SMTP, Novu and Amazon SNS, including a critical event through the pipeline. Each test is skipped unless its `LIVE_*` variables are set. See the runbook, "Check the delivery providers with real accounts".

## Queue (standard and background events)
- `Outbox` — turns a processed event into one `Job` per routed, configured channel. Routes are plain configuration. Critical events are never queued; `RecordDirect` only logs them. Idempotent per event and channel.
- `Store` — the queue. `MemoryStore` and `PostgresStore` (table `delivery_jobs`) share one contract test. Jobs are leased, so several instances can share a queue and a crashed worker's job is picked up again.
- `Dispatcher` — sends due jobs. Retries after 30 s doubling to 1 h, dead-letters after 5 attempts or at once on `ErrPermanent`, applies the daily cap (`WithDailyCap`, SMS only by default, never to critical).
- `Targets` — where each channel delivers. Jobs hold the text, never the target: addresses and URLs are read from configuration at send time.
- `RedactError` — URLs reduced to their host and a bounded length, used for every stored or logged delivery error.

Tests: provider behaviour, the store contract (memory; PostgreSQL under `-tags integration` with `TEST_DATABASE_URL`), outbox routing and idempotency, backoff, dead-letter, cap, redaction.

## Tenant jobs (milestone 40a-4b)

`Job` gains `TenantID` and `RecipientID` (`json:"-"`), `Message` gains `TenantID`, `RecipientID` and `NotBefore`. `Store.ClaimTenant` leases due jobs of every tenant except `default` (same lease, `FOR UPDATE SKIP LOCKED`); `Claim` still returns only `default`. `List`, `Counts` and `Requeue` ignore tenant jobs in memory exactly as in PostgreSQL (a tenant job is `ErrNotFound` for a retry); `CountSent` counts every tenant because the daily cap limits spend. `Depth` (milestone 42a) counts `pending`, `sending` and `dead` jobs of every tenant. The `/metrics` queue gauge uses it. This is a deliberate exception to the tenant filter, and the answer holds no tenant. `Dispatcher.WithRecorder` gives a `Recorder` the result of each attempt (`sent`, `retry` or `dead`). It also reports when the daily cap stops a job. See `docs/metrics.md`.

- **Outbox:** a tenant message gets jobs for exactly `Message.Channels`, never the route table or workspace targets; `NextAttemptAt = max(now, NotBefore)`; `RecordDirect` writes tenant and recipient.
- **Dispatcher:** `WithRecipients(Recipients)` (`Address(ctx, tenant, user, channel)`) turns on tenant delivery. `RunOnce` then also claims a `ClaimTenant` batch. A tenant job is email only; the address is read when it is sent (a contact changed after queuing is honoured); no address is a permanent failure ("person has no email address"); a lookup error retries with backoff; any other channel is a permanent failure. The request holds only that one address. Without `WithRecipients` tenant jobs are never claimed, and the Java dispatcher claims `default` only.
- **Redaction:** `RedactError` also replaces email addresses with `<email>`, since SMTP errors quote the recipient.

## Job senders and per-channel limits (milestone 40b-2)

- `JobSender` (`Send(ctx, Job) error`) sends a whole queued job itself. `Dispatcher.WithJobSender(channel, s)` registers one; it runs before the targets, the provider and the tenant contact lookup. An error wrapping `ErrPermanent` dead-letters the job, any other error retries.
- `Dispatcher.WithMaxAttempts(channel, n)` sets one channel's attempt limit; every other channel keeps the global one. `WithDeadLetterHook(fn)` is called after a job dies.
- `ChannelCallback` (`"callback"`) marks an app callback job (`event_id` is the callback id, so `UNIQUE (event_id, channel)` makes the enqueue idempotent). It is not a routing channel: `ParseChannels` refuses it and the outbox never routes to it. The sender is `pkg/callbacks`.
- `NewGuardedClient(blockPrivate, timeout)` is the HTTP client for URLs a person configured: no redirects, no proxy, and with `blockPrivate` a connect-time refusal of loopback, private and link-local addresses. `WebhookProvider` and the callback sender both use it.

**`PostgresStore.EnqueueTx` (40b-3)** is `Enqueue` on the caller's transaction (`Execer`), so `pkg/actions` can queue a callback job in the same transaction that marks an action link used. The SQL stays here.

**`MessageDecorator` (40b-4):** `Dispatcher.WithDecorator` lets a tenant email's text be adjusted at send time only (today: the action links, by `actions.Decorator`). It runs in `tenantRequest`, after the address is read, for the email channel only; critical events are never queued, so it never touches one. The stored job's `message` is not changed. An error is retried like any send error and is stored as `decorate message: ...` (redacted like every `last_error`); a decorator must never put a link in its error.

## Slack direct messages for app users (milestone 40d-2)

- **`SlackBotProvider`** (`slack_bot_provider.go`) is a `Provider` for tenant people: `NewSlackBotProvider(token, apiURL)`, `Send` direct-messages every `req.SlackUserIDs` with `chat.postMessage` (one section block, one `actions` block of url buttons, each button with `action_id` `ap_action_<key>`, previews off). Its own client (`NewGuardedClient`, 10 s, no redirects, no proxy). Outcomes: ok; retry on 429 (`RetryAfterError`, `Retry-After` capped at an hour), 5xx, 408, network errors and Slack's transient codes; every other code or 4xx is `ErrPermanent`. Errors hold only a fixed phrase and a code of `[a-z0-9_]`; never the token, user id, URL, link or body. A value that is not a user id is refused, so the bot never posts to a channel.
- **Dispatcher:** `WithTenantSlack(provider, ActionLinker)`. A tenant job on `slack` uses it (never the workspace webhook provider); no bot or no Slack contact is permanent. The id is read from `Recipients` at send time; `ActionLinker.ActionLinks(ctx, job)` builds the buttons at send time, so no job holds a link. `process` waits the longer of `RetryAfterError.After` and the backoff.
- **Critical events never get here:** `Outbox.Enqueue` still returns 0 for them; the pipeline sends their Slack DM best-effort and in the background (`pipeline/tenant_slack.go`).

`NewSlackBotProvider` refuses, by itself, a base URL that is not https on `slack.com` or a subdomain (http(s) on `localhost` or `127.0.0.1` for tests), or that has user info, a query or a fragment. It uses `config.ValidateSlackAPIURL`, the same check as `SLACK_API_URL`, so the bot token can only go to Slack.

## Personal jobs (milestone 47d)

- `Job.IsPersonal` is true for each tenant job, and for a `default` job that names a recipient. The dispatcher finds the address through `Recipients` at the time of sending.
- A personal job never uses the workspace targets or the workspace Slack webhook. Email and Slack are the only channels.
- With `AUTH_EMAIL_VERIFICATION=required`, a console job for an unverified person becomes a dead letter: `person email is not verified` (`ErrEmailNotVerified`).
- If the person has no address, the job becomes a dead letter: `person has no email address` or `person has no slack address`. The error holds no address.
- A `default` personal job gets no action links.
- `SlackBotProvider.ByEmail` calls `users.lookupByEmail` (scope `users:read.email`). The address is in the request body, not in the URL.
- The Java dispatcher does not claim a job that names a recipient.
