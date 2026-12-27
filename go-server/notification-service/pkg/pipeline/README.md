# pipeline

Runs one event through policy, dedup, delivery and persistence.

- Returns `ErrDuplicateDelivery` when the event ID was already stored (webhook redelivery), so nothing is sent twice.
- Critical events skip dedup merging and are reserved, then delivered inline (see below); if delivery or storing the result fails, the reservation and the dedup entry are released so the retry is not suppressed.

## Reserve, then deliver (milestone 45a)

A critical event, of the console workspace or a tenant, is sent by one request at a time. `New` takes an `EventStore` (`event.Repository` plus `Reserver`), so a store that cannot reserve does not compile, and the server refuses to start with one.

1. `Lookup`: an id that is done gives `ErrDuplicateDelivery`; one being sent gives `ErrDeliveryInProgress` (the handlers answer 503 with `Retry-After: 5`, never "duplicate").
2. `Reserve`: atomically stores the event with status `sending` and a lease of `criticalLease` (2 minutes). If `Reserve` fails for any other reason (read-only database, full disk, statement timeout, rejected payload) the event is **sent anyway** (owner decision, 2026-12-27): a warn log with `event_id` only, the inline delivery as usual, then `Complete` and `Save` as best effort. If those fail, the request answers as a failed save did before 45a and the retry sends again; the duplicate guard is lost only while the database refuses writes. A failed `Lookup` still fails the request, as the duplicate check did before. `Reserve` ignores the request's cancellation and is bounded by `reserveTimeout` (5 seconds), so a cancelled request cannot leave a reservation nobody releases.
3. Send, inline. The send keeps the values of the request context, for example the request id and the trace span. It does not keep its cancellation or deadline.
   - A disconnect or `REQUEST_TIMEOUT` cannot stop an alert.
   - `criticalDeliveryTimeout` (60 seconds) limits the send and the SMTP fallback. It is shorter than `criticalLease`.
   - The delivery log row has its own 2-second context.
   - The steps before the send (`Lookup`, tenant rules, dedup) still use the request context.
4. `Complete` on success, `Release` on failure or panic, both on a fresh bounded context. A failed `Release` leaves the row until the lease passes.

A process that stops mid-send leaves a `sending` row. The first retry after the lease takes it over (logged at warn with `event_id`) and sends. A lease that passed under a live send would cost a second send, never a lost alert. Non-critical events are not reserved: `Save` replaces a stale reservation, and their delivery jobs are unique per event and channel.
- A dedup store outage fails open: the event is treated as unique.

## Delivery of non-critical events (milestone 22)

`WithOutbox` hands standard and background events to `delivery.Outbox`, which queues them for the channels they are routed to. Only events that are still `queued` after preferences and dedup are handed over, so a muted, held or merged event stays quiet. A queue failure is logged and never fails or loses the event. Critical events are still delivered inline; the outbox only logs them and never queues them.

## Tenant events (milestone 40a-4c)

`WithTenants(Tenants{Rules, Preferences, Contacts, EmailConfigured})` turns on `POST /v1/notify` events. `Handle` sends an event whose `TenantID` is not `default` to `handleTenant` (`tenant.go`); without `WithTenants` it returns `ErrTenantsNotConfigured`. Order: duplicate check (`Lookup`), tenant rules (a read failure fails the request, never "no rules"), `policy.EvaluateTenant` (the workspace's locked critical rules first), dedup with the tenant keys, then critical or `routeTenant`.

- **Critical:** handled right after policy and dedup. Never AI, never merged, never muted, delayed, budgeted, held, deferred or narrowed. The person's email is read once, the event is sent inline to that one address (never the workspace's channels or the request's or rule's channels), one direct delivery row is recorded with the tenant, `in_app` is set and the status is `sent`. No address, or no email provider (`EmailConfigured` false): in-app only, nothing sent. A send failure forgets the dedup entry, stores nothing and returns the error (the handler answers 503, so the retry delivers). A failure to store the result after a successful send is at-least-once by design: the reservation is released and the retry sends again. The provider's error is masked (`redactedError`) because it can quote the address.
- **Workspace critical rules:** only the workspace's locked critical rules apply to a tenant event, plus the tenant's own rules; an unlocked workspace critical rule is intentionally ignored. The `pipeline.Handle` span of a tenant event carries no rule name and no source (tenant free text).
- **Non-critical (`routeTenant`, first row that applies):** 1 background: held for the digest; 2 only `digest` allowed (or nothing): held; 3 muted by the person: held (even with `bypassDigest`); 4 email possible and in quiet hours: `delayed`, the email job waits in `next_attempt_at` until the window ends; 5 email possible and the person's budget used up: `budget_exceeded`; 6 email possible: `queued`; 7 no email possible but `in_app` allowed: `sent` (in-app only); 8 otherwise: held. Allowed channels are the request's (all five if it names none) narrowed by the matching rule's. In-app never counts against the budget.
- **Layer 2:** the built-in heuristic only, for adaptive standard events without `bypassDigest`. A model configured with `WithClassifier` is never given a tenant event. Workspace tuning, overrides and preferences never apply.
- `bypassDigest` (payload or rule) lifts a background event to standard and skips the classifier; it never makes an event critical. `priorityHint` is only a payload value.
- `ProcessPending` and `ReleaseDelayed` return `ErrTenantEvent`: a tenant event is decided once, at ingest, and never waits for the worker. Held events are `digest` or `budget_exceeded` with tenant and recipient, so the workspace list and digest never see them.
- **Action links (40b-4):** `Tenants.Links` (a `TenantLinks`, pure and with no I/O) adds an `Actions` block to the body of a critical event's inline email; queued emails get theirs at send time from the dispatcher. `handleTenant` first stamps `evt.CreatedAt` (`Tenants.Now`, default `time.Now`, truncated to microseconds) so the token made before the event is saved equals the one made from the stored row. `criticalBody` guards the call: a panic, or an empty answer, sends the app's own text, and nothing about a link is logged. A critical event with no links configured is delivered exactly as before. `tenant_links_test.go` proves a failing or missing link maker never stops the inline send.
- Logs carry `event_id`, `attention_class` and `decision_status` only; ids, titles, bodies, addresses and links never.

The attention worker (milestone 29): `Handle` can defer the attention step with `WithAsyncAttention`; `ProcessPending` and `ReleaseDelayed` finish it for a worker (`pkg/attention/worker.go`). `WithBudget` caps standard interruptions. A critical event is never deferred, budgeted or released by either path.

## Slack direct messages (milestone 40d-2)

`Tenants.Slack` (a `TenantSlack`, in practice the `delivery.SlackBotProvider`; the pipeline never imports a provider) and `Tenants.SlackLinks` turn the `slack` channel on for app people. Standard events: `routeTenant` queues one job per possible channel (`email`, `slack`), with one budget count and the same quiet hours; Slack is possible when the bot is set, the request and rule allow `slack` and the person has a Slack id. **Critical events:** `deliverTenantCriticalEmail` is exactly the old inline email path; only after it succeeds `sendCriticalSlack` (`tenant_slack.go`) builds the buttons (guarded) and sends the DM on its own goroutine with a 10 s context detached from the request, reads the Slack id there, logs a failure redacted and records it as a dead direct delivery on channel `slack`. It never returns an error, never queues, and cannot delay the email or the answer; `WaitBackground` waits for these sends. Tests: `tenant_slack_test.go` (a blocked, failing, panicking, timing-out Slack never delays or fails a critical event; a failed email sends no Slack; no model or budget call).

**Hardening (40d-2).** The critical Slack DM starts only after `eventRepo.Complete` succeeded (a failed one sends no Slack message; the inline email is unchanged). At most `maxCriticalSlackSends` (16) run at once; extra ones are skipped with a count-only warning. The delivery-log row of the DM is written on a fresh 5-second context, so a Slack call that used its whole timeout still leaves its failure record. `WaitBackgroundFor(timeout)` drains the sends at shutdown and returns how many were left.
