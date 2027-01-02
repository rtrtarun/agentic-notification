# Java notification service

The Java implementation of the Attention Orchestration platform (`java-server/notification-service`). It follows the Go service milestone by milestone and must behave the same; a shared HTTP contract ([contract/](contract/README.md), 39 files) is replayed against both, so "the same" is checked by tests. Current milestone: [milestones/](milestones/README.md); finished milestone records (34 to 38): [archived/milestones/](archived/milestones/). Operating notes: [the service README](../java-server/notification-service/README.md).

## What it does today
Each item works as in Go; the milestone and contract file that prove it are in brackets.

- **Ingestion** (34, 35; files 02, 05, 07): `POST /webhooks/github` (HMAC signature, size limit, event and delivery id validation; a redelivery answers 200 `duplicate`) and `POST /notify` (API key, SSRF host allow-list, one-line title, size limits, no caller-chosen SMS numbers).
  - The service removes U+0000 from event text and payloads before the rules.
  - It also removes U+0000 from feedback reasons, override notes, rules and account names.
  - It refuses a rule condition or an override field that has only U+0000.
  - It refuses JSON with more than 1,000 nesting levels. The Go service accepts up to 10,000 levels.
  - It refuses an identifier that contains U+0000.
  - It stores U+FFFD in place of an unpaired surrogate escape, as the Go service does.
- **Reserve, then deliver, for critical events** (45b; Go 45a):
  - The service stores a critical event as `sending` before it sends it inline. The lease is 2 minutes (`events.reserved_until`).
  - While a send is in flight, a repeat answers `503` with `Retry-After: 5`. MCP `publish_event` returns a tool error.
  - A failed send releases the reservation, so the retry sends again. The service takes over a stale reservation.
  - If the database refuses the reservation, the service sends the alert anyway.
  - The service obeys a reservation that the Go service holds on a shared database.
- **Layer 1, deterministic, no AI** (34, 35, 37a; files 03, 04, 08, 11): normalization; rules from the shared `rules.yaml` (strict decoding, locked critical rules first) and the shared `policy_rules` table (run-time reload); rule `payloadMatch` (up to five predicates: eq, ne, gt, gte, lt, lte, exists over a dotted path, with `branch`, `author` and `severity` aliases) and per-rule `channels` (a critical rule cannot choose channels); deduplication (memory, or Redis shared across replicas and with Go, failing open at run time); threading.
- **Critical events** are decided by rules alone. They are delivered inline before they are stored. They never reach AI, merging, muting, delay, budget or the queue. If any channel fails, delivery fails, and the sender retries. The `SacredInvariantTest` cases prove it.
- **Delivery** (35, 41a to 41c; files 09, 28, `providers/novu-trigger.json`, `providers/sns-publish.json`):
  - Email: SMTP, or Novu when `NOVU_API_KEY` is set. SMTP is the fallback for Novu.
  - A Novu trigger counts only when the reply is `acknowledged` with the status `processed`, as in Go.
  - Slack and Teams webhooks.
  - Text messages: `SMS_GATEWAY=mock`, `http` or `sns`. The service sends texts to `SMS_RECIPIENTS` only. `SMS_DAILY_LIMIT` caps the queued texts across every tenant (default 50). Critical texts are never capped.
  - Providers send at the same time.
  - Standard and background events use a durable PostgreSQL queue. The queue retries with doubling backoff, keeps dead letters, supports manual retry and uses leases that survive a crashed worker. It uses `FOR UPDATE SKIP LOCKED`.
- **Channels API** (41d; file 29):
  - `GET /api/channels` lists `email`, `slack`, `teams` and `sms`, with each target masked.
  - `POST /api/channels/{id}/test` sends one `[TEST]` message through that channel only. Only an admin or the API key can call it.
  - A channel accepts one test each 10 seconds.
  - A test does not use the pipeline or the queue. It does not count against `SMS_DAILY_LIMIT`.
  - A failed test logs the cause. The log does not contain a webhook path or a recipient address.
  - An email address is masked by its first character. Go masks by its first byte, so the two differ only for a first letter outside ASCII.
- **Accounts** (36; file 10): sign-up with admin approval (`AUTH_SIGNUP=approval`, default off), sign-in (`403` with `code` `pending` or `rejected`), sign-out, `GET /api/auth/me`, `GET /api/auth/status`, and admin `GET`/`POST /api/users`, `PATCH /api/users/{id}`. `HttpOnly` session cookie plus CSRF token; the API key still works. Passwords are argon2id in Go's format, so an account made by one service signs in on the other.
- **Single sign-on** (47c; files 36, 38, 39, `providers/oidc-transaction.json`): any OpenID Connect provider, or Microsoft Entra ID with `ENTRA_TENANT_ID`.
  - `GET /api/auth/oidc/start` and `GET /api/auth/oidc/callback` work as in Go. The result goes to `CONSOLE_URL` with `signin=denied` or `signin=failed` when the sign-in is refused.
  - Authorization code with PKCE and nonce. Only RS256 tokens are accepted.
  - The service finds the account by `(issuer, subject)`. Without a link, the ID token must have `email_verified` set to the boolean `true` (security fix S1). A missing claim, the text `"true"` and `false` are refused.
  - With a verified email, the service links the account that has that email. If there is none, it makes a new member, but only for a domain in `OIDC_ALLOWED_DOMAINS`.
  - The first link by email to an account that has a password removes the password, ends all sessions of the account, and then links (owner decision S2). The audit line is `sso.linked`. A password reset does not restore password sign-in. An admin can set a new password. A link marks the account as verified.
  - Java has no `GET /api/audit`. Read the audit lines `sso.linked` and `sso.link_failed` in the `audit_log` table, or use the Go service.
  - The transaction cookie has the Go format. With the same `AUTH_SECRET`, a sign-in can start on one service and finish on the other behind one address.
  - A maximum of four callbacks can wait for the provider at the same time, so that a slow provider does not stop `critical` events. The service answers the next one with `503` and `Retry-After: 5`, as Go does. `GET /api/auth/oidc/start` takes a place only when it must fetch the discovery document (owner decision S3).
  - The token address and the key address from the provider must use `https`. The service does not read `HTTPS_PROXY`.
  - The service needs the column `users.email_verified`. Upgrade the Go service first.
- **Feedback and overrides** (37b; file 12): `POST /feedback` (opened, dismissed, undo, always, never, reply) and `/api/overrides`. An override outranks quiet hours, judgement and the budget for non-critical events; "never" on a critical event is refused; `OVERRIDES_ADMIN_ONLY=true` makes a member's choice only a signal.
- **Attention Intelligence, heuristic** (37c; file 13): a deterministic classifier that can only move an adaptive standard event to background and never sees a critical one (`GuardedClassifier`); explanations (`GET /api/explain/{eventId}`); digests (`GET /api/digests`, `GET /api/digests/{id}`, admin `POST /api/digests/generate`, `501` with a database (K5), `409` while the same process makes a digest, scheduled by `ATTENTION_DIGEST_EVERY` only without a database); the attention budget (Redis with Go's key and script, so both services count one budget, or memory), which holds over-budget events for the next digest and never drops them; `GET /api/attention/status`.
- **Learning** (38a, 38c; files 14, 15): suggestions (`GET /api/learning/suggestions`, admin apply and dismiss, the same suggestion id as Go) and offline score tuning (admin `POST /api/learning/runs`, `GET /api/learning/runs`, `GET /api/learning/adjustments?status=`, admin approve, reject and retire). **Nothing changes until an admin approves**; the heuristic reads only an in-memory snapshot; critical events are never counted and a scope a critical or locked rule covers is never proposed; an explicit override still wins. The arithmetic and ids match Go's, and the tables are shared with one running run across both services.
- **Agent steps and traces** (39a; file 16): `POST /api/events` (one step of an agent run: `traceId`, `parentEventId`, `agentName`, `severity`, telemetry in `metadata`) through the same pipeline as a webhook; an agent's `severity` is only data for rules and never sets the class. `GET /api/events?traceId=` (and `/events`) narrows the list to one run; `GET /api/traces` and `GET /api/traces/{id}` group steps into runs with depth, totals, worst class and status, ties broken exactly as in Go. One run is one thread (`<source>:trace:<run>`), and two steps merge only when they share the run, type, parent, step kind and attempt, with Go's key text, so Redis deduplicates a step across the two services (fixed in 39d, finding F15; before it, Java put every agent step of one source in one thread). The Python SDK works against this service (39d).
- **MCP server** (39b; file 17): `POST /api/mcp`, one JSON-RPC 2.0 message per request, protocol `2024-11-05` whatever the client proposes, tools `publish_event`, `get_recent_events`, `notify_user` and `explain_decision`, acting only as the REST API does; a notification gets 202 with no body. Go's stdio `cmd/mcp-server` pointed at this service (`AGENTPULSE_URL`) gives a stdio MCP server too; Claude Code 2.1.328 and the MCP Inspector 2.16.0 used it through that server in 39d.
- **Tracing and span export** (39c; file 18): every response except `/health` and `/healthz` carries a W3C `traceparent` that continues a valid incoming one and keeps its sampled flag (only bit 0 means sampled); requests, the pipeline and its steps are spans with Go's names and attributes, the span context passed explicitly as a parameter (no `ThreadLocal`). With `OTEL_EXPORTER_OTLP_ENDPOINT` set, sampled spans go to a collector as OTLP/HTTP JSON through a bounded, never-blocking buffer; retries only after a network error, 429 or 5xx; no payload or error text is ever exported. Read back from Jaeger 2.11.0 by `scripts/verify_jaeger.py` in 39d.
- **Metrics** (42b; file 30, `providers/metrics-render.txt`):
  - `GET /metrics` uses the Go names, labels and buckets. It needs the API key or a session. [metrics.md](metrics.md) lists the differences in the values.
  - A queue that cannot be read in 2 seconds leaves out only the gauge.
  - `Authorization: Bearer <key>` works on each protected route, as in Go. `X-API-Key` wins when a request has both.
  - The counters only observe. They do not change a decision.
- **Analytics and activity** (42c; file 31):
  - `GET /api/analytics?range=24h|7d|30d` and `GET /api/activity?limit=1..200` answer as in Go.
  - The numbers come from the newest 1000 events of the console workspace.
  - The service reads the inbox state and the action trail that the Go service writes. It does not write them.
- **Event retention** (43a):
  - The service deletes events older than `EVENT_RETENTION` (default 90 days). It does this at the start, then each hour.
  - `0` turns retention off. Without `DATABASE_URL` the service deletes nothing, as in Go.
  - The statement is the Go statement. It covers all tenants, and it includes `critical` events.
  - The database also deletes the `notification_state` and `event_trail` rows of each deleted event.
  - Feedback, digests and delivery jobs stay.
  - The purge has its own thread. It does not run on a request, so it does not delay a `critical` event.
  - If a redelivery arrives after the purge, the service processes it as a new event, as in Go.
  - Difference from Go: the statement stops after one hour. The Go service sets no time limit.
- **Other API:** `GET /health` and `GET /healthz` (open; returns `version`), `GET /events` (cursor-compatible with Go), the rules API (`/api/rules`, `/reorder`, `/test`), `GET /api/policies`, `GET /api/deliveries`, `POST /api/deliveries/{id}/retry`.

## What it does not do yet (Go only)
The interactive API reference (`/docs`, `/openapi.json`), the inbox, CORS (a console on another site cannot use the API in a browser), streaming, a language model for Attention Intelligence (`ATTENTION_PROVIDER` other than `heuristic` is refused at start), quiet-hours preferences, personal digests (`?scope=me` is refused) and delivering digests (they are stored and readable), and per-person budgets and schedules. The order these arrive in is [roadmap.md](roadmap.md) (milestones 41 to 43).


Password reset and email verification (milestone 47b) match Go. Java deletes used and expired tokens (older than 7 days) at start and then each hour (`TokenPurge`), as the Go retention loop does. With Novu as provider, the link goes to Novu in the payload. Java does not limit one mail job to 10 seconds, and it relies on the time limits of the provider. Java has no `hostedSignup` in `GET /api/auth/status`.

## Open items

- **No inbound rate limit (milestone 45e).** The Go service answers `429` over `RATE_LIMIT_PER_MINUTE`. The Java service does not read this setting. Contract file 33 is Go only until then.
- **A Redis that hangs delays `critical` events (found 2026-12-27).** Java runs the dedup check before the inline send (`Pipeline.java`). The Redis timeout is 2 seconds (`JedisKeyStore.java`). Thus a Redis that does not answer can delay a `critical` event by 2 seconds or more. Go has a limit of 250 ms. The Java fix needs its own change.

## Architecture
```text
com.agentpulse.notification
  domain/           Event, Rule, Predicate, DecisionState, Attention, Status (no I/O)
  application/      Pipeline, PolicyEngine, Predicates, RulesLoader, RulesService, GitHubNormalizer, Dedup,
                    Notify, Delivery, QueueOutbox, Dispatcher, Targets, Accounts, Oidc, Overrides, Feedback,
                    Heuristic, GuardedClassifier, Digests, Budgets, Learning, Tuning, AgentEvents, Traces,
                    Mcp, RawJson, Telemetry, Channels, InboxItems, Insights, Retention, and the Ports (interfaces)
  infrastructure/   Config, Database, the PostgreSQL stores (events, rules, deliveries, accounts, feedback,
                    digests, learning, tuning, inbox state), RedisDeduper, JedisKeyStore, the memory stores, Providers
                    (SMTP, Novu, Slack, Teams), SmsGateways (mock, HTTP, SNS), OidcHttp, OtlpExporter, Metrics
  interfaces/       HttpApi (routing), ApiSupport (auth, bodies), NotifyApi, RulesApi, DeliveriesApi, AuthApi,
                    FeedbackApi, AttentionApi, LearningApi, TuningApi, AgentApi, McpApi, ChannelsApi, MetricsApi, InsightsApi, Routes, Signature, Cursor, Query
  Main              the only place concrete classes are built
```
- Plain JDK `HttpServer`, Jackson, HikariCP, Jedis and BouncyCastle (argon2id); no Spring.
- The ports (`EventRepository`, `NotificationProvider`, `Classifier`, `Preferences`, `Budget`, `Outbox`, `Deduper`) are interfaces. `Preferences` has no Java implementation yet; the invariant is still tested against it.
- **The Go service owns the schema.** Java never creates or alters a table; it waits up to 60 seconds for `events`. `go run ./cmd/migrate` (in the Go module) creates the schema on its own, and the Go service migrates on start.
- Redis keys are Go's (`dedup:` plus the dedup key; the budget key and script), so an event seen by one service is a duplicate for the other and both count one budget.
- A `rediss://` address uses TLS. The service checks the certificate and that it names the host, as the Go service does (milestone 49a).
- Where Go's encoding rules leak into answers, Java copies them: JSON keys match without regard to case, whole-number floats are written without `.0`, ids from Go's `json.RawMessage` are echoed byte for byte, and lists break ties as Go's do.

## Configuration
Same names as Go: `PORT`, `API_KEY`, `ALLOW_UNAUTHENTICATED_API`, `GITHUB_WEBHOOK_SECRET`, `ALLOW_UNSIGNED_WEBHOOKS`, `DATABASE_URL`, `REDIS_URL`, `RULES_PATH`, `DEDUP_WINDOW`, `MAX_BODY_BYTES`, `DEFAULT_NOTIFY_EMAIL`, `SMTP_*`, `SMTP_REQUIRE_STARTTLS`, `NOVU_API_KEY`, `NOVU_API_URL` (default `https://api.novu.co`; http or https), `NOVU_WORKFLOW_ID` (default `attention-orchestration`), `SMS_GATEWAY`, `SMS_RECIPIENTS`, `SMS_HTTP_URL`, `SMS_HTTP_HEADERS`, `SMS_HTTP_BODY`, `SMS_DAILY_LIMIT`, `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, `SLACK_WEBHOOK_URL`, `TEAMS_WEBHOOK_URL`, `NOTIFY_ALLOWED_WEBHOOK_HOSTS`, `NOTIFY_ALLOWED_EMAIL_DOMAINS`, `NOTIFY_STANDARD_CHANNELS`, `NOTIFY_BACKGROUND_CHANNELS`, `EVENT_RETENTION`, `LOG_LEVEL`; accounts: `AUTH_BOOTSTRAP_EMAIL`, `AUTH_BOOTSTRAP_PASSWORD`, `AUTH_SESSION_TTL`, `AUTH_COOKIE_SECURE`, `AUTH_COOKIE_SAMESITE`, `AUTH_SIGNUP`; single sign-on: `OIDC_ISSUER`, `OIDC_NAME`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `OIDC_ALLOWED_DOMAINS`, `ENTRA_TENANT_ID`, `AUTH_SECRET`, `PUBLIC_URL`, `CONSOLE_URL`; attention: `ATTENTION_CLASSIFY` (default `true`), `ATTENTION_BUDGET_PER_HOUR` (default `10`, `0` turns it off), `ATTENTION_DIGEST_EVERY` (default `0`: only on request; no effect with a database); `OVERRIDES_ADMIN_ONLY`; learning: `LEARNING_MIN_SIGNALS` (5), `LEARNING_LOOKBACK` (30 days), `LEARNING_MIN_PEOPLE` (2), `LEARNING_MAX_ADJUSTMENT` (20, at most 50), `LEARNING_HALF_LIFE` (14 days), `LEARNING_TRAIN_EVERY` (default `0`: only when an admin starts a run); `DISPATCHER_ENABLED` (default `true`); `CONFIG_REFRESH_INTERVAL` (default `10s`; `0` turns it off; minimum `1s`); span export: `OTEL_EXPORTER_OTLP_ENDPOINT` (unset: off), `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_SERVICE_NAME` (default `notification-service-java`), `OTEL_EXPORT_BATCH` (100), `OTEL_EXPORT_BUFFER` (2048); `APP_VERSION` is set by the image build.

**Secrets from files (milestone 45g).** Each secret that the Java service reads also accepts `<NAME>_FILE`, with the rules of the Go service. See [configuration.md](configuration.md#secrets-from-files-milestone-45g). The Java service also refuses `change-me`, and it logs the same warnings about weak secrets.

**Amazon SNS settings.** With `SMS_GATEWAY=sns`, set `AWS_REGION`, `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. The service refuses to start if one of them is missing or empty. Set `AWS_SESSION_TOKEN` only for temporary credentials. The service does not trim these values. It does not support role-based credentials. No test calls the real SNS service.

**Difference from Go.** The Java service refuses to start if the access key, the secret key or the session token has a character outside printable ASCII, such as a newline. This check applies only with `SMS_GATEWAY=sns`. The error names the setting, but not the value. The Go service does not make this check. With `SMS_GATEWAY=sns`, the Java service also refuses to start with a region that makes no valid host. The Go service fails each send instead.

No `API_KEY` means the API refuses requests. No `GITHUB_WEBHOOK_SECRET` means the webhook refuses, unless the matching `ALLOW_*` flag is set. No `DATABASE_URL` keeps everything in memory.

**Two services on one database:** set the same `EVENT_RETENTION` on both. One replica purges in each hour, and it uses its own period. If one service has `0` and the other does not, the other one deletes.

Also run one queue dispatcher. On the other service, set `DISPATCHER_ENABLED=false`.

The two services share the learning and retention schedules through the table `schedule_leases` (milestone 48d). Upgrade the Go service first: the Java service waits for this table. The replica that takes a lease uses its own settings.

The Java service cannot send a digest yet. Thus, with a database, it makes no scheduled digest and does not take the digest lease. `ATTENTION_DIGEST_EVERY` has no effect then, and the service writes a warning. With a database, a digest on request (`POST /api/digests/generate`) answers `501` and stores no digest (decision K5). Without a database, it stores a digest and does not send it. The Java service refuses a bare `0` for a duration, except for `EVENT_RETENTION` and `CONFIG_REFRESH_INTERVAL`. Write `0s` instead. Go accepts both forms. The optional Kubernetes manifests in [`k8s/java/`](../k8s/README.md) use these settings.

**Personal jobs (milestone 47d).** The Go service can queue a job for one console person. Such a job has a `recipient_id`. The Java dispatcher does not claim it, because Java cannot find the address of a person. Java shows the job in the list and counts it. A manual retry in Java puts it back in the queue, and Go then sends it. Java has no `PERSONAL_DELIVERY` setting and no `/api/me/delivery` routes.

## Run and test
```bash
docker compose up --build postgres redis go-notification-service java-notification-service
curl localhost:8081/health

# tests, no local JDK needed (from the repository root; Git Bash needs MSYS_NO_PATHCONV=1)
docker run --rm -v "$(pwd):/app" -v m2cache:/root/.m2 -w /app/java-server/notification-service \
  maven:3.9-eclipse-temurin-17 mvn clean verify
```
`mvn verify` passes with no database: the PostgreSQL classes and the Redis adapter are outside the 80 percent gate and their tests skip. Set `TEST_DATABASE_URL` (a database migrated by the Go `cmd/migrate`) and `TEST_REDIS_URL` to run them; CI always does.

## Tests
- Milestone 45b, offline: **578 tests, 5 skipped** (the PostgreSQL and Redis ones), 91.9 percent of lines.
- Milestone 45b, with PostgreSQL 16 and Redis 7: **629 tests, none skipped**.
- Offline (milestone 42c): **550 tests, 5 skipped** (the PostgreSQL and Redis ones), 91.7 percent of lines.
- Offline (milestone 43a): **538 tests, 5 skipped, 91.8 percent of lines**.
- With PostgreSQL 16 and Redis 7 (milestone 43a): **578 tests, none skipped, 95.4 percent of lines**.
- Offline (milestone 45f): **508 tests, 5 skipped** (the PostgreSQL and Redis ones), 91.5 percent of lines.
- Offline (milestone 41d): **479 tests, 5 skipped** (the PostgreSQL and Redis ones), 91.1 percent of lines.
- With PostgreSQL 16 and Redis 7 (slice 39d): **426 tests, none skipped**, 95.0 percent of lines.
- `SacredInvariantTest` (31 cases): a purge that never ends and a collector that never answers do not delay a critical event; critical events skip the classifier, dedup (memory and Redis), overrides, preferences, budget, learning and the queue, are delivered inline, and fail loudly when delivery fails; an agent cannot make its own step critical.
- `ContractTest` replays the shared contract files, as `TestContract` does in Go. It finds 39 files: 28 run and 11 are skipped, and 2 steps are skipped.
  - Files marked `"goOnly": true` are reported as **skipped** with the reason "Go only until a Java parity milestone" (`Assumptions.abort`). A Go-only file never fails Java's build, and it never goes unnoticed.
  - The skipped files are 19 to 27 (the `/v1` tenant API, milestone 40), 33 (rate limits, until milestone 45e) and 37 (the agent registry, milestone 50b). Files 34 and 35 (password reset) run on Java since phase 47b.
  - Java parity for `/v1` is not scheduled ([roadmap.md](roadmap.md), post-40 backlog).
  - A step with `"goOnly": true` is also reported as skipped. One step has it: the console preferences step in file 13.
- The Java contract suite cannot run against a managed database yet. Its runner cannot give each file an empty store on a running service.
- CI: the `java-service` job is green on PR #20 (39a) and PR #21 (39b).

## Known behaviours
- **The schema (milestone 45b).** The service needs `events.reserved_until`. It refuses to start on an older schema. Upgrade the Go service first.
- **A hung database (milestone 45b).** The reservation has a limit of 5 seconds. Then the service sends the alert without the duplicate guard.
  - The read before the reservation (`lookup`) also has a limit of 5 seconds, as in Go. A `critical` event continues to the reservation after a failed read. Other events fail, and the sender must retry.
  - `complete` and `release` have a statement limit of 2 seconds and a network limit of 10 seconds.
- **No overall limit for a critical send (milestone 45b).** Go stops a send after 60 seconds. Java has only the time limit of each channel. If a send took more than 2 minutes, a repeat could send the event again. The alert would not be lost.
- **App tenants (milestone 40a-3).** The Go service can store data for an app integration's tenants in the shared tables. This service reads, claims, retries and deletes only the console workspace's rows (`tenant_id = 'default'`); the tenant API itself is Go only and its contract files are skipped here. It needs a schema with `events.tenant_id`, so upgrade the Go service first.
- **Webhook posts (milestone 45f).** The service finds the host address one time. It refuses the host if one address is not public. It tries the addresses in order until one accepts the connection. All tries share the 10 second time limit. TLS checks the certificate against the host name. The service follows no redirect and uses no proxy.
  - Only a failed connection moves to the next address. For a host with IPv4 and IPv6 addresses, the Go service can start the other family after 300 ms.
  - The service sends no credentials from the URL. The Go service sends them.
  - JVM proxy properties, such as `https.proxyHost`, no longer apply to webhooks. The JDK client used them before.
  - The service now refuses a host that has a record in `fc00::/7`.
- **Trusted proxy (milestone 45c).** `TRUSTED_PROXY` has the same form and the same rule as in Go. The client address goes to the sign-in limit, the sign-up limit, the audit trail and the log line for a rejected webhook ([trusted proxy](deployment.md#trusted-proxy)).
  - When the service uses the address of the connection, an IPv6 address has the long Java form. Go writes the short form. An address from the header has the short form in both services.
- Rule patterns support `*` and `?` as `path.Match` does; character classes and escapes are rejected at load.
- Both services edit `policy_rules` and `overrides`. The service that makes a change applies it immediately. Each other replica, of both services, applies it at its next reload (`CONFIG_REFRESH_INTERVAL`, milestone 48c).
- Both services refuse a local rule save that drops or weakens a locked rule in force, with the same `409`, the same log lines and the same gauge `rules_stored_list_refused` (phase 48c-2).
- Traces, digests, MCP reads and explanations look at the newest 1000 events (finding F10, milestone 43). The Go service reads events of any age for them (milestones 43b and 43c). Thus the digest cursor of owner decision H5 (no skipped event at the 500-event boundary) applies in Java only inside the newest 1000 events.
- Java refuses invalid UTF-8 in a request body as invalid JSON, where Go accepts it and replaces the bad bytes.
- The SMTP, Novu and SNS providers have live checks (`mvn -Plive test`, milestone 49c). The owner has not run them yet. Slack is tested against a local fake.
