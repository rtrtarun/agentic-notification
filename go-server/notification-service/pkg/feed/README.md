# feed

The in-app feed of an app integration (milestone 40d-1): `GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed`.

- `Service.List(ctx, Query)` checks the tenant (never `default`, in any letter case), the user, `limit` (1 to 100, default 20) and `cursor`, reads one row more than the limit and builds a `Page`. `NextCursor` is set only when another page exists. Validation errors wrap `ErrInvalid` or `tenant.ErrInvalid` and never repeat the refused value.
- `Reader` is the store interface (`ListFeed`), implemented by `event.InMemoryRepository` and `event.PostgresRepository` and held to one contract (`event/feed_contract_test.go`). No table of its own: the rows are events with `in_app`, served by `events_in_app_feed_idx` (created in 40a-1).
- `Linker` (optional, `actions.Linker`) gives each item its action links. A link is deterministic, the same token as in the email, and is a secret for that person: never log it. Without `ACTIONS_PUBLIC_BASE_URL` the `actions` list is empty.
- An item is `{id, eventType, title, body, payload, attentionClass, decisionStatus, createdAt, actions}`.

What the feed shows: the person's in-app events of that tenant, newest first (`created_at`, then `id`). Merged duplicates are left out; held (`digest`), muted, delayed and queued items are shown with their `decisionStatus`. Critical items are always shown, with the class and status they were decided with.

The feed only reads. It stores no read or unread state (the app keeps its own and sends `opened` feedback) and changes no decision, so it cannot affect the `critical` invariant.
