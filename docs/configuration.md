# Configuration reference

The Go service reads **environment variables** only. There is no `.env` loader, so export them or pass them inline; Docker Compose sets the local ones for you. Every variable is optional unless it says otherwise. Where a setting is unsafe, the service fails closed: with no `API_KEY` every protected route answers `503`.

This page is the full list for the Go service. Production values are in the [deployment guide](deployment.md#production-reference); the Java service reads a subset, listed in [java-service.md](java-service.md).

!!! tip "The ones you need first"
    `API_KEY`, `DATABASE_URL`, `CORS_ALLOWED_ORIGINS` (the console's origin), `GITHUB_WEBHOOK_SECRET` if GitHub sends you webhooks, and `AUTH_BOOTSTRAP_EMAIL` with `AUTH_BOOTSTRAP_PASSWORD` to create the first admin. Everything else has a working default.

## Security

| Variable | Default | Purpose |
|---|---|---|
| `API_KEY` | none | Required `X-API-Key` for `/notify`, `/feedback`, `/metrics` and the `/v1/` API (compared in constant time). Without it protected routes answer `503` |
| `ALLOW_UNAUTHENTICATED_API` | `false` | `true` serves protected routes with no key when `API_KEY` is unset. Local development only |
| `GITHUB_WEBHOOK_SECRET` | none | Verifies `X-Hub-Signature-256` on `POST /webhooks/github`. Without it the endpoint returns `503` |
| `ALLOW_UNSIGNED_WEBHOOKS` | `false` | Accept unsigned webhooks when no secret is set. Local development only |
| `CORS_ALLOWED_ORIGINS` | empty (CORS closed) | Comma-separated browser origins allowed to call the API. The console needs its own origin here, for example `http://localhost:3000` (origin only: no path, no trailing slash) |
| `NOTIFY_ALLOWED_WEBHOOK_HOSTS` | Slack and Teams hosts | Hosts a caller may name in `slackWebhookUrls` / `teamsWebhookUrls` (`*.example.com` allowed). URLs must be `https`. Empty rejects all caller-supplied webhooks |
| `NOTIFY_ALLOWED_EMAIL_DOMAINS` | empty (any valid address) | Restrict `emailRecipients` to these domains |
| `MAX_BODY_BYTES` | `1048576` | Request body limit on every route (`413` when exceeded) |
| `RATE_LIMIT_PER_MINUTE` | `600` | Go only. The maximum requests in one minute for one caller and one route group, then `429` with `Retry-After`. `0` turns the limit off. Maximum `1000000`. See [the runbook](runbook.md#callers-get-429-rate-limit-exceeded-milestone-45d) |
| `TRUSTED_PROXY` | none | Go and Java. The addresses of your proxy: a comma-separated list of IP addresses or CIDR ranges, IPv4 or IPv6. The service reads `X-Forwarded-For` only from these addresses. Empty means that the service ignores the header. A bad entry stops the start. `0.0.0.0/0`, `::/0` and each range of length 0 also stop the start. See [trusted proxy](deployment.md#trusted-proxy) |
| `REQUEST_TIMEOUT` | `25s` | The deadline of each request, with queries and sends. It does not apply to the send of a critical event, which has its own 60-second deadline. |
| `OVERRIDES_ADMIN_ONLY` | `false` | Limits creating always and never notify overrides to admins |
| `API_DOCS_ENABLED` | `false` | `true` serves the interactive API reference at `/docs` and the OpenAPI description at `/openapi.json`, with no key. Docker Compose turns it on. The pages describe the API and hold no data; leave it off on a public production service |

## Secrets from files (milestone 45g)

Each secret setting also accepts `<NAME>_FILE`. Its value is the path of a file that holds the secret. This is the convention of Docker and Kubernetes secret mounts.

| Setting | File form | Services |
|---|---|---|
| `ACTIONS_CALLBACK_SECRET` | `ACTIONS_CALLBACK_SECRET_FILE` | Go |
| `AGENTPULSE_API_KEY` | `AGENTPULSE_API_KEY_FILE` | `cmd/mcp-server` |
| `ACTIONS_SIGNING_SECRET` | `ACTIONS_SIGNING_SECRET_FILE` | Go |
| `ANTHROPIC_API_KEY` | `ANTHROPIC_API_KEY_FILE` | Go |
| `API_KEY` | `API_KEY_FILE` | Go and Java |
| `AUTH_BOOTSTRAP_PASSWORD` | `AUTH_BOOTSTRAP_PASSWORD_FILE` | Go and Java |
| `AUTH_SECRET` | `AUTH_SECRET_FILE` | Go |
| `AWS_ACCESS_KEY_ID` | `AWS_ACCESS_KEY_ID_FILE` | Go and Java |
| `AWS_SECRET_ACCESS_KEY` | `AWS_SECRET_ACCESS_KEY_FILE` | Go and Java |
| `AWS_SESSION_TOKEN` | `AWS_SESSION_TOKEN_FILE` | Go and Java |
| `DATABASE_URL` | `DATABASE_URL_FILE` | Go and Java |
| `GITHUB_WEBHOOK_SECRET` | `GITHUB_WEBHOOK_SECRET_FILE` | Go and Java |
| `NOVU_API_KEY` | `NOVU_API_KEY_FILE` | Go and Java |
| `OIDC_CLIENT_SECRET` | `OIDC_CLIENT_SECRET_FILE` | Go |
| `OTEL_EXPORTER_OTLP_HEADERS` | `OTEL_EXPORTER_OTLP_HEADERS_FILE` | Go and Java |
| `REDIS_URL` | `REDIS_URL_FILE` | Go and Java |
| `SLACK_BOT_TOKEN` | `SLACK_BOT_TOKEN_FILE` | Go |
| `SLACK_WEBHOOK_URL` | `SLACK_WEBHOOK_URL_FILE` | Go and Java |
| `SMS_HTTP_HEADERS` | `SMS_HTTP_HEADERS_FILE` | Go and Java |
| `SMTP_PASSWORD` | `SMTP_PASSWORD_FILE` | Go and Java |
| `TEAMS_WEBHOOK_URL` | `TEAMS_WEBHOOK_URL_FILE` | Go and Java |

Rules:

- The service removes one trailing newline from the content of the file.
- The service refuses to start if you set a setting and its `_FILE` form. An empty variable counts as unset.
- The service refuses to start if it cannot read the file, or if the file is empty or has only spaces.
- The service refuses to start if a secret is `change-me`, the placeholder of the committed examples.
- The service refuses to start if `DATABASE_URL` or `REDIS_URL` is a URL that does not parse.
- The service logs a warning if `API_KEY` or `GITHUB_WEBHOOK_SECRET` is `local-dev-key`, `local-dev-webhook-secret` or `contract-key`.
- The service logs a warning if `SMTP_PASSWORD` is `password`, the default of the Compose files.
- The service logs a warning if `API_KEY` has fewer than 32 characters.
- An error or a warning names the setting. It never shows a value or a path.
- The service reads each file one time, at start-up. Restart the service after a change.

## Storage and scaling

| Variable | Default | Purpose |
|---|---|---|
| `DATABASE_URL` | none (in memory) | PostgreSQL connection string. Migrations run at start under an advisory lock; the Go service then builds the indexes of the large tables with `CREATE INDEX CONCURRENTLY`. For a managed database use `sslmode=verify-full` (see [deployment](deployment.md#managed-postgresql-and-redis-milestone-49a)). Without it everything is lost on restart |
| `MIGRATE_ON_START` | `true` | The Go service creates or updates the schema when it starts. Set `false` when the service runs with a database role without DDL rights. Then run `cmd/migrate` with the owner role before each rollout (Go first). See [deployment.md](deployment.md#least-privilege-database-roles-milestone-49h) |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` | `25` / `5` | Connection pool size |
| `DB_CONN_MAX_LIFETIME` | `30m` | Recycle connections after this long |
| `EVENT_RETENTION` | `2160h` (90 days) | Events older than this are deleted hourly. `0` disables retention. Keep it at 7 days or more when action links are on. Go and Java both delete (Java since 43a). On a shared database, set the same value on both |
| `REDIS_URL` | none (in process) | Shares the dedup window, the attention budget and (Go only) live updates across replicas. Start-up fails if set but unreachable; at run time an outage fails open. `rediss://` uses TLS; both services check the certificate and the host name |
| `DEDUP_WINDOW` | `10m` | How long a repeated event counts as a duplicate |
| `RULES_PATH` | built-in rules | YAML policy rules (attention classes are validated) |
| `CONFIG_REFRESH_INTERVAL` | `10s` | How often a replica reloads the rules, the overrides and (Go only) the workspace preferences from the store. `0` turns the reload off; then a change on one replica reaches the others at their restart. Minimum `1s`. Both services |
| `DISPATCHER_ENABLED` | `true` | Runs the delivery queue worker. Set `false` on one of two services sharing a database. Tenant email that is not critical needs it on at least one Go replica |

## Delivery

| Variable | Default | Purpose |
|---|---|---|
| `DEFAULT_NOTIFY_EMAIL` | none | The workspace's email recipients, a comma list. Never used for an app tenant's people |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_SENDER` | none | Email over SMTP |
| `SMTP_REQUIRE_STARTTLS` | `false` | `true` refuses to send mail over a plaintext connection |
| `NOVU_API_KEY` | none | Email through Novu, with SMTP as the fallback when SMTP is configured; exactly one provider sends each email. A Novu trigger counts only when the reply says that it is `processed` |
| `NOVU_API_URL` | `https://api.novu.co` | Novu address |
| `NOVU_WORKFLOW_ID` | `attention-orchestration` | Novu workflow to trigger |
| `SLACK_WEBHOOK_URL` | none | Slack incoming webhook |
| `TEAMS_WEBHOOK_URL` | none | Microsoft Teams incoming webhook |
| `NOTIFY_STANDARD_CHANNELS` | empty | Channels standard events go to, a comma list of `email`, `slack`, `teams`, `sms`. Empty means the class is only recorded |
| `NOTIFY_BACKGROUND_CHANNELS` | empty | The same for background events |
| `NOTIFY_DIGEST_CHANNELS` | empty | Channels a digest is delivered to. Empty means stored only |

### SMS

| Variable | Default | Purpose |
|---|---|---|
| `SMS_GATEWAY` | none | `mock`, `http` or `sns` |
| `SMS_RECIPIENTS` | none | Numbers in E.164 form |
| `SMS_DAILY_LIMIT` | `50` | Messages a day; `0` means no cap |
| `SMS_HTTP_URL`, `SMS_HTTP_HEADERS`, `SMS_HTTP_BODY` | none | The `http` gateway: address, headers as `Name=value,...`, and a body template with `{{to}}` and `{{text}}` |
| `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` | none | The `sns` gateway |

## Attention intelligence

| Variable | Default | Purpose |
|---|---|---|
| `ATTENTION_CLASSIFY` | `true` | Classify standard and background events (critical events never reach this layer) |
| `ATTENTION_DIGEST_EVERY` | `0` | How often digests are made, for example `24h`. `0` means on request only. All replicas on one database share one schedule. The Java service makes no scheduled digest with a database |
| `ATTENTION_PROVIDER` | `heuristic` | `heuristic`, `ollama` or `claude`. A model that fails falls back to the heuristic; see `GET /api/attention/status`. Tenant (`/v1/`) events always use the heuristic |
| `OLLAMA_URL`, `OLLAMA_MODEL` | none | When the provider is `ollama` |
| `ANTHROPIC_API_KEY` | none | Required when the provider is `claude` |
| `ATTENTION_MODEL` | `claude-haiku-5-5` | Claude model name. The model must accept disabled thinking. `claude-opus-5-6` and `claude-sonnet-5-6` reject it with HTTP 400, so the heuristic answers. The default `claude-haiku-5-5` works. See [Language models](deployment.md#language-models-milestone-49b-go-only) |
| `ATTENTION_TIMEOUT` | `5s` | Deadline for one model call |
| `ATTENTION_MAX_CALLS_PER_MIN` | `60` | Rate cap on model calls |
| `ATTENTION_BUDGET_PER_HOUR` | `10` | Standard interruptions per rolling hour; `0` turns the budget off. Events over it are held for the digest, never dropped |
| `ATTENTION_ASYNC` | `false` | Move the attention step to a background worker, off the ingest path |
| `ATTENTION_WORKER_INTERVAL` | `2s` | How often that worker polls |

Docker Compose gives these model settings from your shell to the Go service: `ATTENTION_PROVIDER`, `OLLAMA_URL`, `OLLAMA_MODEL`, `ANTHROPIC_API_KEY`, `ATTENTION_MODEL`, `ATTENTION_TIMEOUT` and `ATTENTION_MAX_CALLS_PER_MIN`. An empty value gives the default. [Language models](deployment.md#language-models-milestone-49b-go-only) gives the model choice, the timeout, the spend limit and the live checks.

### Learning

Nothing learning proposes changes a score until an admin approves it, and it never touches critical or locked rules.

| Variable | Default | Purpose |
|---|---|---|
| `LEARNING_MIN_SIGNALS` | `5` | Feedback signals a suggestion needs |
| `LEARNING_LOOKBACK` | `720h` | How far back feedback is read |
| `LEARNING_MIN_PEOPLE` | `2` | Distinct people a score proposal needs |
| `LEARNING_MAX_ADJUSTMENT` | `20` | Largest proposed change, in points (at most `50` either way) |
| `LEARNING_HALF_LIFE` | `336h` | How fast old feedback counts less |
| `LEARNING_TRAIN_EVERY` | `0` | How often a learning run starts by itself. `0` means only when an admin starts one with `POST /api/learning/runs`. All replicas on one database share one schedule |

## Accounts and sign-in

The API key keeps working alongside accounts.

| Variable | Default | Purpose |
|---|---|---|
| `AUTH_BOOTSTRAP_EMAIL`, `AUTH_BOOTSTRAP_PASSWORD` | none | Creates the first admin, together, only when no account exists |
| `AUTH_SIGNUP` | `off` | `approval` lets people ask for an account. A sign-up gets no session or data until an admin approves it |
| `AUTH_EMAIL_VERIFICATION` | `off` | `off` or `required`. With `required`, a self sign-up must verify its email address before sign-in, and personal messages go only to verified addresses. It needs `CONSOLE_URL` and an email provider. Without them, the service ignores it and logs a warning. Go only |
| `PERSONAL_DELIVERY` | `off` | Go only. `on` lets the service create personal jobs for console people (today: the test message). Set it `on` only after all replicas are upgraded. `off` or `on`; other values stop the start |
| `HOSTED_MODE` | `off` | Go only. `on` lets an operator make hosted organisations, each with its own workspace and API keys (milestone 50, MVP path). With single sign-on, new people can also sign up, each with a workspace of their own (`HOSTED_SIGNUP_LIMIT`). A workspace reads and changes only its own data, and its alerts go to its own in-app inbox. `off` or `on`; other values stop the start. Do not run the Java service on a database with hosted organisations |
| `HOSTED_SIGNUP_LIMIT` | `100` | Go only. The maximum number of people who can sign up for a hosted workspace with single sign-on. `0` closes sign-up. `0` to `1000000` |
| `AUTH_SESSION_TTL` | `12h` | Session length |
| `AUTH_COOKIE_SECURE` | `auto` | `auto`, `true` or `false` |
| `AUTH_COOKIE_SAMESITE` | `lax` | `lax`, `strict` or `none`. Put the console and the service on one site and keep `lax` ([one site](deployment.md#console-and-api-on-one-site)). Use `none` only when they are on different sites. `none` forces `Secure`, Safari can still block the cookie, and Go and Java log a warning at start-up |
| `AUTH_SECRET` | random at each start | Signs single sign-on state (Go and Java). Set it when single sign-on is on, or a sign-in in progress fails across a restart or between replicas. When both services serve one address, set the same value on both |
| `PUBLIC_URL` | none | The service's own address, for single sign-on redirects |
| `CONSOLE_URL` | none | The console address. Single sign-on returns the person to it. Password reset and verification links open it. Without it and an email provider, password reset is off. Include the console path, for example `https://console.<domain>/console/` ([console path](deployment.md#console-path-console-or-the-root-path)) |
| `ENTRA_TENANT_ID` or `OIDC_ISSUER` | none | Single sign-on with Microsoft Entra ID or any OpenID Connect provider |
| `OIDC_NAME`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `OIDC_ALLOWED_DOMAINS` | none | The provider's label, client, secret and the email domains allowed in |

The Go service and the Java service read the single sign-on settings with the same names (Java since milestone 47c). Each service does not start with a setting that is not usable.

The provider must send the boolean claim `email_verified` in the ID token. Without it, only identities that are already linked can sign in. No account is linked or made. Microsoft Entra ID normally does not send this claim. No setting turns off this check.

## App integrations (`/v1/`, Go only)

These are for the [tenant API](app-integration.md). Each secret is at least 32 bytes and is never logged.

| Variable | Default | Purpose |
|---|---|---|
| `ACTIONS_CALLBACK_ALLOWED_HOSTS` | empty (refuses every URL) | Hosts an app's callback URL may use, exact or `*.suffix`. Separate from `NOTIFY_ALLOWED_WEBHOOK_HOSTS` |
| `ACTIONS_CALLBACK_SECRET` | none | Shared with the app; signs callbacks (`X-AgentPulse-Signature`). Unset means no callback is sent. Needs the Go dispatcher on |
| `ACTIONS_CALLBACK_ALLOW_INSECURE` | `false` | Tests only. Allows http and turns off the private-address block, so a callback could reach internal hosts. Leave unset |
| `ACTIONS_PUBLIC_BASE_URL` | none | Where action links point, for example `https://attention.example.com`. Unset means emails carry no action links |
| `ACTIONS_SIGNING_SECRET` | none | Required with `ACTIONS_PUBLIC_BASE_URL` and different from `ACTIONS_CALLBACK_SECRET`. Signs link tokens. **Rotating it voids every open link** |
| `SLACK_BOT_TOKEN` | none (Slack direct messages off) | A Slack bot token (`xoxb-...`) of an app with the `chat:write` scope, installed in the deployment's one Slack workspace. Sends app users direct messages at their contact's `slackUserId`. With the scope `users:read.email`, it also finds console people by their email. Must start with `xoxb-` or start fails. A secret: never logged |
| `SLACK_API_URL` | `https://slack.com/api` | Tests only; leave unset. Only https on `slack.com`, or `localhost` and `127.0.0.1` for a fake Slack, are accepted |

## Observability and process

| Variable | Default | Purpose |
|---|---|---|
| `PORT` | `8080` | Listen port |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. Logs are JSON on stdout |
| `APP_VERSION` | `dev` | Release returned by `/health`. The image build sets it from `VERSION` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | none (no export) | Collector base URL; spans go to `/v1/traces` as OTLP/HTTP JSON |
| `OTEL_EXPORTER_OTLP_HEADERS` | none | `name=value,...`, URL-encoded. A secret: never logged |
| `OTEL_SERVICE_NAME` | `notification-service` | Service name on spans |
| `OTEL_EXPORT_BATCH` | `100` | Spans per export request (at most `1000`) |
| `OTEL_EXPORT_BUFFER` | `2048` | Spans waiting; when full, new spans are dropped, never waited for |

## Local observability profile

These variables apply only to `docker compose --profile observability` (see [deployment.md](deployment.md)).

| Variable | Default | Purpose |
|---|---|---|
| `GRAFANA_ADMIN_PASSWORD` | `admin` (local development only) | Password of the Grafana user `admin`. Grafana listens on `127.0.0.1:3000` only. Prometheus reads `API_KEY` to scrape `/metrics` |

## MCP server (`cmd/mcp-server`)

The stdio MCP server is a separate binary that calls the service over HTTP.

| Variable | Default | Purpose |
|---|---|---|
| `AGENTPULSE_URL` | none | The service address, Go or Java |
| `AGENTPULSE_API_KEY` | none | The service's API key |

## Console build

These values are not service settings. The console build reads them. They are public, because they go into the built files.

| Variable | Default | Purpose |
|---|---|---|
| `CONSOLE_BASE_PATH` | none | A GitHub repository variable. The Pages workflow gives it to the build as `VITE_BASE`. Set `/console/` on a custom domain. Empty means `/<repository>/console/`. See [console path: `/console/` or the root path](deployment.md#console-path-console-or-the-root-path) |
| `VITE_BASE` | `/` | The path where the console is served. Start and end it with `/`. Leave it empty to serve the console at the root path |
| `BACKEND_URL` | none | A GitHub repository variable. The Pages workflow gives it to the build as `VITE_BACKEND_URL`. Without it, the console opens in demo mode |

## Benchmark tool (`cmd/loadgen`)

| Variable | Purpose |
|---|---|
| `LOADGEN_API_KEY` | The API key that `loadgen run` sends to `/api/events` |
| `LOADGEN_WEBHOOK_SECRET` | The secret that signs the webhooks that `loadgen run` sends |
| `LOADGEN_DATABASE_URL` | The PostgreSQL URL that `loadgen run` reads for the result. See [deploy/bench](../deploy/bench/README.md) |

## Tests only

| Variable | Purpose |
|---|---|
| `TEST_DATABASE_URL` | PostgreSQL for `go test -tags integration`; integration tests skip without it |
| `TEST_REDIS_URL` | Redis for the integration tests that need it |
| `CONTRACT_ON_DATABASE` | With any value, the Go contract suite uses PostgreSQL: one new database on the `TEST_DATABASE_URL` server for each contract file |
| `MIGRATION_LOCK_ROWS` | Row counts, for example `1000000,5000000`, that turn on `TestMigrationLockTime` |
| `LIVE_DATABASE_URL`, `LIVE_REDIS_URL`, `LIVE_POOLED`, `PRODUCTION_DATABASE_HOST`, `PRODUCTION_REDIS_HOST`, `LIVE_CHECK_ONLY`, `SKIP_JAVA` | Settings of `scripts/verify_managed_db.sh`; the top of the script explains each one |
| `LIVE_SMTP_HOST`, `LIVE_SMTP_PORT`, `LIVE_SMTP_USERNAME`, `LIVE_SMTP_PASSWORD`, `LIVE_SMTP_SENDER`, `LIVE_EMAIL_TO` | The real mail server and test mailbox of the live checks (milestone 49c). The services do not read these variables |
| `LIVE_NOVU_API_KEY`, `LIVE_NOVU_WORKFLOW_ID`, `LIVE_NOVU_API_URL` | The real Novu account of the live checks |
| `LIVE_AWS_REGION`, `LIVE_AWS_ACCESS_KEY_ID`, `LIVE_AWS_SECRET_ACCESS_KEY`, `LIVE_AWS_SESSION_TOKEN`, `LIVE_SMS_TO` | The real Amazon SNS account and verified number of the live checks |
| `VERIFY_API_KEY`, `VERIFY_WEBHOOK_SECRET` | `scripts/verify_delivery.py` only; default: the local Compose values |

The live checks send real messages. The [runbook](runbook.md#check-the-delivery-providers-with-real-accounts) gives the steps.
