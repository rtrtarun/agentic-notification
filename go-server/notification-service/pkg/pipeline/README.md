# pipeline

Runs one event through policy, dedup, delivery and persistence.

- Returns `ErrDuplicateDelivery` when the event ID was already stored (webhook redelivery), so nothing is sent twice.
- Critical events skip dedup merging and are delivered before being stored; if delivery or saving fails the dedup entry is released so the retry is not suppressed.
- A dedup store outage fails open: the event is treated as unique.

## Delivery of non-critical events (milestone 22)

`WithOutbox` hands standard and background events to `delivery.Outbox`, which queues them for the channels they are routed to. Only events that are still `queued` after preferences and dedup are handed over, so a muted, held or merged event stays quiet. A queue failure is logged and never fails or loses the event. Critical events are still delivered inline; the outbox only logs them and never queues them.

## Tenant events (milestone 40a-4c)

`WithTenants(Tenants{Rules, Preferences, Contacts, EmailConfigured})` turns on `POST /v1/notify` events. `Handle` sends an event whose `TenantID` is not `default` to `handleTenant` (`tenant.go`); without `WithTenants` it returns `ErrTenantsNotConfigured`. Order: duplicate check, tenant rules (a read failure fails the request, never "no rules"), `policy.EvaluateTenant` (the workspace's locked critical rules first), dedup with the tenant keys, then critical or `routeTenant`.

- **Critical:** handled right after policy and dedup. Never AI, never merged, never muted, delayed, budgeted, held, deferred or narrowed. The person's email is read once, the event is sent inline to that one address (never the workspace's channels or the request's or rule's channels), one direct delivery row is recorded with the tenant, `in_app` is set and the status is `sent`. No address, or no email provider (`EmailConfigured` false): in-app only, nothing sent. A send failure forgets the dedup entry, stores nothing and returns the error (the handler answers 503, so the retry delivers). A save failure after a successful send is at-least-once by design: the retry sends again. The provider's error is masked (`redactedError`) because it can quote the address.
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

**Hardening (40d-2).** The critical Slack DM starts only after `eventRepo.Save` succeeded (a failed Save sends no Slack message; the inline email is unchanged). At most `maxCriticalSlackSends` (16) run at once; extra ones are skipped with a count-only warning. The delivery-log row of the DM is written on a fresh 5-second context, so a Slack call that used its whole timeout still leaves its failure record. `WaitBackgroundFor(timeout)` drains the sends at shutdown and returns how many were left.

## Metrics (milestone 42a)

`WithRecorder(Recorder)` counts. It never decides.

- `Decided`: once for each decision that `Handle` returns. Not for a redelivery or an error.
- `BudgetChecked`: for each budget check. Never for a critical event.
- `InlineDelivered`: for each finished inline delivery of a critical event. This includes the background Slack message of a tenant critical event. A failed read of the person's Slack id counts as a failed delivery.

The calls are in memory. Each call comes after the delivery or decision that it reports. `recorder_test.go` proves that a critical event is delivered and stored in the same way, with or without the recorder.
