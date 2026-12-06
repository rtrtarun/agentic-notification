# server

HTTP interface: routing, middleware and handlers. No business logic here.

Middleware order: request ID, CORS, logging/metrics, auth, request timeout. `/health` is unauthenticated; `/notify`, `/feedback`, `/metrics` need `X-API-Key` (fails closed); `/webhooks/github` needs a valid HMAC signature. Every body is size-limited. Logs use `http_status` (not `status`) to avoid clashing with log-backend reserved fields.

## App integration API (`/v1`)

For app backends only: the API key as `X-API-Key` or `Authorization: Bearer`; a signed-in session gets 401. Tenant `default` is refused (400) in any letter case. Metrics and traces label every `/v1/tenants/...` path as `/v1/tenants`.

| Route | Methods | Handler |
|---|---|---|
| `/v1/tenants/{tenantId}/users/{userId}/contact` | PUT, GET, DELETE | `tenant_handlers.go` (`pkg/contacts`) |
| `/v1/tenants/{tenantId}/users/{userId}/preferences` | PUT, GET, DELETE | `tenant_preferences_handlers.go` (`pkg/preferences`) |
| `/v1/tenants/{tenantId}/callback` | PUT, GET, DELETE | `callback_handlers.go` (`pkg/callbacks`); wiring and the dead-callback hook in `callbacks_setup.go` |
| `/v1/rules`, `/v1/rules/{id}` | POST, GET, DELETE | `tenant_rules_handlers.go` (`pkg/rules`) |

`tenantsHandler` routes `/v1/tenants/...` by the last path segment. Preferences: `PUT` replaces the whole object and answers 200 with what was stored (`quietHours` null when off, `mutedEventTypes` [] when none; nothing set deletes and answers the empty object); unknown keys are refused with 400 naming the key; 400 names the first bad field; `GET` answers 404 `{"error":"preferences not found"}` when none; `DELETE` answers 204 even when none; other methods 405; over `MAX_BODY_BYTES` 413; a store failure 500.

## Tenant callbacks (milestone 40b-2)

`tenantsHandler` sends `/v1/tenants/{tenantId}/callback` to `callbackHandler`. `PUT` takes a strict `{"url": ...}`, answers 200 `{url, updatedAt}` (an identical repeat keeps `updatedAt`) and 400 for a bad tenant, a missing or refused URL (the message names the field, never the URL) or an unknown key; `GET` answers 404 `callback not set`; `DELETE` answers 204 also when none was set. `PUT` and `DELETE` are audited with the host only.

`initCallbacks` (`callbacks_setup.go`) builds the service from `ACTIONS_CALLBACK_ALLOWED_HOSTS` and `ACTIONS_CALLBACK_ALLOW_INSECURE`. Only when `ACTIONS_CALLBACK_SECRET` is set does it register the signed sender on the dispatcher (`WithJobSender`, 12 attempts) and the dead-letter hook that logs `tenant_id`, `callback_id` and attempts and counts `callbacks_dead_total`. It never logs the URL, body or signature.
