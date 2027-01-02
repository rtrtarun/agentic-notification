# Java notification service

The Java implementation of the Attention Orchestration core. It reaches parity with the Go service one milestone at a time. Milestones 34 to 39 are built so far, and delivery and the channels API are built in 41a to 41d. A shared HTTP contract proves that both services behave the same. It has 25 files that Java runs ([docs/contract](../../docs/contract/README.md)). For the scope, layout and settings, see [docs/java-service.md](../../docs/java-service.md).

## What it does
`POST /webhooks/github` verifies the signature, normalises the event, evaluates the rules, deduplicates, delivers critical events inline, and stores everything in the PostgreSQL schema the Go service migrates. `GET /events` lists what was stored. `GET /health` and `GET /healthz` are open.

**Critical events** are decided by rules alone. They never reach AI. They are never merged, muted, delayed or budgeted. They are delivered inline. The service reserves the event as `sending` before the send, and completes it after the send. A repeat during the send answers `503` with `Retry-After: 5`. The reservation commits only while the caller waits (`ReserveCommitGuard`: `PENDING`, `COMMITTING`, `ABANDONED`). The `SacredInvariantTest` cases prove each guarantee.

Also: `POST /notify` (agents ask the service to notify people, with the Go service's validation), the rules API (`/api/rules`, `/api/policies`, stored in the shared `policy_rules` table; the service reloads them and the overrides at each `CONFIG_REFRESH_INTERVAL`, default 10 seconds), the durable delivery queue (`/api/deliveries`; retry with backoff, dead letters, manual retry) and Redis deduplication shared across replicas and with the Go service.

**Metrics (42b).** `GET /metrics` shows counters in the Prometheus text format, with the Go service's names. It needs the API key or a session. A request can send the key as `X-API-Key` or as `Authorization: Bearer`. See [docs/metrics.md](../../docs/metrics.md).

**Delivery (41a to 41c).** The service delivers as follows:
- Email goes through Novu when `NOVU_API_KEY` is set. SMTP is the fallback. Exactly one provider sends each email.
- Slack and Teams go through webhooks. The service connects only to the address that it checked (`PinnedWebhookPoster`, milestone 45f).
- Text messages use `SMS_GATEWAY`: `mock`, `http` or `sns`. The service sends texts to `SMS_RECIPIENTS` only. A daily cap limits queued texts (`SMS_DAILY_LIMIT`, default 50).
- The SNS gateway signs each request with SigV4 in house.
- Critical email and critical text are delivered inline.

**Channels API (41d).** `GET /api/channels` lists each channel with a masked target. `POST /api/channels/{id}/test` sends one `[TEST]` message through one channel. Only an admin or the API key can run a test, and a channel accepts one test each 10 seconds. A test does not use the queue or the pipeline, and it stores no event.

Accounts (milestone 36): `POST /api/auth/signup` (off unless `AUTH_SIGNUP=approval`; the account is pending until an admin approves it), `/api/auth/login`, `logout`, `me`, `status`, and `/api/users` (admin). Sessions use an `HttpOnly` cookie and a CSRF token, and the API key still works; settings `AUTH_BOOTSTRAP_EMAIL`, `AUTH_BOOTSTRAP_PASSWORD`, `AUTH_SESSION_TTL`, `AUTH_COOKIE_SECURE`, `AUTH_COOKIE_SAMESITE`, `AUTH_SIGNUP`; `GET /health` returns `version` (`APP_VERSION`). No CORS. Single sign-on works as in Go (milestone 47c): `/api/auth/oidc/start` and `/callback`, with the settings `OIDC_*`, `ENTRA_TENANT_ID`, `AUTH_SECRET`, `PUBLIC_URL` and `CONSOLE_URL`.

Password reset and email verification (milestone 47b): `POST /api/auth/password-reset`, `/api/auth/password-reset/confirm`, `/api/auth/verify-email` and `/api/auth/verify-email/resend`. Both features need an email provider and an http or https `CONSOLE_URL`. Without them, both are off. `AUTH_EMAIL_VERIFICATION=required` makes a self sign-up verify its address before sign-in. Account mail uses its own sender, after the HTTP answer. It does not use the pipeline or the delivery queue. The tokens are in the table `auth_tokens` (Go owns it), and a link from one service works on the other.

**Analytics (42c).** `GET /api/analytics` and `GET /api/activity` answer as in Go. The service reads the inbox state and does not write it.

Not here yet (Go only): inbox, language-model Attention Intelligence. The service deletes events older than `EVENT_RETENTION` each hour (milestone 43a). Agent steps and traces (`/api/events`, `/api/traces`) work as in Go (milestone 39a). The MCP server (`POST /api/mcp`) works in the same way (milestone 39b). Rule `payloadMatch` and `channels` work (milestone 37a).

**Two services on one database must be configured alike**: both run a dispatcher against `delivery_jobs`, and a queued job goes to whichever claims it first.

## Layout
```
com.agentpulse.notification
  domain/           Event, Rule, DecisionState (no I/O)
  application/      Pipeline, PolicyEngine, Dedup, RulesLoader, GitHubNormalizer, Channels, Ports (interfaces)
  infrastructure/   PostgresEventRepository, Database, Providers (SMTP, Novu, Slack, Teams), SmsGateways (mock, HTTP, SNS), Metrics, Config
  interfaces/       HttpApi, ChannelsApi, MetricsApi, InsightsApi, Signature, Cursor
  Main              the only place concrete classes are built
```

## Run
With the rest of the stack (from the repository root; the Go service creates the schema, the Java service waits for it):

```bash
docker compose up --build postgres redis go-notification-service java-notification-service
curl localhost:8081/health
```

On Kubernetes: the optional manifests are in [`k8s/java/`](../../k8s/README.md). Apply them after `k8s/go/`.

Settings use the Go service's names: `PORT`, `API_KEY`, `ALLOW_UNAUTHENTICATED_API`, `GITHUB_WEBHOOK_SECRET`, `ALLOW_UNSIGNED_WEBHOOKS`, `DATABASE_URL`, `RULES_PATH`, `DEDUP_WINDOW`, `DEFAULT_NOTIFY_EMAIL`, `SMTP_*`, `NOVU_*` (`NOVU_API_KEY`, `NOVU_API_URL`, `NOVU_WORKFLOW_ID`), `SMS_*`, `AWS_*` (`AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`), `SLACK_WEBHOOK_URL`, `TEAMS_WEBHOOK_URL`, `LOG_LEVEL`. Unless `ALLOW_UNAUTHENTICATED_API=true`, the API refuses requests when `API_KEY` is not set. Unless `ALLOW_UNSIGNED_WEBHOOKS=true`, the webhook refuses requests when `GITHUB_WEBHOOK_SECRET` is not set. Without `DATABASE_URL`, events are kept in memory.

## Test
No local JDK is needed; use the Maven container from the repository root:

```bash
docker run --rm -v "$(pwd):/app" -v m2cache:/root/.m2 -w /app/java-server/notification-service \
  maven:3.9-eclipse-temurin-17 mvn clean verify
```

`mvn verify` passes with no database: the PostgreSQL classes and the Redis adapter are outside the 80 percent line-coverage gate and their tests are skipped. Set `TEST_DATABASE_URL` (a PostgreSQL the Go migrations have run on: `go run ./cmd/migrate` in the Go module) and `TEST_REDIS_URL` to run them; CI always does. The shared HTTP contract in [docs/contract](../../docs/contract/README.md) runs as part of the suite.
