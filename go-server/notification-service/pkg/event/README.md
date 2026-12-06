# event

Event model and persistence.

- `Repository` — `Save` (idempotent on `ID`), `Exists`, `List` (newest `DefaultListLimit` rows, oldest first, ordered by `created_at` then `id` in both the PostgreSQL and the in-memory repository, so the order is fixed and matches the Java service).
- `Purger` — `DeleteOlderThan`, used by the retention loop (`EVENT_RETENTION`).
- `InMemoryRepository` for tests and local runs; `PostgresRepository` for production (parameterised SQL only).

PostgreSQL integration tests: `go test -tags integration` with `TEST_DATABASE_URL` set.

`WorkQueue` (milestone 29, optional): `ClaimPending` (FOR UPDATE SKIP LOCKED with leases, never a critical event), `ListDelayed`, `UpdateDecision` (refuses to change a critical event). Implemented by the in-memory and PostgreSQL repositories.

## Tenant events (milestone 40a-4b)

`Event` carries `TenantID`, `RecipientID`, `IdempotencyKey`, `Title`, `Body` and `InApp` (all `json:"-"`; an empty `TenantID` means `default`). `PostgresRepository.Save` writes them to `events.tenant_id`, `recipient_id`, `idempotency_key`, `in_app`, `title`, `body` (the last two are added by this milestone, `NOT NULL DEFAULT ''`; recipient and key are NULL when empty). `ON CONFLICT (id) DO NOTHING` is unchanged.

The in-memory repository now filters like PostgreSQL: `List`, `ClaimPending` and `ListDelayed` return only default-workspace events, while `Exists` checks every tenant (ids are unique across the table). `tenantContract` (`tenant_contract_test.go`) holds the rule and runs on both stores. No endpoint writes tenant rows yet; `POST /v1/notify` arrives in 40a-4c.

`GetForRecipient` and `LatestForTask` (`recipient_lookup.go`, both repositories) serve `POST /v1/feedback`: they find a tenant event by id, or a person's newest event whose `payload.taskId` is the given JSON string (a number never matches; ties go to the higher id). Both are scoped to tenant and recipient and never return default-workspace events. `recipientContract` holds the rules and runs on both stores.
