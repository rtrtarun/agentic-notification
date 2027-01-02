# Runbook: notification service

For whoever is on call. Each section is a symptom, what it means, and what to do.

## Quick facts

- Logs are JSON on stdout; every request has a `request_id` (also the `X-Request-ID` response header).
- `GET /health` needs no key. `GET /metrics` (Prometheus text) needs `X-API-Key`.
- State: PostgreSQL (events), optional Redis (dedup window). Everything else is stateless.
- `GET /health` also returns `version`, the release the image was built from (`dev` for a build outside the publish workflow). Compare it with `VERSION` and the image tag to see what is running.
- Kill switch: scale the Deployment to 0, or unset `GITHUB_WEBHOOK_SECRET`. Then webhooks return 503. GitHub does not redeliver them automatically. After the stop, [redeliver the failed GitHub webhooks](#redeliver-a-failed-github-webhook).

## Alerts to set up

Page on burn rate, not raw thresholds:

- Error ratio: `sum(rate(http_requests_total{code="5xx",route="/webhooks/github"}[5m])) / sum(rate(http_requests_total{route="/webhooks/github"}[5m]))` above 2% for 10 minutes.
- Latency: P99 `histogram_quantile(0.99, sum by (le, route) (rate(http_request_duration_seconds_bucket[5m])))` above 8s on `/webhooks/github`. GitHub stops after 10 seconds and records a failed delivery. It does not redeliver it automatically ([redeliver a failed GitHub webhook](#redeliver-a-failed-github-webhook)).
- Target SLOs (adjust to your contract): webhook availability 99.5%, P99 under 5s.

## The console

The web console (`apps/web`) reads `GET /events` and posts to `/feedback`. Its own error screens say what to do; the matching service-side causes:

| Console says | Cause | Fix |
|---|---|---|
| "The service rejected this API key." | `X-API-Key` does not match `API_KEY` | Enter the current key in Connection settings |
| "The service has no API key, so it refuses every request." | `API_KEY` is unset on the service | Set `API_KEY` and restart |
| "Can't reach http://..." | Service down, wrong address, or the browser blocked the call (CORS) | Start the service, or add the console's origin to `CORS_ALLOWED_ORIGINS` |
| "No events yet." | Healthy service, nothing ingested | Add the GitHub webhook as the screen describes |
| Events missing that you expect | The console shows only the first page (200 events). The API returns at most 500 events in one page | Send `GET /events` again with `cursor` set to `nextCursor`. The Java service reaches only the newest 1,000 events |

The API key is entered in the browser and kept per tab. Rotate it by changing `API_KEY` on the service and entering the new value; no console deploy is needed.

## Symptoms

### The service does not start and names a secret setting (milestone 45g)
The message names the setting. It never shows the value.

| Message | Action |
|---|---|
| `<NAME> is the placeholder "change-me"; set a real value` | Set a real value. If the setting is optional, remove it |
| `set <NAME> or <NAME>_FILE, not both` | Remove one of the two. Look in the Deployment, the Secret and the Compose file |
| `<NAME>_FILE names a file that cannot be read: ...` | Make sure that the path is correct and that the secret is mounted. The containers do not run as root, so the file mode must let the user read it |
| `<NAME>_FILE names an empty file` | Write the value into the secret. Restart |
| `DATABASE_URL is not a valid URL` or `REDIS_URL is not a valid URL` | Look for a space or a second newline in the value. Encode special characters of the password |

A warning about a published local default or a short `API_KEY` does not stop the service. Set a long random value: `openssl rand -hex 32`. To rotate a secret, see [the table](deployment.md#secrets-and-variables).

### Callers get 429 `rate limit exceeded` (milestone 45d)
Go only. The caller used all of `RATE_LIMIT_PER_MINUTE` (default 600) for one route group. The answer has `Retry-After`, in seconds. The service did not receive the request. It stored and sent nothing.

- **Find the route:** read `http_rate_limited_total{route}` or the log line `request rate limited`. The line has `route` and `principal_kind`. The service writes one line each minute for each bucket.
- **Route groups:** `/webhooks/github`, `/api/events`, `/notify`, `/api/mcp`, `/api/traces`, `POST /v1/notify`, and all other `/v1/` writes. Each group has its own count. `GET` requests of `/v1/` have no limit.
- **Callers:** all holders of the API key share one caller. Each signed-in person is one caller. All signed webhooks are one caller.
- **Fix:** stop the sender that loops, or increase `RATE_LIMIT_PER_MINUTE`, or set it to `0`. Then restart the service.
- **GitHub does not redeliver a failed delivery automatically.** Redeliver each delivery that got `429`. See [Redeliver a failed GitHub webhook](#redeliver-a-failed-github-webhook).
- **Critical events:** a caller that is over its limit gets `429` for a critical event too. The sender must send it again.
- **Several replicas:** each replica has its own count. The effective limit is higher.
- **Python SDK:** it does not send a refused call again. With `raise_errors=False` (the default), it logs a warning and drops the call. Thus a critical agent step that gets `429` on `/api/events` is lost. Set `RATE_LIMIT_PER_MINUTE` so that each caller stays under the limit.
- **Shared buckets:** all signed GitHub deliveries share one bucket. All callers of `/v1/notify` share the `service` bucket. For the steps, see [A caller gets 429](#a-caller-gets-429).

### A caller gets 429
A caller over its limit gets `429` with `Retry-After`. The service did not receive the request. It stored and sent nothing. The sender must send the request again after the wait.

Each credential has its own bucket. Each API key and each workspace key has one bucket for each route group. Callers that use one credential share that bucket.

Caution: do not set `RATE_LIMIT_PER_MINUTE` to `0` in production. The limit is then off for every caller.

1. Find the route and the caller. Read `http_rate_limited_total{route}` and the log line `request rate limited`.
2. Give each caller class its own workspace key. The owner of a hosted workspace creates keys at `/api/workspace/keys`.
3. Raise `RATE_LIMIT_PER_MINUTE` above the total rate of the callers that share one key.
4. Restart the service.
5. Send the refused request again after `Retry-After`.

A self-hosted deployment has only `API_KEY`. Its callers share one bucket for each route group, so use step 3. A workspace key reaches `/api/events` and the other routes that the API reference lists. `/v1/notify` does not accept a workspace key.

**Residual risk (accepted).** On one shared key, a caller that sends too much can cause `429` for another caller of that key for up to one minute. The limit cannot separate callers that share a key. Step 2 removes this risk.

### People cannot sign in
- **Wrong password:** the answer is the same for every cause (`incorrect email or password`). After five failures an account is locked for fifteen minutes (`429`); the sign-in log shows `login.locked`.
- **"Waiting for approval" / "not approved":** a sign-up is pending until an admin approves it on the Users screen (or `PATCH /api/users/{id}` with `{"status":"active"}`). Only the right password shows this message.
- **Signs in and returns to the sign-in page (people can't stay signed in):** the browser did not keep the session cookie. The console says so.
  - Look for a start-up warning that starts with `AUTH_COOKIE_SAMESITE=none:`. It shows that the console and the service are on different sites. Safari and strict privacy settings block that cookie.
  - The fix is one site: for example `console.<domain>` and `api.<domain>`, with `AUTH_COOKIE_SAMESITE=lax`. Follow [Console and API on one site](deployment.md#console-and-api-on-one-site).
  - As a temporary step, set `AUTH_COOKIE_SAMESITE=none` (it forces `Secure`). Some browsers still block the cookie.
  - On one site, make sure that `CORS_ALLOWED_ORIGINS` is the exact console origin, for example `https://console.<domain>`.
- **Sign-up answers 404:** `AUTH_SIGNUP` is unset (off). Set `AUTH_SIGNUP=approval`. **429:** too many sign-up requests from one address in an hour. Behind a proxy, set `TRUSTED_PROXY`, or all people share one address ([trusted proxy](deployment.md#trusted-proxy)).
- **Locked out of every admin:** the bootstrap admin is only created when there are no accounts. Use the API key to `PATCH /api/users/{id}` (a new password, or re-enable the account).

### No spans reach the collector
- **Export is off** unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set; the start-up log says `span export on` when it is.
- **The caller asked for no sampling:** a request whose `traceparent` ends in `-00` (or another even flag) is traced locally but not exported, in both services. Requests without a `traceparent` are always sampled. `/health` is never traced.
- **`span export failed ... status=4xx`** in the log: the collector refused the request (wrong path, missing or wrong `OTEL_EXPORTER_OTLP_HEADERS`). 4xx answers other than 429 are not retried.
- **`status=0 network_error=true`:** the collector is unreachable; each batch is retried once, then counted as failed. Requests are never slowed by this.
- **At shutdown** the log line `span export stopped sent=N dropped=N failed=N` gives the totals; a growing `dropped` means the collector is slower than the traffic: raise `OTEL_EXPORT_BUFFER` or fix the collector.
- **Docker Compose:** the endpoint must name the collector as the containers see it (`http://jaeger:4318`, not `localhost`), and the `observability` profile must be up. After changing the variable, recreate the services (`docker compose up -d --force-recreate ...`); `--build` alone rebuilds the image but can leave the old container running.
- **Spans arrive late:** each service sends every two seconds or when a batch fills, so wait a few seconds before searching.
- **Check what the viewer stored, not only that it answered:** a collector can answer 200 and still drop fields it cannot read. `python scripts/verify_jaeger.py` reads the traces back from Jaeger and names the first thing that is wrong.

### An MCP client cannot use AgentPulse
- **`claude mcp list` says failed, or the Inspector cannot connect:** run the stdio server by hand with `AGENTPULSE_URL` and `AGENTPULSE_API_KEY` set; it logs to stderr only. A wrong key answers each tool call with an error, not a failed connection.
- **`unknown method server/discover` in a capture:** expected. Claude Code probes with it first and falls back to `initialize`.
- **Tool calls are refused in `claude -p`:** allow them with `--allowedTools mcp__<name>__publish_event,...` (the server name you gave `claude mcp add`).

### Logs show `bind message has N result formats but query has M columns` or `prepared statement "" requires N`
The database connection goes through a pooler (for Neon, a host with `-pooler`), which mixes up the Go driver's prepared statements between the background workers. Use the direct host, then redeploy. The pooled host is not supported until the fix for finding MS5 is merged and tested with `LIVE_POOLED=1`.

### Saving rules or preferences fails with `unsupported jsonb version number` (finding MS5)
`DATABASE_URL` has `binary_parameters=yes`, and the service is a version without the MS5 fix. Update the service, or remove the parameter and redeploy. Use the direct host.

### Callbacks are not arriving (tenant apps, milestone 40b-2)
- **Nothing is sent:** `ACTIONS_CALLBACK_SECRET` is unset (no sender is registered) or this process has `DISPATCHER_ENABLED=false` (the start-up log warns). Callbacks run only on the Go dispatcher.
- **`PUT .../callback` answers 400 `host is not allowed`:** add the host to `ACTIONS_CALLBACK_ALLOWED_HOSTS` (exact or `*.suffix`; it is separate from `NOTIFY_ALLOWED_WEBHOOK_HOSTS`). A URL changed to a host that is no longer allowed dies as "no longer allowed".
- **Attempts keep failing:** the log shows `delivery failed; will retry` with `channel=callback` and the status (for example `callback answered status 503`) or the network error; the URL is never logged. 408, 429, 5xx and network errors are retried for 12 attempts (about 5 hours); any other answer, including a redirect, kills the callback at once. `blocked address` means the host resolves to a private address.
- **Dead callbacks:** `callbacks_dead_total` on `/metrics` and the log line `callback dead-lettered` (`tenant_id`, `callback_id`, `attempts`). The console does not list tenant jobs. Requeue one after fixing the cause:
  `UPDATE delivery_jobs SET status = 'pending', attempts = 0, next_attempt_at = NOW(), last_error = '' WHERE channel = 'callback' AND status = 'dead' AND event_id = '<callback id>';`
- **The app rejects the signature:** it must hash `<X-AgentPulse-Timestamp>.<raw body bytes>` with the shared secret (test vector in `pkg/callbacks/README.md`) and compare with `X-AgentPulse-Signature` in constant time; each retry has a new timestamp and signature but the same body.

### Action links say "This link isn't valid" (tenant apps, milestone 40b-3)
- **Every link:** `ACTIONS_SIGNING_SECRET` is unset on this instance, or was rotated after the links were sent (rotating voids every open link), or two instances have different secrets.
- **One link:** the notification was purged (`EVENT_RETENTION` under 7 days), the link was altered or truncated by a mail client, or it belongs to another person. "This link has expired" is a separate page: links last 7 days from the notification.
- **"This can't be done right now" (503):** `ACTIONS_CALLBACK_SECRET` is unset, or the tenant has no callback URL (`PUT /v1/tenants/{tenantId}/callback`). The link is not used up; it works once that is fixed.
- **"Something went wrong" (500):** a store failure; the link is not used up. The log line `action request failed` has the error text, never the token.
- **The proxy answers 401 or 403:** it must let `/v1/actions/` through without an API key. Do not log the request path there: it holds the token.

### Metrics show dead letters, a growing queue, dropped spans or missing gauge lines (milestone 42a)
[metrics.md](metrics.md) describes every series. It also gives the query that shows each one.
- **`delivery_jobs_total{result="dead"}` rising:** the dispatcher gives up on jobs. The `channel` label shows which channel. The log line `delivery dead-lettered` has `channel`, `attempts` and a redacted error. A channel that is not configured on this replica makes its jobs dead at once. Check that every replica has the same channel settings.
- **`delivery_capped_total{channel="sms"}` rising:** the daily SMS cap (`SMS_DAILY_LIMIT`, default 50) holds messages. The cap never applies to critical events. Raise the limit only when you want that spend.
- **`delivery_queue_jobs{status="pending"}` growing:** no dispatcher drains the queue. Check that at least one replica runs with `DISPATCHER_ENABLED=true`. Check that the dispatcher log lines appear.
- **`delivery_inline_total{result="failed"}` above zero:** a critical event could not be delivered inline. Treat it as a critical alert. See "Critical alerts are not arriving" above. The pipeline logs each failed direct delivery.
- **`span_export_spans_total{result="dropped"}` growing:** the collector is slower than the traffic. See "No spans reach the collector" above.
- **`delivery_queue_jobs` lines missing from `/metrics`:** the queue read failed, or took longer than 2 seconds. The rest of the answer is still 200. The log line `metrics gauge unavailable` has the error. Check the database.
- **`/metrics` answers 401:** the key is missing or wrong, or the Prometheus credentials file is out of date. **405:** the scraper used a method other than GET.

### Webhooks return 401
Signature mismatch. Check `GITHUB_WEBHOOK_SECRET` matches the secret in the GitHub webhook settings. Logs show `rejected webhook with invalid signature`.

### Webhooks return 503 `webhook secret not configured`
`GITHUB_WEBHOOK_SECRET` is unset. Set it (preferred). `ALLOW_UNSIGNED_WEBHOOKS=true` is for local development only.

### API calls return 503 `api key not configured`
`API_KEY` is unset. Set it from the Secret. `ALLOW_UNAUTHENTICATED_API=true` exists for local development only.

### Webhooks return 500
Look up the `request_id` in the logs. `deliver critical event` means every channel failed (the error lists each one). `persist event` means PostgreSQL is failing; check the database. A failed attempt does not mark the event as seen, so a redelivery is processed, not dropped. GitHub does not redeliver it automatically. Fix the cause, then follow [Redeliver a failed GitHub webhook](#redeliver-a-failed-github-webhook).

### Redeliver a failed GitHub webhook
GitHub does not automatically redeliver a failed webhook delivery. A delivery fails when the service answers with a `4xx` or `5xx` status, does not answer in 10 seconds, or is down. An operator must redeliver each failed delivery by hand. GitHub can redeliver only deliveries from the last 3 days. A redelivery has the same `X-GitHub-Delivery`, thus the same event id. If the service already processed the event, the redelivery answers `200 duplicate` and sends nothing.

**Redeliver in the GitHub UI:**

1. Open the monitored repository, then **Settings**, then **Webhooks**.
2. Select the URL of the service webhook.
3. Open **Recent Deliveries**.
4. Select a failed delivery.
5. Select **Redeliver**.
6. Make sure that the new answer is `202`, or `200` with `duplicate`.
7. Do steps 4 to 6 again for each failed delivery.

**Redeliver with the GitHub REST API** (for many deliveries, or a script):

1. List the failed deliveries: `GET /repos/{owner}/{repo}/hooks/{hook_id}/deliveries?status=failure`.
2. For each delivery `id`, send `POST /repos/{owner}/{repo}/hooks/{hook_id}/deliveries/{delivery_id}/attempts`. GitHub answers `202`.
3. Make sure that the new attempt shows `202`, or `200` with `duplicate`.

With the GitHub CLI, step 2 is `gh api -X POST repos/{owner}/{repo}/hooks/{hook_id}/deliveries/{delivery_id}/attempts`.

### Critical alerts are not arriving
- A disconnect of the sender does not stop a critical send. The send has its own 60-second deadline, not `REQUEST_TIMEOUT`.
- GitHub can show a timeout for an alert that the service sent. A redelivery gets `503` during the send and `200 duplicate` after it.
- A shutdown waits only 10 seconds. It can stop a send. The first retry after the 2-minute lease then sends the alert.
- Startup log `no delivery channel configured`: set `SMTP_*` plus `DEFAULT_NOTIFY_EMAIL`, or `SLACK_WEBHOOK_URL` / `TEAMS_WEBHOOK_URL`.
- Webhook error `webhook target resolves to a blocked address`: the URL points at a private or loopback address. Only public hosts are allowed.
- Each channel is tried independently; one failing channel does not stop the others, so check every error in the logged message.

### `/notify` returns 400 `webhook host not allowed` or `email domain not allowed`
The request names a host or domain outside `NOTIFY_ALLOWED_WEBHOOK_HOSTS` / `NOTIFY_ALLOWED_EMAIL_DOMAINS`. Add it if legitimate. Hosts of `SLACK_WEBHOOK_URL` and `TEAMS_WEBHOOK_URL` are always allowed.

### Duplicate notifications
- Same event delivered twice with the same `X-GitHub-Delivery`: should not happen; it is acknowledged as `duplicate`. Check that the event table is reachable.
- Without `REDIS_URL`, each replica dedups on its own. Set `REDIS_URL` when running more than one replica.
- If a critical event was delivered but saving failed, the redelivery notifies again. This is deliberate (at-least-once): a duplicate is safer than a lost critical alert.

### Critical event answers 503 `event is being delivered; retry shortly` (milestones 45a and 45b)
- Both services give this answer and write the two warn logs in these sections. The Java service has no `/v1/notify`.
- Meaning: another request is sending the same critical event right now. The event has the same webhook delivery id, agent event id or `/v1/notify` key. The answer has `Retry-After: 5`. This request did not send or store anything.
- Expected: a sender that retries gets `200 duplicate` after the first send finishes. If the first send failed, the retry sends the event. A short run of these answers is normal when a channel is slow.
- Stuck: an event shows `Sending now` in the console and does not change. A crashed send keeps its reservation for 2 minutes after the reservation was made (`events.reserved_until`). The first retry after that takes over the reservation and sends the alert. The service writes a warn log `took over a reservation whose send never finished`. If no retry arrives, nothing sends the alert. Resend the event from its source. For a GitHub event, [redeliver the webhook](#redeliver-a-failed-github-webhook).
- A crash during a send delays the alert by up to 2 minutes. The alert then needs a retry from the sender. GitHub does not redeliver a failed webhook automatically. The Python SDK never retries. After a crash, look for `Sending now` events and resend them.
- Do not delete a `sending` row by hand while its send can still run. Deleting it allows a second send.

### Warn log `critical reservation failed; sending without the duplicate guard` (milestones 45a and 45b)
- Meaning: the database refused the write that reserves a critical event. Causes: read-only after a failover, disk full, statement timeout, or a payload that PostgreSQL rejects. The service still sends the alert. The log line carries only `event_id`.
- Java stops waiting for the reservation after 5 seconds. Thus a write that hangs also gives this log.
- Effect: the service then tries to store the outcome. If that fails too, the request answers `500`. On `/v1/notify` it answers `503`. On MCP it returns a tool error. Every retry of the sender sends the alert again, until a write succeeds.
  - One exception exists. The reservation may have been written, although it returned an error. If storing the outcome then fails, the `sending` row stays. Retries get `503` for 2 minutes. After that, one retry sends again. The alert is not lost. If no retry comes, the event keeps the status "Sending now".
- Action: check that the database accepts writes. If one event repeats while other events are stored, check its payload. For example, PostgreSQL refuses a NUL character (`\u0000`) in a payload.

### Redis is down
Start-up fails if `REDIS_URL` is set and unreachable. At runtime the service keeps working and treats events as unique (`dedup check failed; treating event as unique`), so duplicates may get through but nothing is suppressed.

A Redis that hangs can slow `standard` and `background` events for some seconds. The dedup check does not delay a `critical` event for more than 250 ms. This applies to `redis://` and to `rediss://` (TLS). The service then writes the same warn log and sends the event.

### The database restarts or fails over
Requests fail for a short time with `500` or `503`. The dispatcher and the attention worker try again, and queued jobs stay in the database. A `critical` event is sent inline, or the sender gets a `5xx` and must send it again. Delivery of a `critical` event is at least once.

### Start-up is slow or waits after an upgrade (milestone 49a)
The service builds the missing indexes of the large tables before it listens. A second replica waits for the first one. A start also waits while any index build runs in the database. Look at the progress:

```sql
SELECT pid, phase, blocks_done, blocks_total FROM pg_stat_progress_create_index WHERE datname = current_database();
```

A build waits for transactions that started before it. Find a long one in `pg_stat_activity` (`xact_start`). Do not use `CREATE INDEX` without `CONCURRENTLY` on a live table.

### Log shows `index build failed`
The service runs, but some queries are slower. The next start removes the invalid index and builds it again. You can also run `./migrate`. A `statement_timeout` on the database role stops a long build; remove it for the role that migrates.

### Database is full or slow
Retention deletes events older than `EVENT_RETENTION` (default 90 days) every hour. Lower it, or investigate with `pg_stat_activity`.

The Java service runs the same purge (milestone 43a). It is safe to run both purges on one database. Set the same `EVENT_RETENTION` on both services, because the shorter period wins. To stop retention, set `0` on both services.

 Queries are bounded by `REQUEST_TIMEOUT`; the pool is `DB_MAX_OPEN_CONNS`.

### Requests return 413
Body over `MAX_BODY_BYTES` (default 1 MiB). GitHub payloads are capped at 25 MB by GitHub; raise the limit only if you receive such events.

### Rules edits do not seem to apply
Rules are stored in the `policy_rules` table and edited in the console (Rules and Workflows). `RULES_PATH` or the built-in defaults only **seed an empty table**; after the first start the stored rules win, so editing `rules.yaml` alone changes nothing. The one exception: a `locked: true` rule in the file that is missing from the table is added back at start-up. To start over, `DELETE FROM policy_rules;` and restart. Restart **all** replicas of both services, and do not edit rules before the restart is complete.

A change on one replica reaches the other replicas at their next reload (`CONFIG_REFRESH_INTERVAL`, default 10 seconds). If a change does not arrive, look for these log messages:

- `reloading the rules failed; keeping the rules in force` (Java: `reloading failed; keeping the last good set`). The `error` field gives the cause. Make sure that the database answers.
- `the stored rules are refused; keeping the rules in force`, with the key `rule` (the name of the locked rule that fails). A person or a script changed `policy_rules` directly, or the replicas have different rules files. The replica that writes this warning still uses the protected rules. The gauge `rules_stored_list_refused` is `1` on that replica. The service writes the warning one time for each different stored list, so one line is enough to act. Do these steps:
    1. Do not restart a replica.
    2. Compare `policy_rules` with the rules file.
    3. Repair `policy_rules`. Make each locked rule locked, enabled and equal to the rule in the file.
    4. Make sure that each replica writes `the stored rules are accepted again` and that the gauge is `0`.
    5. Restart a replica only after the repair, if a restart is still necessary.
- While the stored rules are refused, each rule edit in the console answers `409` with `the stored rules drop or weaken a locked rule that is in force; repair the stored rules`. This includes create, update, delete, reorder and "apply suggestion". Nothing is saved. Repair `policy_rules` first, then do the edit again.
- The "start over" step (`DELETE FROM policy_rules;`) also removes the locked rules. Thus each rule edit answers `409` until all replicas restart and seed the table again.
- The alert `LockedRulesRefused` in `deploy/prometheus/alerts.yml` fires when `max(rules_stored_list_refused) == 1` for 5 minutes. The gauge shows the state of one replica only, so the alert uses `max` across all replicas.
- A restart repairs the locked rules. At start, the rules file wins for each locked rule. The service replaces a stored locked rule that is unlocked, disabled or changed with the rule from the file. The rule keeps its ID. The service writes the warning `a stored locked rule differs from the rules file; the rules file wins`, with the key `rule`. The locked rules also follow the order of the file. A locked rule that the file does not name stays as stored.

### Live updates show "Reconnecting"
The console reads `GET /api/stream` (server-sent events) and falls back to polling every 15 seconds, so nothing is lost while it reconnects. Behind a reverse proxy the stream needs response buffering off and a read timeout above 60 seconds (the service already sends `X-Accel-Buffering: no` and a heartbeat every 25 seconds). A wrong API key or a `503` makes the console retry slowly on purpose. The broker is in process: with several replicas a console hears about events handled by the replica it is connected to, and polling covers the rest. At most 100 streams are accepted per replica (`503` with `Retry-After` beyond that).

### A muted or quiet-hours event looks wrong
Preferences (Preferences screen, `GET`/`PUT /api/preferences`) apply to standard and background events only. A muted source or repository becomes `background` with status `digest` and the reason "muted in your preferences"; quiet hours give a standard event status `delayed` and a reason naming when the window ends. Critical events are never changed. Preferences are one row in the `preferences` table.

### Channel test returns 429, 409 or 502
`POST /api/channels/{id}/test`: 429 means a test was sent in the last 10 seconds; 409 means the channel is not configured (see the variable named on the Channels screen); 502 means delivery failed, and the reason is in the service log, not in the response.

### Standard events are not being delivered
Check `NOTIFY_STANDARD_CHANNELS` (empty means standard events are only recorded) and that the named channel is configured on Channels. Muted, held, quiet-hours and merged events are not delivered by design. Open Channels > Deliveries: *Waiting* means the dispatcher has not reached the job or it is backing off; *Gave up* shows the redacted error and a Retry button. A job is dead at once if its number is invalid or its channel was un-configured after queuing.

### Email through Novu fails with `novu did not process the trigger`
Novu accepted the request but did not run the workflow. The status in the error tells why, for example `trigger_not_active` or `no_workflow_active_steps_defined`. Activate the workflow `NOVU_WORKFLOW_ID` in Novu and check that it has an email step. `status unknown` means that the reply had no readable status. SMTP sends the email if it is configured. The queue tries a queued job again, 5 times in total.

### SMS
`SMS_GATEWAY=mock` only logs (the Channels screen shows "Mock"). For production set `SMS_GATEWAY=sns` with `AWS_REGION`, `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` (SNS must be out of the SMS sandbox for the account), or `http` with `SMS_HTTP_URL`, `SMS_HTTP_HEADERS` and `SMS_HTTP_BODY`. Numbers are E.164 and come only from `SMS_RECIPIENTS`. `SMS_DAILY_LIMIT` (default 50) caps queued texts per UTC day; critical events are never capped.

### Signing in and accounts
Set `AUTH_BOOTSTRAP_EMAIL` and `AUTH_BOOTSTRAP_PASSWORD` once to create the first admin (nothing happens if an account already exists). People then sign in at the console; admins add others under Users & Access. A person who is locked out waits fifteen minutes; an admin can reset their password. If the only admin is lost, add a new database row or start a fresh service with the bootstrap settings and an empty `users` table. List the console's origin in `CORS_ALLOWED_ORIGINS`. Put the console and the service on one site, so the default `AUTH_COOKIE_SAMESITE=lax` works ([one site](deployment.md#console-and-api-on-one-site)). `none` is only for two sites; it forces `Secure` and the service logs a warning at start-up.

### Reset or verification emails do not arrive (milestone 47a)
1. Read `GET /api/auth/status`. If `passwordReset` is `false`, set `CONSOLE_URL` and an email provider.
2. Search the logs for `account mail failed`. The line shows the `stage` and, for SMTP, the `smtp_code`.
3. Search the logs for `account mail dropped`. It shows that too many mails wait.
4. Examine the SMTP or Novu settings. Send a test on the Channels screen.
5. Tell the person to wait one hour. An account gets a maximum of three reset mails and three verification mails in one hour.

The service sends no mail to a disabled or rejected account. It sends no reset mail to a single sign-on account. The request answers `202` in all these cases.

A person can find that a different person made an account with their address. Tell the person to use "Forgot your password?". The reset gives the account to the owner of the mailbox. Examine the request before you approve it.

With `AUTH_EMAIL_VERIFICATION=required`, a person without the mail stays `unverified`. Set the value to `off` to let approved people sign in.

### Single sign-on (Microsoft Entra ID)
Register an app in Entra ID, add `PUBLIC_URL/api/auth/oidc/callback` as a web redirect URI, create a client secret, then set `ENTRA_TENANT_ID` (a tenant ID or domain, not `common`), `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `PUBLIC_URL`, `CONSOLE_URL` and `OIDC_ALLOWED_DOMAINS` (comma list of email domains whose people may be created as members; empty means only existing accounts can sign in). With several replicas set the same `AUTH_SECRET` on each. A refused sign-in returns to the console with `?signin=denied` or `failed`; the reason is in the audit log or the service log, never in the address.

A first sign-in needs `email_verified` set to `true` in the ID token. This applies to a link to an existing account and to a new account. Microsoft Entra ID normally does not send this claim, so a first sign-in with Entra ID is refused. The audit log then shows `email not verified by identity provider`. Identities that are already linked sign in as before.

A `503` from `/api/auth/oidc/callback` means that four sign-ins already wait for the provider. Examine the provider. A `503` from `/api/auth/oidc/start` is possible only before the service has the discovery document of the provider.

A person who had a password and signs in with single sign-on for the first time loses the password. A disabled or pending account also loses its password at the link. The audit line is `sso.linked`. If a step of the link fails, the audit line is `sso.link_failed` and the person can sign in again with the password if it is still there.

A password reset does not give the password back, because an account without a password cannot reset. This is also true when no mailer is set. To restore password sign-in, an admin sets a new password with `PATCH /api/users/{id}`.

### An event was not delivered because of an override
Open the event: its decision reason names the override ("never notify override for github / star"). Preferences > Always and never notify lists every override with who chose it; remove it there. Critical events ignore overrides, so a missing critical alert is a different problem (see "Critical alerts are not arriving"). To stop members from creating overrides set `OVERRIDES_ADMIN_ONLY=true`.

### Digests are empty, or something was held that should not be
A digest covers events whose outcome is `digest` or `delayed` since the last one. If it is empty, nothing was held: check Activity for outcomes. If something was held that should not be, open it and press "Explain in words": it names the rule, any override and whether Attention Intelligence took part. To stop Attention refining a rule, edit the rule and turn off "Let Attention refine this"; to stop it everywhere set `ATTENTION_CLASSIFY=false`. A digest is only delivered when `NOTIFY_DIGEST_CHANNELS` names a configured channel; otherwise it is stored and visible under Digests. Digests are made every `ATTENTION_DIGEST_EVERY` (`24h` is typical) or by an admin on request. All Go replicas share one schedule. Java makes no scheduled digest with a database. A digest on request starts the interval again.

### A scheduled job does not run
The digest, the learning run and retention each have a row in `schedule_leases`. Read `holder`, `lease_until` and `last_run_at`. A job runs when `lease_until` is in the past and `last_run_at` is one interval old or more. A replica that stopped during a job holds the lease until `lease_until`. A log line says "skipped" when the service cannot read the table. Do not delete a row while a job runs.

### An app user was not emailed (`POST /v1/notify`)
Read the `decisionStatus` and reason of the event first (the 202 answer carries the status; the reason is stored with the event). Then, in this order:
- `sent` with "in-app only: no email provider is configured": configure SMTP or Novu (see deployment.md). Nothing was queued.
- `sent` with "in-app only: no email address on file", or a critical event that reached nobody: the person has no contact. `PUT /v1/tenants/{tenantId}/users/{userId}/contact` with their email. A tenant event is never sent to the workspace's channels instead.
- `digest` (or `held`): a mute in the person's preferences (a mute holds even an event sent with `bypassDigest`; only a critical event overrides it), a background rule or a digest-only `channels` list, or the request or rule allowed only webhook (not delivered to app users), or only Slack for a person with no Slack id or on a service without `SLACK_BOT_TOKEN`. `GET /v1/tenants/{tenantId}/users/{userId}/preferences` and `GET /v1/rules?tenantId=` show the settings.
- `budget_exceeded`: the person used their hour's interruptions (`ATTENTION_BUDGET_PER_HOUR`, counted per person). In-app is unaffected.
- `delayed`: the person is in quiet hours; the email job is due when the window ends.
- `queued` but nothing arrived: no Go dispatcher is running (`DISPATCHER_ENABLED=false` everywhere), or the job is dead. `GET /api/deliveries` does not list tenant jobs; look in `delivery_jobs` where `tenant_id <> 'default'` (`status`, `last_error`, addresses are masked as `<email>`). "person has no email address" means that the contact was removed after the job entered the queue.
- Taskify reports 503 for a critical event: the inline email failed (the log says `tenant notify failed` with the masked reason). Nothing was stored; Taskify's retry sends it again once the mail server answers.
- Logs and spans never carry a tenant id, user id, title, body or address; use the `event_id` (the answer's `id`).

### A personal test message does not arrive (milestone 47d)
1. Call `GET /api/me/delivery`. Read `reason` for the channel.
2. If the answer to the test is `409`, set `PERSONAL_DELIVERY=on`.
3. If the answer to the test is `503`, set `DISPATCHER_ENABLED=true` on the service that you call. If the job stays `pending`, make sure that a Go dispatcher runs.
4. Read `last_error` of the job in `GET /api/deliveries`. For `slack error: missing_scope`, add the scope `users:read.email` to the Slack app.

### Slack DMs are not arriving (`POST /v1/notify`, milestone 40d-2)
Check in this order. Tenant Slack messages are not listed in `/api/channels` or `/api/deliveries`; look in `delivery_jobs` where `tenant_id <> 'default'` and `channel = 'slack'` (`status`, `last_error`), and for a critical event in the log (`critical slack direct message failed`, with the same code).
- No job at all: `SLACK_BOT_TOKEN` is unset (the start-up log says `Slack direct messages ... are disabled`), the person's contact has no `slackUserId`, or the request or a rule excludes `slack` from `channels`. The event's reason shows how it was routed.
- Job `pending` with attempts: Slack is rate limiting or down. `slack rate limited the request` waits at least Slack's `Retry-After`; `slack returned status 5xx` and network errors retry with backoff (30 s doubling to 1 h, five attempts).
- Job `dead`, by `last_error`: `slack error: invalid_auth`, `not_authed` or `token_revoked`: the token is wrong, revoked or from another app; set a new `SLACK_BOT_TOKEN` and restart; dead jobs are not retried by themselves, see the requeue steps below. `account_inactive`: the bot's account was deactivated. `channel_not_found` or `user_not_found`: the `slackUserId` is wrong or belongs to a different Slack workspace than the bot; fix the contact. `invalid_blocks` or `msg_too_long`: a service bug or an extreme body; report it. `slack direct messages are not configured`: a job was queued, then the token was removed. `person has no slack address`: the contact changed after the job entered the queue. `unknown_error`: Slack answered with a code the service does not keep.
- A critical event with no Slack message: it is best-effort by design (the email is the delivery); check the log line above. The email and the answer to the app are not affected by Slack.
- **Many Slack jobs `dead` after a token problem:** a revoked or invalid token (`invalid_auth`, `not_authed`, `token_revoked`, `missing_scope`) dead-letters every pending tenant Slack job, and fixing the token does not revive them. After setting the new `SLACK_BOT_TOKEN` and restarting, requeue them like callbacks (only for events you still want delivered):
  `UPDATE delivery_jobs SET status = 'pending', attempts = 0, next_attempt_at = NOW(), last_error = '' WHERE channel = 'slack' AND tenant_id <> 'default' AND status = 'dead' AND last_error LIKE 'slack error: %';`
- **Rate-limit bursts:** a burst of Slack `ratelimited` answers uses attempts like any retryable failure; after the limit the standard DM dies. Requeue with the statement above once the burst is over.
- **Shutdown and critical DMs:** at shutdown the service waits up to 10 seconds for in-flight critical Slack sends; `shutdown did not wait for every critical slack send` (with an `unfinished` count) means some were cut off. More than 16 sends at once are skipped (`critical slack skipped: too many sends in flight`); the emails are not affected.
- The message arrives without buttons: `ACTIONS_PUBLIC_BASE_URL` and `ACTIONS_SIGNING_SECRET` are unset, or the notification has no `actionUrls`.

## Deploying

0. Pick the release: images are tagged with the version from the `VERSION` file (for example `0.40.0`, `0.40`, `latest`, `sha-<commit>`); deploy a version tag, not `latest`. After the rollout `GET /health` must return that `version`. See [deployment.md](deployment.md#releases-and-images).
1. Create the Secret `notification-service-secrets` out of band. The file `k8s/secret.example.yaml` shows the keys and the command. Never commit real values.
2. For Kubernetes, set the image tags in `k8s/go/deployment.yaml` to the release. Set the tags in `k8s/java/deployment.yaml` too, if you run Java. See [k8s/README.md](../k8s/README.md).
3. Apply the Go manifests with `kubectl apply -f k8s/go/`. Rolling updates are safe: migrations are idempotent and run under an advisory lock.
4. When the Go pods are ready, apply the Java manifests with `kubectl apply -f k8s/java/`. Skip this step if you do not run Java.
   - **The Java pods restart at first.** The Java service never migrates. It waits up to 60 seconds for the schema, then exits. Kubernetes restarts it. The restarts stop when the Go service has migrated.
   - If the restarts do not stop, check these items:
     - The Go pods are ready.
     - The Go pods use the correct `DATABASE_URL`.
     - Both services read the same Secret.
5. Verify: `/health` is 200, then send a signed test webhook.

**Upgrade across milestones 40b, 43b, 43c and 43d (from 49a).** The service builds the eight indexes of these milestones with `CREATE INDEX CONCURRENTLY`. Writes continue during the build. You do not have to build them by hand.

- The service builds them before it listens. With more than 1 million events, run `./migrate` as a one-off job before the rollout. The old version continues to serve during the build.
- The migration transaction before the build is short. Its `ALTER TABLE` statements lock the table until the commit.
- The [milestone record](milestones/milestone-49.md#lock-time-measurements) gives the measured times.
- If a build fails, see "Log shows `index build failed`".

## Check the delivery providers with real accounts

Milestone 49c. These checks send **real** email and text messages, and they can cost money. Only the owner runs them.

**Rules for each run**

- Use one test mailbox and one test number that you own.
- Set the credentials in your shell only. Do not put them in a file in the repository, a log or a record.
- Keep Amazon SNS in the SMS sandbox. Verify the destination number there first.
- Record the service, the version, the date and the result only. Do not record an address or a number.

**Prepare**

1. Publish the SPF and DKIM records of the sender domain.
2. Create a Novu workflow with the identifier `attention-orchestration` and one email step. The step uses `title`, `message`, `agent` and `group` from the payload.
3. Verify the destination number in the SNS sandbox of one region.

**Variables of the live tests**

| Variable | Needed for | Value |
|---|---|---|
| `LIVE_SMTP_HOST`, `LIVE_SMTP_PORT`, `LIVE_SMTP_USERNAME`, `LIVE_SMTP_PASSWORD`, `LIVE_SMTP_SENDER` | SMTP | The mail server. The port is `587` if you do not set it. The tests require STARTTLS |
| `LIVE_EMAIL_TO` | SMTP, Novu | The test mailbox |
| `LIVE_NOVU_API_KEY`, `LIVE_NOVU_WORKFLOW_ID`, `LIVE_NOVU_API_URL` | Novu | The last two are optional |
| `LIVE_AWS_REGION`, `LIVE_AWS_ACCESS_KEY_ID`, `LIVE_AWS_SECRET_ACCESS_KEY`, `LIVE_AWS_SESSION_TOKEN` | SNS | The session token is only for temporary keys |
| `LIVE_SMS_TO` | SNS | The verified number, for example `+91...` |

A test is skipped when one of its variables is not set.

**Run the adapter checks**

For the Go service, from `go-server/notification-service`:

```bash
go test -tags live -count=1 -run Live -v ./pkg/delivery/ ./pkg/sms/
```

With all variables set, this command sends 6 emails and 3 text messages.

For the Java service, from the repository root in Git Bash:

```bash
MSYS_NO_PATHCONV=1 docker run --rm -v "$(pwd -W):/app" -v m2cache:/root/.m2 \
  $(env | grep -o '^LIVE_[A-Z_]*' | sed 's/^/-e /') \
  -w /app/java-server/notification-service maven:3.9-eclipse-temurin-17 mvn -Plive test
```

With all variables set, this command sends 5 emails and 2 text messages. The profile `live` runs the live tests only.

**Run the end-to-end check**

1. Start the service with its usual settings (`SMTP_*`, `NOVU_*`, `SMS_*`, `AWS_*`). Set `SMTP_REQUIRE_STARTTLS=true` and `SMS_DAILY_LIMIT=5`. The Compose file holds placeholder SMTP values, so run the binary or add a local override file.
2. Write the service log to a file.
3. Set `LIVE_EMAIL_TO`, `LIVE_SMS_TO` and the secrets to the values that the service uses.
4. Run the script:

```bash
python scripts/verify_delivery.py --go http://localhost:8080 --expect email,sms --send --log-file go.log
```

Without `--send`, the script sends nothing. It reads `/health` and the channel list. Add `--java <url>` for the Java service.

**Check by hand**

1. Open the test mailbox. Check that each message is in the inbox, not in spam. Check the SPF and DKIM results in the message headers.
2. Open the Novu dashboard. Check that there is one subscriber for each recipient and no failed step.
3. Daily cap: set `NOTIFY_STANDARD_CHANNELS=sms` and `SMS_DAILY_LIMIT=5`. Send 6 standard events. Five arrive. Channels > Deliveries shows the sixth as *Gave up*, with `daily limit of 5 sms messages reached`.
4. Send one more critical event. It must arrive, because the cap does not apply to it.
5. SNS errors: set `LIVE_SMS_TO` to a number that is not verified. Run `TestLiveSNS`. Record the status that SNS gives.
6. Search the service log for the number. The mock gateway masks it, and no other line may hold it.

Record each result in [milestone 49](milestones/milestone-49.md#phase-49c-delivery-providers).
**Upgrade to milestone 50b.** The service builds the index `events_agent_idx` with `CREATE INDEX CONCURRENTLY`, as the indexes above. Writes continue during the build. You do not have to build it by hand. With more than 1 million events, run `./migrate` as a one-off job before the rollout.

## Backup and recovery

All durable state is in PostgreSQL: events, accounts, rules, queues, feedback and tenant data. Redis holds only the dedup window and the budget counters.

**Targets (owner decision D9, milestone 49).**

| Install | Backup | RPO | RTO |
|---|---|---|---|
| Self-hosted | `scripts/backup_postgres.sh`, nightly, kept 14 days, on encrypted storage | One backup interval (24 hours when nightly) | Less than 1 hour |
| Managed PostgreSQL (Neon, RDS) | The provider's point-in-time recovery | 5 minutes | Less than 1 hour |

**Redis is not backed up.** This is by design. If you lose Redis, dedup and the budget fail open for one window. Some standard events can then repeat once. Critical events do not use Redis, and they are not affected.

**Backups contain personal data**, for example email addresses and event payloads. Keep them on encrypted storage only. Examples are an encrypted disk (BitLocker, LUKS) or a bucket with server-side encryption. Never commit a backup. Git ignores `backups/` and `*.dump`.

### Make a backup

1. Set `DATABASE_URL` to the database. Use an environment variable. Do not write the password in a file in the repository.
2. Run `sh scripts/backup_postgres.sh` from the repository root.
3. Make sure that the script writes `backup done`.

The script runs `pg_dump -Fc` in the `postgres:16` image, so you do not need a local PostgreSQL client. It writes `backups/attention-<UTC time>.dump` and a `.sha256` checksum file. It reads the archive back to make sure that it is complete. Then it deletes its own backups that are older than 14 days.

| Setting | Default | Effect |
|---|---|---|
| `BACKUP_DIR` | `./backups` | The folder for the backups. Put it on encrypted storage. |
| `BACKUP_KEEP_DAYS` | `14` | The script deletes its backups that are older than this. `0` keeps all backups. |
| `BACKUP_DOCKER_NETWORK` | none | Runs `pg_dump` on this Docker network, for example the Compose network with the host `postgres`. |
| `PG_IMAGE` | `postgres:16` | The image with `pg_dump`. Its major version must be equal to the server version or newer. |

The script changes a `localhost` or `127.0.0.1` host to `host.docker.internal`, because `pg_dump` runs in a container. On Windows, run it in Git Bash. The script sets `MSYS_NO_PATHCONV=1` itself.

**Nightly schedule.** On Linux, add a cron line, for example `0 2 * * * cd /opt/attention && DATABASE_URL=... sh scripts/backup_postgres.sh`. Keep `DATABASE_URL` in a file that only the backup user can read. On Windows, use Task Scheduler with `bash.exe -lc "..."`. Copy each backup to a second location, because a backup on the database host is lost with the host.

### Restore from backup

**Do a drill first.** The drill restores into a new container. It never touches a live database.

1. Start Docker. You also need Go, `curl` and `openssl` (Git Bash has `curl` and `openssl`).
2. Optional: set `DRILL_LOGIN_EMAIL` and `DRILL_LOGIN_PASSWORD` to a test account that is in the backup.
3. Run `sh scripts/restore_drill.sh backups/attention-<UTC time>.dump`.
4. Make sure that the last line is `RESULT: PASSED`.
5. Record the RTO line and the backup time in the drill log of the milestone 49 record.

The drill does these steps, and it measures the time of each step:

1. It compares the backup with its `.sha256` file.
2. It starts a new `postgres:16` container. The name starts with `attention-restore-drill-`. The port is `DRILL_PG_PORT` (default `55440`), on `127.0.0.1` only.
3. It runs `pg_restore` in one transaction. If the restore fails, the database stays empty.
4. It builds the Go migrate command and the Go service.
5. It runs the migrate command. The schema must not change. If it changes, the backup comes from an older release.
6. It starts the Go service on `DRILL_SERVICE_PORT` (default `18090`). The service has no Redis, no delivery provider, no model and no dispatcher. Retention is off. Thus the drill sends nothing to people, and it does not change the restored queue.
7. It does the smoke checks:
   - `/health` answers 200.
   - The event count and the latest event time. With `DRILL_EXPECT_EVENTS`, the count must be equal to that value.
   - A contract subset: `/events` with and without the key, a signed webhook, a redelivery, an unsigned webhook (401).
   - Sign-in with the test account (skipped without `DRILL_LOGIN_EMAIL`).
   - A critical event is `critical` and `sent` inline.

Then it removes the container. Set `DRILL_KEEP=1` to keep it for inspection.

**Restore a live install.** Do this only after a drill of the same backup passed.

1. Stop the services that write to the database: the Go service, the Java service and the workers.
2. Create a new, empty database. Do not restore over the old database. Keep it until the new one works.
3. Run `pg_restore --no-owner --no-acl --single-transaction --exit-on-error -d <new database URL> <backup file>`. You can use the `postgres:16` image, as the drill does.
4. Set `DATABASE_URL` of the Go service to the new database. Start the Go service first. It migrates the schema.
5. Start the Java service, if you run it.
6. Do the [smoke checks](deployment.md#smoke-checks). Send one critical test event, and make sure that it arrives.
7. Tell the users that the events after the backup time are lost. GitHub can redeliver recent webhooks from the webhook settings page.

**Managed PostgreSQL.** Use the point-in-time recovery of the provider to a new branch or instance. Then do steps 4 to 7.

### Attention model (milestone 26)
By default Attention Intelligence is the built-in rules-with-reasons heuristic. To use a model, set `ATTENTION_PROVIDER=ollama` (with `OLLAMA_URL` and `OLLAMA_MODEL`) or `ATTENTION_PROVIDER=claude` (with `ANTHROPIC_API_KEY`). Check `GET /api/attention/status` as an admin: `breaker` should be `closed`, and `fallbacks` should stay small compared with `calls`. A rising `fallbacks` count with a `lastError` means the model is down, too slow (raise `ATTENTION_TIMEOUT`) or answering outside the strict JSON format (use a stronger model). Nothing breaks meanwhile: the heuristic answers. A breaker that stays `open` is retried every 30 seconds. To stop any model use immediately, unset `ATTENTION_PROVIDER` and restart. Critical events are never sent to a model, and digests and explanations show a "Written by" badge so you can tell who wrote them.
