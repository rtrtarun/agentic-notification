# server

HTTP interface: routing, middleware and handlers. No business logic here.

Middleware order: request ID, CORS, logging/metrics, auth, request timeout, rate limit (`rate_limit.go`, only on the routes of milestone 45d; for the webhook, the signature check is the auth step). With `API_DOCS_ENABLED=true`, `/docs`, `/docs/*` and `/openapi.json` are served by `pkg/apidocs` with logging and timeout only (no key, no CORS); `/docs/*` shares the label `/docs`. `apidocs_test.go` holds the drift tests between `openapi.yaml` and the routes. `/health` is unauthenticated; `/notify` and `/feedback` need `X-API-Key` (fails closed); `/metrics` needs the API key (`X-API-Key` or `Authorization: Bearer`) or a console session; `/webhooks/github` needs a valid HMAC signature. `/metrics` answers only GET. Any other method gets 405 with `Allow: GET`. If the queue gauge cannot be read, the gauge is left out and logged. The answer stays 200. Every body is size-limited. Logs use `http_status` (not `status`) to avoid clashing with log-backend reserved fields.

**Client address (milestone 45c).** `client_address.go` gives the address for the sign-in and sign-up limits, the audit trail and the log line for a rejected webhook. It reads `X-Forwarded-For` only from a peer in `TRUSTED_PROXY`. `docs/contract/fixtures/client-address.json` pins the rule for Go and Java. See [trusted proxy](../../../../docs/deployment.md#trusted-proxy).

## App integration API (`/v1`)

For app backends only: the API key as `X-API-Key` or `Authorization: Bearer`; a signed-in session gets 401. Tenant `default` is refused (400) in any letter case. Metrics and traces label every `/v1/tenants/...` path as `/v1/tenants`.

| Route | Methods | Handler |
|---|---|---|
| `/v1/tenants/{tenantId}/users/{userId}/contact` | PUT, GET, DELETE | `tenant_handlers.go` (`pkg/contacts`) |
| `/v1/tenants/{tenantId}/users/{userId}/preferences` | PUT, GET, DELETE | `tenant_preferences_handlers.go` (`pkg/preferences`) |
| `/v1/tenants/{tenantId}/callback` | PUT, GET, DELETE | `callback_handlers.go` (`pkg/callbacks`); wiring and the dead-callback hook in `callbacks_setup.go` |
| `/v1/rules`, `/v1/rules/{id}` | POST, GET, DELETE | `tenant_rules_handlers.go` (`pkg/rules`) |
| `/v1/notify` | POST | `tenant_notify_handlers.go` (`pkg/appnotify`, `pkg/pipeline/tenant.go`) |

`tenantsHandler` routes `/v1/tenants/...` by the last path segment. Preferences: `PUT` replaces the whole object and answers 200 with what was stored (`quietHours` null when off, `mutedEventTypes` [] when none; nothing set deletes and answers the empty object); unknown keys are refused with 400 naming the key; 400 names the first bad field; `GET` answers 404 `{"error":"preferences not found"}` when none; `DELETE` answers 204 even when none; other methods 405; over `MAX_BODY_BYTES` 413; a store failure 500.

`POST /v1/notify` (milestone 40a-4c): one notification for one person of an app tenant. The attention pipeline decides the outcome. The answers are:

- 202 `{id, duplicate:false, attentionClass, decisionStatus}`.
- 200 with `duplicate:true` and the stored values, for a repeated key.
- 400 names the field. Examples are unknown keys, wrong types, the `default` tenant and a title with a line break.
- 401 for a missing or wrong key, or for a session. Also 405 and 413.
- 503 with `Retry-After: 5` and `event is being delivered; retry shortly`, while another request sends the same critical event. `/webhooks/github` and `POST /api/events` give the same answer. MCP `publish_event` returns it as a tool error.
- 503 with `Retry-After: 5` and a fixed body for every other failure. The cause is logged with addresses and URLs masked. It is never answered.

`initTenantNotify` in `server.go` enables tenant events in the pipeline and builds the service. The server tests run it against a fake SMTP server. Tenant email needs an email provider and a Go dispatcher with `DISPATCHER_ENABLED=true`. A queued email is sent by the dispatcher. A critical one is sent inline.

`POST /v1/feedback` (`tenant_feedback_handlers.go`, `pkg/feedback`): API key only; strict body `{tenantId, userId, notificationId?, taskId?, signal, snoozeDuration?, reason?, idempotencyKey?}`. 202 `{"status":"recorded"}` (also for a repeated `idempotencyKey`); 400 names the field (unknown key, bad or `default` tenant, no `notificationId` or `taskId`, unknown `signal`, missing or unexpected `snoozeDuration`, too long `taskId` or `reason`, bad key); 401 for no key, a wrong key or a session; 404 `notification not found` for an unknown, another tenant's or another person's notification; 405 for other methods; 413 over `MAX_BODY_BYTES`; 500 on a store failure. Neither ids nor text are logged. The route label is `/v1/feedback`.

## Workspaces (milestone 50c-lite)

`orgs_handlers.go` serves `/api/orgs`, `/api/orgs/{id}`, `/api/orgs/{id}/keys`, `/api/orgs/{id}/keys/{keyId}` and `/api/workspace` (`pkg/orgs`). Only an operator manages workspaces: the `API_KEY` of the environment or an admin of the deployment. `authMiddleware` checks the environment key first. Then it sends a key that starts with `ak_` to `serveWorkspace`. That function authenticates the key and gives a principal with the workspace and its tenant. The principal reaches only what `workspaceRoute` allows: `GET` and `HEAD` on `/api/workspace`, `/events`, `/api/events`, `/api/traces`, `/api/traces/{id}`, `/api/notifications`, `/api/notifications/{id}` and `/api/analytics` (milestone 50d). Since MVP step 4 it also allows `POST /api/events` (`hostedEvent` puts the event in the tenant and makes its id with `tenant.EventID`) and the notification writes on its own rows. Each other method and path answers `403 not available for hosted workspaces yet`. `serveWorkspace` builds the `workspaceViews` of the tenant (`workspace_views.go`): events, inbox and analytics that read only that tenant. The handlers read through `eventsFor`, `inboxFor` and `insightsFor`, which give the deployment's own stores to every other principal. A workspace principal is never an admin (`principal.admin()`), and `principal.tenantID()` gives its tenant. `caller()` gives each workspace its own rate limit bucket.

A signed-in person can belong to a hosted workspace too (MVP step 3). `serveSession` finds the membership of the person (`orgs.WorkspaceOf`). A person with a membership gets the same workspace principal, with `keyID` empty, and reaches only what `workspaceSessionRoute` allows: the routes of `workspaceRoute`, the keys of the workspace (`workspace_keys.go`, owner only, at most 10 active keys), `GET /api/auth/me`, `POST /api/auth/logout` and `POST /api/auth/password`. A suspended workspace answers `403`. A person with no membership is a person of the deployment, as before. `initOpenSignup` (`auth_setup.go`) turns on open sign-up when `HOSTED_MODE=on` and single sign-on is configured. Each new person gets a workspace from `orgs.SignUp`, up to `HOSTED_SIGNUP_LIMIT`. The callback sends `signin=closed` to the console when sign-up is full.

## Agent registry (milestone 50b)

`agent_registry_handlers.go` serves `/api/agents` and `/api/agents/{name}` (`pkg/agents`). `GET` needs a key or a session. `PATCH` and `DELETE` need an admin, and a session also needs CSRF. All the text after the prefix is the name, because the name of a discovered agent can contain `/`. `Handler` sends `/api/agents/...` to the handler before the mux, so the mux does not redirect `.` or `..`. The metric label is `/api/agents`. The pipeline does not read the registry.

## Action links (milestone 40b-3)

`GET` and `POST /v1/actions/{token}` (`action_handlers.go`, `pkg/actions`) are registered with logging and timeout only: no API key, no service-only check, no CORS. The handler sets the page headers on every answer (`Cache-Control: no-store`, `Referrer-Policy: no-referrer`, `X-Content-Type-Options`, `X-Frame-Options: DENY`, a restrictive CSP), validates the token before it reads a form (body limit 4 KB), calls one `actions.Service` method and renders a page. `routeLabel` maps every `/v1/actions/...` path to `/v1/actions/{token}`, which is the metric label, the span name and (through `logPath`) the access-log path; the handler logs nothing about the request except a store failure's own error text. `initActions` (`action_setup.go`) builds the service when `ACTIONS_SIGNING_SECRET` is set (otherwise every link answers 404), over the memory or PostgreSQL store, and logs once when `ACTIONS_PUBLIC_BASE_URL` is unset or `EVENT_RETENTION` is under 7 days. With the base URL set, `initActions` also builds the `actions.Linker` (`s.actionLinker`): the dispatcher gets an `actions.Decorator` (links added to a queued tenant email at send time) and `initTenantNotify` passes the same linker to the pipeline for a critical event's inline email (40b-4). Without a base URL both are nil and emails carry no links.

## Tenant callbacks (milestone 40b-2)

`tenantsHandler` sends `/v1/tenants/{tenantId}/callback` to `callbackHandler`. `PUT` takes a strict `{"url": ...}`, answers 200 `{url, updatedAt}` (an identical repeat keeps `updatedAt`) and 400 for a bad tenant, a missing or refused URL (the message names the field, never the URL) or an unknown key; `GET` answers 404 `callback not set`; `DELETE` answers 204 also when none was set. `PUT` and `DELETE` are audited with the host only.

`initCallbacks` (`callbacks_setup.go`) builds the service from `ACTIONS_CALLBACK_ALLOWED_HOSTS` and `ACTIONS_CALLBACK_ALLOW_INSECURE`. Only when `ACTIONS_CALLBACK_SECRET` is set does it register the signed sender on the dispatcher (`WithJobSender`, 12 attempts) and the dead-letter hook that logs `tenant_id`, `callback_id` and attempts and counts `callbacks_dead_total`. It never logs the URL, body or signature.

`GET /v1/analytics/feedback?tenantId=&since=` (`tenant_analytics_handlers.go`, `pkg/insights`): API key only; read only. 200 `{tenantId, since, groups:[{eventType, label, delivered, acted, dismissed, muted, snoozed, users}], truncated}`; 400 names the field (missing, invalid or `default` tenant; `since` not RFC 3339, in the future or more than 366 days back); 401 for no key, a wrong key or a session; 405 with `Allow: GET`; 500 on a query failure. The tenant id is in the query, so it is in no log field; the route label is `/v1/analytics`. Wired by `initTenantAnalytics` (memory or PostgreSQL store).

## App learning suggestions (milestone 40c-2)

`tenant_learning_handlers.go` serves `/v1/learning/suggestions` (`POST` to propose, `GET ?tenantId=&status=` to list) and `/v1/learning/suggestions/{id}/decision` (`POST` `{tenantId, decision, decidedBy}`; `approve`, `reject` or `retire`). Both are API key only (`v1(...)`), strict JSON, and one call into `learning.AppSuggestions` each. Errors: validation 400 (names the field, never the value), guardrail 403 (the console's message), unknown or another tenant's id 404, conflict or wrong state 409, 413. Audit: the actor is always `app:<api key label>` (the `decidedBy` an app sends is its own claim, so it is in the detail, never the actor); a submit is `tenant_learning.submit`; a decision is `tenant_learning.<decision>` with detail `status=... decidedBy=...`; a refused decision (403, 404, 409) is `tenant_learning.<decision>.refused` with an outcome only. The rationale is never audited. Per-tenant caps (100 pending or approved, 500 in all) answer 409 naming the limit. The route label and access-log path are `/v1/learning`: tenant ids and suggestion ids never reach metrics, spans or logs. `initTenantLearning` (called by `initTuning`) wires the service over the same repository, snapshot and clock as the console tuner, and gives the pipeline's tenant heuristic the shared `attention.Tuning`; the console's `/api/learning/...` handlers never see app rows. Contract: `docs/contract/26-tenant-learning.json` (Go only).

`tenantsHandler` sends `/v1/tenants/{tenantId}/users/{userId}/in-app-feed` to `inAppFeedHandler` (`feed_handlers.go`, milestone 40d-1). `GET` only (405 otherwise); it passes `limit` and `cursor` to `feed.Service.List` and writes `{items, nextCursor?}`. 400 for a bad or `default` tenant, a bad user, a `limit` outside 1 to 100 or an invalid cursor (messages never repeat the value); a store failure is 500 and logs only the error. The route label and the access log use `/v1/tenants`, never ids, titles, cursors or action links. The feed is read only and changes no decision. The contract runner (`contract_test.go`) accepts an absolute URL as a step `path` (`requestTarget`).

**Slack bot (40d-2):** `initSlackBot` (`slack_setup.go`) builds the `SlackBotProvider` from `SLACK_BOT_TOKEN` and registers it on the dispatcher for tenant jobs (`WithTenantSlack`) and on the pipeline's `Tenants`; unset, it logs once that Slack DMs are disabled. It adds nothing to `/api/channels`.

**Shutdown drain (40d-2):** `closeAll` first waits up to 10 seconds (`backgroundDrainTimeout`) for the pipeline's background Slack sends of critical events, so their delivery-log rows are written before the database closes; on timeout it logs a count only.

**Event reads (milestone 43b).** `eventsHandler` and the MCP backend read one `event.Repository.Page`. `lookupEvent` (feedback, `explainHandler`, MCP `explain_decision`) uses `event.Repository.Get`. Thus they reach events of any age.


## Schedules (milestone 48d)

The digest scheduler, the learning schedule and `runRetention` each take a lease of `pkg/schedule` first. One replica of all that share the database runs each job in each interval. `initScheduleStore` uses memory without a database. The purge of old account link tokens does not use a lease. Each replica does it each hour. If the lease store fails, the run is skipped. Ingestion does not use it.

## Personal delivery (milestone 47d)
- `recipients_setup.go` makes one `recipients.Resolver`. The dispatcher reads each address from it.
- `GET /api/me/delivery` and `POST /api/me/delivery/test` are in `personal_delivery_handlers.go`. They are for signed-in people only.
- `PERSONAL_DELIVERY=off` is the default. Then the test route answers `409`.
