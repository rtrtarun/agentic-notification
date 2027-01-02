# Environment variables

The Go service reads its settings from environment variables only. It does not read a `.env` file. This page gives each variable, its default, its effect, when to set it and its risk.

The service checks all values when it starts. A bad value stops the start, and the message names the variable. The message never repeats a secret.

A test (`TestEveryEnvironmentVariableIsDocumented` in `pkg/config`) makes sure that this page names each variable that the code reads.

!!! warning "Secrets"
    The variables marked **secret** are passwords, keys or tokens. Put them in a secret store, for example a Kubernetes Secret. Do not write them in a file in the repository. The service never writes them to a log.

## Minimum set for production

Set these variables before the first production start:

1. Set `API_KEY` to a long random value.
2. Set `DATABASE_URL` to the PostgreSQL connection string.
3. Set `CORS_ALLOWED_ORIGINS` to the origin of the console.
4. Set `AUTH_BOOTSTRAP_EMAIL` and `AUTH_BOOTSTRAP_PASSWORD` to make the first admin.
5. Set `GITHUB_WEBHOOK_SECRET` if GitHub sends webhooks.
6. Set `REDIS_URL` if you run two or more replicas.
7. Set the email provider: `SMTP_*` or `NOVU_API_KEY`.

All other variables have a safe default.

## Security

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `API_KEY` (**secret**) | none | The key for `/notify`, `/feedback`, `/metrics`, `/v1/` and the console without a session. The service compares it in constant time. | Always, in each environment. | Without it, protected routes answer `503`. |
| `ALLOW_UNAUTHENTICATED_API` | `false` | With `true` and no `API_KEY`, protected routes need no key. | Only on your own computer. | Anyone who can reach the port can read and change all data. |
| `GITHUB_WEBHOOK_SECRET` (**secret**) | none | Checks `X-Hub-Signature-256` on `/webhooks/github`. | When GitHub sends webhooks. | Without it, the route answers `503`. |
| `ALLOW_UNSIGNED_WEBHOOKS` | `false` | Accepts webhooks with no signature when no secret is set. | Only on your own computer. | Anyone can send false events. |
| `CORS_ALLOWED_ORIGINS` | empty | The browser origins that can call the API. Write the origin only: no path, no `/` at the end. | Set the console origin. | An empty value closes CORS. The console on a different origin cannot connect. |
| `NOTIFY_ALLOWED_WEBHOOK_HOSTS` | Slack and Teams hosts | The hosts that a caller can name in `/notify`. `*.example.com` is permitted. | Change it only to add a trusted host. | An empty value refuses all caller webhooks. A wide value can send data to the wrong host. |
| `NOTIFY_ALLOWED_EMAIL_DOMAINS` | empty (all) | The domains that `/notify` can send email to. | Set it to stop email to outside domains. | |
| `MAX_BODY_BYTES` | `1048576` | The maximum request body on each route. | Increase it only for large agent payloads. | A large value uses more memory for each request. |
| `RATE_LIMIT_PER_MINUTE` | `600` | Go only. The maximum requests in one minute for one caller and one route group. Over the limit, the answer is `429` with `Retry-After`. `0` turns the limit off. | Increase it for a busy sender. | With several replicas, each replica has its own count. |
| `TRUSTED_PROXY` | none | Go and Java. The IP addresses or CIDR ranges of your proxy, with commas. The service reads `X-Forwarded-For` only from them. | Behind a proxy, so that the sign-in and sign-up limits and the audit trail use the address of each person ([trusted proxy](../deployment.md#trusted-proxy)). | A range that is too wide lets a caller select its own address. A bad entry stops the start, and so does `0.0.0.0/0` or `::/0`. |
| `REQUEST_TIMEOUT` | `25s` | The deadline of each request, with queries and `/notify` sends. | Decrease it if callers have a short timeout. | It does not stop a critical send. That send has its own 60-second deadline. |
| `OVERRIDES_ADMIN_ONLY` | `false` | Only admins can make "always" and "never" overrides. | In a team, to stop a person muting events for all. | |
| `API_DOCS_ENABLED` | `false` | Serves the interactive API reference at `/docs` and the description at `/openapi.json`, with no key. | In development and test environments. | The reference shows all routes. It shows no data. |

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

## Storage and scale

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `DATABASE_URL` (**secret**) | none | The PostgreSQL connection string. The service migrates at start, under an advisory lock. | Always, in production. | Without it, data is in memory. A restart loses all data. |
| `DB_MAX_OPEN_CONNS` | `25` | The maximum open connections. | Change it to match the database limit and the number of replicas. | Replicas times this value must be less than the database limit. |
| `DB_MAX_IDLE_CONNS` | `5` | The idle connections kept open. | Rarely. | |
| `DB_CONN_MAX_LIFETIME` | `30m` | The service closes a connection after this time. | Behind a proxy that closes old connections. | |
| `EVENT_RETENTION` | `2160h` (90 days) | The service deletes older events each hour. `0` stops retention. On a shared database, the shorter value of Go and Java wins. | To meet your data policy. | Keep 7 days or more when action links are on. |
| `REDIS_URL` (**secret**) | none | Shares the dedup window, the budget and (Go only) live updates across replicas. | With two or more replicas. | If it is set but unreachable, the start fails. At run time, an outage lets events through. |
| `DEDUP_WINDOW` | `10m` | How long a repeated event counts as a duplicate. | Increase it for noisy sources. | A long window merges more events. It never merges a critical event. |
| `RULES_PATH` | built-in rules | A YAML rules file. The service checks the attention classes. | To start with your own rules. | After the first start, the stored rules win. |
| `MIGRATE_ON_START` | `true` | The Go service creates or updates the schema at start. | Set `false` when the service uses a runtime database role without DDL rights (`deploy/postgres/runtime-role.sql`). | With `false`, run `cmd/migrate` before each rollout. Otherwise the service starts on an old schema. |
| `CONFIG_REFRESH_INTERVAL` | `10s` | How often a replica reloads the rules, the overrides and (Go only) the workspace preferences. `0` stops the reload. Minimum `1s`. | Decrease it if a change must reach the other replicas faster. | Each replica sends three queries in each interval (Java sends two). With `0`, a replica does not see the changes of other replicas until it restarts. |
| `DISPATCHER_ENABLED` | `true` | Runs the delivery queue worker. | Set `false` on one service when the Go and Java services share a database. | Tenant email that is not critical needs it on one Go replica or more. |

## Delivery

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `DEFAULT_NOTIFY_EMAIL` | none | The workspace email recipients, a comma list. | To get workspace email. | It never applies to tenant people. |
| `SMTP_HOST`, `SMTP_PORT` | none | The SMTP server. | For email over SMTP. | |
| `SMTP_USERNAME`, `SMTP_PASSWORD` (**secret**) | none | The SMTP sign-in. | When the server needs it. | |
| `SMTP_SENDER` | none | The "From" address. | With SMTP. | |
| `SMTP_REQUIRE_STARTTLS` | `false` | Refuses to send over a connection without TLS. | Always, in production. | Without it, mail can go in plain text. |
| `NOVU_API_KEY` (**secret**) | none | Sends email through Novu. SMTP is the fallback, if it is set. One provider sends each email. | To use Novu. | |
| `NOVU_API_URL` | `https://api.novu.co` | The Novu address. | For a different Novu region or your own Novu. | |
| `NOVU_WORKFLOW_ID` | `attention-orchestration` | The Novu workflow to start. | To match your Novu workflow. | |
| `SLACK_WEBHOOK_URL` (**secret**) | none | The workspace Slack incoming webhook. | To send workspace events to Slack. | The URL is the credential. |
| `TEAMS_WEBHOOK_URL` (**secret**) | none | The workspace Teams incoming webhook. | To send workspace events to Teams. | The URL is the credential. |
| `NOTIFY_STANDARD_CHANNELS` | empty | Channels for standard events: `email`, `slack`, `teams`, `sms`. | To deliver standard events. | Empty means the service only records standard events. |
| `NOTIFY_BACKGROUND_CHANNELS` | empty | The same, for background events. | Rarely. Background events are for digests. | |
| `NOTIFY_DIGEST_CHANNELS` | empty | Channels that get each digest. | To send digests. | Empty means the service only stores digests. |

### SMS

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `SMS_GATEWAY` | none | `mock`, `http` or `sns`. | To send SMS. `mock` only writes a log. | |
| `SMS_RECIPIENTS` | none | Phone numbers in E.164 form. | With a gateway. | |
| `SMS_DAILY_LIMIT` | `50` | Queued messages for each UTC day. `0` means no limit. | To control cost. | Jobs over the limit are dead. Critical events are not counted. |
| `SMS_HTTP_URL` | none | The `http` gateway address. | With `SMS_GATEWAY=http`. | |
| `SMS_HTTP_HEADERS` (**secret**) | none | Headers, `Name=value,...`. They often hold the credential. | With `http`. | |
| `SMS_HTTP_BODY` | none | A body template with `{{to}}` and `{{text}}`. | With `http`. | |
| `AWS_REGION` | none | The Amazon SNS region. | With `SMS_GATEWAY=sns`. | |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` (**secret**) | none | The SNS credentials. Roles are not supported. | With `sns`. | Give the key permission for `sns:Publish` only. |

## Attention intelligence (layer 2)

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `ATTENTION_CLASSIFY` | `true` | Classifies adaptive standard events. Critical events never reach it. | Set `false` to use only the rules. | |
| `ATTENTION_PROVIDER` | `heuristic` | `heuristic`, `ollama` or `claude`. A model that fails falls back to the heuristic. | To use a model. | Tenant events always use the heuristic. |
| `OLLAMA_URL`, `OLLAMA_MODEL` | none | The Ollama server and model. | With `ollama`. | |
| `ANTHROPIC_API_KEY` (**secret**) | none | The Claude key. | Necessary with `claude`. | Event text goes to the model provider. |
| `ATTENTION_MODEL` | `claude-haiku-5-5` | The Claude model. | To use a different model. | |
| `ATTENTION_TIMEOUT` | `5s` | The deadline of one model call. | Increase it for a slow local model. | A long value slows each event when `ATTENTION_ASYNC=false`. |
| `ATTENTION_MAX_CALLS_PER_MIN` | `60` | The maximum model calls in each minute. Over it, the heuristic decides. | To control cost. | |
| `ATTENTION_BUDGET_PER_HOUR` | `10` | Standard interruptions in each rolling hour. `0` stops the budget. | To change the limit. | Held events go in the next digest. They are not lost. |
| `ATTENTION_DIGEST_EVERY` | `0` | How often to make a digest, for example `24h`. `0` means on request only. | To get digests by schedule. | |
| `ATTENTION_ASYNC` | `false` | Moves the attention step to the background worker. | When a model is slow. | The event status is `queued` until the worker runs. |
| `ATTENTION_WORKER_INTERVAL` | `2s` | How often the worker runs. | Rarely. | |

### Learning

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `LEARNING_MIN_SIGNALS` | `5` | The signals that a suggestion or a proposal needs. | Increase it for more evidence. | A low value makes weak proposals. |
| `LEARNING_MIN_PEOPLE` | `2` | The different people that a score proposal needs. | Increase it in large teams. | |
| `LEARNING_LOOKBACK` | `720h` | How far back the service reads feedback. | | |
| `LEARNING_HALF_LIFE` | `336h` | After this time, a signal counts half. | | |
| `LEARNING_MAX_ADJUSTMENT` | `20` | The largest score change, in points. The hard limit is 50. | | |
| `LEARNING_TRAIN_EVERY` | `0` | How often a learning run starts. `0` means only on request. | To run learning by schedule. | All replicas on one database share one schedule. |

## Accounts and sign-in

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `AUTH_BOOTSTRAP_EMAIL`, `AUTH_BOOTSTRAP_PASSWORD` (**secret**) | none | Makes the first admin, only when no account exists. | At the first start. | Change the password after the first sign-in. |
| `AUTH_SIGNUP` | `off` | `approval` lets people ask for an account. An admin must approve it. | To let a team ask for access. | |
| `AUTH_EMAIL_VERIFICATION` | `off` | `off` or `required`. With `required`, a self sign-up must verify its email address. Personal messages go only to verified addresses. | To accept only real addresses. | It needs `CONSOLE_URL` and an email provider. Without them, the service ignores it and logs a warning. |
| `PERSONAL_DELIVERY` | `off` | `on` lets the service send messages to one console person. Go only. | After all replicas are upgraded. | An old Java or Go replica can send a personal job to the workspace. |
| `HOSTED_MODE` | `off` | `on` lets an operator make hosted organisations. Each organisation has its own workspace and API keys. With single sign-on, new people can sign up, each with a workspace of their own. A workspace gets its alerts in its own in-app inbox. Go only. | To serve more than one workspace from one deployment. | The Java service does not know hosted organisations. Do not run it on the same database. |
| `HOSTED_SIGNUP_LIMIT` | `100` | The maximum number of people who can sign up for a hosted workspace. `0` closes sign-up. Go only. | To change the number of accounts. | A high value lets more people use the free plan of your database and host. |
| `AUTH_SESSION_TTL` | `12h` | The length of a session. | | A long value keeps a stolen cookie valid for longer. |
| `AUTH_COOKIE_SECURE` | `auto` | `auto`, `true` or `false`. | Set `true` behind a TLS proxy. | `false` sends the cookie over plain HTTP. |
| `AUTH_COOKIE_SAMESITE` | `lax` | `lax`, `strict` or `none`. | Keep `lax` with the console and the service on one site ([one site](../deployment.md#console-and-api-on-one-site)). Use `none` only for two sites. | `none` forces `Secure`. Safari and strict privacy settings can block the cookie. The service logs a warning at start-up. |
| `AUTH_SECRET` (**secret**) | random at each start | Signs the single sign-on state. | Always, with single sign-on. | Without it, a sign-in fails after a restart or on a different replica. |
| `PUBLIC_URL` | none | The address of the service, for single sign-on. | With single sign-on. | |
| `CONSOLE_URL` | none | The console address for single sign-on and for account email links. | With single sign-on, password reset or email verification. | Without it, password reset and email verification are off. |
| `ENTRA_TENANT_ID` | none | Single sign-on with Microsoft Entra ID. | For Entra ID. | |
| `OIDC_ISSUER` | none | Single sign-on with a different OpenID Connect provider. | For other providers. | |
| `OIDC_NAME` | none | The label of the sign-in button. | | |
| `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` (**secret**) | none | The client of the service at the provider. | With single sign-on. | |
| `OIDC_ALLOWED_DOMAINS` | none | Email domains that can make a new account at first sign-in. | With single sign-on. | A wide value lets unknown people in. |

## App integrations (`/v1/`, Go only)

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `ACTIONS_CALLBACK_ALLOWED_HOSTS` | empty (refuse all) | The hosts that a callback URL can use: exact or `*.suffix`. | When apps get callbacks. | |
| `ACTIONS_CALLBACK_SECRET` (**secret**) | none | Signs each callback (`X-AgentPulse-Signature`). At least 32 bytes. | When apps get callbacks. | Without it, no callback is sent, and action links answer `503`. |
| `ACTIONS_CALLBACK_ALLOW_INSECURE` | `false` | Permits `http` and private addresses for callbacks. | Tests only. | A callback can reach internal hosts. |
| `ACTIONS_PUBLIC_BASE_URL` | none | The public address in action links. | To put action links in messages. | Without it, messages have no action links. |
| `ACTIONS_SIGNING_SECRET` (**secret**) | none | Signs action link tokens. At least 32 bytes. It must differ from the callback secret. | With `ACTIONS_PUBLIC_BASE_URL`. | A change makes all open links invalid. |
| `SLACK_BOT_TOKEN` (**secret**) | none | A Slack bot token (`xoxb-`) with `chat:write`. Sends direct messages to tenant people. | For Slack direct messages. | A different prefix stops the start. |
| `SLACK_API_URL` | `https://slack.com/api` | The Slack API address. | Tests only. | The service accepts only `slack.com`, `localhost` or `127.0.0.1`. |

## Observability and process

| Variable | Default | Effect | When to set it | Risk |
|---|---|---|---|---|
| `PORT` | `8080` | The listen port. | | |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. | `debug` to see spans as log records. | `debug` writes more data. It never writes secrets. |
| `APP_VERSION` | `dev` | The release that `/health` shows. The image build sets it. | | |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | none | The collector address. Spans go to `/v1/traces`. | To send traces. | |
| `OTEL_EXPORTER_OTLP_HEADERS` (**secret**) | none | Headers for the collector, `name=value,...`. | When the collector needs a key. | |
| `OTEL_SERVICE_NAME` | `notification-service` | The service name on spans. | | |
| `OTEL_EXPORT_BATCH` | `100` | Spans in each export request (maximum 1000). | | |
| `OTEL_EXPORT_BUFFER` | `2048` | Spans that wait. When the buffer is full, new spans are dropped. | | |

## MCP server (`cmd/mcp-server`)

| Variable | Default | Effect |
|---|---|---|
| `AGENTPULSE_URL` | none | The address of the Go or Java service. |
| `AGENTPULSE_API_KEY` (**secret**) | none | The API key of that service. |

## Benchmark tool (`cmd/loadgen`)

| Variable | Effect |
|---|---|
| `LOADGEN_API_KEY` (**secret**) | The API key that `loadgen run` sends to `/api/events`. |
| `LOADGEN_WEBHOOK_SECRET` (**secret**) | The secret that signs the webhooks that `loadgen run` sends. |
| `LOADGEN_DATABASE_URL` (**secret**) | The PostgreSQL URL that `loadgen run` reads for the result. Use it only on a local benchmark database. |

## Tests only

| Variable | Effect |
|---|---|
| `TEST_DATABASE_URL` | The PostgreSQL database for `go test -tags integration`. Without it, those tests are skipped. |
| `TEST_REDIS_URL` | The Redis server for the integration tests that need it. |
| `CONTRACT_ON_DATABASE` | Runs the Go contract suite on PostgreSQL, with a new database for each contract file. |
| `MIGRATION_LOCK_ROWS` | Turns on the lock-time test for the listed row counts. |
| `LIVE_DATABASE_URL`, `LIVE_REDIS_URL` | The managed services that `scripts/verify_managed_db.sh` checks. Never the production services. |

## Related pages

- [Configuration reference](../configuration.md): the short table of the same variables.
- [Deployment guide](../deployment.md#production-reference): production values.
- [Java service](../java-service.md): the variables that the Java service reads.
