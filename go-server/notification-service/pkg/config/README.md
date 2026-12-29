# config

`LoadConfig` reads and validates environment variables (see the service README for the full table). Defaults fail closed: no API key means no access, CORS is closed, webhooks must be signed. `WebhookHostAllowList` combines the configured allow-list with the hosts of operator-configured webhook URLs.

**Secrets (45g, `secrets.go`):** each name in `secretSettings` also accepts `<NAME>_FILE`. `Secret(name)` reads one (also used by `cmd/migrate` and `cmd/mcp-server`). It refuses both forms, an unreadable or empty file, `change-me` and a `DATABASE_URL` or `REDIS_URL` that does not parse. An error never holds a value or a path. `SecretWarnings` lists the published local defaults and a short `API_KEY`; `server.NewServer` logs them. Add each new secret setting to `secretSettings`.

**Tenant callbacks (40b-2):** `ACTIONS_CALLBACK_ALLOWED_HOSTS` (list, empty refuses every URL), `ACTIONS_CALLBACK_ALLOW_INSECURE` (bool; tests only, never in production: it allows http and disables the private-address block, and `LoadConfig` has no production flag to refuse it, so only a startup warning guards it), `ACTIONS_CALLBACK_SECRET` (at least 32 bytes, otherwise `LoadConfig` fails without repeating the value).

**Action links (40b-3):** `ACTIONS_PUBLIC_BASE_URL` (https, or http for `localhost` or `127.0.0.1`; no query, fragment or user info; a path prefix is allowed; kept without a trailing slash) and `ACTIONS_SIGNING_SECRET` (at least 32 bytes; required with the base URL; must differ from `ACTIONS_CALLBACK_SECRET`). Errors name the setting and never repeat a value.

**Slack direct messages (40d-2, `slack.go`):** `SLACK_BOT_TOKEN` (`xoxb-`, a secret, unset means off) and `SLACK_API_URL` (tests only; https on slack.com or http(s) on localhost or 127.0.0.1). Errors name the setting and never repeat a value.

`ValidateSlackAPIURL` (`slack.go`) is exported so `delivery.NewSlackBotProvider` applies the same host rule as the configuration.

**Migrations at start (49h, owner decision D5):** `MIGRATE_ON_START` (bool, default `true`). `false` sets `MigrateOnStartDisabled`, and the server does not run the migrations when it starts. Use it with a runtime database role without DDL rights (`deploy/postgres/runtime-role.sql`); run `cmd/migrate` (`./migrate` in the image) with the owner role before each rollout. The field is negative, like `DispatcherDisabled`, so a `Config` built in code migrates by default.
