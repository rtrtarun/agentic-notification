# callbacks

Where an app integration (such as Taskify) is called back, and the sender that calls it (milestone 40b-2). Nothing creates callback jobs yet; 40b-3 does when a person clicks an action link.

- **`Store`** keeps one URL per tenant in the `tenant_callbacks` table (`tenant_id` primary key, `url`, `updated_at`; see `pkg/db`). `MemoryStore` and `PostgresStore` pass one contract (`store_contract_test.go`; the PostgreSQL run needs `-tags integration`). Putting the URL already stored leaves `updated_at` alone.
- **`Policy`** is what a URL must be: at most 2048 characters, `https`, a host on `ACTIONS_CALLBACK_ALLOWED_HOSTS` (exact or `*.suffix`, lower case, empty refuses everything), no user info, no fragment. `AllowInsecure` (`ACTIONS_CALLBACK_ALLOW_INSECURE`, development only) also accepts `http`. Errors name the field and never repeat the URL.
- **`Service`** validates the tenant (`default` is refused in any letter case) and the URL, then stores it: `Set`, `Get` (`ErrNotFound` when none), `Delete`.
- **`Signer`** signs a body: `X-AgentPulse-Signature: sha256=<hex>` where the hex is HMAC-SHA256, keyed with `ACTIONS_CALLBACK_SECRET` (at least 32 bytes), of `<X-AgentPulse-Timestamp>.<body>`.
- **`Sender`** implements `delivery.JobSender` for `delivery.ChannelCallback`. It reads the tenant's URL when it sends, checks the policy again, and posts the job's `message` (the exact JSON body, stored when the callback was queued) with `Content-Type: application/json`, a fresh timestamp and signature. The body and the callback id never change between retries; the timestamp and signature do.

| Answer | Outcome |
|---|---|
| 2xx | sent |
| 408, 429, 5xx, network error, no URL set | retried (12 attempts, about 5 hours: 30 seconds, doubling, one hour cap) |
| any other status (including 3xx: redirects are never followed) | permanent: the job is dead |

Calls use `delivery.NewGuardedClient`: no redirects, no proxy, a 10 second timeout, and (unless `AllowInsecure`) a connect-time refusal of loopback, private and link-local addresses (a refusal is permanent: the job is dead at once). Errors drop the transport's URL; logs and `last_error` never hold the URL, path, body, signature or secret. A dead callback is logged by the server (`tenant_id`, `callback_id`, attempts) and counted in `callbacks_dead_total`.

## Checking a signature (for app developers)

Read the raw request body bytes, take `X-AgentPulse-Timestamp`, compute HMAC-SHA256 with the shared secret over `<timestamp>.<raw body>`, hex-encode, prefix `sha256=`, and compare in constant time. Delivery is at-least-once: the same body is re-sent on a retry, each time with a fresh timestamp and signature, so a fresh timestamp does not mean a new callback.

- **Deduplicate on the `callbackId`** in the signed body: process each id once and answer 2xx for a repeat.
- **Reject old timestamps:** refuse a request whose timestamp differs from your clock by more than a maximum skew (5 minutes recommended).

Test vector:

```
secret    = 0123456789abcdef0123456789abcdef
timestamp = 1790000000
body      = {"callbackId":"cb-0123456789abcdef0123456789abcdef","tenantId":"acme"}
signature = sha256=26b1234125cf0eb20d65c6555a5dd1fa3056d4f9b966c3b011c1abb53a973736
```

Shell check: `printf '%s' '1790000000.{"callbackId":"cb-0123456789abcdef0123456789abcdef","tenantId":"acme"}' | openssl dgst -sha256 -hmac 0123456789abcdef0123456789abcdef`

The secret is one per deployment for now (per-tenant secrets later). It is a setting, never stored in the database.
