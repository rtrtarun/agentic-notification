# tenant

Validates the identifiers an app integration sends, and maps an idempotency key to an event id. Nothing here trims, folds case or rewrites: an id is accepted exactly as sent or refused.

| Function | Rule |
|---|---|
| `ValidateID` | tenant id: `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`, case-sensitive |
| `ValidateExternal` | `ValidateID`, and refuses `default` in any letter case (the console's workspace) |
| `ValidateUserID` | `^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$` (safe in a URL path) |
| `ValidateIdempotencyKey` | 1 to 320 printable ASCII characters (so never a NUL byte) |
| `EventID` | `n-` plus the first 32 hex characters of `SHA-256(tenantId + "\x00" + key)` |

`EventID` relies on the validators: neither a tenant id nor a key can contain NUL, so two different `(tenant, key)` pairs never hash the same bytes. Ids start with `n-`; GitHub and agent event ids never do, so they cannot collide.
