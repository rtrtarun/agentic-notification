# Flows

This page describes each flow of the platform, step by step. Each flow gives the trigger, the steps, the result and the failure behaviour. The [LLD](lld.md) gives the internal design of each part.

## Contents

| Group | Flows |
|---|---|
| Events in | [1 GitHub webhook](#1-github-webhook-to-decision), [2 Agent step](#2-agent-step-and-trace), [3 Direct notification](#3-direct-notification-post-notify), [4 MCP tool](#4-mcp-tool-call) |
| Decide and send | [5 Critical event](#5-critical-event), [6 Queued delivery](#6-queued-delivery-and-retries), [7 Attention worker](#7-attention-worker-and-quiet-hours), [8 Digest](#8-digest) |
| Feedback and learning | [9 Feedback and overrides](#9-feedback-and-overrides), [10 Rule suggestions](#10-rule-suggestions), [11 Score tuning](#11-score-tuning) |
| Console | [12 Sign-in](#12-sign-in-sessions-and-csrf), [13 Sign-up approval](#13-sign-up-with-approval), [14 Single sign-on](#14-single-sign-on-openid-connect), [15 Inbox and live updates](#15-inbox-and-live-updates), [16 Rule change and dry run](#16-rule-change-and-dry-run) |
| App integrations (`/v1/`) | [17 Tenant set-up](#17-tenant-set-up), [18 App notification](#18-app-notification-post-v1notify), [19 Action link](#19-action-link-click-and-callback), [20 Slack direct message](#20-slack-direct-message), [21 In-app feed](#21-in-app-feed), [22 App feedback and report](#22-app-feedback-and-report), [23 App learning suggestion](#23-app-learning-suggestion) |
| Operation | [24 Start and stop](#24-start-and-stop), [25 Retention](#25-retention), [26 API reference](#26-api-reference) |

---

## 1. GitHub webhook to decision

**Trigger.** GitHub sends `POST /webhooks/github`.

```mermaid
sequenceDiagram
    autonumber
    participant GH as GitHub
    participant MW as Middleware
    participant H as Handler
    participant P as Pipeline
    participant DB as Event store
    participant D as Delivery
    GH->>MW: POST with X-Hub-Signature-256, X-GitHub-Event, X-GitHub-Delivery
    MW->>MW: body limit, HMAC check in constant time
    alt no secret, or bad signature
        MW-->>GH: 503 or 401
    else signature correct
        MW->>H: request, with the timeout
        H->>H: make the event (id = github-event-delivery)
        H->>P: Handle(event)
        P->>DB: Exists(id)?
        alt id stored
            P-->>GH: 200 duplicate (nothing sent)
        else new
            P->>P: rules, dedup, then critical or attend
            opt critical
                P->>D: send on all channels at the same time
            end
            P->>DB: Save
            P-->>GH: 202 with the class and status
        end
    end
```

**Steps.**

1. The middleware reads the raw body, to a maximum of `MAX_BODY_BYTES`.
2. The middleware calculates HMAC SHA-256 with `GITHUB_WEBHOOK_SECRET`. It compares the result in constant time.
3. The handler makes an event. The event id contains the GitHub delivery id.
4. The pipeline checks the id. A redelivery answers `200` with status `duplicate`. A critical event that is still being sent by another request answers `503` with `Retry-After: 5`, and nothing is sent.
5. The pipeline applies the rules, dedup and the attention steps ([LLD 4.1](lld.md#41-workspace-path)).
6. The pipeline saves the event. The stream tells the open consoles to refresh.

**Failure.** If a channel of a critical event fails, or the save fails, the service releases the dedup key. It answers `500`. GitHub does not redeliver the webhook automatically. An operator redelivers it ([runbook](../runbook.md#redeliver-a-failed-github-webhook)). The service processes the redelivery as a new event.

The service reserves a critical event as `sending` before it sends the event. If a channel fails, the service deletes the reservation. If the database refuses the reservation, the service sends the event anyway. It then saves the event if it can. If the process stops during the send, the reservation expires after 2 minutes. The next delivery then sends the event.

## 2. Agent step and trace

**Trigger.** An agent, the Python SDK or the MCP tool `publish_event` sends `POST /api/events`.

1. `agentevents.Normalize` checks the event type, the ids, the step kind, the telemetry numbers and the sizes.
2. The agent's `severity` goes into the payload. It does not set the class. Only the rules set the class.
3. The pipeline decides the step as it decides a webhook.
4. `GET /api/traces` groups the steps that have the same `traceId` into runs.
5. `GET /api/traces/{id}` gives the ordered steps. The depth comes from `parentEventId`. The totals are duration, tokens, cost, retries and failures.

**Result.** The console Traces screen shows each run, with the decision of each step.

## 3. Direct notification (`POST /notify`)

**Trigger.** A caller with the API key sends a message for named recipients.

1. `ValidatingService` checks the request:
    - The title is one line, with a maximum of 200 characters.
    - Each webhook URL is `https`, and its host is on `NOTIFY_ALLOWED_WEBHOOK_HOSTS`.
    - Each email address is a plain address. If `NOTIFY_ALLOWED_EMAIL_DOMAINS` is set, the domain must be on it.
2. `MultiProvider` sends on all channels at the same time.
3. The webhook client refuses private addresses when it opens the connection. It does not follow redirects.
4. The service answers `202`. If all channels fail, it answers `500` with a general message.

This route does not go through the rules. Use it for messages that a caller has already decided to send.

## 4. MCP tool call

**Trigger.** An AI client calls a tool through `cmd/mcp-server` (stdio) or `POST /api/mcp`.

1. The MCP server reads one JSON-RPC 2.0 message.
2. It checks the arguments. A wrong argument gets a plain message, for example `unknown argument "x"`.
3. It runs the tool: `publish_event`, `get_recent_events`, `notify_user` or `explain_decision`.
4. `cmd/mcp-server` calls the REST API with `AGENTPULSE_API_KEY`. `POST /api/mcp` calls the service directly.

Both paths use one dispatcher, so the tools are the same.

---

## 5. Critical event

**Trigger.** A rule gives the class `critical`. For example, the locked rule `github-security-advisory`.

```mermaid
flowchart LR
    A["Rule: critical"] --> B["Dedup: tag a thread,<br/>never merge"]
    B --> C["Send now on every<br/>configured channel"]
    C --> D{"all sent?"}
    D -- yes --> E["status sent, save"]
    D -- no --> F["release dedup key,<br/>error to the caller"]
```

1. The rule sets `critical`. The pipeline does not call the classifier.
2. Dedup gives a key and a thread. The pipeline does not merge the event.
3. The pipeline skips overrides, preferences, quiet hours, the budget and the worker.
4. `deliverCritical` sends through all configured channels at the same time.
5. If each channel accepts the message, the status is `sent`. If one channel fails, the delivery fails and the caller gets an error. The sender then sends the event again.
6. The service writes a direct row to the delivery log. It never queues a critical event.

**Tenant critical event.** The service reads the person's email and sends to that one address. A Slack direct message follows in the background. See [flow 18](#18-app-notification-post-v1notify).

## 6. Queued delivery and retries

**Trigger.** An event that is not critical gets the status `queued`.

```mermaid
sequenceDiagram
    autonumber
    participant P as Pipeline
    participant O as Outbox
    participant Q as delivery_jobs
    participant W as Dispatcher
    participant X as Provider
    P->>O: Enqueue(event)
    O->>Q: one job for each routed, configured channel
    loop every 2 s
        W->>Q: Claim 20 due jobs (SKIP LOCKED, lease 2 min)
        W->>W: read the target now (address or URL)
        W->>X: Send
        alt accepted
            W->>Q: Complete (sent)
        else temporary error
            W->>Q: Fail, retry after 30 s doubled (max 1 h)
        else permanent error or attempt 5
            W->>Q: Fail (dead)
        end
    end
```

1. The outbox makes one job for each channel in the route. `NOTIFY_STANDARD_CHANNELS` and `NOTIFY_BACKGROUND_CHANNELS` give the routes. A rule's `channels` replace them for that rule.
2. A job contains the text. It does not contain the target. The dispatcher reads the address or the URL when it sends.
3. The dispatcher claims jobs with a lease. If a replica stops, the lease ends and a different replica claims the job.
4. A temporary error schedules a retry. The wait starts at 30 seconds and doubles, to a maximum of 1 hour.
5. After 5 attempts, or after a permanent error, the job is `dead`.
6. An admin can send a dead workspace job again: `POST /api/deliveries/{id}/retry`.
7. SMS has a daily limit for each UTC day (`SMS_DAILY_LIMIT`). A job over the limit is `dead`. It does not wait.

**Tenant jobs.** The dispatcher claims them only if it has the contact directory. It reads the person's address at send time. If the person has no address, the job is dead.

## 7. Attention worker and quiet hours

**Trigger.** The worker runs each `ATTENTION_WORKER_INTERVAL` (2 s).

1. The worker claims pending events (`ClaimPending`). An event is pending only when `ATTENTION_ASYNC=true`.
2. For each pending event, it runs the attention steps: classify, overrides and preferences, budget.
3. The worker reads delayed events (`ListDelayed`).
4. For each delayed event, it checks the quiet hours again. If the window ended, the event becomes `queued` and its jobs go in the queue.
5. The worker refuses critical events and tenant events. Those never wait for the worker.

## 8. Digest

**Trigger.** The scheduler runs each `ATTENTION_DIGEST_EVERY`, or a person sends `POST /api/digests/generate`. One replica takes the `digest:workspace` lease and makes the digest. A second request answers `409`.

1. The generator selects the events since the last digest. The status must be `digest`, `delayed` or `budget_exceeded`.
2. It never selects a critical event or a merged duplicate.
3. It groups the events by repository and source. It selects a maximum of three highlights.
4. The heuristic writes the summary. If a model is set, the model writes it, with the heuristic as a fallback.
5. The generator stores the digest. If `NOTIFY_DIGEST_CHANNELS` is set, the outbox sends it.
6. With `?scope=me`, a person makes a digest from their own preferences.

---

## 9. Feedback and overrides

**Trigger.** A person acts on a notification in the console. The console sends `POST /feedback`.

1. `feedback.Service.Record` checks the action: `opened`, `dismissed`, `undo`, `always`, `never` or `reply`.
2. It finds the event. It copies the source, the event type and the repository to the feedback row.
3. `always` or `never` makes an override, with the scope `type`, `repository` or `source`.
4. If `OVERRIDES_ADMIN_ONLY=true` and the person is not an admin, the service keeps the signal only.
5. The service refuses `never` on a critical event.
6. `undo` removes the override that the person's last `always` or `never` made.

**Effect.** The pipeline reads the override for the next event. "Never" sends it to the digest. "Always" keeps it deliverable, and the preferences do not apply. An override never applies to a critical event.

## 10. Rule suggestions

**Trigger.** An admin opens the Learning screen. The service calls `learning.Service.Review`.

1. The service reads the recent feedback, to `LEARNING_LOOKBACK` (30 days).
2. Five or more `dismissed` or `never` signals, with no positive signal, suggest that the rule is made quieter.
3. Two or more `always` signals on a background rule, with no negative signal, suggest promotion.
4. The service ignores feedback about critical events. It never makes a suggestion for a locked, disabled or critical rule.
5. The admin applies or dismisses each suggestion. `Apply` checks the guardrail again.

## 11. Score tuning

**Trigger.** An admin sends `POST /api/learning/runs`, or `LEARNING_TRAIN_EVERY` starts a run.

```mermaid
flowchart LR
    R["Run: read feedback,<br/>events, rules"] --> W["Weight by age<br/>(half-life 14 days)"]
    W --> O["offset = round(max x (P - N) / (P + N + 2))<br/>clamped to +/- 20"]
    O --> G{"guardrail:<br/>critical or locked?"}
    G -- yes --> X["no proposal"]
    G -- no --> PR["proposed, with<br/>evidence and impact"]
    PR --> A{"admin"}
    A -- approve --> ACT["active, new version,<br/>snapshot refreshed"]
    A -- reject --> REJ["rejected"]
    ACT -- retire --> RET["retired"]
```

1. The run reads feedback about delivered, non-critical events in the lookback.
2. It weights each signal by age. It caps the influence of each person.
3. It needs `LEARNING_MIN_SIGNALS` signals from `LEARNING_MIN_PEOPLE` people.
4. It saves one proposal for each source and event type, with an impact estimate.
5. Only an admin's approval makes a proposal `active`.
6. The heuristic reads an in-memory snapshot. If the snapshot is older than 5 minutes, the heuristic ignores it.

Only one run can run at a time across all services on the database.

---

## 12. Sign-in, sessions and CSRF

**Trigger.** A person signs in on the console.

```mermaid
sequenceDiagram
    autonumber
    actor U as Person
    participant C as Console
    participant S as Service
    U->>C: email and password
    C->>S: POST /api/auth/login
    S->>S: lock-out check, argon2id check
    alt wrong, unknown, disabled or SSO-only
        S-->>C: 401 (one message for all cases)
    else pending or rejected
        S-->>C: 403 with code pending or rejected
    else correct
        S->>S: make a session, store SHA-256 of the token
        S-->>C: 200, cookie attn_session, CSRF token
    end
    C->>S: PUT /api/rules/x with cookie and X-CSRF-Token
    S->>S: check the session and the CSRF token
```

1. The service locks an account after 5 failures in 15 minutes. It locks an address after 25.
2. An unknown email takes the same time as a known one, because the service checks a dummy hash.
3. The session lasts `AUTH_SESSION_TTL` (12 hours).
4. Each change (`POST`, `PUT`, `PATCH`, `DELETE`) with a session must have `X-CSRF-Token`.
5. `POST /api/auth/logout` deletes the session.
6. A password change or a disabled account ends all sessions of that person.
7. The audit log records each sign-in, each failure and each change to an account.

## 13. Sign-up with approval

**Trigger.** `AUTH_SIGNUP=approval`, and a person sends `POST /api/auth/signup`.

1. The service makes the account with the status `pending`.
2. The person cannot sign in. Sign-in answers `403` with the code `pending`.
3. An admin opens the Users screen. The admin approves or rejects the account (`PATCH /api/users/{id}`).
4. An approved account is `active`. A rejected account gets `403` with the code `rejected`.

## 14. Single sign-on (OpenID Connect)

**Trigger.** A person selects the single sign-on button. The Go and Java services do the same steps.

1. `GET /api/auth/oidc/start` makes the state, the nonce and a PKCE verifier. A signed cookie holds them.
2. The service sends the browser to the identity provider.
3. The provider sends the browser to `GET /api/auth/oidc/callback` with a code.
4. The service exchanges the code. It checks the RS256 signature, the issuer, the audience, the expiry and the nonce.
5. The service finds the account by issuer and subject. If there is no link, the ID token must have `email_verified` set to the boolean `true`. The service then links the account by email. If that account has a password, the service first removes the password and ends all sessions of the account, and writes the audit line `sso.linked`. Or it makes a new account, if the domain is on `OIDC_ALLOWED_DOMAINS`.
6. The service makes a session and sends the browser to `CONSOLE_URL`.

A maximum of four callbacks can wait for the provider at the same time. The next one gets `503` with `Retry-After`. A start takes a place only when it must fetch the discovery document. After that, the service keeps the document and a start needs no place.

Set `AUTH_SECRET` when you use single sign-on. If you do not set it, a sign-in fails after a restart or on a different replica.

## 15. Inbox and live updates

**Trigger.** A person opens the console.

1. The console reads `GET /api/notifications` with filters and a cursor.
2. The console opens `GET /api/stream` (server-sent events) with `fetch`. The key goes in a header, not in the URL.
3. When an event arrives, the stream sends a short message with no content. The console reads the API again.
4. The person reads, archives, snoozes, acknowledges, resolves, deletes or changes the priority.
5. These actions change `notification_state` and `event_trail`. They never change the event or its decision.
6. A critical notification always shows as critical. A person cannot lower it.

## 16. Rule change and dry run

**Trigger.** An admin changes a rule on the Rules screen.

1. Any signed-in person can send `POST /api/rules/test` with a sample event. The service shows each rule and the rule that decided. It changes nothing.
2. An admin sends `POST`, `PUT` or `DELETE` on `/api/rules`. A locked rule cannot be changed, disabled or deleted.
3. `rules.Service` stores the full list in one transaction.
4. The service gives the new list to the engine. The next event uses it. A restart is not necessary.
5. Each other replica reads the list at its next reload (`CONFIG_REFRESH_INTERVAL`) and applies it. It ignores a list that removes or changes a locked rule.
5. Locked rules always run first, also after `POST /api/rules/reorder`.

---

## 17. Tenant set-up

**Trigger.** An app (for example Taskify) prepares to send notifications. All calls use the API key.

1. Set the contact of each person: `PUT /v1/tenants/{tenantId}/users/{userId}/contact` with `email`, `slackUserId` or `phone`.
2. Optional: set the person's quiet hours and muted event types: `PUT .../preferences`.
3. Optional: add rules: `POST /v1/rules`. A critical rule needs a real condition in each entry.
4. Optional: set the callback URL: `PUT /v1/tenants/{tenantId}/callback`. The host must be on `ACTIONS_CALLBACK_ALLOWED_HOSTS`.

The service refuses the tenant `default`. Each `PUT` replaces the whole object.

## 18. App notification (`POST /v1/notify`)

**Trigger.** The app sends one notification for one person.

```mermaid
flowchart TD
    A["POST /v1/notify"] --> B{"valid?"}
    B -- no --> E400["400 names the field"]
    B -- yes --> C["id = n- + SHA-256(tenant, key)<br/>lock the key"]
    C --> D{"id stored?"}
    D -- yes --> E200["200 duplicate, stored class and status"]
    D -- no --> F["locked workspace critical rules,<br/>then the tenant's rules"]
    F --> G["dedup with tenant keys"]
    G --> H{"critical?"}
    H -- yes --> I["read email, send inline to one address,<br/>in-app, status sent"]
    I -- send fails --> E503["release dedup, store nothing,<br/>503 Retry-After 5"]
    I -- sent --> SL["Slack DM in the background"]
    H -- no --> J["heuristic only; mute, quiet hours,<br/>budget for the person; narrow channels"]
    J --> K["queued, delayed, in-app only, or held"]
    SL --> L["save"]
    K --> L
    L --> E202["202 id, attentionClass, decisionStatus"]
```

1. `appnotify` checks each field. It does not trim or change a value. It names the first bad field.
2. The event id comes from the tenant and the idempotency key. A repeat gets the first answer.
3. Requests with the same key, in one process, wait for each other.
4. The pipeline runs the tenant path ([LLD 4.2](lld.md#42-tenant-path)).
5. For a queued email, the dispatcher reads the address and adds the action links at send time.

**Failure.** Each failure that is not a bad request answers `503` with `Retry-After: 5`. The app retries with the same key.

## 19. Action link click and callback

**Trigger.** A person selects an action link in an email, a Slack message or the in-app feed.

```mermaid
sequenceDiagram
    autonumber
    actor U as Person
    participant S as Service
    participant DB as PostgreSQL
    participant W as Dispatcher
    participant A as App
    U->>S: GET /v1/actions/{token}
    S->>S: verify the signature, then the expiry
    S-->>U: page with the action and a form (no change)
    U->>S: POST /v1/actions/{token} with csrf
    S->>DB: one transaction: mark used, queue callback, record signal
    S-->>U: "Done" page
    W->>A: POST callback, signed, with X-AgentPulse-Timestamp
    A-->>W: 2xx
```

1. `GET` shows a confirmation page. It changes nothing, so link scanners cannot act.
2. `POST` checks the token, the CSRF value, the notification and the readiness.
3. If `ACTIONS_CALLBACK_SECRET` is not set, or the tenant has no callback URL, the service answers `503`. The link stays unused.
4. One transaction marks the token used, queues the callback job and records the feedback signal.
5. A second `POST` shows "already done". It writes nothing.
6. The dispatcher posts the callback. It retries 12 times in about 5 hours. The `callbackId` stays the same.

**App side.** Check the signature. Process each `callbackId` one time. Refuse a timestamp older than 5 minutes.

## 20. Slack direct message

**Trigger.** `SLACK_BOT_TOKEN` is set, `slack` is allowed and the person has a `slackUserId`.

1. **Standard event.** `routeTenant` queues one Slack job next to the email job. The budget counts one interruption.
2. The dispatcher reads the Slack id at send time. It adds the link buttons at send time.
3. Slack `429` waits for `Retry-After`. Slack `5xx` retries. Other errors are permanent.
4. **Critical event.** The service sends the email first, inline. After the save, it sends the Slack message in the background with a 10-second timeout.
5. A Slack failure never delays or fails the critical email.

## 21. In-app feed

**Trigger.** The app sends `GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed`.

1. The service checks the tenant, the user, `limit` (1 to 100) and `cursor`.
2. It reads the person's in-app events, newest first.
3. It leaves out merged duplicates. It shows held, delayed and queued items with their status.
4. Each item has its action links, if `ACTIONS_PUBLIC_BASE_URL` is set.
5. The feed stores no read state. The app sends `opened` feedback.

## 22. App feedback and report

**Trigger.** The app sends `POST /v1/feedback`, and later `GET /v1/analytics/feedback`.

1. The signal is `opened`, `acted`, `dismissed`, `snoozed` or `muted`. `snoozed` needs `snoozeDuration`.
2. With `notificationId`, the service finds the notification of that tenant and person.
3. With only `taskId`, it finds the person's latest notification for that task.
4. With `idempotencyKey`, a retry stores nothing new.
5. The signal changes nothing else. `muted` does not make a preference.
6. The report counts delivered, acted, dismissed, muted and snoozed notifications for each event type and label.

## 23. App learning suggestion

**Trigger.** The app sends `POST /v1/learning/suggestions`.

1. The service checks the guardrail. If a locked or critical rule covers the pattern, it answers `403`.
2. It stores the suggestion as `PENDING_APPROVAL`. The app's evidence is stored as a claim.
3. The service counts its own evidence from the stored feedback when it lists the suggestion.
4. The app's admin approves, rejects or retires it: `POST .../{id}/decision`.
5. An approved suggestion changes the heuristic score of that tenant's non-critical events only.

---

## 24. Start and stop

**Start.**

1. Read and check all settings. A bad value stops the start, with the name of the setting.
2. Connect to PostgreSQL. Run the migrations under the advisory lock. Then build the missing indexes of the large tables.
3. Connect to Redis, if it is set. If Redis is unreachable, the start fails.
4. Load the rules. Make all services ([LLD 2](lld.md#2-composition-root)).
5. Start the HTTP server, the dispatcher, the worker, the retention loop and the schedules.

**Stop (SIGINT or SIGTERM).**

1. Stop new connections. Let current requests end, for a maximum of 10 seconds.
2. End all streams.
3. Wait a maximum of 10 seconds for background Slack sends of critical events.
4. Send the remaining spans. Close Redis and PostgreSQL.

## 25. Retention

**Trigger.** The loop runs at start, and then each hour.

1. Calculate the cut-off: now minus `EVENT_RETENTION` (90 days).
2. Delete the events older than the cut-off, in all tenants.
3. Log the number of deleted events.

The loop runs only with PostgreSQL and a retention above zero. The Go service and the Java service each run this loop. Keep the retention at 7 days or more when action links are on.

## 26. API reference

**Trigger.** A developer opens `/docs` on a service with `API_DOCS_ENABLED=true`.

1. The service sends the page, the Swagger UI files and `init.js`. All files are in the binary.
2. The page loads `/openapi.json`. The service makes it from `pkg/apidocs/openapi.yaml`.
3. The developer selects **Authorize** and enters the API key. The page does not keep it after the page closes.
4. The developer can send requests with **Try it out**.

When the setting is off, `/docs` and `/openapi.json` answer `404`.
