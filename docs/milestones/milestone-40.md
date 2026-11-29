# Milestone 40: tenant notification API for app integrations (Taskify)

Plan: [tenant-api-plan.md](tenant-api-plan.md) (approved 2026-11-23). Slices 40a to 40d; slice 40a is built in five phases so each one is small enough to review.

| Slice | Phase | Scope | Status |
|---|---|---|---|
| 40a | 40a-1 | Foundation: tenant ids, the additive migration, contacts API, Bearer auth, `/healthz` | built |
| 40a | 40a-2 | Per-tenant rules (`matchAny`, rule order, critical-condition check) and `/v1/rules` | built |
| 40a | 40a-3 | Isolation: console reads and both queue dispatchers limited to tenant `default`, Go and Java | **built, awaiting review** |
| 40a | 40a-4 | `POST /v1/notify` through the attention pipeline for one recipient | not started |
| 40a | 40a-5 | Contract files, renumbering the roadmap, `docs/app-integration.md` | not started |
| 40b | | Signed action links, callback, per-user feedback | not started |
| 40c | | App-submitted learning, feedback analytics | not started |
| 40d | | In-app feed, Slack direct messages | not started |

## Phase 40a-1: foundation

### What was built
- **`pkg/tenant`:** strict id validation (tenant, user, idempotency key) and the `(tenant, key)` to event id mapping. `default` is refused in any letter case on `/v1/`. See the package README.
- **Migration (additive only, `pkg/db/migrate.go`):** `tenant_id TEXT NOT NULL DEFAULT 'default'` on `events`, `policy_rules`, `overrides`, `feedback`, `digests`, `learning_suggestions`, `learning_adjustments`, `delivery_jobs`; `events.recipient_id`, `events.idempotency_key` (unique per tenant when set), `events.in_app` with the feed index; `delivery_jobs.recipient_id`; new table `contacts`. (40a-1 also added `tenant_id` and `match_any` to `policy_rules`; 40a-2 removed them before release, see below.) No existing key, unique constraint or `ON CONFLICT` target changed, so Java's inserts (which do not name these columns) still write tenant `default`. The columns for later phases are added now so the shared-database check runs against the final 40a schema once.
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

## Phase 40a-2: per-tenant rules

### What was built
- **`pkg/policy`:** `TenantRule`, `TenantMatch`, `Engine.EvaluateTenant` (locked critical workspace rules, then the tenant's rules, then no match), `PolicyDecision.BypassDigest`.
- **`pkg/rules`:** `TenantService`, `TenantStore`, `MemoryTenantStore`, `PostgresTenantStore`.
- **Database:** new table `tenant_rules (tenant_id, id, seq, name, body, created_at)`, primary key `(tenant_id, id)`, unique `(tenant_id, name)`.
- **API (API key only, tenant `default` refused):**
  - `POST /v1/rules` `{tenantId, name, attentionClass?, matchAny, channels?, bypassDigest?}`: 201 `{id}`; 400 naming the field; 409 for a different rule under a taken name; 413.
  - `GET /v1/rules?tenantId=`: 200 `{"rules":[...]}` in evaluation order (oldest first).
  - `DELETE /v1/rules/{id}?tenantId=`: 204; 404 for an unknown id **or another tenant's rule** (same answer).
  - Create and delete are written to the audit trail.
- **Nothing evaluates these rules yet.** `/v1/notify` (40a-3) is their first user.

### Changes from the plan
| Plan | Built | Why |
|---|---|---|
| Tenant rules are `policy_rules` rows with `tenant_id` and `match_any` | Separate `tenant_rules` table; the two `policy_rules` columns and index are removed from the migration | Both Go and Java save console rules with `DELETE FROM policy_rules` and load every row. Tenant rules there would be deleted by any console edit and loaded into the workspace engine, and the plan's Java filter list did not cover rules. Now Java needs no change for rules |
| `policy.Rule` gains `matchAny`; `when` stays usable with it | A separate `TenantRule` type with `matchAny` only | The API body is flat and Taskify sends no `when`. Console rules, rules files and Java are untouched |
| `matchAny` entries are rule conditions | `{eventTypes?, payloadMatch?: {path: value}}`, exact equality | The shape and meaning of Taskify's client and mock |
| (not said) | A critical rule **may** list channels; they are ignored | Taskify's critical default rule sends them, and the plan says a critical decision overrides channels |
| (not said) | Repeating an identical create returns the same id | Taskify retries a bootstrap whose response was lost; refusing it would leave the workspace unable to record the rule |
| 100 rules (console limit) | 1000 per tenant | Taskify registers three per workspace |
| (not said) | Unknown request keys are refused | A misspelt `attentionClass` would silently downgrade a critical rule |

### Known limit
"A real condition" cannot detect every condition that is true for all of an app's events (for example a `payloadMatch` on a field the app always sends with one value, or a broad pattern such as `task.*`). The check refuses empty entries and wildcard-only event types, as the plan describes.

### Tests
- `pkg/policy` (93.7 percent): entry matching, catch-all detection, any-of and first-match order, locked critical rule not shadowed, other workspace rules not applied, hints and `bypassDigest` never critical, stored catch-all critical rule never matches.
- `pkg/rules` (87.7 percent with PostgreSQL): one contract for both stores (idempotent repeat, conflict, order, JSON round trip, two tenants), every refusal, limits, lost-insert race, and a console `Replace` leaving tenant rules in place.
- `pkg/server` (84.7 percent): **Taskify's three default rule bodies** accepted, repeated and listed; refusals; tenant scoping; auth; audit; console rules unaffected.
- Full Go tests, `go vet`, integration suite (PostgreSQL 16); the real binary kept a rule across a restart. Java `mvn verify` on the migrated database: 426 tests, 0 failures, 5 skipped.

### Notes for 40a-3
- Console reads of `events` and `overrides` in **Go** must filter `tenant_id = 'default'` before the first tenant row is written; the plan lists those filters for Java only. Overrides need it on both sides, as a tenant override would otherwise answer for workspace events.
- Apply `bypassDigest` (request or rule) so the event is never `background`.

### Review checklist
- [ ] The storage change (separate table) is acceptable.
- [ ] Exact, case-sensitive `payloadMatch` is what Taskify means.
- [ ] Ignoring channels on a critical rule, rather than refusing them, is right.

## Phase 40a-3: isolation

Built before `/v1/notify` (the plan's order was changed), so that the first tenant row ever written is already invisible to the console and unclaimable by either dispatcher.

### What was built
Every PostgreSQL read, claim, retry and delete the console workspace uses now filters `tenant_id = 'default'`, in both services:

| Table | Limited | Not limited, on purpose |
|---|---|---|
| `events` | list (which feeds the console, inbox, traces, learning, digests, MCP and explanations), attention-worker claim, delayed list (Go) | duplicate check (ids are unique across tenants); retention purge (it applies to everyone) |
| `delivery_jobs` | claim, list, counts, manual retry | the daily SMS cap counts every tenant, because it limits spend |
| `notification_state`, `event_trail` (Go) | reads, through the event's tenant | |
| `digests`, `feedback` | all reads | |
| `overrides` | load, delete | |
| `learning_suggestions`, `learning_adjustments` | get, list, newest version | |

No schema change. A console call naming a tenant's delivery, digest, override, suggestion or adjustment by id gets the same answer as an unknown id.

**Java** also refuses to start (after its 60 second wait) against a schema without `events.tenant_id`, so an upgrade that migrates Go first is enforced instead of failing request by request.

### Tests
- Go `pkg/db/tenant_isolation_integration_test.go`: one console row and one tenant row per table, inserted with plain SQL into a database of its own (`dbtest.OpenIsolated`), then every store read, claim, retry and delete. All eight table groups **were seen to fail without the filters**.
- Java `PostgresTenantIsolationTest` (7 tests): the same on the Java stores; all 7 **were seen to fail without the filters**.
- Java `mvn clean verify` on a Go-migrated PostgreSQL 16: 433 tests, 0 failures, 5 skipped (Redis), coverage checks met.

### Notes for 40a-4
- The in-memory stores have no tenant yet. The fields, and the memory filtering held to the same contracts, come with the code that first writes tenant rows.
- The Go dispatcher does not claim tenant jobs yet; 40a-4 adds the contact lookup and then lets it.
- The upserts on `overrides.scope_key` and the learning ids are not filtered: tenant keys (40b, 40c) must be ones a console value can never produce.

### Questions before 40a-4
1. **Quiet hours and mutes for app users.** The plan stores them in `tenant_preferences` but lists no API that writes them. Proposed: leave the table out until such an API exists; workspace preferences never apply to tenant events.
2. **Digests for app users.** The plan holds events for a person's digest but lists no API that builds or reads it. Proposed: 40a-4 marks them held and leaves them out of the workspace digest; building tenant digests needs its own decision.

### Review checklist
- [ ] Every console query on the tables above is covered (search for the table names).
- [ ] The two deliberate exceptions (retention, SMS cap) are right.
- [ ] Upgrade order, Go first, is acceptable.
