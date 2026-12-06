# actions

What happens when a person clicks an action link in a notification (milestone 40b-3). A click becomes one signed callback to the app and one feedback signal, once. Nothing in this package mints a link into a message yet: 40b-4 does that; until then only tests mint tokens.

A click is a layer 4 signal and an outbound callback. It never calls the pipeline, never changes an event's class or decision, and works the same on a critical notification. A critical event never creates a callback job and never waits on anything here (`TestCallbackEnqueueNeverRunsForCriticalEvents`). No AI.

## The actions

`Table()` is the fixed list; `Lookup(key)` finds one.

| Key | Callback `action` | Id sent | Default text | Feedback signal |
|---|---|---|---|---|
| `complete` | `complete` | `taskId` | Mark done | `acted` |
| `snooze_2h` | `snooze`, `duration: "2h"` | `taskId` | Snooze 2h | `snoozed` (`2h`) |
| `approve` | `approve` | `jobId` | Approve | `acted` |
| `reject` | `reject` | `jobId` | Reject | `acted` |
| `unblock` | `unblock` | `taskId` | Unblock and set In Progress | `acted` |
| `view` | none (a plain link, no token) | | View | none |

The id comes from the stored event's `payload` and must be a non-empty string of at most 128 characters. The duration comes from the action key, never from a token.

## The token

`v1.<claims>.<mac>`: `claims` is base64url of `{"t":tenantId,"u":userId,"n":notificationId,"a":actionKey,"e":expiryUnix}`; `mac` is base64url of HMAC-SHA256 (`ACTIONS_SIGNING_SECRET`) over `"v1." + claims`. The claims are signed, not encrypted: whoever holds a link can read the tenant and user ids.

- **`Codec.Mint`** is deterministic: the expiry is the notification's stored time (truncated to microseconds, as both event stores keep it) plus 7 days, so the same action on the same notification gives the same token in every message. A different action gives a different token.
- **`Codec.Verify`** checks, in order: length (at most 1024) and characters; the signature, in constant time, before the claims are decoded; the claims (strict, a tokenised action, tenant never `default`); the expiry. It returns `ErrInvalid` or `ErrExpired` and never text taken from the token.
- **`CSRF(token)`** is 32 hex characters of HMAC(secret, `"csrf"`, NUL, token). **`Hash(token)`** is the SHA-256 in hex (what is stored). **`CallbackID(token)`** is `cb-` plus the first 32 hex characters of SHA-256(`"callback"`, NUL, token): every retry of one click has the same id.

Rotating `ACTIONS_SIGNING_SECRET` voids every open link.

## The flow (`Service`)

- **`Inspect`** (GET): verify, find the notification for that tenant and person, report whether the token is used. Writes nothing, so link scanners and previews cannot act.
- **`Act`** (POST): verify, csrf, notification, readiness, redeem. Not ready (`ErrNotReady`: `ACTIONS_CALLBACK_SECRET` unset, or the tenant has no callback URL) leaves the token unused. `Redeem` is atomic: it marks the token used and queues the callback job and records the signal in one go; a replay answers `AlreadyDone` and writes nothing.
- The callback body is built by `CallbackBody` with a fixed key order: `callbackId, tenantId, userId, notificationId, action, duration (snooze only), taskId or jobId, occurredAt`. 40b-2's sender posts it byte for byte.

## The store

`Store` has `Redeem` and `Used`. `MemoryStore` holds one lock around check, mark, enqueue and signal. `PostgresStore` runs one transaction: `INSERT INTO action_tokens_used (token_hash, tenant_id) ... ON CONFLICT (token_hash) DO NOTHING`; if a row was inserted, `delivery.PostgresStore.EnqueueTx` and `feedback.PostgresStore.AddTenantTx` write on the same transaction (their SQL stays in their packages), then commit; any failure rolls the mark back and the link works again. Both run `storeContract` (`store_contract_test.go`; the PostgreSQL run needs `-tags integration`): redeem once, replay, 20 concurrent redeems give one job and one signal, a failed enqueue rolls back.

Table `action_tokens_used (token_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, used_at TIMESTAMPTZ NOT NULL DEFAULT NOW())` (see `pkg/db`). The token itself is never stored. Rows older than 8 days could be removed safely, because an expired token is refused before the table is read; that is left to housekeeping.

## Pages

`Pages.Render` draws the answers with `html/template`: sentence-case text, inline CSS, no JavaScript, no external resources. The confirmation page shows the action, the escaped notification title and `<form method="POST">` with a hidden `csrf` value and **no `action` attribute**, so it posts back to the URL it was served from and a public base URL with a path prefix keeps working behind a proxy that strips it. The server sets the headers (`Cache-Control: no-store`, `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, a restrictive `Content-Security-Policy`).
