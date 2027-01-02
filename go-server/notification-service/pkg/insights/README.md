# insights

Read-only analytics and the activity timeline, computed from the notification history.

- `Service.Analytics(ctx, range)` — totals by level and outcome, a time series (hourly for 24h, daily for 7d and 30d), top sources, repositories and event types, and an `Attention` summary (interruptions, held back, median time to read, open critical).
- `Service.Activity(ctx, limit)` — arrivals and people's actions merged newest first.
- `Analyze` and `BuildActivity` are pure functions, so the maths is tested without a store.

It reads through the `Store` interface (`store.go`) and a source of actions, which `inbox.Service` satisfies. Nothing here changes an event or a decision.

## Store (milestone 43e)

- `MemoryStore` gives `Analyze` the visible notifications. It is the reference that PostgreSQL must match.
- `PostgresStore` computes analytics in SQL over all retained events of one workspace: totals, series, median, top lists. `Recent` and `ByIDs` read the newest rows for the activity feed. It has no table of its own.
- Every query starts from `inbox.VisibleFrom(tenant)`: it filters the tenant and leaves deleted notifications out.
- One contract (`storeContract`) runs on memory in `go test` and on PostgreSQL under `-tags integration`. The contract checks that a critical notification keeps its class.
- Limit: the activity feed reads the newest `limit` rows and the events of the newest `limit` actions. Analytics are not a data warehouse.

## Tenant feedback report (milestone 40c-1)

`TenantFeedback.Report(ctx, tenantID, since)` serves `GET /v1/analytics/feedback`: for one app tenant, by event type and each string in `payload.labels` (or `null`), the distinct notifications `delivered` (decision `sent` or `queued`), `acted`, `dismissed`, `muted` and `snoozed` (at least one attributed signal each, so repeats count once) and the distinct `users` (recipients). The population is the tenant's notifications stored at or after `since` (default 30 days ago; not in the future, at most 366 days back). At most 1000 rows, then `Truncated`. The definitions are in [docs/app-integration.md](../../../../docs/app-integration.md#feedback-analytics).

- `TenantFeedbackStore` is the interface; `MemoryTenantFeedbackStore` loops over `event.InMemoryRepository.ListTenantSince` and `feedback.TenantStore.ListTenant`; `PostgresTenantFeedbackStore` is one SQL statement over `events` and `feedback` (a lateral expansion of `payload.labels` guarded by `jsonb_typeof`, `COUNT(DISTINCT ...) FILTER`). It reads only; no table or index is added.
- One contract (`tenantFeedbackContract`, a hand-counted fixture) runs on memory in `go test` and on PostgreSQL under `-tags integration` (`dbtest.OpenIsolated`).
- The tenant is always an argument and every read filters `tenant_id` (never `default`), so another tenant's and the console's rows are never counted. Nothing here changes an event or a decision; a critical notification is counted like any other.
