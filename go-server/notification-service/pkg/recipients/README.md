# recipients

This package finds the addresses of one person at the time of sending (milestone 47d). It does not store an address. No error holds an address.

## Resolver
`Resolve(ctx, tenantID, userID)` returns `Address{Email, SlackUserID}`. `Address(ctx, tenantID, userID, channel)` returns one address, or `""`. The dispatcher uses `Address`.

| Person | Email | Slack user ID |
|---|---|---|
| Console person (tenant `default`) | The email of the account. The account must be active and approved. | `users.lookupByEmail` through the Slack bot. The process keeps the answer for one hour. |
| App user (other tenants) | The contact (`contacts`). | The contact. |

- If no person can receive the message, `Resolve` returns `ErrUnreachable`. `Address` returns `""`.
- With `AUTH_EMAIL_VERIFICATION=required`, the address must also be verified (owner decision D1). This applies to email and to Slack. The error is `delivery.ErrEmailNotVerified`. With `off`, each active, approved account can receive messages.
- Console people have no phone (owner decision D3).
- Only the `slack` channel calls Slack. A failed lookup is an error, and the cache does not keep it.

## Personal
`Personal` serves `GET /api/me/delivery` and `POST /api/me/delivery/test`.

- `Status` tells if email and Slack can reach the person. It masks the email address.
- `Test` queues one job for each channel that can reach the person. It needs `PERSONAL_DELIVERY=on`. It refuses when `DISPATCHER_ENABLED` is `false`.
- A test writes no event and uses no attention budget. The event ID of the job starts with `personal-test-`.
- Each person can send one test in 10 seconds. The limit is in the process. Thus each replica has its own limit.

- `SendDigest` (milestone 47e) queues a stored personal digest for each wanted channel that reaches the person. The job has the class `digest`, the event `personal-digest-<digest id>` and the group `personal-digest`. The queue keeps one job for each event and channel, so a repeat queues nothing new. `Available` tells if personal delivery is on and the dispatcher is enabled.
- `ReserveDigest` allows one digest that a person asks to send now, for each person in each minute. The limit is in the process.

## Tests
`recipients_test.go` covers the account states, no Slack bot, a failed lookup, the end of the cache time, the switch and the masking. It uses fakes and a clock that the test controls.
