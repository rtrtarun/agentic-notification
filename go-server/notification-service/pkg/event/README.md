# event

Event model and persistence.

- `Repository` — `Save` (idempotent on `ID`, and it replaces only a stale reservation), `Exists`, `List` (newest `DefaultListLimit` rows, oldest first, ordered by `created_at` then `id` in both the PostgreSQL and the in-memory repository, so the order is fixed and matches the Java service).
- `Get`, `GetMany`, `Page` — lookups and keyset pages of console events (milestone 43b). See below.
- `Purger` — `DeleteOlderThan`, used by the retention loop (`EVENT_RETENTION`).
- `InMemoryRepository` for tests and local runs; `PostgresRepository` for production (parameterised SQL only).

## Lookups and pages (milestone 43b)

These methods read events of any age. They read one workspace only: the default workspace, or the hosted workspace of a `ForTenant` view (milestone 50d). They have no tenant exception.

`ForTenant(tenantID)` on `PostgresRepository` and `InMemoryRepository` returns a view on the same store. Its console reads (`List`, `Get`, `GetMany`, `Page` and the `ReportReader`) see only the events of `tenantID`. The id is `DefaultTenant` or a hosted id (`IsHostedTenant`: `~` and 26 lowercase base32 characters). Each other id gives `ErrNotAWorkspace`. Writes, `Exists` and the work queue do not change. `workspaceContract` (`workspace_contract_test.go`) runs on the two stores. `TestNoNewDefaultTenantFilters` fails on a new SQL filter on `'default'` in a file that is not in its allow-list.

| Method | Result |
|---|---|
| `Get(ctx, id)` | One event. It returns `ErrNotFound` for an unknown id or an event of another tenant. |
| `GetMany(ctx, ids)` | Each found event one time, in no fixed order. PostgreSQL reads at most 1000 ids in one statement. |
| `Page(ctx, PageQuery)` | The events newest first, and a flag that shows if older events remain. |

- `Page` orders by `created_at`, then by the bytes of the id (`COLLATE "C"`). The memory store gives the same order.
- `Before` is a `pagination.Cursor`. `TraceID` keeps one agent run. `Limit` is at most `DefaultListLimit`. A `Limit` below 1 gives an empty page.
- The index `events_tenant_created_id_idx` serves the order and the cursor.
- PostgreSQL refuses U+0000 and invalid UTF-8. For such an id or trace id, the methods find nothing.
- `queryContract` (`query_contract_test.go`) holds the rules and runs on both stores.

- `InMemoryRepository.ListAll` returns all events of the console workspace. The memory inbox store uses it (milestone 43d).
- `Storable` tells if PostgreSQL can hold a text.

## Agent activity (milestone 50b)

`AgentActivity(ctx, tenantID, name, since)` reads the agents that the events of one tenant name. It returns the last time of each agent from all events. It counts the steps, the failed steps and the worst class from the events after `since`. A `name` that is not empty limits the result. The index `events_agent_idx` serves it. `agentContract` (`agents_contract_test.go`) runs on the two stores.

## Traces, digests and integrations (milestone 43c)

`ReportReader` is part of `Repository`. It reads the default workspace only, and events of any age.

| Method | Result |
|---|---|
| `RecentTraceIDs(ctx, limit)` | Run ids, the newest step first. Equal times use the byte order of the run id. |
| `TraceSteps(ctx, ids)` | Each event of the runs, oldest first, by `created_at` and then the bytes of the id. |
| `Held(ctx, after, to, limit)` | Held events after the cursor `after` (a `HeldCursor`) and created at or before `to`. The order is the creation time, then the bytes of the id. An event is after the cursor when its time is later than `At`, or when `ID` is not empty, the time is `At` and the id is larger than `ID`. An empty `ID` covers each event at `At`. It never returns a `critical` event or a merged repeat. |
| `SourceSummary(ctx, source, topN)` | The number of events, the last event and the most frequent event types. |

- The indexes `events_trace_steps_idx`, `events_held_idx` and `events_source_idx` serve these reads.
- `RecentTraceIDs` and `SourceSummary` count all matching rows. Their time grows with the table.
- `reportContract` (`report_contract_test.go`) holds the rules and runs on both stores.

`List` stays for the readers that milestone 43 moves later. Its order of equal times follows the database collation.

**U+0000 (`strip_nul.go`).** PostgreSQL cannot store U+0000 in `TEXT` or `JSONB`. The service removes it before it stores text.

| Function | Input |
|---|---|
| `StripNUL` | An event. |
| `StripNULMap` | A decoded JSON object, with all its keys and string values. |
| `StripNULStrings` | A list of strings. |
| `StripNULString` | One string. |

`pipeline.Handle` applies `StripNUL` to each event before the rules and dedup. These callers also clean their own input:

- `agentevents.Normalize`
- `appnotify`, before it checks the request
- the GitHub webhook mapping, before it reads the repository
- `notification.ValidatingService`, for `/notify`
- `feedback`, `overrides`, `rules`, `preferences` and `auth`, for stored free text

A rule or an override must not become wider because of the removal. `rules` refuses a `when` condition that has only U+0000. `overrides` refuses such a `source`, `eventType` or `repository`.

The functions remove U+0000 from all of a payload. This includes `payload.taskId` and `payload.jobId`. This is accepted behaviour.

The functions do not change the other identifiers, so two ids cannot become one. Event ids do not come from the cleaned text, so the service still finds a redelivery.

Two keys of one object can become equal. The key that was already clean wins. If no key was clean, the first key in code point order wins. A map without U+0000 stays the same map.

## Reservations (milestone 45a)

`Lookup`, `Reserve`, `Complete` and `Release` (`reservation.go` in memory, `postgres_reservation.go`) back the pipeline's `Reserver` interface. A reserved row has `decision_status = 'sending'`. Its `events.reserved_until` is the end of its lease, by the database clock. The memory store's clock is set with `WithClock`.

`Reserve` is one statement: `INSERT ... ON CONFLICT DO UPDATE ... WHERE`. On a `*sql.DB` it runs in a transaction with `idle_in_transaction_session_timeout` of 5 seconds. It commits only if its context is still live, so a caller that stopped leaves no row (decision A5). `Event.Clone` (`clone.go`) gives a deep copy, also of typed slices and maps, for a call that the caller can abandon. The `WHERE` clause takes over only a stale reservation, so one concurrent caller wins. Otherwise `Reserve` returns `ErrReservationDone` or `ErrReservationHeld`. `Complete` and `Release` change only `sending` rows of the event's own tenant. `Lookup` and `Reserve` see every tenant, as `Exists` does, because an id is unique across the table. `Save` also replaces a stale reservation and leaves every other row alone. `reservationContract` holds the rules and runs on both stores.

PostgreSQL integration tests: `go test -tags integration` with `TEST_DATABASE_URL` set.

`WorkQueue` (milestone 29, optional): `ClaimPending` (FOR UPDATE SKIP LOCKED with leases, never a critical event), `ListDelayed`, `UpdateDecision` (refuses to change a critical event). Implemented by the in-memory and PostgreSQL repositories.

## Tenant events (milestone 40a-4b)

`Event` carries `TenantID`, `RecipientID`, `IdempotencyKey`, `Title`, `Body` and `InApp` (all `json:"-"`; an empty `TenantID` means `default`). `PostgresRepository.Save` writes them to `events.tenant_id`, `recipient_id`, `idempotency_key`, `in_app`, `title`, `body` (the last two are added by this milestone, `NOT NULL DEFAULT ''`; recipient and key are NULL when empty). A repeated id changes nothing, except a stale reservation (see above).

The in-memory repository now filters like PostgreSQL: `List`, `ClaimPending` and `ListDelayed` return only default-workspace events, while `Exists` checks every tenant (ids are unique across the table). `tenantContract` (`tenant_contract_test.go`) holds the rule and runs on both stores. No endpoint writes tenant rows yet; `POST /v1/notify` arrives in 40a-4c.

`Event.RequestedChannels` (not stored) carries the channels an app asked for on a tenant event. `TenantDecisionReader` (`TenantDecision(ctx, tenantID, id)`, memory and PostgreSQL, tenant in the query so another tenant's event is never found) gives `POST /v1/notify` the stored class and status for a repeated key; it is part of `tenantContract`.

`GetForRecipient` and `LatestForTask` (`recipient_lookup.go`, both repositories) serve `POST /v1/feedback`: they find a tenant event by id, or a person's newest event whose `payload.taskId` is the given JSON string (a number never matches; ties go to the higher id). Both are scoped to tenant and recipient and never return default-workspace events. `recipientContract` holds the rules and runs on both stores.

**Creation time (40b-3).** Both stores keep `CreatedAt` as UTC truncated to microseconds (`storedTime`); the PostgreSQL store writes it (or leaves a zero time to `NOW()`), so anything derived from it, such as an action token's expiry, is the same across stores and across a round trip (PostgreSQL would round, not truncate). `recipientContract` checks it on both. `GetForRecipient` on PostgreSQL also returns `Title`, `Body`, `TenantID` and `RecipientID` (the action page shows the title).

`InMemoryRepository.ListTenantSince(ctx, tenantID, since)` lists one tenant's events stored at or after `since` (never the default workspace). It exists for the in-memory tenant feedback report in `pkg/insights` (milestone 40c-1); the PostgreSQL report runs its own statement.

**In-app feed (40d-1).** `ListFeed(ctx, tenantID, userID, after, limit)` (`feed.go`, both repositories; consumed by `pkg/feed`) returns the person's `in_app` events of that tenant, newest first by `(created_at, id)`, strictly older than the `after` cursor (`pkg/pagination`), at most `limit`. Merged duplicates (`merged_into` set or status `merged`) are left out; muted, held, delayed and queued items stay. Tenant and recipient are both in the `WHERE`, and the default workspace never matches. The PostgreSQL query is served by `events_in_app_feed_idx` (40a-1; no migration) and binds `LIMIT` as `int64`; `TestPostgresFeedUsesIndex` checks the plan. `feedContract` holds the rules and runs on both stores (50 rows with one timestamp paged by 7 while new rows arrive).
