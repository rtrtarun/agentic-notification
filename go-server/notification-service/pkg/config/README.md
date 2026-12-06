# config

`LoadConfig` reads and validates environment variables (see the service README for the full table). Defaults fail closed: no API key means no access, CORS is closed, webhooks must be signed. `WebhookHostAllowList` combines the configured allow-list with the hosts of operator-configured webhook URLs.

**Tenant callbacks (40b-2):** `ACTIONS_CALLBACK_ALLOWED_HOSTS` (list, empty refuses every URL), `ACTIONS_CALLBACK_ALLOW_INSECURE` (bool, local development), `ACTIONS_CALLBACK_SECRET` (at least 32 bytes, otherwise `LoadConfig` fails without repeating the value).
