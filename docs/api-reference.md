# API reference

Every HTTP route of the service, grouped by who calls it. Each response carries `X-Request-ID` and `traceparent`. Routes marked **Go only** are not served by the Java service; the rest behave the same in both, as the [shared HTTP contract](contract/README.md) proves.

**Auth**, as used below:

- **none**: open.
- **key**: the API key (`X-API-Key`) or a signed-in session.
- **admin**: an admin session or the API key.
- **API key only**: `X-API-Key` or `Authorization: Bearer`; a session is refused.
- **HMAC**: the webhook's signature.

## Interactive reference

The Go service can serve this reference itself, like the `/docs` page of a FastAPI service:

- `GET /docs`: an interactive page (Swagger UI). Select **Authorize**, enter the API key, then **Try it out** on any route.
- `GET /openapi.json`: the OpenAPI 3.1 description of every route.

Both are off unless `API_DOCS_ENABLED=true`. Docker Compose turns them on, so locally open <http://localhost:8080/docs>. They need no key and hold no data. The description lives in [`pkg/apidocs/openapi.yaml`](../go-server/notification-service/pkg/apidocs/openapi.yaml); two tests fail when a route and the description disagree. The Java service does not serve them.

## Details

The request and response details of each route are in its milestone record and, for the `/v1/` API, in the [app integration guide](app-integration.md). Request examples are in [your first events](getting-started/first-events.md).

## Health and metrics

| Method and path | Auth | Purpose |
|---|---|---|
| `GET /health`, `GET /healthz` | none | Liveness and readiness (`/healthz` is the same answer, for app integrations that probe it) |
| `GET /metrics` | key or session | Prometheus text format. It shows the decision, delivery and queue series. [metrics.md](metrics.md) lists them all. Other methods answer 405 with `Allow: GET`. Go and Java |
| `GET /docs`, `GET /openapi.json` | none | Interactive API reference and the OpenAPI description, when `API_DOCS_ENABLED=true` (Go only) |

## Sending events in

| Method and path | Auth | Purpose |
|---|---|---|
| `POST /webhooks/github` | HMAC `X-Hub-Signature-256` | Ingest a GitHub event. 202 with the decision. 200 `duplicate` on redelivery. Another request sends the same critical event right now: 503 with `Retry-After: 5` and `{"error":"event is being delivered; retry shortly"}`. Nothing is sent or stored (milestone 45a; Java 45b) |
| `POST /api/events` | key | Ingest one agent step (trace, parent, agent, metadata). It uses the same pipeline as a webhook. Another request sends the same critical event right now: 503 with `Retry-After: 5` (milestone 45a, Go) |
| `POST /notify` | key | Send a validated notification |
| `POST /feedback` | key | Record opened, dismissed, undo, always, never or reply |

**U+0000.** PostgreSQL cannot store this character. The service removes it from text before it checks the value. It does not refuse the request.

This applies to:

- event titles, messages, bodies and agent fields
- `source`, `eventType` and `repository`
- payload and metadata keys and values, at all levels
- feedback reasons, override notes, rules, console preferences and account names

The service also removes U+0000 from `payload.taskId` and `payload.jobId`. It refuses a rule condition or an override field that has only U+0000.

The service does not change other identifiers, such as `id`, `traceId`, `userId` or `idempotencyKey`. It refuses an event or `/v1/` identifier that contains U+0000.

### `POST /notify`

```json
{
  "agent": {"name":"agent1","owner":"dev","group":"ops"},
  "title":"Alert",
  "message":"Hello",
  "emailRecipients":["user@example.com"],
  "slackWebhookUrls":["https://hooks.slack.com/services/..."],
  "teamsWebhookUrls":["https://example.webhook.office.com/..."]
}
```

Rejected with `400`: non-`https` or non-allow-listed webhook hosts, recipients that are not plain addresses (or outside the allowed domains), titles with line breaks or over 200 characters, messages over 20,000 characters, more than 20 recipients or 10 webhooks. Every channel is attempted even if one fails.

## Rate limits (Go only)

The Go service limits these routes: `/webhooks/github`, `/api/events`, `/notify`, `/api/mcp`, `/api/traces`, `/api/traces/{id}`, `POST /v1/notify` and the other `/v1/` writes. Over the limit, the answer is `429` with `Retry-After` in seconds and the body `{"error":"rate limit exceeded"}`. The limit runs after authentication, so a wrong key gets `401`. A refused request is not stored or sent. See `RATE_LIMIT_PER_MINUTE` in [configuration.md](configuration.md).

## App integrations (`/v1/`)

For an app (such as Taskify) that sends notifications for its own users. Tenant `default` is refused on every `/v1/` route, and an object of another tenant answers `404`, the same as an unknown id. The guide for app developers is [app-integration.md](app-integration.md).

| Method and path | Auth | Purpose |
|---|---|---|
| `PUT\|GET\|DELETE /v1/tenants/{tenantId}/users/{userId}/contact` | API key only (`X-API-Key` or `Authorization: Bearer`; a session is refused) | Milestone 40a-1, Go only: how an app integration's person can be reached. PUT replaces the whole contact. Tenant `default` is refused on every `/v1/` route |
| `PUT\|GET\|DELETE /v1/tenants/{tenantId}/users/{userId}/preferences` | API key only | Milestone 40a-4a, Go only: one person's quiet hours and muted event types for an app tenant. PUT replaces the whole object (nothing set deletes it); GET 404 when none; DELETE 204. `/v1/notify` applies them to non-critical events only |
| `GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed` | API key only | Milestone 40d-1, Go only: one person's in-app items, newest first, keyset paging (`limit` 1 to 100, default 20, `cursor`); `{items, nextCursor?}`. Muted, held and delayed items show with `decisionStatus`, merged ones do not; each item carries its signed action links. Read only: no read state, no decision changes |
| `POST\|GET /v1/rules`, `DELETE /v1/rules/{id}` | API key only | Milestone 40a-2, Go only: an app integration's own rules, per tenant, in `tenant_rules`. Workspace locked critical rules run before them. Evaluated by `POST /v1/notify` (40a-4c) |
| `POST /v1/notify` | API key only | Milestone 40a-4c, Go only: one notification for one person of an app tenant, through the attention pipeline (section 10.7). 202 `{id, duplicate:false, attentionClass, decisionStatus}`. 200 `duplicate:true` with the stored values. 400 names the field. 503 + `Retry-After: 5` for every other failure. The same 503 answers with the text `event is being delivered; retry shortly` while another request sends a critical notification with the same key (milestone 45a). Route label `/v1/notify` |
| `POST /v1/feedback` | API key only | Milestone 40b-1, Go only: one person's signal (`opened`, `acted`, `dismissed`, `snoozed` with `snoozeDuration`, `muted`) about a notification or task. 202 `{"status":"recorded"}`; 404 for another tenant's or person's notification; optional `idempotencyKey`. Stored in `feedback` with the tenant; never changes routing and never reaches the console or learning |
| `PUT\|GET\|DELETE /v1/tenants/{tenantId}/callback` | API key only | Milestone 40b-2, Go only: where an app is called back (https, host on `ACTIONS_CALLBACK_ALLOWED_HOSTS`). `PUT` answers `{url, updatedAt}`; `GET` 404 `callback not set`; `DELETE` 204. Callbacks are signed and retried on the delivery queue (12 attempts, about 5 hours) |
| `GET\|POST /v1/actions/{token}` | **none** (the signed token is the authority) | Milestone 40b-3, Go only: the click flow of an action link. `GET` shows a confirmation page and changes nothing (200, 404, 410); `POST` with the page's csrf value acts once: one signed callback and one feedback signal in one transaction with the single-use mark (200 done or already done, 400, 403, 404, 410, 413, 503 callbacks not ready, 500). Answers are HTML. Route label, log path and span name are the template `/v1/actions/{token}`: the token is a secret in a URL path. Exempt from the API key and service-only checks, with no CORS. Milestone 40b-4 puts the links in the email: a queued tenant email gets its `Actions` block at send time (`delivery.MessageDecorator`, so no stored job holds a token), a critical tenant event's inline email gets it from `pipeline.Tenants.Links`, a pure call that cannot delay or fail the send; `POST /v1/notify` refuses unknown action keys, missing ids and bad `view` or label text with 400 |
| `GET /v1/analytics/feedback` | API key only | Milestone 40c-1, Go only: read-only report for one tenant (`?tenantId=` required and never `default`, `?since=` RFC 3339, default 30 days ago, at most 366 days back): per event type and `payload.labels` string (or `null`), distinct notifications `delivered` (decision `sent` or `queued`), `acted`, `dismissed`, `muted`, `snoozed` (each at most once per notification, attributed feedback only) and distinct `users`. At most 1000 rows, then `truncated`. 400 for a bad tenant or `since`, 405 with `Allow: GET`. One SQL statement on PostgreSQL (`pkg/insights`), a loop in memory. Route label `/v1/analytics`; tenant ids are never in logs, metrics or spans. Never reaches the console analytics or the pipeline |
| `POST\|GET /v1/learning/suggestions`, `POST /v1/learning/suggestions/{id}/decision` | API key only | Milestone 40c-2, Go only: an app proposes a bounded score shift (`delta`, at most `LEARNING_MAX_ADJUSTMENT`) for one event pattern of its own tenant; nothing changes until its admin approves through `decision` (`approve`, `reject`, `retire`, with `decidedBy`). Statuses `PENDING_APPROVAL`, `APPROVED`, `REJECTED`, `RETIRED`. An approved shift applies only to that tenant's non-critical events (the heuristic's score, `heuristic-v1+tuned-N`); a type covered by a locked or critical rule is 403, another tenant's id is 404, a conflict 409. The app's claimed evidence is shown beside evidence counted from its own `/v1/feedback`. Critical events never reach it |

## Console

What the web console reads and changes.

| Method and path | Auth | Purpose |
|---|---|---|
| `GET /events`, `GET /api/events` | key | Recent events, newest first; `?limit=`, `?cursor=`, `?traceId=` (`/api/events`) |
| `GET /api/notifications` and `/api/notifications/{id}` and actions | key | The inbox: filters, sort, `?cursor=` or `page`, state changes, bulk actions |
| `GET /api/analytics`, `GET /api/activity` | key | Overview, analytics and activity data |
| `/api/rules` (list, create, update, delete, `reorder`, `test`), `GET /api/policies` | key to read, admin to change | Rules, with payload predicates and per-rule channels; dry runs accept a sample payload. Create, update, delete and `reorder` answer `409` for a locked rule, and also when the stored rules drop or weaken a locked rule that is in force (phase 48c-2). Then nothing is saved: repair `policy_rules` first |
| `GET /api/channels`, `POST /api/channels/{id}/test`, `GET /api/integrations` | key, admin to test | Channel and integration status; rate-limited test sends |
| `GET /api/deliveries`, `POST /api/deliveries/{id}/retry` | key, admin to retry | The delivery queue and dead letters |
| `GET`/`PUT /api/preferences` | key to read, admin to change | Workspace quiet hours and mutes |
| `GET`/`PUT /api/me/preferences` | signed-in person | Personal preferences with workspace fallback |
| `GET /api/me/delivery` | signed-in person | Where the personal messages of the person go. Answers `200` `{enabled, channels:{email:{reachable, address, reason}, slack:{reachable, reason}}}`; the address is masked. `400` for a service key |
| `POST /api/me/delivery/test` | signed-in person, CSRF | Optional body `{channels:["email","slack"]}`. Answers `202` `{queued, unreachable}`; `400` unknown channel or service key; `403` bad CSRF; `409` `PERSONAL_DELIVERY` is off; `429` with `Retry-After` (one test for each person in 10 seconds); `503` when `DISPATCHER_ENABLED` is `false` on this service (no job is queued) |
| `GET`/`POST`/`DELETE /api/overrides` | key | Always and never notify choices |
| `GET /api/digests`, `GET /api/digests/{id}`, `POST /api/digests/generate` | key; admin to generate | Workspace digests (generate answers 409 while a digest is being made; the Java service answers 501 when it has a database, because it cannot send a digest); `?scope=me` for the signed-in person's own (any person may make theirs). With `?scope=me` the list also holds `schedule` and `nextDueAt`, and `&deliver=true` on generate sends the digest now (`409` when `PERSONAL_DELIVERY` is off, `503` without a dispatcher, `429` for a second request in one minute). The schedule is the `digest` part of `/api/me/preferences` (milestone 47e) |
| `GET /api/explain/{eventId}` | key | Plain-language reason for a decision, labelled heuristic or model |
| `GET /api/attention/status` | admin | Which engine is active, breaker state, fallbacks |
| `GET /api/learning/suggestions`, `POST .../{id}/apply`, `POST .../{id}/dismiss` | key to read, admin to resolve | Suggestions from feedback. `apply` answers `409` when the stored rules drop or weaken a locked rule that is in force; the suggestion stays pending |
| `GET /api/learning/adjustments?status=`, `POST .../{id}/approve`, `.../reject`, `.../retire` | key to read, admin to decide | Learned score adjustments (milestone 38b) |
| `GET /api/learning/runs`, `POST /api/learning/runs` (`?wait=true` waits) | key to read, admin to start | Learning runs (milestone 38b) |
| `GET /api/stream` | key | Server-sent events for live updates |

## Workspaces (milestone 50c-lite, Go only)

| Method and path | Auth | Purpose |
|---|---|---|
| `GET /api/workspace` | key, workspace key | `{orgId, name, hosted}`. The deployment's own workspace answers `{"orgId":"default","name":"This deployment","hosted":false}` |
| `POST /api/orgs` | operator, CSRF | `{name}`: makes a workspace and its console tenant. 201 `{id, name, status, plan, createdAt}`, 400, 403, 409 `hosted mode is off` |
| `GET /api/orgs` | operator | `{orgs:[...]}`, newest first. 403 |
| `GET /api/orgs/{id}`, `PATCH /api/orgs/{id}` | operator, CSRF to change | One workspace. `PATCH` takes `{name?, status?}`, with `status` `active` or `suspended`. 400, 403, 404 |
| `POST /api/orgs/{id}/keys` | operator, CSRF | `{name}`. 201 `{id, name, prefix, key}`. The service shows `key` one time and keeps only its hash. 400, 403, 404 |
| `GET /api/orgs/{id}/keys` | operator | `{keys:[...]}` with no secrets. 403, 404 |
| `DELETE /api/orgs/{id}/keys/{keyId}` | operator, CSRF | Revokes the key at once. 204, 403, 404 |
| `GET /api/workspace/keys` | owner of a hosted workspace (session) | `{keys:[...]}` with no secrets. 403 for a key or a person of the deployment (MVP step 4) |
| `POST /api/workspace/keys` | owner of a hosted workspace, CSRF | `{name}`. 201 `{id, name, prefix, key}`, shown one time. 409 at 10 active keys. 400, 403 |
| `DELETE /api/workspace/keys/{keyId}` | owner of a hosted workspace, CSRF | Revokes the key at once. 204, 403, 404 for a key of another workspace |

An operator is the `API_KEY` of the environment or an admin of the deployment. A workspace key (`ak_...`) can read `GET /api/workspace`, `/events`, `/api/events`, `/api/traces`, `/api/traces/{id}`, `/api/notifications`, `/api/notifications/{id}` and `/api/analytics` (milestone 50d-lite). Each one answers only with the rows of the workspace, and the id of another workspace's row answers 404. Since MVP step 4, the key can also send `POST /api/events` (the event goes to the workspace, and `eventId` in the answer is made from the tenant and the agent's id), and change its own notifications: `PATCH` and `DELETE /api/notifications/{id}`, `POST /api/notifications/{id}/acknowledge|resolve|snooze`, `POST /api/notifications/mark-all-read` and `POST /api/notifications/bulk-actions`. The id of another workspace's notification answers 404. Each other write and each other route answers `403 not available for hosted workspaces yet`.

A person who signed up for a hosted workspace with single sign-on (MVP step 3) reaches the same reads, event sends and notification writes with a session, the keys of its workspace, and also `GET /api/auth/me`, `POST /api/auth/logout` and `POST /api/auth/password`. `GET /api/auth/me` then has `workspace` (`id`, `name`, `role`). A suspended workspace answers `403 this workspace is suspended`. `GET /api/auth/status` has `hostedSignup` (`true` when sign-up makes a workspace). After single sign-on, the console address has `signin=closed` when sign-up is full, and `signin=throttled` after too many sign-ups from one address.

## Agents

| Method and path | Auth | Purpose |
|---|---|---|
| `GET /api/traces`, `GET /api/traces/{id}` | key | Agent runs and their ordered steps with decisions |
| `GET /api/agents` | key | Milestone 50b, Go only: `{agents:[{name, registered, displayName, owner, team, status, lastSeenAt, steps24h, failures24h, worstClass24h}]}`, in the order of the names. It has the registered agents and the agents that the events name. `status` is absent for an unregistered agent |
| `GET /api/agents/{name}` | key | Milestone 50b, Go only: one agent, with `description`. 404 `agent not found` if it is not registered and no event names it. Percent-encode the name |
| `PATCH /api/agents/{name}` | admin, CSRF | Milestone 50b, Go only: `{displayName?, owner?, team?, description?, status?}`. A partial update: a field that is not in the body keeps its value. The name has 1 to 100 ASCII letters, digits, `.`, `_` or `-`, with a letter or digit first. 201 for a new registration, 200 for a change, 400 names the field, 403. `status` is `active` or `retired`. The registry is only descriptive |
| `DELETE /api/agents/{name}` | admin, CSRF | Milestone 50b, Go only: removes the registration. The events stay. 204, 404, 403 |
| `POST /api/mcp` | key | Model Context Protocol over HTTP, with one JSON-RPC message per request. `publish_event` returns a tool error with the text `event is being delivered; retry shortly` while the same critical event is being sent (milestone 45a; Java 45b) |

The stdio MCP server (`cmd/mcp-server`) offers the same tools as `POST /api/mcp`; setting it up is in [deployment](deployment.md#mcp-clients-built-in-milestone-31-checked-with-real-clients-in-slice-39d).

## Accounts

Password reset and email verification (milestone 47a, Go only) are public routes. Each needs `POST` and a JSON body.

| Route | Request | Answers |
|---|---|---|
| `/api/auth/password-reset` | `{email}` | `202` `{"status":"requested"}` for each email |
| `/api/auth/password-reset/confirm` | `{token, password}` | `204`, or `400` |
| `/api/auth/verify-email` | `{token}` | `204`, or `400` |
| `/api/auth/verify-email/resend` | `{email}` | `202` for each email |

- Each route can also answer `400` (bad JSON or no `email`), `405`, `413`, `429` with `Retry-After`, `500` and `503` (feature off).
- A bad, used or expired token gets `400` `this link is invalid or has expired`.
- `429` counts requests for each client address. The limit is 20 link requests and 20 link uses in one hour. Behind a proxy, set `TRUSTED_PROXY`, so that the limit counts each person.
- An account gets a maximum of three reset mails and three verification mails in one hour. The service ignores more requests and tells nobody.
- A pending account can reset its password. A successful reset marks the address as verified.
- `POST /api/auth/login` can answer `403` with `code` `unverified`. It does this only after a correct password.
- `GET /api/auth/status` adds `passwordReset` (`true` or `false`) and `emailVerification` (`off` or `required`).
- Each user in `GET /api/users` has `emailVerified`.


| Method and path | Auth | Purpose |
|---|---|---|
| `/api/auth/*`, `/api/users`, `GET /api/audit` | public sign-in routes; admin for users and audit | Accounts, sessions, single sign-on (Go), audit trail; milestone 36 adds public `POST /api/auth/signup` (a pending account, off unless `AUTH_SIGNUP=approval`), `status` in the auth status answer and on users, a `403` with `code` `pending` or `rejected` at sign-in, and `PATCH /api/users/{id}` with `status` to approve or reject. `GET /health` returns `version`. The Java service has the same routes except single sign-on |
