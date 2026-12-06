# contacts

The directory an app integration (such as Taskify) fills in so the platform can reach a person: email, Slack user id and phone, per tenant and user.

- `Service.Replace` validates ids and the contact, then stores it. **It replaces the whole contact:** a missing or empty field is cleared, and a contact with every field empty is deleted. Repeating the same call changes nothing.
- Formats: `email` is a plain address of at most 254 characters with no display name; `slackUserId` matches `^[UW][A-Z0-9]+$` (at most 32); `phone` is E.164 (`^\+[1-9][0-9]{1,14}$`). A bad field refuses the whole call and is named in the error.
- `Store` takes the tenant on every call. `MemoryStore` and `PostgresStore` share one contract test (`contract_test.go`; the PostgreSQL run needs `-tags integration`).
- Addresses are read at send time. They are never copied into delivery jobs, and never logged.

Tenant `default` is refused: it belongs to the console workspace.

`Service.Address(ctx, tenantID, userID, channel)` returns the address for `email`, `slack` (Slack user id) or `sms` (phone), or `""` when there is no contact, the field is unset or the channel has none. It is what the delivery dispatcher calls at send time (it satisfies `delivery.Recipients` without importing it); only a store failure is an error.
