# pipeline

Runs one event through policy, dedup, delivery and persistence.

- Returns `ErrDuplicateDelivery` when the event ID was already stored (webhook redelivery), so nothing is sent twice.
- Critical events skip dedup merging. They are reserved, then sent inline (see below). If the send or the storing of the result fails, the service releases the reservation and the dedup entry. The retry is then not suppressed.

## Reserve, then deliver (milestone 45a)

Only one request at a time sends a critical event. This applies to console events and to tenant events. `New` takes an `EventStore` (`event.Repository` plus `Reserver`). A store without the reservation methods does not compile. The server refuses to start with such a store.

1. `Lookup`. A done id gives `ErrDuplicateDelivery`. An id that is being sent gives `ErrDeliveryInProgress`. The handlers answer `503` with `Retry-After: 5`. They never answer "duplicate" for it.
2. `Reserve`. The store writes the event with status `sending` and a lease of `criticalLease` (2 minutes), in one atomic step. `Reserve` ignores the request cancellation. It is bounded by `reserveTimeout` (5 seconds) with `boundedCall`: the wait ends at the limit, also for a driver that ignores its context. The call gets `Event.Clone`, and the store rolls back a reservation that the caller abandoned (decision A5). So a cancelled request cannot leave a reservation that nobody releases.
3. Send, inline. The send keeps the values of the request context, for example the request id and the trace span. It does not keep its cancellation or deadline.
   - A disconnect or `REQUEST_TIMEOUT` cannot stop an alert.
   - `criticalDeliveryTimeout` (60 seconds) limits the send and the SMTP fallback. It is shorter than `criticalLease`.
   - Novu and all its recipients share the time before the last 15 seconds (`delivery.SMTPReserve`). A hanging Novu cannot stop SMTP.
   - If Novu fails for some recipients only, SMTP sends to all recipients. A recipient that Novu accepted can get a second email. No alert is lost.
   - The delivery log row has its own 2-second context.
   - The steps before the send (`Lookup`, tenant rules, dedup) still use the request context. A disconnect during the tenant rules read stops the request. A disconnect during `Lookup` does not stop a critical console event.
4. `Complete` on success, `Release` on failure or panic, both on a fresh bounded context. A failed `Release` leaves the row until the lease passes.

If `Reserve` fails for another reason, the event is **sent anyway** (owner decision, 2026-12-27). Other reasons are a read-only database, a full disk, a statement timeout or a rejected payload. The service writes a warn log with `event_id` only, sends the event inline. Then it runs `Save` and `Complete`, in this order, as best effort. A reservation that commits late thus does not stay `sending`. If those fail, the request answers as a failed save did before 45a, and the retry sends again. The duplicate guard is lost only while the database refuses writes.

`Lookup` is bounded by `lookupTimeout` (5 seconds) with `boundedCall` (decision A6). If it fails or gives no answer (owner decision A1, 2026-12-28):

- A `critical` event goes on to `Reserve`. The reservation refuses a repeat. The service writes a warn log with `event_id` only.
- Any other event fails the request. The service sends nothing and stores nothing.

The service runs policy before it decides, because policy gives the class. A tenant event also needs its tenant rules. If that read fails, the request fails for each class. The time limit uses the request context, and the `lib/pq` driver stops a read only when the database server obeys the cancel request.

A process that stops during a send leaves a `sending` row. The first retry after the lease takes over the row. The service logs the takeover at warn, with `event_id`, and sends the event. If a lease passed during a live send, the event would be sent twice. It would never be lost. Non-critical events are not reserved. `Save` replaces a stale reservation. Their delivery jobs are unique per event and channel.
- A dedup store outage fails open: the event is treated as unique.

## Delivery of non-critical events (milestone 22)

`WithOutbox` hands standard and background events to `delivery.Outbox`, which queues them for the channels they are routed to. Only events that are still `queued` after preferences and dedup are handed over, so a muted, held or merged event stays quiet. A queue failure is logged and never fails or loses the event. Critical events are still delivered inline; the outbox only logs them and never queues them.

## Tenant events (milestone 40a-4c)

`WithTenants(Tenants{Rules, Preferences, Contacts, EmailConfigured})` turns on `POST /v1/notify` events. `Handle` sends an event whose `TenantID` is not `default` to `handleTenant` (`tenant.go`). Without `WithTenants`, `Handle` returns `ErrTenantsNotConfigured`. The order is: duplicate check (`Lookup`); tenant rules (a read failure fails the request, never "no rules"); `policy.EvaluateTenant` (the workspace's locked critical rules first); dedup with the tenant keys; then critical or `routeTenant`.

- **Critical:** handled right after policy and dedup. The event never goes to AI, and it is never merged, muted, delayed, budgeted, held, deferred or narrowed. The service reads the person's email once, and sends the event inline to that one address. It never uses the workspace's channels, the request's channels or a rule's channels. It records one direct delivery row with the tenant, and it sets `in_app` and the status `sent`. With no address, or with no email provider (`EmailConfigured` false), the event is in-app only. Nothing is sent.
- **Critical failures:** a send failure forgets the dedup entry, stores nothing and returns the error. The handler answers 503, so the retry sends. A failure to store the result after a successful send is at-least-once by design: the service releases the reservation, and the retry sends again. The service masks the provider's error (`redactedError`), because it can quote the address.
- **Workspace critical rules:** only the workspace's locked critical rules apply to a tenant event, plus the tenant's own rules; an unlocked workspace critical rule is intentionally ignored. The `pipeline.Handle` span of a tenant event carries no rule name and no source (tenant free text).
- **Non-critical (`routeTenant`, first row that applies):** 1 background: held for the digest; 2 only `digest` allowed (or nothing): held; 3 muted by the person: held (even with `bypassDigest`); 4 email possible and in quiet hours: `delayed`, the email job waits in `next_attempt_at` until the window ends; 5 email possible and the person's budget used up: `budget_exceeded`; 6 email possible: `queued`; 7 no email possible but `in_app` allowed: `sent` (in-app only); 8 otherwise: held. Allowed channels are the request's (all five if it names none) narrowed by the matching rule's. In-app never counts against the budget.
- **Layer 2:** the built-in heuristic only, for adaptive standard events without `bypassDigest`. A model configured with `WithClassifier` is never given a tenant event. Workspace tuning, overrides and preferences never apply.

`Handle` sends an event of a hosted workspace (tenant `~...`, `event.IsHostedTenant`) to `handleHosted` (`hosted.go`, MVP step 4). The order is: duplicate check, `policy.EvaluateHosted`, dedup with the hosted keys, the heuristic (it only lowers an adaptive standard event), save. Each event that is not merged is in-app: critical and standard as `sent`, background as `digest`. No channel, outbox, stream, budget, preferences or model. A save failure forgets the dedup entry.
- `bypassDigest` (payload or rule) lifts a background event to standard and skips the classifier; it never makes an event critical. `priorityHint` is only a payload value.
- `ProcessPending` and `ReleaseDelayed` return `ErrTenantEvent`: a tenant event is decided once, at ingest, and never waits for the worker. Held events are `digest` or `budget_exceeded` with tenant and recipient, so the workspace list and digest never see them.
- **Action links (40b-4):** `Tenants.Links` (a `TenantLinks`, pure and with no I/O) adds an `Actions` block to the body of a critical event's inline email; queued emails get theirs at send time from the dispatcher. `handleTenant` first stamps `evt.CreatedAt` (`Tenants.Now`, default `time.Now`, truncated to microseconds) so the token made before the event is saved equals the one made from the stored row. `criticalBody` guards the call: a panic, or an empty answer, sends the app's own text, and nothing about a link is logged. A critical event with no links configured is delivered exactly as before. `tenant_links_test.go` proves a failing or missing link maker never stops the inline send.
- Logs carry `event_id`, `attention_class` and `decision_status` only; ids, titles, bodies, addresses and links never.

The attention worker (milestone 29): `Handle` can defer the attention step with `WithAsyncAttention`; `ProcessPending` and `ReleaseDelayed` finish it for a worker (`pkg/attention/worker.go`). `WithBudget` caps standard interruptions. A critical event is never deferred, budgeted or released by either path.

## Slack direct messages (milestone 40d-2)

`Tenants.Slack` (a `TenantSlack`, in practice the `delivery.SlackBotProvider`; the pipeline never imports a provider) and `Tenants.SlackLinks` turn the `slack` channel on for app people. Standard events: `routeTenant` queues one job per possible channel (`email`, `slack`), with one budget count and the same quiet hours; Slack is possible when the bot is set, the request and rule allow `slack` and the person has a Slack id. **Critical events:** `deliverTenantCriticalEmail` is exactly the old inline email path; only after it succeeds `sendCriticalSlack` (`tenant_slack.go`) builds the buttons (guarded) and sends the DM on its own goroutine with a 10 s context detached from the request, reads the Slack id there, logs a failure redacted and records it as a dead direct delivery on channel `slack`. It never returns an error, never queues, and cannot delay the email or the answer; `WaitBackground` waits for these sends. Tests: `tenant_slack_test.go` (a blocked, failing, panicking, timing-out Slack never delays or fails a critical event; a failed email sends no Slack; no model or budget call).

**Hardening (40d-2).** The critical Slack DM starts only after `eventRepo.Complete` succeeded. A failed `Complete` sends no Slack message. The inline email is unchanged. At most `maxCriticalSlackSends` (16) run at once. Extra ones are skipped, and the service logs a warning with a count only. The service writes the delivery-log row of the DM on a fresh 5-second context. So a Slack call that used its whole timeout still leaves its failure record. `WaitBackgroundFor(timeout)` drains the sends at shutdown and returns how many were left.

## Metrics (milestone 42a)

`WithRecorder(Recorder)` counts. It never decides.

- `Decided`: once for each decision that `Handle` returns. Not for a redelivery or an error.
- `BudgetChecked`: for each budget check. Never for a critical event.
- `InlineDelivered`: for each finished inline delivery of a critical event. This includes the background Slack message of a tenant critical event. A failed read of the person's Slack id counts as a failed delivery.

The calls are in memory. Each call comes after the delivery or decision that it reports. `recorder_test.go` proves that a critical event is delivered and stored in the same way, with or without the recorder.
