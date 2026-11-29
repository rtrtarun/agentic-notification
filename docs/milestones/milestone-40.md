# Milestone 40: tenant notification API for app integrations (Taskify)

Plan: [tenant-api-plan.md](tenant-api-plan.md) (approved 2026-11-23). Slices 40a to 40d; slice 40a is built in four phases so each one is small enough to review.

| Slice | Phase | Scope | Status |
|---|---|---|---|
| 40a | 40a-1 | Foundation: tenant ids, the additive migration, contacts API, Bearer auth, `/healthz` | **built, awaiting review** |
| 40a | 40a-2 | Per-tenant rules (`matchAny`, rule order, critical-condition check) and `/v1/rules` | not started |
| 40a | 40a-3 | `POST /v1/notify` through the attention pipeline for one recipient | not started |
| 40a | 40a-4 | Java: `tenant_id = 'default'` filters, shared-database test, contract files, renumbering the roadmap | not started |
| 40b | | Signed action links, callback, per-user feedback | not started |
| 40c | | App-submitted learning, feedback analytics | not started |
| 40d | | In-app feed, Slack direct messages | not started |

## Phase 40a-1: foundation

### What was built
- **`pkg/tenant`:** strict id validation (tenant, user, idempotency key) and the `(tenant, key)` to event id mapping. `default` is refused in any letter case on `/v1/`. See the package README.
- **Migration (additive only, `pkg/db/migrate.go`):** `tenant_id TEXT NOT NULL DEFAULT 'default'` on `events`, `policy_rules`, `overrides`, `feedback`, `digests`, `learning_suggestions`, `learning_adjustments`, `delivery_jobs`; `events.recipient_id`, `events.idempotency_key` (unique per tenant when set), `events.in_app` with the feed index; `delivery_jobs.recipient_id`; `policy_rules.match_any`; new table `contacts`. No existing key, unique constraint or `ON CONFLICT` target changed, so Java's inserts (which do not name these columns) still write tenant `default`. The columns for later phases are added now so the shared-database check runs against the final 40a schema once.
- **`pkg/contacts`:** `Contact`, `Store` (tenant is an explicit parameter), `MemoryStore`, `PostgresStore`, `Service`. PUT replaces the whole contact; all-empty deletes; an identical repeat is a no-op (`updated_at` unchanged).
- **API (all need the API key; tenant `default` is a 400):**
  - `PUT|GET|DELETE /v1/tenants/{tenantId}/users/{userId}/contact`: 200 with the contact (unset fields are `null`), 404 when none, 204 on delete, 400 naming the bad field.
  - `GET /healthz`: same answer as `/health`, no key, not traced.
- **Auth:** `Authorization: Bearer <key>` is accepted anywhere `X-API-Key` is. `/v1/` also refuses a signed-in person's session (service key only). CORS allows the `Authorization` header.
- **Metrics:** `/v1/tenants/...` collapses to the label `/v1/tenants`; other `/v1/` paths are `other`.

### Decisions made while building
- `userId` format is not fixed by the plan; chosen as `^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$` so it is safe in a path and in keys, and covers UUIDs and emails. **Please confirm with Taskify** that their user ids fit.
- `tenant_preferences` (plan section 3) is left to phase 40a-3, where it is first used.

### Tests
- `pkg/tenant` (94.7 percent), `pkg/contacts` (93.9 percent with the PostgreSQL contract; 78.8 percent without a database), `pkg/server` tenant and auth tests: Bearer and `X-API-Key`, wrong or wrong-scheme key, session refused on `/v1/`, put/get/delete, replace-and-clear, refusals that save nothing, tenant `default` in every case, two tenants independent, addresses never logged, route labels.
- Full `go test ./...`, `go vet ./...` and the integration suite (PostgreSQL 16) pass.
- Java `mvn verify` against a database migrated by this code (`TEST_DATABASE_URL`, PostgreSQL 16): 426 tests, 0 failures, 5 skipped (the Redis ones). Java is unchanged in this phase.

### Not in this phase
Rules, `/v1/notify`, Java code changes, contract files 19 to 22, roadmap renumbering, `docs/app-integration.md`.

### Review checklist
- [ ] The migration only adds (read `pkg/db/migrate.go`, the last block).
- [ ] `default` is refused in every case and on every verb.
- [ ] A contact address appears in no log.
- [ ] The `userId` format suits Taskify.
