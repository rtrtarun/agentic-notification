# Milestone 40: tenant notification API for app integrations (Taskify)

Plan: [tenant-api-plan.md](tenant-api-plan.md) (approved 2026-11-23). Slices 40a to 40d; slice 40a is built in five phases so each one is small enough to review.

**State (2026-12-14): every phase is merged to `master`.** The owner's milestone review (the checklists at the end of each phase) is still open; once it is done, this record and the plan move to `../archived/milestones/`.

| Slice | Phase | Scope | Status |
|---|---|---|---|
| 40a | 40a-1 | Foundation: tenant ids, the additive migration, contacts API, Bearer auth, `/healthz` | merged (PR #29) |
| 40a | 40a-2 | Per-tenant rules (`matchAny`, rule order, critical-condition check) and `/v1/rules` | merged (PR #28) |
| 40a | 40a-3 | Isolation: console reads and both queue dispatchers limited to tenant `default`, Go and Java | merged (PR #30) |
| 40a | 40a-4a | `tenant_preferences` table and `/v1/tenants/{tenantId}/users/{userId}/preferences` | merged (PR #33, 2026-12-06) |
| 40a | 40a-4b | Tenant rows in the shared stores; Go dispatcher sends tenant email | merged (PR #38, 2026-12-06) |
| 40a | 40a-4c | `POST /v1/notify` through the attention pipeline for one recipient | merged (PR #43, 2026-12-06) |
| 40a | 40a-5 | Contract files 19 to 23, Java skip, renumbering the roadmap, `docs/app-integration.md` | merged (PR #41, 2026-12-06) |
| 40b | 40b-1 | `POST /v1/feedback`: per-user feedback | merged (PR #39, 2026-12-06) |
| 40b | 40b-2 | Tenant callback URL and the signed callback sender | merged (PR #40, 2026-12-06) |
| 40b | 40b-3 | Action tokens and `/v1/actions/{token}` | merged (PR #42, 2026-12-06) |
| 40b | 40b-4 | Action links in messages | merged (PR #44, 2026-12-06) |
| 40c | 40c-1 | `GET /v1/analytics/feedback` | merged (PR #45, 2026-12-07) |
| 40c | 40c-2 | App-submitted learning suggestions | merged (PR #46, 2026-12-14) |
| 40d | 40d-1 | In-app feed | merged (PR #47, 2026-12-14) |
| 40d | 40d-2 | Slack direct messages | merged (PR #49, 2026-12-14) |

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

## Phase 40a-4: `POST /v1/notify` for one recipient (plan approved by the owner 2026-12-05)

Drafted 2026-12-05 by the milestone-planner from milestone-40.md, tenant-api-plan.md, the 40a-1..40a-3 code, and Taskify's client (read-only: `internal/domain/event.go` `Notification`, `tests/mockagentpulse/server.go` `CheckNotify`, `docs/blockers.md` R2).

Owner decisions of 2026-12-05: (1) add `tenant_preferences` and an API for it; workspace preferences never apply to tenant events. (2) digest events are marked held and kept out of the workspace digest; tenant digests deferred.

**Go only.** Java parity is out of scope (owner decision 2026-11-22). Java needs no code change.

### 1. Goals

Split into three PRs against master; each leaves a runnable system and stops for review.

| Sub-phase | Scope | Branch |
|---|---|---|
| 40a-4a | `tenant_preferences` table, memory + PostgreSQL stores on one contract, `PUT|GET|DELETE /v1/tenants/{tenantId}/users/{userId}/preferences`, the `Decide` logic. Nothing evaluates preferences yet. | `feature/m40a4a-tenant-preferences` |
| 40a-4b | Tenant fields on events and delivery jobs; in-memory stores filter like PostgreSQL; Go dispatcher claims tenant jobs and reads the address from contacts at send time; tenant dedup keys and per-person budget scopes. No endpoint writes tenant rows yet. | `feature/m40a4b-tenant-delivery` |
| 40a-4c | `POST /v1/notify` through `pipeline.Handle`: idempotency, tenant rules, tenant preferences, per-person budget, channels, critical inline delivery, held-for-digest. | `feature/m40a4c-v1-notify` |

Design approval covers all three; build approval asked now is 40a-4a only. 4b and 4c are re-checked against the code when each starts.

- G1 (4a) An app can set, read and clear one person's quiet hours and muted event types, per tenant.
- G2 (4b) Tenant rows are invisible to every console read and workspace channel, in memory exactly as in PostgreSQL. A queued tenant email reaches the address as it stands at send time.
- G3 (4c) Taskify posts its `domain.Notification` unchanged and gets `202 {id, duplicate:false}` or `200 {id, duplicate:true}`. Decided by locked critical workspace rules, then tenant rules; adjusted by the person's preferences and budget; queued for email and/or marked in-app, or held.
- G4 A critical tenant event is delivered inline to that person; never AI, never merged by dedup; mutes, quiet hours, budget, digests and the async worker never touch it; never sent to workspace channels.
- G5 Every existing Go test and contract file 01–18 passes unchanged in both services.

Not in this phase: tenant digests, in-app feed read and Slack DMs (40d), action links/callback and tenant feedback/overrides (40b), contract files 19+ and `docs/app-integration.md` (40a-5), any Java change.

### 2. Architecture decisions

**Preferences (4a)**
- In `pkg/preferences`: `TenantService`, `TenantStore`, `MemoryTenantStore`, `PostgresTenantStore`; reuses `QuietHours.Window`. Persistence pattern with `pkg/overrides`/`pkg/contacts` as reference.
- Wire shape `{"quietHours": {"start","end","timezone"} | null, "mutedEventTypes": [...] | null}`. PUT replaces whole; null/missing clears; nothing set deletes the row; identical repeat changes nothing (not even `updated_at`); GET with nothing stored is 404; unknown keys refused.
- Validation strict, nothing trimmed, 400 names first bad field: start/end `^([01][0-9]|2[0-3]):[0-5][0-9]$` and differ; timezone required, `time.LoadLocation`, `Local` refused; ≤50 mutes, each 1–100 chars, no control chars, `policy.ValidatePattern`, no repeats; matching `path.Match`, case-sensitive.
- `TenantPreferences.Decide(evt, now) (Adjustment, bool)`: critical never adjusted; muted → `digest` ("muted in this person's preferences"); standard in quiet hours → `delayed` with `Until` = window end (`Adjustment` gains `Until time.Time`); background untouched by quiet hours.
- `TenantService.DecideFor(ctx, evt)` loads the row (none = no adjustment), injected clock.
- Workspace and tenant preferences never cross.

**Tenant rows in shared stores (4b)**
- `event.Event` gains `TenantID`, `RecipientID`, `IdempotencyKey`, `Title`, `Body`, `InApp` (all `json:"-"`); empty TenantID = default. `PostgresRepository.Save` writes them; `ON CONFLICT (id) DO NOTHING` unchanged.
- In-memory `List`, `ClaimPending`, `ListDelayed` return only tenant default; `Exists` checks all tenants (same exception as PostgreSQL). Retires the "in-memory stores have no tenant" landmine.
- `delivery.Job` gains `TenantID`, `RecipientID`; `delivery.Message` gains `TenantID`, `RecipientID`, `NotBefore`. `Store.ClaimTenant(ctx, now, lease, limit)` claims `tenant_id <> 'default'` with lease + SKIP LOCKED. `Claim` keeps its default filter. Memory `List`/`Counts`/`Requeue`/`Claim` filter default; `CountSent` counts all (spend exception).
- Outbox: tenant message → jobs for exactly `m.Channels`, never workspace routes/targets; `NextAttemptAt = max(now, NotBefore)`; `RecordDirect` writes tenant + recipient.
- Dispatcher: `WithRecipients(Recipients)`; `Recipients.Address(ctx, tenantID, userID, channel)`. `RunOnce` also claims a `ClaimTenant` batch when wired. Tenant jobs email only; address read at send time; no address = permanent failure; lookup error = retry; other channels permanent. Only that one address.
- `contacts.Service.Address` implements `Recipients` without importing `pkg/delivery`.
- `delivery.RedactError` also masks email addresses as `<email>`.
- Dedup tenant keys: thread `t|<tenant>|<user>|<source>:<subject>`; key `t|<tenant>|<user>|<source>|<eventType>|<subject>|<first 16 hex of sha256(title NUL body)>`; subject = `payload.taskId` else `payload.jobId` else empty. Workspace keys byte-identical.
- Budget `TenantScope(t,u) = "t:"+t+"|u:"+u`, same per-hour limit; `MemoryBudget` sweeps idle scopes.
- No collision with console keys: ids `n-`, dedup `t|`, budget `t:`; workspace sources never contain `|`.

**`/v1/notify` (4c)**
- New `pkg/appnotify`: `Service.Submit(ctx, Request) (Result, error)` validates, builds the event, takes an in-process keyed lock, calls `Pipeline.Handle` (interface), maps `pipeline.ErrDuplicateDelivery` to duplicate. Handler decodes/calls/encodes.
- Request fields (400 names the field): `tenantId` (required, `ValidateExternal`), `userId` (required), `idempotencyKey` (required, 1–320 printable ASCII), `source` (optional, default `taskify`, `^[a-z0-9][a-z0-9_.-]{0,49}$`), `eventType` (required, `^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`), `title` (required, one line, ≤500 chars, no control chars), `body` (required, ≤20000), `channels` (optional, non-empty subset of slack/email/in_app/webhook/digest, no repeats), `priorityHint` (optional critical/high/medium/low, copied into payload, never a verdict), `payload` (optional object; `bypassDigest` must be boolean), unknown keys refused.
- Idempotency: id = `tenant.EventID(tenantId, idempotencyKey)`, backed by the 40a-1 unique index. First wins; repeat with different body still duplicate. Concurrent same key serialised by keyed lock (second waits, bounded by its context). Cross-replica overlap remains open question 7 in implementation-sync.
- `Pipeline.Handle` routes non-default TenantID to `handleTenant` in `pkg/pipeline/tenant.go`, reusing Exists, dedup, guarded classifier, budget, outbox, Save, spans. Deps via `WithTenants(Tenants{Rules, Preferences, Contacts, Email})`.
- Policy `EvaluateTenant`: locked critical workspace rules first, then tenant rules; no match = standard adaptive. `bypassDigest` lifts background to standard, never makes critical.
- Layer 2: **heuristic only** for tenant events (owner decision 2026-12-05, Q3): adaptive standard events without bypassDigest are scored by the deterministic heuristic, never sent to Ollama or Claude, until per-tenant AI opt-in exists. Workspace tuning and overrides never apply.
- Routing (first match wins), allowed = request channels (all five if omitted) narrowed by rule channels:
  1. background → `digest` held, no email, in_app if allowed
  2. allowed only digest (or nothing) → held, no email, no in_app
  3. muted → held, in_app if allowed
  4. email allowed + contact + email configured + in quiet hours → `delayed`, email job due at window end, in_app if allowed
  5. as 4 outside quiet hours, budget used up → `budget_exceeded` held, in_app if allowed
  6. as 5, budget ok → `queued`, email now, in_app if allowed
  7. no email possible, in_app allowed → `sent` "in-app only"
  8. otherwise (slack/webhook only) → held, reason says so
  In-app never counts against budget; quiet hours/mutes/budget don't affect it.
- Critical tenant: right after policy and dedup — read contact email (error = error); if email + configured, send inline to that one address and record a direct log row with tenant; `in_app = true`, `sent` (no email → "in-app only"); send failure → forget dedup, don't store, 503. Never touches request/rule channels, bypassDigest, preferences, budget, classifier, async worker, workspace targets.
- Never for tenant events: async deferral, live-console publisher, workspace preferences/overrides. `ProcessPending`/`ReleaseDelayed` refuse tenant events with `ErrTenantEvent`.
- Held = `decision_status` digest or budget_exceeded with tenant + recipient; invisible to workspace digest.
- Quiet hours decided once at ingest; job waits in `next_attempt_at`; budget not re-checked at release (open question 2).
- Errors: validation 400; every other failure 503 + `Retry-After: 5` (Taskify retries 429/5xx only). No 500.
- Observability: route label `/v1/notify`; tenant/user ids never metric labels or span attributes; logs carry `event_id`, `tenant_id`, `attention_class`, `decision_status` only.

### 3. Database changes (Go, `pkg/db/migrate.go`, appended, additive)

4a, owned by `pkg/preferences`:
```sql
CREATE TABLE IF NOT EXISTS tenant_preferences (
    tenant_id         TEXT NOT NULL,
    user_id           TEXT NOT NULL DEFAULT '',
    quiet_start       TEXT NOT NULL DEFAULT '',
    quiet_end         TEXT NOT NULL DEFAULT '',
    quiet_timezone    TEXT NOT NULL DEFAULT '',
    muted_event_types JSONB NOT NULL DEFAULT '[]',
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, user_id),
    CHECK ((quiet_start = '') = (quiet_end = '') AND (quiet_start = '') = (quiet_timezone = '')),
    CHECK (jsonb_typeof(muted_event_types) = 'array')
)
```
`user_id ''` reserved for a later tenant-wide row. `Put` = `INSERT … ON CONFLICT (tenant_id, user_id) DO UPDATE … WHERE (…) IS DISTINCT FROM (EXCLUDED…)`.

4b, owned by `pkg/event`:
```sql
ALTER TABLE events ADD COLUMN IF NOT EXISTS title TEXT NOT NULL DEFAULT ''
ALTER TABLE events ADD COLUMN IF NOT EXISTS body  TEXT NOT NULL DEFAULT ''
```
No new index. 4c: none. Java: nothing (inserts don't name new columns; never reads tenant_preferences; dispatcher claims default only). Proof: Java `mvn clean verify` on a migrated database each sub-phase.

### 4. APIs

All: API key (`X-API-Key` or Bearer; session → 401), tenant `default` any case → 400, 413 over `MAX_BODY_BYTES`.

4a `/v1/tenants/{tenantId}/users/{userId}/preferences`:
| Method | Answers |
|---|---|
| PUT | 200 stored object (`quietHours` null when off, `mutedEventTypes` [] when none); nothing set deletes and answers 200 with the empty object; 400 names field; 401; 413; 500 store failure |
| GET | 200; 404 `{"error":"preferences not found"}`; 400; 401; 500 |
| DELETE | 204 (also when nothing); 400; 401; 500 |
| other | 405 |

4c `POST /v1/notify`:
| Status | When |
|---|---|
| 202 | accepted and decided — `{"id":"n-<32 hex>","duplicate":false,"attentionClass":"…","decisionStatus":"…"}` |
| 200 | seen before — `{"id":"n-…","duplicate":true,"attentionClass":"…","decisionStatus":"…"}` (the stored values) |
| 400 | invalid body (names field), default tenant, unknown key, not JSON |
| 401 | missing/wrong key, wrong scheme, session |
| 405 | not POST |
| 413 | too large |
| 503 | store/lookup failure, critical send failure, waiter context ended — `Retry-After: 5` |

Not returned: 409, 429, 500. Every existing route and contract file unchanged.

### 5. Folder changes

4a: `pkg/preferences/tenant.go`, `tenant_memory.go`, `tenant_postgres.go`, `tenant_test.go`, `tenant_contract_test.go`, `tenant_postgres_integration_test.go`; `preferences.go` (`Adjustment.Until`); `pkg/db/migrate.go` + test; `pkg/server/tenant_handlers.go` (route by last segment), `tenant_preferences_handlers.go` + test, `server.go` (`initTenantPreferencesStore`).

4b: `pkg/event` (model, repository, workqueue_memory, postgres_repository, `tenant_contract_test.go`, integration test); `pkg/delivery` (queue, outbox, pgqueue, dispatcher, tests); `pkg/contacts` (`Address`); `pkg/dedup`; `pkg/budget`; `pkg/db` (migrate, isolation integration test adds `ClaimTenant`); `pkg/server/server.go` (contacts before dispatcher, `.WithRecipients`).

4c: `pkg/appnotify` (new: appnotify.go, validate.go, keylock.go, tests, README); `pkg/pipeline/tenant.go` (new), `pipeline.go`, `tenant_test.go`, `tenant_invariant_test.go`; `pkg/attention/tuning.go`; `pkg/server` (`tenant_notify_handlers.go` + test, handlers.go, middleware.go knownRoutes, server.go, e2e + integration tests).

Docs per sub-phase: CHANGELOG, milestone-40.md, package READMEs, architecture.md, deployment.md + runbook.md (tenant email needs an email provider and a Go dispatcher), implementation-sync.md, java-service.md, agents.md §4 (after 4b) and §7.

### 6. Risks

| Risk | Mitigation |
|---|---|
| Tenant data leaks via paths 40a-3 missed (memory stores, live stream, direct rows, workspace critical targets) | Memory filters on one contract with PostgreSQL; no publisher; tenant on direct records; critical uses only the person's address; tests across console reads in memory and PostgreSQL |
| Workspace behaviour changes via shared hot paths | Every tenant branch gated on non-default TenantID; golden tests for workspace dedup keys and budget scope; `Claim` unchanged; all existing tests/contracts pass |
| Critical tenant event muted/delayed/budgeted/held/deferred/narrowed/sent to AI | Critical branch right after policy+dedup; critical-path test; critical-invariant-guard on 4b and 4c; `ErrTenantEvent` |
| Double critical send across replicas or save-after-send failure | Keyed lock + Exists for one replica; rest is existing open question 7, documented |
| Tenant email never goes out (Go dispatcher off, no email provider) | No email queued without a provider ("in-app only"); deployment/runbook docs; plain dead-letter reasons |
| Address leaks via provider errors | `RedactError` masks emails, regression test; log-capture test |
| Quiet-hours emails all go out at window end without budget | Documented; low volume; tenant digests can fold later |
| Heuristic demotes Taskify events to background | Explicit-class rules not adaptive; bypassDigest skips classifier; no workspace tuning; test |
| Strict decoding refuses a Taskify body (4xx = lost) | Fields from Taskify's type and R2; 500-char title; fixture bodies replayed; open question 1 |
| Per-event rule load (≤1000 rules) | Taskify has 3 rules; cache only if measured |
| Memory budget map grows | Idle sweep, tested |
| Upgrade order | Additive only; Go first; Java verify each sub-phase |

### 7. Tests

Fakes, no network, injected clocks. Windows without cgo: no `-race`, say so.

- 4a unit: `NormaliseTenant` table (accepts/refuses listed cases, no value echoed); `Decide` (exact and `task.*` mutes, quiet windows incl. across midnight in two zones, background never delayed, critical never adjusted even with mute `*` + quiet hours); `tenantStoreContract` on memory; server: every status, Bearer and X-API-Key, session 401, unknown field 400, default/Default/DEFAULT on every verb, route label, workspace `/api/preferences` independent.
- 4b unit: `tenantContract` on memory; extended `lifecycleContract` (Claim never tenant, ClaimTenant only tenant with lease/reclaim, List/Counts exclude, Requeue tenant = ErrNotFound, CountSent all); dispatcher (address at send time, single address, no contact = dead no retry, lookup error = retry, non-email permanent, no WithRecipients = never claimed); RedactError; contacts.Address; dedup golden; TenantScope + sweep.
- 4c unit: appnotify field rules, Taskify sample bodies accepted, mapping, duplicate, keylock concurrency; `routeTenant` one test per row + narrowing; workspace preferences/overrides/tuning never applied; quiet-hours job due at window end; per-person budget independence; async off for tenant; held events absent from digest; ProcessPending/ReleaseDelayed refuse tenant.
- **Critical-path test** `TestTenantCriticalIsDeliveredInlineWhateverElseIsSet` (+ server-level `TestV1NotifyCriticalBypassesEverything`): critical rule, `channels:["digest"]`, `bypassDigest:false`, mute `*`, in quiet hours, budget exhausted, async on, recording classifier, identical earlier event, workspace targets configured → one inline email before Handle returns, critical/sent/in_app, not merged, classifier/budget/preferences never called, only a direct record with tenant, workspace targets untouched. Companions: no contact → in-app only; send failure → nothing stored, dedup forgotten, retry delivers; `priorityHint:"critical"` alone stays standard; bypassDigest never makes critical; tenant rule can't shadow locked critical.
- Integration (`-tags integration`): 4a `TestPostgresTenantPreferencesContract`, migrate checks; 4b contracts on PostgreSQL, Save column check, `TestConsoleStoresNeverSeeTenantRows` + ClaimTenant (`OpenIsolated`); 4c full flow (rules, contact, preferences → notify → RunOnce → fake email at contact address → console reads show nothing → duplicate 200).
- Contract: files 01–18 unchanged on Go and Java after each sub-phase; new files come in 40a-5.
- E2E memory (4c): Taskify's three rules, contact, preferences, fixture bodies (p1_critical inline, task.assigned queued then delivered, p4_low held, mention in_app sent, repeat duplicate); log capture shows no address/user id/title/body.

### 8. Acceptance criteria

40a-4a: section 4 table covered; memory and PostgreSQL pass `tenantStoreContract`; migrate diff only appends the table; default refused every case/verb; workspace preferences unchanged, full Go suite passes; `pkg/preferences` ≥80%; Java verify on migrated DB; docs + CHANGELOG in the same commit.

40a-4b: all existing tests and contracts 01–18 unchanged; tenant rows invisible to console reads in memory and PostgreSQL; tenant email delivered by Go dispatcher to send-time address, never claimed without contacts or by Java; no address in `last_error`/logs; workspace dedup keys and budget scope unchanged; critical-invariant-guard clean; Java verify.

40a-4c: every `/v1/notify` status covered; Taskify fixtures accepted and Taskify's notify client tests pass with only the base URL changed; critical-path test + companions pass, guard clean; two tenants/two users independent; held events absent from workspace digest; own metric label, no ids in labels/spans/logs; ≥80% coverage, CI green; Java verify; agents.md §4/§7, implementation-sync, deployment, runbook, architecture updated.

### Owner decisions (2026-12-05)
| # | Question | Decision |
|---|---|---|
| 1 | Line breaks in `title` | Refused with 400 naming `title` (strict, no silent rewriting) |
| 2 | Quiet hours | Decided once at ingest; the email job waits until the window ends; critical always bypasses |
| 3 | AI on app events | Heuristic only for tenant events until per-tenant AI opt-in exists; a test proves a configured model is never called for a tenant event |
| 4 | Mute against `bypassDigest` | A mute holds non-critical events even with `bypassDigest`; only `critical` overrides a mute |
| 5 | Split | 40a-4a, 40a-4b, 40a-4c as separate PRs, 40a-4a first |
| 6 | 202 answer | Carries `attentionClass` and `decisionStatus` (also on the 200 duplicate), so `21-tenant-notify.json` checks the critical invariant over HTTP |

### Phase 40a-4a: what was built
- **`pkg/preferences`:** `tenant.go` (`TenantPreferences`, `TenantQuietHours`, `NormaliseTenant`, `Decide`, `TenantStore`, `TenantService` with `Replace`, `Get`, `Delete`, `DecideFor`, `WithClock`, `ErrTenantNotFound`, and `ValidationError{Field, Message}`, which names the field and never repeats the value), `tenant_memory.go`, `tenant_postgres.go`. `Adjustment` gains `Until`.
- **Migration:** `tenant_preferences`, appended last (`pkg/db/migrate.go`).
- **API:** `PUT|GET|DELETE /v1/tenants/{tenantId}/users/{userId}/preferences`. `tenantsHandler` routes by the last path segment; the contact handling moved unchanged into `contactHandler`. Route label stays `/v1/tenants`.
- **Workspace critical rules (hardening review):** an unlocked workspace critical rule is intentionally ignored for tenant events; only locked workspace critical rules and the tenant's own rules apply.
- **At-least-once critical (hardening review):** a critical tenant event is emailed before it is stored, so a failed `Save` after a successful send is an error, forgets the dedup entry and the retry emails again, by design (pinned by `TestTenantCriticalSaveFailureAfterSendRetriesAndSendsAgain`).
- **Built differently from the plan, to confirm:**
  1. `DecideFor(ctx, tenantID, userID, evt)` takes the tenant and person explicitly, because `event.Event` gets those fields only in 40a-4b, which can narrow it.
  2. A mute sets class `background` and status `digest`, as workspace mutes do.
  3. "Nothing set" (`{}`, all-null, `[]` mutes or JSON `null`) deletes and answers 200 with the empty object; a zero-byte body is 400, as on the contact route.
- **Tests:** `tenant_test.go` (validation cases, mutes, quiet hours across midnight in two zones, background never delayed, `TestTenantDecideNeverAdjustsCritical` with mute `*` and quiet hours covering now, `DecideFor` not reading a failing store for a critical event), `tenantStoreContract` on memory and PostgreSQL, `tenant_postgres_test.go` (fake database), `TestMigrateAppendsTenantPreferencesLast`, `tenant_preferences_integration_test.go` (the checks on a real database), and server tests for every status, both auth headers, a session, unknown keys, `default` in four letter cases on every verb, independence from workspace preferences and between tenants, and no personal data in the handler's logs.
- **Gates:** `gofmt`, `go vet -tags integration`, `go test ./...`, `govulncheck` (with `GOTOOLCHAIN=go1.26.11`) clean; `pkg/preferences` 84.4 percent, `pkg/server` 84.9 percent, total 82.9 percent. **Not run locally:** the PostgreSQL integration tests and Java `mvn verify` on the migrated database (Docker Desktop not running), `-race` (no cgo), golangci-lint (not installed). CI runs them.
- **Fixed here (owner decision 2026-12-06):** the access log wrote the raw path, so tenant and user ids reached the logs on every `/v1/tenants` route, including `/contact` since 40a-1. New `logPath` in `pkg/server/middleware.go` logs `/v1/` paths as their route template (also covering the action tokens of 40b-3); other paths are unchanged. `TestAccessLogNeverWritesV1Ids` and the preferences log test (now checking every line) fail without it.

### Phase 40a-4b: what was built
- **`event`:** `Event` gains `TenantID`, `RecipientID`, `IdempotencyKey`, `Title`, `Body` and `InApp` (all `json:"-"`), `DefaultTenant` and `IsDefaultTenant()`. `Save` writes them (tenant empty becomes `'default'`; recipient and key are NULL when empty). The in-memory `List`, `ClaimPending` and `ListDelayed` return tenant `default` only, as PostgreSQL does; `Exists` checks every tenant.
- **`delivery`:** `Job` gains `TenantID` and `RecipientID`; `Message` gains `TenantID`, `RecipientID`, `NotBefore`. `Store.ClaimTenant` claims `tenant_id <> 'default'` (same lease and `SKIP LOCKED`); `Claim` keeps `tenant_id = 'default'`. A tenant message gets jobs for exactly its channels, never the workspace routes or targets, due at `max(now, NotBefore)`. `Dispatcher.WithRecipients(Recipients)` makes `RunOnce` also claim a tenant batch; a tenant job is email only, to the address read at send time (no contact: dead without retry; lookup error: retried with backoff; another channel: permanent). Without `WithRecipients` tenant jobs are never claimed. `RedactError` masks email addresses as `<email>`.
- **`contacts`:** `Service.Address`, which implements `delivery.Recipients` without importing it. **`dedup`:** tenant thread and key texts (`t|<tenant>|<user>|...`, content hash of title and body); workspace keys are byte for byte unchanged (golden test). **`budget`:** `TenantScope` (`t:<tenant>|u:<user>`) and a sweep of idle scopes.
- **Migration:** `events.title` and `events.body` (`NOT NULL DEFAULT ''`), appended last. Java never names them.
- **Built differently from the plan:** the tenant batch is `tenantBatchSize = 5`, smaller than the workspace batch of 20, so a slow mail server cannot hold it past the 2-minute lease or delay the next workspace poll for long (the lease and batch sizing as a whole is finding F16, milestone 48b); `delivery.DefaultTenant` is a separate constant from `event.DefaultTenant` (delivery does not import event); existing assertions on the `Save` argument count and on the last migration statement were updated.
- **Tests:** `tenantContract` on memory and PostgreSQL; `lifecycleContract` extended (tenant claim and lease, `CountSent` across tenants); dispatcher tests (send-time address, one address, no contact, lookup error, non-email channel, no `WithRecipients`, workspace jobs still sent, batch cap); outbox tests (exact channels, `NotBefore`, a critical tenant message is still never queued); `RedactError`; `contacts.Address`; dedup golden and tenant keys; `TenantScope` and the sweep; `tenant_isolation_integration_test.go` with `ClaimTenant`; a server test that the dispatcher is wired to contacts.
- **Review:** `critical-invariant-guard` (read-only): holds; no path where a critical event reaches AI, is merged, delayed or suppressed, or loses inline delivery; no pipeline code changed. Low notes: a future email daily cap would count tenant sends (`CountSent` has no tenant filter, SMS only today); `RunOnce` sends tenant jobs after the workspace batch (bounded by the batch size above).
- **Gates:** `gofmt`, `go vet -tags integration ./...` and `go test ./...` clean; total coverage 83.0 percent (gate 80). Package coverage: budget 97.1, dedup 91.5, server 84.9, contacts 81.6, delivery 78.7, event 61.5, db 48.3 (the PostgreSQL implementations in `event`, `delivery` and `contacts` and most of `db` are reached only by the integration tests). **Not run locally:** the PostgreSQL integration tests and Java `mvn verify` on the migrated database (Docker not running), `-race` (no cgo), golangci-lint and govulncheck. CI runs them.

### Phase 40a-4c: what was built
- **`appnotify` (new):** `Service.Submit(ctx, Request) (Result, error)` validates (400 names the field and never repeats the value), builds the event with `id = tenant.EventID(tenantId, idempotencyKey)`, takes an in-process keyed lock (a waiter gives up when its context ends, and the lock map does not grow) and calls `Pipeline.Handle`. `pipeline.ErrDuplicateDelivery` becomes a duplicate whose class and status are read from the stored event through `event.TenantDecisionReader`. A title with a line break (or any control character, or U+2028/2029) is refused with 400 naming `title`; `priorityHint` is copied into the payload and is never a verdict.
- **`POST /v1/notify`:** `tenantNotifyHandler` decodes (unknown keys and wrong types name the field), calls `Submit` and encodes. 202 and 200 carry `id`, `duplicate`, `attentionClass` and `decisionStatus`; every failure that is not a bad request is 503 with `Retry-After: 5` and a fixed body; the log line carries the request id and the error with addresses and URLs masked. Route label `/v1/notify` is in `knownRoutes`.
- **Pipeline (`pkg/pipeline/tenant.go`):** `Handle` sends a non-default tenant to `handleTenant`; `WithTenants(Tenants{Rules, Preferences, Contacts, EmailConfigured})` enables it (without it: `ErrTenantsNotConfigured`). Order: duplicate check, rules (a read failure fails the request, never "no rules"), `EvaluateTenant` (locked workspace critical rules first), dedup with tenant keys, then critical or `routeTenant`. `routeTenant` implements the eight rows of the plan; heuristic only for adaptive standard events without `bypassDigest` (a fresh `attention.Heuristic` with no tuning, so workspace tuning never applies and a configured model is never called). `ProcessPending` and `ReleaseDelayed` return `ErrTenantEvent`. A held event is `digest` or `budget_exceeded` with tenant and recipient, so the workspace `List` (and the digest built from it) never sees it.
- **Critical tenant events:** read the person's email (an error is an error), send inline through the delivery service to that one address, record one direct row with tenant and recipient, mark in-app, status `sent`. No address, or no email provider: in-app only, nothing sent or recorded. A send failure: the failed attempt is logged as a dead direct row, the dedup entry is forgotten, nothing is stored and the request answers 503, so the retry delivers.
- **`event`:** `Event.RequestedChannels` (not stored), `TenantDecision` and `TenantDecisionReader`, implemented by the memory and PostgreSQL repositories with the tenant in the query. **`dbtest`:** `OpenIsolatedURL` (also returns the database address, for a test that starts the whole service). **Wiring:** `initTenantNotify` in `server.go` (the only change there besides a field and an import). **No migration.**
- **Built differently from the plan, to confirm:**
  1. `Tenants` has `EmailConfigured bool` instead of an `Email` dependency: the inline send reuses the pipeline's delivery service, and the server sets it from `emailProvider(cfg) != nil`.
  2. `DecideFor` keeps its explicit `(ctx, tenantID, userID, evt)` signature (narrowing it was optional and only churned tests).
  3. `pkg/attention/tuning.go` is unchanged: a fresh heuristic without tuning already keeps workspace tuning away.
  4. Logs carry `event_id`, `attention_class` and `decision_status` and no tenant id (owner instruction of this build; the plan allowed `tenant_id`). Spans of tenant events carry event type, class and status only: the source and the rule name are tenant free text and are not exported.
  5. A failure reading the person's preferences or the tenant's rules is a 503 (fail closed), not "no preferences". A failed email enqueue is a 503 too, so a promised email is never lost silently. A repeated key whose first event is not yet visible (another replica still finishing) is a 503 (`ErrNotVisibleYet`).
  6. A quiet-hours event keeps status `delayed` in the store: no worker releases tenant events, the email job simply waits (budget is not re-checked at release, open question 2).
  7. **Found and fixed while testing:** the inline send's provider error quoted the address and reached the span log; the error is now a masked `redactedError` that still unwraps.
- **Tests:** `pkg/appnotify` (field table naming each field, no value echoed, Taskify's body shapes, mapping, duplicate with stored values, key-lock concurrency and give-up, 100 percent); `pkg/pipeline/tenant_test.go` (one test per routing row and narrowing, heuristic only with a recording model that must never be called, workspace preferences, overrides and unlocked rules never applied, async off, held events absent from the workspace list, refusals, per-person budgets, lookup failures, log capture) and `tenant_invariant_test.go` (`TestTenantCriticalIsDeliveredInlineWhateverElseIsSet`: critical rule, `channels:["digest"]`, `bypassDigest:false`, mute `*`, quiet hours, budget used up, async on, a recording model, an identical earlier event and workspace targets configured, giving one inline email to the person only, not merged, nothing consulted; companions: no contact or no provider, send failure then retry, `priorityHint:"critical"` alone stays standard, `bypassDigest` never critical, a tenant rule cannot shadow a locked rule, an empty critical condition, another tenant's rule, workspace critical unchanged); `event` tenant contract gains `TenantDecision`; `pkg/server` tests against a fake SMTP server (every status, both auth headers, session 401, 413, refusals, 503 without detail, Taskify's flow end to end with the address read at send time, `TestV1NotifyCriticalBypassesEverything`, critical send failure then retry, no contact, two tenants and two people, route label, metrics and logs free of ids) and `TestV1NotifyOnPostgreSQL` (integration tag, isolated database).
- **Gates:** `gofmt`, `go vet -tags integration ./...` and `go test ./...` clean; integration tests passed against a throwaway PostgreSQL 16 (one container on port 55432, removed afterwards), except that `pkg/auth` hit a deadlock once when all packages ran in parallel and passed alone (a session store test, unrelated). Total coverage 83.4 percent (gate 80); `appnotify` 100.0, `pipeline` 96.5, `server` 85.2, `event` 59.5 (its PostgreSQL code is covered by the integration tests). **Not run locally:** Java `mvn verify` on the migrated database, `-race` (no cgo), golangci-lint and govulncheck. CI runs them. `critical-invariant-guard` review: to be run by the owner's reviewer before merge.

### Phase 40b-1: what was built
- **`feedback`:** `tenant.go` (`TenantService.Record`, `TenantInput`, `TenantStore`, `TenantEvents`, the signal constants `SignalOpened`, `SignalActed`, `SignalDismissed`, `SignalSnoozed`, `SignalMuted`, `IdempotentID`, `ErrNotificationNotFound`). `EventFeedback` gains `SnoozeDuration` and `TaskID`. `MemoryStore` stores each row with its tenant: `Add` and `List` are the console's (`default` only), `AddTenant` and `ListTenant` take the tenant explicitly. `PostgresStore.AddTenant` inserts with `ON CONFLICT (id) DO NOTHING` and reports whether a row was added; `ListTenant` orders by time then id.
- **`event`:** `GetForRecipient` and `LatestForTask` on `InMemoryRepository` and `PostgresRepository` (`recipient_lookup.go`). Both are scoped to tenant and recipient and never match the default workspace; `LatestForTask` matches a `payload.taskId` JSON string only (`jsonb_typeof` guard in SQL), newest first, ties to the higher id.
- **Migration** (appended last): `feedback.snooze_duration`, `feedback.task_id` (`NOT NULL DEFAULT ''`) and `events_tenant_task_idx`. The rows reuse `feedback.tenant_id`, `user_id` and `action` (owner decision).
- **API:** `POST /v1/feedback` (`tenant_feedback_handlers.go`), strict body, 202 `{"status":"recorded"}`, 400 naming the field, 401, 404 `notification not found` (unknown, another tenant's and another person's alike), 405, 413, 500. Route label `/v1/feedback`; wiring in `initFeedback` (`initTenantFeedback`).
- **Decisions kept from the plan and the owner:** `muted` is observational (no preference, no override, no `scope_key` write); `idempotencyKey` is optional and recommended; unattributed feedback keeps the task id with an empty event id; both ids given: the notification wins and the task id is stored too.
- **Built differently from the plan, to confirm:**
  1. `docs/contract/22-tenant-feedback.json` and the `app-integration.md` section were not written here: `/v1/notify` does not exist in this branch, so a contract step cannot create a notification over HTTP. The Go tests create events through the event store; the contract file belongs with 40a-4c or 40a-5.
  2. The critical-path test proves that feedback on a critical tenant event leaves it, the overrides and the person's preferences unchanged; the "next identical critical event is still critical, inline and not merged" half needs the tenant pipeline of 40a-4c and should be added there.
  3. Lookups return `(event, ok, err)` instead of a not-found error, and `taskId` accepts spaces and any printable character up to 128 runes.
- **Tests:** `tenantStoreContract` on memory and PostgreSQL (two tenants, console blind to tenant rows and the reverse, filters, round-trip of the new columns, idempotent insert, tie order); `recipientContract` on both event repositories; service tests (every refusal and edge, attribution never crossing users or tenants, one 404 for three cases, idempotent repeat with the first body winning, store and lookup failures, critical event untouched); fake-database tests of `AddTenant`; server tests for each status, both auth headers, a session refused, `default` in three letter cases, method and size limits, route label, logs free of ids and text, tenant feedback invisible to the console store and to learning (`Analyze` and `Review` with more than `MinSignals` tenant rows), and the critical event test; migration order test; `tenant_isolation_integration_test.go` writes a row through `AddTenant`.
- **Gates:** see the CHANGELOG entry. Not run locally: Java `mvn verify` on the migrated database, `-race` (no cgo), golangci-lint, govulncheck.

### Phase 40b-2: what was built
- **`pkg/callbacks` (new, README with a signature test vector):** `Store` (`Put`, `Get`, `Delete`, memory and PostgreSQL, one `storeContract`), `Policy` (https, host on the allow-list, no user info, no fragment, at most 2048 characters; `AllowInsecure` adds http), `Service` (`Set`, `Get`, `Delete`; tenant `default` refused in any letter case), `Signer` (`sha256=` plus hex HMAC-SHA256 of `<ts>.<body>`; secret of at least 32 bytes) and `Sender`, which implements `delivery.JobSender`: it reads the tenant's URL when it sends, re-checks the policy, and posts the stored body bytes unchanged with a fresh `X-AgentPulse-Timestamp` and `X-AgentPulse-Signature` on each attempt. 2xx is sent; 408, 429, 5xx, network errors and "no URL set" are retried; every other answer is permanent. Errors drop the `*url.Error` wrapper, so they never carry the URL.
- **`pkg/delivery`:** `JobSender`, `Dispatcher.WithJobSender(channel, s)` (runs before the targets, the provider and the contact lookup), `WithMaxAttempts(channel, n)` (the global limit stays for every other channel), `WithDeadLetterHook(fn)`, `ChannelCallback = "callback"` (not a routing channel: `ParseChannels` refuses it, and an outbox override naming it queues nothing), and `NewGuardedClient(blockPrivate, timeout)`, the dialer moved out of `WebhookProvider` (which now uses it; behaviour unchanged).
- **Migration:** `tenant_callbacks (tenant_id PRIMARY KEY, url, updated_at)`, appended last. No secret column.
- **API:** `PUT|GET|DELETE /v1/tenants/{tenantId}/callback` (`callback_handlers.go`, routed from `tenantsHandler`); `PUT` and `DELETE` are audited as `tenant_callback.set` and `tenant_callback.delete` with the host only.
- **Settings:** `ACTIONS_CALLBACK_ALLOWED_HOSTS` (empty refuses every URL), `ACTIONS_CALLBACK_ALLOW_INSECURE` (http and private addresses, warns at start), `ACTIONS_CALLBACK_SECRET` (at least 32 bytes, refused at start when shorter, never repeated in the error). Without the secret no sender is registered. A warning is logged when the secret is set and `DISPATCHER_ENABLED=false`.
- **Hardening after the invariant review:** a blocked (private) address is permanent for callbacks; receiver guidance (at-least-once, deduplicate on `callbackId`, 5 minute skew); `ACTIONS_CALLBACK_ALLOW_INSECURE` documented as tests only (no production flag exists in config to refuse it); tests for the job sender not affecting default-tenant jobs and for `NewWebhookProvider` unchanged.
- **Retries:** 12 attempts per callback job (`callbacks.MaxAttempts`); with the 30 second base, doubling to the one hour cap, that is about 5 hours. A dead callback is logged (`tenant_id`, `callback_id`, attempts, redacted error) and counted in `callbacks_dead_total` (no labels).
- **Built differently from the plan, to confirm:**
  1. **No contract file `23-tenant-actions.json` in this phase.** Java replays every file in `docs/contract/` and the `goOnly` marker that skips a file belongs to 40a-5, which is not built. The same cases (every 400, `default` in four letter cases, 401, 404, 405, 413, the audit) are Go handler tests in `callback_handlers_test.go`; the contract file and its `ACTIONS_CALLBACK_ALLOWED_HOSTS=callbacks.contract.test` setting should be added with the `goOnly` runner change.
  2. **A 3xx answer is permanent** (the plan names only other 4xx): redirects are never followed, so retrying cannot help.
  3. **A callback whose host the allow-list no longer contains is permanent** ("no longer allowed"): the policy is checked again when sending.
  4. **The isolation checks for callback jobs are in `dispatch_integration_test.go`** (list, counts and console claim return nothing; the dispatcher claims it) rather than as a new row in `tenant_isolation_integration_test.go`, whose fixed counts a new row would change.
  5. `docs/app-integration.md` does not exist yet (40a-5); the signature check for app developers is in the `pkg/callbacks` README. The runbook has a "Callbacks are not arriving" entry.
- **Tests:** policy table, store contract on memory, fake-database PostgreSQL tests, signer vector (checked with `openssl`) and tampering, sender outcome table (every status class, no URL, default tenant refused, policy re-check, URL changed after queuing, private address refused when connecting, no URL/body/signature in errors), the dispatcher's job sender (routing before provider and lookup, channel limit, permanent error, hook, other channels keep the global limit, tenant email untouched, not claimed without recipients), a 503 then 200 run with identical bodies and fresh valid signatures (memory queue; PostgreSQL in the integration test), death after 12 attempts, server tests for every status, both auth headers, a session, `default` in four letter cases on every verb, tenant independence, the audit trail, store failure logging, the wiring (signed callback from the queue, dead callback logged without secrets and counted, no sender without a secret), config and metrics tests, `TestMigrateAppendsTenantCallbacksLast`. **Critical path:** `TestCriticalEventIsDeliveredInlineWhileEveryCallbackFails` (a critical event is texted inline and logged as direct, never queued, while a callback fails 12 times and dies); the outbox test that a critical message and a `callback` channel override queue nothing.
- **Gates:** `gofmt`, `go vet -tags integration ./...` and `go test ./...` clean; total coverage 83.3 percent (gate 80). Package coverage: callbacks 90.4, config 94.8, metrics 92.9, server 85.1, delivery 79.8 (the PostgreSQL queue is reached only by the integration tests), db 48.3. **Not run locally:** the PostgreSQL integration tests (including `TestPostgresStoreContract` for callbacks and the dispatcher run on PostgreSQL) and Java `mvn verify` (no database of our own: the only running Postgres belongs to another project and was left alone), `-race` (no cgo), golangci-lint (not installed) and govulncheck. CI runs them.

### Phase 40a-5: what was built
Docs, contract JSON and test-runner code only; no product code changed.
- **Contract files (all Go only, `"goOnly": true`):** `19-tenant-basics.json` (`/healthz` without a key; `X-API-Key`, Bearer, wrong key, wrong scheme; contacts `PUT`, `GET`, `DELETE`, `null` clears, all-empty deletes, identical repeat, Taskify's sample values refused, `default` in four letter cases on every verb, bad ids, two tenants apart, 405 and 404 routes), `20-tenant-rules.json` (Taskify's three default rules created, repeated and listed in order; the repeat's id equals the first, proven by deleting through one and getting 404 through the other; 409; every 400; a catch-all and a wildcard-only critical rule refused; another tenant's rule is 404; 405), `21-tenant-notify.json` (202, 200 duplicate, the key belongs to the tenant, every refusal, preferences `PUT`, `GET`, `DELETE` and their refusals, and the critical invariant over HTTP: a rule-made critical event naming only `digest` is `sent`, `priorityHint: critical` alone stays `standard`, `bypassDigest` never makes anything critical, a person who muted `*` still gets the critical event and a standard one is held), `22-tenant-feedback.json` (deferred from 40b-1: by notification id, by task id, unattributed, keyed repeat, every 400, 404 for another tenant, another person and an unknown id, `default`, 401, 405; `muted` feedback on a critical notification writes no mute and the next critical and standard notifications are unchanged), `23-tenant-actions.json` (deferred from 40b-2: the callback `PUT`, `GET`, `DELETE`, every 400, `default` in four letter cases on every verb, 401, 405, 404). The callback file keeps the planned name `23-tenant-actions.json`.
- **Runner:** Go's `TestContract` gains an optional top-level `env` per file (applied with `t.Setenv` on top of the shared environment before the file's fresh service starts; `23` sets `ACTIONS_CALLBACK_ALLOWED_HOSTS=callbacks.contract.test` and a 41-byte `ACTIONS_CALLBACK_SECRET`) and parses `goOnly` (ignored: Go replays every file). This is the shape milestone 41a is to give both runners. Java's `ContractTest` reads `goOnly` and calls `Assumptions.abort("Go only until a Java parity milestone")`; it ignores `env`.
- **Roadmap:** old 40 to 49 are now 41 to 50 in the living documents (`roadmap.md`, root `README.md`, `implementation-sync.md`, `architecture.md`, `java-service.md`, `milestones/README.md`, `agents.md`), with the old-to-new table in `roadmap.md` and the CHANGELOG entry; milestone 40 has its own roadmap section; milestone 47 notes what 40 delivers for app tenants and milestone 50 the tenancy it delivers; Java parity for `/v1` is a "Post-40 backlog" item, not scheduled (owner decision Q1). Milestone 39's forward references are untouched (Q2). The roadmap status table is brought up to date (milestone 40 in progress, 41 to 50 planned).
- **Guide:** `docs/app-integration.md`, linked from the root README, `docs/README.md`, `architecture.md` section 10.7 and `deployment.md`.
- **Built differently from the plan:**
  1. Five contract files, not three: 22 and 23 were deferred from 40b-1 and 40b-2 until the `goOnly` marker existed, and both phases are in this base. Their numbers follow the 40b plans.
  2. The renumbering search found stale numbers only in the documents listed above. Two further stale things were fixed on the way: `architecture.md`'s route table (a stray blank line, a duplicate stale rules row, no preferences row) and its "17-file contract".
  3. `/v1/notify`'s 202 body already carries `attentionClass` and `decisionStatus` (40a-4c), so file 21 pins the critical rule over HTTP instead of leaving it to file 26.
  4. **Findings while writing the contract (behaviour as built, now pinned):** a key belongs to the **tenant**, not the person (the id is `tenant.EventID(tenantId, idempotencyKey)`), so the same key for another person is a `200` duplicate; and two standard events with the same title and body from one source are merged by dedup (`decisionStatus: merged`), so contract steps carry the key in the title.
  5. `goOnly` skips whole files only; a file cannot mix Java and Go steps.
- **Tests:** none new beyond the contract files. The same file's steps are the Go regression for the endpoints.
- **Gates:** see the review checklist. Replaying 19 to 23 against a throwaway PostgreSQL 16 (one fresh database per file, through a temporary, uncommitted override of the runner's `DATABASE_URL`) passed, so memory and PostgreSQL agree. The guide's curl examples ran against the built Go binary with the in-memory stores (not through `docker compose up`).
- **Review checklist:** the files and numbers above; `ContractTest` shows 23 tests, 5 skipped with the reason; no stale milestone number in a living document (the roadmap's old-to-new table and the CHANGELOG keep old numbers on purpose); the guide's claims against the code; `goOnly` and `env` in `docs/contract/README.md`.

---

### Phase 40b-3: what was built
- **`pkg/actions` (new, README):** the fixed action table (`complete`, `snooze_2h`, `approve`, `reject`, `unblock`, `view`), `Codec` (`Mint`, `Verify`, `CSRF`, plus `Hash` and `CallbackID`), `Service` (`Inspect`, `Act`, `Validate`), `Store` with `MemoryStore` and `PostgresStore` and one `storeContract`, and `Pages` (`html/template`). Token, checks, expiry (stored time plus 7 days, same token every time), csrf and callback id are as planned; the callback body has the planned fixed key order and is built by `CallbackBody`.
- **Routes:** `GET`/`POST /v1/actions/{token}` in `action_handlers.go`, registered with logging and timeout only (no API key, no service-only check, no CORS). Statuses are exactly the plan's table; the order of checks is method, format and signature, expiry, csrf, notification, readiness, redeem. A `POST` validates the token before it reads the form, so a forged token with a bad form is 404.
- **Single use:** `action_tokens_used (token_hash PRIMARY KEY, tenant_id NOT NULL, used_at)`, appended last in `pkg/db/migrate.go`, owned by `pkg/actions`. `PostgresStore.Redeem` is one transaction: conditional insert, then `delivery.PostgresStore.EnqueueTx`, then `feedback.PostgresStore.AddTenantTx`, then commit. The memory store does the same under one lock and removes its mark when the enqueue or the signal fails; both stores treat a repeated job or signal id as success, so the retry converges on one job and one signal.
- **Settings:** `ACTIONS_PUBLIC_BASE_URL` (https; http only for `localhost` or `127.0.0.1`; no query, fragment or user info; a path prefix is allowed; stored without a trailing slash; nothing uses it until 40b-4) and `ACTIONS_SIGNING_SECRET` (at least 32 bytes, required with the base URL, different from `ACTIONS_CALLBACK_SECRET`; errors never repeat a value). With no signing secret the route answers 404 to every link. With the base URL unset a start-up line says messages carry no links; a warning is logged when `EVENT_RETENTION` is under 7 days while links are on.
- **Redaction:** `routeLabel` maps every `/v1/actions/...` to `/v1/actions/{token}`; the access log's `path` (through the existing `logPath`, which already templates every `/v1/` path), the metric label and the span name all come from it. Handlers log nothing but a store failure's own error text. No new span attribute and no new metric.
- **Owner-approved fixes:** (a) `evt.CreatedAt` is stored `.UTC().Truncate(time.Microsecond)` in the memory store and written that way (or left to `NOW()` when zero) by the PostgreSQL store; `recipientContract` has a round-trip subtest, including a time that PostgreSQL would round up to the next second, on both stores. (b) The confirmation form is `<form method="POST">` with no `action` attribute. Found while building: the PostgreSQL `GetForRecipient` did not return the title, so the confirmation page would have had none; it now reads `title` and `body` and sets the tenant and recipient (memory already did).
- **Built differently from the plan, to confirm:**
  1. **No new `loggedPath`.** The existing `logPath` already returns the route template for every `/v1/` path, so only `routeLabel` needed the new case.
  2. **No contract file yet** (23 and its environment variables): 40a-5's Go-only mechanism is not merged. Every status is covered by Go handler tests in `action_handlers_test.go`; the contract file follows with that mechanism.
  3. **`docs/app-integration.md` and `ACTIONS_*` in `docs/contract/README.md`** do not exist yet (40a-5); settings are in `deployment.md`, the failure entry in the runbook.
  4. `Used` takes the tenant as well as the hash (a lookup by hash alone would answer for another tenant's token).
  5. The contract for the stores runs on `dbtest.OpenIsolated` because it counts every job and signal it wrote and other packages clear those tables.
  6. Existing positional migration tests in `pkg/db/migrate_test.go` moved by one statement (the table is the new last one); `TestPostgresRepositorySaveUsesExpectedColumns` now expects 25 arguments (`created_at`).
- **Tests:** token (round trip, same token every time, each forgery: altered claims, swapped signature, another secret, truncation, bad characters, wrong version, over-long; signed but unacceptable claims; expiry at the second; csrf binding; callback id and hash), service (every action's job, body and signal, the replay, check order, 503 leaves the token usable, store failures carry no secret, the view link is https only), store contract on memory (and PostgreSQL under the integration tag: redeem once, replay, 20 concurrent redeems, rollback on a failed enqueue, cancelled context), pages (escaping, form without `action`), config table, migration order, server (every status, headers at every status, no key needed while every other `/v1/` route still needs one, store failure is 500 with a clean log, the capture test over logs, `/metrics` and spans, route label and log path), PostgreSQL end to end (isolated database: `GET` writes nothing, 20 concurrent `POST`s give one mark, one job and one signal, one signed callback received, the token never stored). **Critical path:** `TestCallbackEnqueueNeverRunsForCriticalEvents` and `TestActionOnACriticalNotificationQueuesOneCallbackAndChangesNothingElse`; every earlier critical test is unchanged.
- **Security review (read-only, after the build):** verdict: the design holds. It asked for three tests, added in a follow-up commit: `TestActionTokenForAnotherTenantsEventIsInvalidAndWritesNothing` (a validly signed token for another tenant or another recipient answers invalid on `Inspect` and `Act`, writes no used mark, job or signal, and the right token still works afterwards), `TestPostgresRedeemRollsBackWhenEnqueueFails` (integration: a failing enqueue inside the redeem transaction leaves no `action_tokens_used` row and no feedback row, and the token redeems afterwards), and the oversized form case, which `TestActionsEveryStatus` already covers (413 with a valid csrf, then asserts no job or signal was written).
- **Known limit:** callbacks share the tenant dispatch queue with tenant email (5 per pass), so a slow callback endpoint can delay other tenants' standard email. Critical events are never queued, so they are unaffected. The lease, batch and fairness work is finding F16 in milestone 48b.
- **Gates:** `gofmt -l .` clean, `go vet -tags integration ./...` clean, `go test ./...` green with total coverage 83.8 percent (gate 80; `pkg/actions` 82.7 by unit tests alone, 93.8 with the PostgreSQL tests; `pkg/server` 85.6, `pkg/config` 95.3). The whole suite also passed with `-tags integration` against a throwaway PostgreSQL 16 container (own port, removed afterwards; run with `-p 1` because the shared-database packages deadlock when run in parallel on one machine, a flake that predates this phase and that CI avoids with its own timing). Not run: `-race` (no cgo on this machine), golangci-lint (not installed), govulncheck, Java `mvn verify`, and the `critical-invariant-guard` review, which is still to run.

### Phase 40b-4: what was built
- **`pkg/actions`:** `validate.go` (`ValidatePayload`, `PayloadError`) and `links.go` (`Linker` with `Links` and `Decorate`, `Decorator`). Rules as planned: known keys only, `taskId` for `complete`, `snooze_2h` and `unblock`, `jobId` for `approve` and `reject` (a string of 1 to 128 characters), `view` an https URL of at most 2048 characters, labels of 1 to 40 printable characters on one line, other values only need to be strings. Keys are checked in sorted order so a payload always gets the same answer; a key with odd characters is named `(key)` so an error never echoes arbitrary text.
- **Owner decisions applied:** an unknown key in `actionUrls` or `actionLabels` is a 400; Novu gets the text body only (the link lines are in the text, nothing structured is added); `\r`, `\n`, any control, space or line-separator character is refused in `actionUrls.view`, and any non-printable character in a label, so a plain-text link line cannot be split or injected; held `digest` items have no message, so no links; one deterministic token per action per notification (`Codec.Mint`), the same in every message.
- **Where links are added:** `appnotify.normalise` calls `ValidatePayload` (the 400). A queued tenant email gets its block at send time: `delivery.MessageDecorator` (new, `Dispatcher.WithDecorator`) is called from `tenantRequest`, and `actions.Decorator` reads the stored notification and appends it, so `delivery_jobs.message` never holds a link or token. A critical tenant event's inline email gets it from `pipeline.Tenants.Links`, called inline by `deliverTenantCritical`. `initActions` builds the `Linker` only when `ACTIONS_PUBLIC_BASE_URL` is set (it already needs the signing secret) and wires both; unset, both are nil and mail is unchanged.
- **Critical path:** `criticalBody` calls the link maker with a `recover`: a panic or an empty answer sends the app's own text, nothing about links is logged, and nothing about links is on the way to layer 2, preferences, budget or the queue. A critical event with links unset is delivered as before. Proven by `TestTenantCriticalEmailGoesOutWhenLinksFail` (pipeline) and `TestCriticalTenantEmailGoesOutWhenLinksFailOrAreUnset` (server: maker panics, maker returns nothing, unconfigured), plus `TestCriticalTenantEventIsEmailedInlineWithLinks` (rule-made critical, `actionUrls`, `channels: ["digest"]`: sent inline with links, nothing queued, the inline token equals the one minted from the stored event). The existing invariant suites are unchanged and green.
- **Built differently from the plan, to confirm:**
  1. **`handleTenant` now stamps `evt.CreatedAt`** (`Tenants.Now`, default `time.Now`, truncated to microseconds) before anything else. The plan did not say how a critical event's inline email, sent before the event is saved, can carry the token of the stored row: the store only sets the time at `Save`, and PostgreSQL leaves it to `NOW()` when it is zero. Stamping first makes the inline token and the stored row agree (tested on memory and PostgreSQL). Every tenant event is stamped, links or not.
  2. **No `MessageDecorator` in `pipeline`.** The pipeline's hook is `TenantLinks.Decorate(evt, body) string`, pure and without a context or an error, because the critical path has no I/O to wait on. The queued path's `delivery.MessageDecorator` takes a context and may fail, because it reads the stored notification.
  3. **A queued email whose notification cannot be read is retried, not sent without links**; one whose notification is gone (purged) is sent plain. A link line over 998 characters (only a very long `view` can do it) is left out of the email.
  4. **Error text:** `actionUrls.acknowledge: is not a known action` has the colon every other `/v1/notify` error has (`field: message`); the plan's examples had none. The ids are checked only for keys present in `actionUrls`.
  5. **Contract file is `24-tenant-action-links.json`, not extra steps in 21.** File 21 is untouched. The plan's later files shift up by one (analytics 25, learning 26, feed 27). Java skips it (`goOnly`).
  6. **Stricter `view`:** it also rejects user info (`https://u:p@host`), stricter than the click page's own check.
- **Tests:** `validate_test.go` (about 45 cases), `links_test.go` (order, labels, same token every time and equal to one made from the microsecond-truncated stored time, every omission, the 998-character rule, `Decorator`), `delivery/decorator_test.go` (send-time only, retry on error, none without a decorator), `pipeline/tenant_links_test.go` (inline links and stored time, panic, empty, unconfigured, in-app only makes none, queued message holds none, the stamp), `appnotify/validate_test.go` (new refusals), `server/action_links_test.go` (the slice acceptance on memory; absent links; held notification; critical; retry), and in `action_integration_test.go` the same acceptance on PostgreSQL with `SELECT ... message LIKE '%/v1/actions/%'` returning none.
- **Slice 40b acceptance (end to end, memory and PostgreSQL):** `POST /v1/notify` for a user with an email contact; the fake SMTP server receives one email with `Finish it`, `Snooze 2h` and `View` lines; `GET` of the first link is 200 and changes nothing; `POST` with its csrf is 200; the dispatcher delivers one signed `complete` callback to a fake Taskify with `taskId`; a second `POST` is 200 and sends nothing; `snooze_2h` then sends `snooze` with `duration: "2h"`; feedback holds one `acted` and one `snoozed` for the notification; the token appears in no log line.
- **Slice 40b review checklist (for the owner):**
  - [ ] 40b-1: `POST /v1/feedback` statuses, attribution, idempotency key, tenant isolation of every read.
  - [ ] 40b-2: callback URL allow-list (`ACTIONS_CALLBACK_ALLOWED_HOSTS`), signature and timestamp format, 12 attempts, `callbackId` stable across retries.
  - [ ] 40b-3: single use under 20 concurrent clicks, GET changes nothing, csrf, token never stored, route template in logs, spans and metrics.
  - [ ] 40b-4: unknown key is 400; no link in `delivery_jobs.message`; `Actions` block reads right in a real mail client; a critical event is still emailed at once with or without `ACTIONS_*` settings.
  - [ ] Settings for a real deployment: `ACTIONS_PUBLIC_BASE_URL`, `ACTIONS_SIGNING_SECRET`, `ACTIONS_CALLBACK_SECRET`, the callback URL per tenant, the proxy lets `/v1/actions/` through without an API key.
  - [ ] Taskify renamed `acknowledge` (now a 400) before 40b is turned on.
- **Gates:** `gofmt -l .` clean, `go vet -tags integration ./...` clean, `go test ./...` green with total coverage 84.0 percent (gate 80; `pkg/actions` 88.9, `pkg/appnotify` 100, `pkg/pipeline` 97.0, `pkg/delivery` 80.0, `pkg/server` 85.7). The whole suite also passed with `-tags integration -p 1` against a throwaway PostgreSQL 16 container (own port, removed afterwards). Not run: `-race` (no cgo on this machine), golangci-lint, govulncheck, Java `mvn verify` (no Java change; the new contract file is `goOnly`).

### Phase 40c-1: what was built
- **`GET /v1/analytics/feedback?tenantId=&since=`** (API key only, Go only, `pkg/server/tenant_analytics_handlers.go`): decode the two query parameters, call `insights.TenantFeedback.Report`, encode. Statuses as planned: 200, 400 (missing, invalid or `default` tenant in any letter case; `since` not RFC 3339, in the future or more than 366 days back; the message names the field and never repeats the value), 401 (no key, wrong key, a session), 405 with `Allow: GET`, 500 (logged without the tenant id). The route label, log path and span name are `/v1/analytics` (new `knownRoutes` entry); the tenant id is in the query and in no log field, metric label or span attribute.
- **`pkg/insights`:** `tenant_feedback.go` (`TenantFeedback` service with the clock, the 30-day default, the 366-day and future checks, the 1000-row cap and `truncated`; `TenantFeedbackStore` interface next to its consumer), `tenant_feedback_memory.go` (a loop over the tenant's events and attributed feedback) and `tenant_feedback_postgres.go` (one statement, `feedbackGroupsSQL`). Definitions are exactly the plan's and are written in [app-integration.md](../app-integration.md#feedback-analytics). The memory store reads events through the new `InMemoryRepository.ListTenantSince` (tenant-scoped, never the console) and feedback through `feedback.TenantStore.ListTenant`.
- **PostgreSQL statement:** `events e LEFT JOIN LATERAL (labels) LEFT JOIN feedback f ... GROUP BY e.event_type, lb.label` with `COUNT(DISTINCT ...) FILTER (...)`. `tenant_id = $1 AND tenant_id <> 'default' AND created_at >= $2`; the feedback join is on `tenant_id` and `event_id` and only the four counted actions. `LIMIT` is bound as `int64` and the counts are scanned as `int64`. No schema change; `events_tenant_idx` and `feedback_event_idx` serve it.
- **Owner decision applied (JSON type guard):** the labels are expanded only when `jsonb_typeof(e.payload->'labels') = 'array'` (otherwise an empty array) and only elements with `jsonb_typeof(elem) = 'string'` are kept, so a scalar, an object, `null`, a number or an array without strings gives `label: null` and no runtime error. Tested with a scalar and an object `labels` on memory (in the fixture) and on PostgreSQL (the fixture and `TestPostgresMalformedLabels`, which also stores `null`, a number, `true` and a list of numbers).
- **Built differently from the plan, to confirm:**
  1. **`jsonb_array_elements`, not `jsonb_array_elements_text`.** The text variant turns a number into the string `"42"`, so the owner's `jsonb_typeof(elem) = 'string'` filter can only be applied to the jsonb elements; the string is then read with `#>> '{}'`. Same behaviour as decided.
  2. **`DISTINCT` inside the labels join.** A label repeated in one notification (`["a","a"]`) counts once, in memory and in SQL. The plan said "each string value"; this is the reading that keeps `COUNT(DISTINCT e.id)` and the memory loop equal.
  3. **`ORDER BY ... COLLATE "C"`.** The plan sorted "by event type, then label". PostgreSQL's default collation is locale-dependent, so the statement sorts bytewise (`Zeta` before `alpha`), as the memory store does. The fixture pins it.
  4. **Contract file is `25-tenant-analytics.json`,** not `24` (taken by 40b-4). The later plans shift again: learning is 26 and the feed 27. Java skips it (`goOnly`; its runner lists every `.json`).
  5. **The PostgreSQL contract uses `dbtest.OpenIsolated`,** as the task asked, because other packages clear the shared `events` table while they run.
  6. **The query plan for a 100,000-event table is not recorded;** it needs a load fixture that was not in scope for this phase (see "Not verified").
- **Critical path:** read only. `TestCriticalCountedDecisionsUnchanged` and the contract step show a critical notification and its `acted` and `muted` signals are counted, and its class (`critical`) and status (`sent`) are the same before and after the call; the store contract also checks every fixture decision is unchanged after a read. Contract file 25 sends the same critical notification again after the report and still gets `critical` and `sent`. No pipeline, classifier, dedup, budget or suppression code was touched.
- **Tenant isolation:** the fixture holds another tenant's event and feedback and a console event and feedback with the same type and label, none of which are counted; `default` returns no groups from the store even if a caller bypassed the handler check; tenant notifications never appear in `/api/analytics` (`TestTenantAnalyticsStayOutOfTheConsole`).
- **Tests:** `pkg/insights` (`tenant_feedback_contract_test.go`: the hand-counted fixture with 12 tenant events, 15 tenant signals, `since` inclusive and exclusive, another tenant, an empty tenant, `default`, the limit, decisions unchanged; `tenant_feedback_test.go`: memory contract, service bounds, truncation at exactly 1000 and 1001, error wrapping, critical path; `tenant_feedback_postgres_integration_test.go`: the same contract on PostgreSQL and malformed labels), `pkg/event` (`ListTenantSince`), `pkg/server` (`tenant_analytics_handlers_test.go`: the report through HTTP, every 400, 401, 405 and the 500, console isolation, route label), and contract file 25.
- **Review checklist (for the owner):**
  - [ ] The definitions in [app-integration.md](../app-integration.md#feedback-analytics) are what Taskify expects (delivered is `sent` or `queued`; signals once per notification; users are distinct recipients; the period follows the notification's time; held digest items are not delivered).
  - [ ] Other tenants and the console are never counted (fixture, memory and PostgreSQL).
  - [ ] The statement is one query; run `EXPLAIN` on a large tenant before enabling it for a big app.
- **Gates:** `gofmt -l .` clean, `go vet -tags integration ./...` clean, `golangci-lint run` (v2.15.0) 0 issues, `go test ./...` green with total coverage 84.0 percent (gate 80; `pkg/insights` 87.7, `pkg/server` 85.7, `pkg/event` 61.8 and `pkg/feedback` 79.0 are unit-only figures, their PostgreSQL code runs in the integration suite). The whole suite also passed with `-tags integration` against a throwaway PostgreSQL 16 container (own port, removed afterwards), including the 40c-1 contract and malformed-labels tests. Not run: `-race` (no cgo on this machine), govulncheck, Java `mvn verify` (no Java change; the new contract file is `goOnly`), the query plan on a 100,000-event table.

### Phase 40c-2: what was built
- **Endpoints (all `/v1`, API key only, strict JSON, Go only):** `POST /v1/learning/suggestions` (201, also for an identical repeat; 400, 401, 403 guardrail, 409, 413), `GET /v1/learning/suggestions?tenantId=&status=` (newest first, at most 500; statuses `PENDING_APPROVAL`, `APPROVED`, `REJECTED`, `RETIRED`), `POST /v1/learning/suggestions/{id}/decision` (`approve`, `reject`, `retire`; 200, 400, 401, 403 at approve, 404 for an unknown id **or another tenant's**, 409). No console path decides on these rows, as planned: the app's admin approves through `/v1`, and the console's `/api/learning/...` handlers never see them (a console approve of an app id is 404).
- **`pkg/learning`:** `app_suggestions.go` (`AppSuggestions`: `Submit`, `List`, `Decide`, the guardrail, the wire statuses), `TenantAdjustmentRepository` in `tuning_model.go`, tenant methods and `ListActiveApp` on `MemoryAdjustments` and `PostgresAdjustments`, `TenantAdjustmentID` (`ta-` plus 24 hex of SHA-256(tenant, NUL, source, NUL, type), source and type lower-cased) and `TenantScopeKey` (`t`, RS, tenant, RS, console key; RS is the record separator 0x1e). `Tuner.WithApp` adds every tenant's active app adjustments to the snapshot refresh, each checked against the workspace rules and its tenant's rules; a tenant whose rules cannot be read gets none that round. Who decided is in `resolved_by` (no new column); `evidence` stays `{}` for app rows.
- **`pkg/attention`:** `Adjustment` gains `TenantID` and `Version`; `Tuning` keys a tenant's adjustment by tenant (case-sensitive) and looks it up only for a non-default-tenant event, so a tenant event never meets a workspace adjustment and the reverse, and one tenant never meets another's. Each tenant's tuned label carries the highest version among its adjustments. `pipeline.Tenants.Tuning` hands the same snapshot to the tenant heuristic.
- **`pkg/feedback`:** `SignalScope`, `SignalCounts`, `TenantSignalCounter` (memory) and `PostgresStore.CountTenantSignals` (one grouped query: the tenant's feedback joined to its own non-critical events, grouped by lower-cased source and type), held to one fixture (`signalCounterContract`). `pkg/learning` reads it through its own `EvidenceCounter` interface.
- **`pkg/db`:** three appended statements (`origin`, `claimed_evidence`, the partial index), with owning-package comment; `tenant_id` already existed. Existing migration-order guard tests were shifted by three and a new one guards these.
- **Precondition re-checked:** a tenant standard event with no rule class, or one whose rule only sets channels, reaches the heuristic (`routeTenant` calls `classifyTenant` when `adaptive`), and it does so whatever `ATTENTION_CLASSIFY` says, because the tenant classifier is always the built-in heuristic. The contract file proves the shift with `ATTENTION_CLASSIFY=false`. (The owner-decisions note says "when `ATTENTION_CLASSIFY` is on"; the code does not need it.) An event with `bypassDigest` skips the heuristic and so is not shifted.
- **Owner decisions applied:** event-pattern scope only (rule scope deferred); `retire` added; status names as listed; an omitted `source` is `appnotify.DefaultSource`, passed to the service as `AppSuggestionConfig.DefaultSource` (not hard-coded in `pkg/learning`); the score ceiling is the workspace's (`attention.Tuning` clamps to `MaxTuningDelta` and the heuristic never answers `critical`), proven with `+20`, `-20` and a huge offset in `attention`, `pipeline`, `learning` and `server` tests.
- **Critical path (proofs):** `TestTenantCriticalIsUntouchedByAnApprovedAdjustment` (pipeline; deltas -20, +20, huge and huge negative: still critical, sent inline, classifier never called, no `learned adjustment` or model version on the event), `TestAPositiveTenantAdjustmentNeverPromotesAStandardEventToCritical`, `TestV1LearningCriticalEventsStayCriticalWhateverIsApproved` (HTTP, mail received once), `TestATenantAdjustmentIsClampedAndNeverMakesAnEventCritical` (attention), contract steps in file 26. Locked and critical scopes are refused with 403 (`TestProtectedScopesAreRefusedAtSubmitAndApprove`, `TestV1LearningProtectedScopesAreRefusedWith403`, contract). Tenant suggestions do not appear in the console lists, `MaxVersion` or runs, and the reverse (`TestV1LearningStaysApartFromTheConsole`, `TestTenantsHaveTheirOwnVersionsAndNeverShareAdjustments`, the extended `TestConsoleStoresNeverSeeTenantRows`).
- **Built differently from the plan, to confirm:**
  1. **Contract file is `26-tenant-learning.json`, not 25.** 25 is reserved for 40c-1 (analytics, open PR #45); the plan's own renumbering already moved learning to 26. Java skips it (`goOnly`).
  2. **Guardrail is 403, not 400.** The plan's table says 403 ("the console's message") and so it is built; a request that names a protected event type gets `{"error":"critical and locked rules can never be adjusted by learning"}` with 403. If 400 is wanted for the submit, it is a one-line change in `tenantLearningFailed`.
  3. **A tenant's snapshot version** is the highest `Version` among that tenant's *active* adjustments (the store's own counter, `MaxVersionTenant`, is over all statuses and is used when approving or retiring). The label can therefore step back after the latest adjustment is retired; it still never equals another tenant's or the console's by construction of the keys, and it is only a label.
  4. **Counted evidence on a submit or decision response** degrades to zeroes (and is logged without detail) if the count fails, because the change already happened; a list fails with 500 instead.
  5. **`decidedBy` and the audit:** **superseded by the hardening below:** the audit actor is `app:<api key label>`; `decidedBy` (1 to 128 characters, no control characters) is in the audit detail with the status, never the rationale.
  6. **Memory mode** counts evidence with `TenantSignalCounter` over the event store (one lookup per signal), which the plan did not name; PostgreSQL uses the single grouped query.
- **Hardening after the invariant review (separate commit, no invariant breach was found):**
  1. Audit actor is `app:<api key label>`, `decidedBy` moves to the detail (`TestV1LearningDecisionAuditActorIsNotTheClaimedNameAlone`); `resolved_by` keeps it.
  2. Refused decisions (403, 404, 409) are audited as `tenant_learning.<decision>.refused` with `outcome=guardrail|not_found|wrong_state` only (`TestV1LearningFailedDecisionsAreAudited`).
  3. Per-tenant caps: 100 pending or approved (`MaxOpenSuggestionsPerTenant`) and 500 in all (`MaxSuggestionsPerTenant`, equal to the list bound, so `ListTenant` can no longer silently truncate); 409 naming the limit; an identical repeat stays idempotent (`TestSuggestionsPerTenantAreCapped` in `learning` and `server`, plus a total-cap test).
  4. `Tuner.refresh`: a failed `ListActiveApp` logs a warning and the workspace set still replaces the snapshot (`TestAppAdjustmentReadFailureDoesNotDropWorkspaceAdjustments`).
  5. Compare-and-set: `SaveTenantIf` (memory and PostgreSQL, contract subtest; PostgreSQL race test `TestPostgresConcurrentDecisionsOnOneSuggestionHaveOneWinner`); the loser gets 409 and the version moves once.
  6. `TestV1Learning500PathLeaksNoTenantOrId`.
  7. A refresh that drops an approved adjustment because its scope became protected logs one count-only warning (`TestARefreshLogsHowManyApprovedAdjustmentsItDropped`).
- **Known limits (40c-2):** a rule added after approval takes effect at the next refresh, and an APPROVED adjustment can be dropped by the guardrail, so APPROVED does not promise it is applied (the warning above is the only signal); the tenant critical-rule check probes with an empty source (`tenantCriticalCovers` matches by event type only), which can only fail open for events that never reach the heuristic anyway; a repeated decision is 409 rather than a replay of the first response; the caps are read just before the write, so replicas racing can overshoot by a few.
- **Tests:** `learning/app_suggestions_test.go` (validation, every submit transition, decisions, tenant isolation of keys and versions, +20, guardrail at submit, approve and refresh, tenant rules unreadable, counted evidence, id and key non-collision), `learning/tenant_adjustment_contract_test.go` (memory always; PostgreSQL on `dbtest.OpenIsolated`), `attention/tuning_test.go` (tenant keys, clamp, stale), `feedback/tenant_signals_contract_test.go` (memory and PostgreSQL fixture), `pipeline/tenant_tuning_test.go`, `server/tenant_learning_handlers_test.go` (auth, methods, end to end with `/v1/notify`, refusals, 403, 404, console isolation, audit, counted evidence, route label and logs), `db/migrate_test.go`, the extended `db/tenant_isolation_integration_test.go`, contract `26-tenant-learning.json`.
- **Review checklist (for the owner):**
  - [ ] A suggestion changes nothing until approved; after approval only that tenant's matching non-critical events shift; after retire they are back.
  - [ ] `critical` events and protected types: untouched and refused (403) at submit and approve; run `critical-invariant-guard`.
  - [ ] Ids and keys cannot meet the console's (`ta-` and RS); every console read still filters tenant `default`; `ListActiveApp` is the one new cross-tenant read (listed in `implementation-sync.md`).
  - [ ] Counted evidence next to claimed evidence reads right for Taskify's admin screen.
  - [ ] Decide 403 versus 400 for a protected type (see difference 2).
- **Gates:** `gofmt -l .` clean, `go vet -tags integration ./...` clean, `golangci-lint run` (v2.15.0) 0 issues, `go test ./...` green with total coverage 83.9 percent (gate 80; unit-only: `pkg/attention` 89.3, `pkg/pipeline` 97.0, `pkg/server` 85.8, `pkg/learning` 77.9 and `pkg/feedback` 79.2 because their PostgreSQL code is covered only by the integration run, where they are 90.6 and 91.1). The suites of the changed packages and `-p 1 -tags integration ./...` also passed against a throwaway PostgreSQL 16 container (own port, removed afterwards). Not run: `-race` (no cgo on this machine; CI runs it), `govulncheck`, Java `mvn verify` (Java is unchanged and skips file 26) and the `critical-invariant-guard` subagent (not available to the builder; the invariant tests above are the proof to review).

### Phase 40d-1: what was built
- **`GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed?limit=&cursor=`** (API key only, Go only). `tenantsHandler` routes the new last segment `in-app-feed` to `inAppFeedHandler` (`pkg/server/feed_handlers.go`), which decodes the two query values, calls `feed.Service.List` once and encodes. `GET` only (405 otherwise); 400 for a bad or `default` tenant (any letter case), a bad user, a `limit` outside 1 to 100 or a bad cursor (`cursor is not valid; use the nextCursor from a previous page`, the `/events` text, never echoing the value); 401 without the key or with a session; a store failure is 500 and logs the error only. The route label and the access log use the `/v1/tenants` collection, so ids and cursors are never in a label, log or span.
- **`pkg/feed` (new):** `Service` with a `Reader` interface (`ListFeed`) and an optional `Linker` (`actions.Linker`), `Query`, `Item`, `Page`. It asks the store for `limit + 1` rows so `nextCursor` is only sent when another page exists. An item is `{id, eventType, title, body, payload, attentionClass, decisionStatus, createdAt, actions:[{key, label, url}]}`; `actions` is `[]` (never null) when links are not configured or the item has none. Links are the ones the email carries (`Linker.Links`: deterministic, same token); they are never logged.
- **`pkg/event`:** `ListFeed(ctx, tenantID, userID, after, limit)` on `InMemoryRepository` and `PostgresRepository`, held to one contract (`feedContract`, run on memory in the unit suite and on PostgreSQL under `-tags integration` with `dbtest.OpenIsolated`). The PostgreSQL query filters `tenant_id`, `recipient_id`, `tenant_id <> 'default'`, `in_app`, `merged_into IS NULL` and `decision_status IS DISTINCT FROM 'merged'`, pages with `(created_at, id) < ($3, $4)`, orders `created_at DESC, id DESC` and binds `LIMIT` as `int64`. `scanEvents` gained a variant (`scanEventsWith`) that scans `title` and `body` in the same query, so there is no query per row.
- **What is shown:** the person's in-app events, newest first, with `decisionStatus` (owner decision 2026-12-05). Muted, held (`digest`), delayed and queued items stay; merged duplicates are left out. A muted event type becomes `background` with status `digest` in the pipeline, so it appears as such. Critical items appear with the class and status they were decided with. No read state is stored; the app keeps its own and sends `opened` feedback.
- **Database:** none. `events_in_app_feed_idx` (40a-1) is used: the integration test `TestPostgresFeedUsesIndex` runs `EXPLAIN` on the feed query with `enable_seqscan = off` (a three-row table would otherwise be scanned sequentially) and requires `Index Scan using events_in_app_feed_idx`; the recorded plan is `Limit -> Index Scan using events_in_app_feed_idx on events`, `Index Cond: tenant_id, recipient_id, ROW(created_at, id) < ROW(...)`, `Filter: merged_into IS NULL AND decision_status IS DISTINCT FROM 'merged'`.
- **Critical path:** read only, no pipeline code changed. `TestInAppFeedLeavesCriticalNotificationsAlone` (server): with `task.*` muted and quiet hours covering the whole day, a standard event is held and a critical one is `critical` / `sent`, delivered inline by mail; the feed lists the critical item first as `critical` / `sent`; three feed reads leave the stored class and decision state of the critical event identical; the next critical event is still `sent` inline (a second mail) and the model is never called. `feedContract` also checks that a critical row keeps its class and status through the store. Contract file 27 shows a rule-made critical item first, `critical` / `sent`.
- **Built differently from the plan, to confirm:**
  1. **Contract file is `27-tenant-feed.json`, not 26.** 25 and 26 are reserved by the open PRs for 40c-1 and 40c-2; 24 is 40b-4's. Java skips it (`goOnly`). Files 01 to 18 are untouched. When those PRs merge, nothing renumbers.
  2. **The contract runner's absolute-URL rule** is a small helper (`requestTarget` in `contract_test.go`): a step path that is an absolute URL (saved from an earlier answer, such as a feed item's action URL) is sent as its path and query. The file opens the `snooze_2h` link from the feed with no key (200) and posts without a csrf value (403); the full `POST` stays in 40b-4's Go end-to-end test.
  3. **The service validates the raw `limit` and `cursor` strings** (`feed.Query`), so the handler holds no parsing; the plan had the service check them, this just names where the integer parse lives.
  4. **The PostgreSQL query plan is for the query shape with the cursor.** Without a cursor the same index serves it (same two leading columns and order).
- **Tests:** `pkg/feed/feed_test.go` (validation including `default` in three cases and no echoed values, mapping, paging, exact page without a next cursor, empty list, actions present and absent, store errors; 100 percent), `pkg/event/feed_contract_test.go` (order, class and status kept, merged and non-in-app and other-person, other-tenant and workspace rows never shown, cursor and limit, 50 rows with one timestamp in pages of 7 with new items arriving between pages, cancelled context), `pkg/event/feed_postgres_integration_test.go` (the contract on PostgreSQL and the plan check), `pkg/server/feed_handlers_test.go` (auth, session, methods, `default` in three letter cases, 400s, empty feed, route label, an end-to-end run through `POST /v1/notify` with action links equal to the stored event's `Links`, the link opening without a key, no token or title in logs, paging, other person and tenant), and `docs/contract/27-tenant-feed.json`.
- **Gates:** `gofmt -l .` clean, `go vet -tags integration ./...` clean, `golangci-lint run` (v2.15.0) 0 issues, `go test -count=1 ./...` green with total coverage 83.9 percent (`pkg/feed` 100, `pkg/server` 85.7). The whole suite also passed with `-tags integration` against a throwaway PostgreSQL 16 container (own port, removed afterwards). Not run: `-race` (no cgo on this machine), govulncheck, Java `mvn verify` (no Java change; the new file is `goOnly`).

### Phase 40d-2: what was built
- **Provider:** `delivery.SlackBotProvider` (`slack_bot_provider.go`) behind the existing `Provider` interface; the pipeline and domain never import it (`pipeline.TenantSlack` is a one-method interface). `chat.postMessage` to the user id opens the DM. Body: `channel`, `text`, a `section` block (title in bold, then the body, `&`, `<` and `>` escaped, cut to 2900 characters) and, when there are links, one `actions` block of url buttons (at most 25; a url over 3000 characters is dropped), `unfurl_links` and `unfurl_media` false. **Every button carries `action_id` `ap_action_<key>`** (owner decision 5; asserted in the provider, dispatcher, pipeline and server tests). The provider refuses any channel value that is not shaped like a user id (`U` or `W` and capitals or digits), so the bot can never post into a channel.
- **Client and secrets:** `NewGuardedClient(false, 10s)` (no redirects, no proxy, bounded); the token is only in the `Authorization` header. Errors never carry the URL, the token, the user id, a link or the response body: only a fixed phrase and, for `ok:false`, the error code when it is made of `a-z`, `0-9` and `_` (anything else becomes `unknown_error`). `SLACK_BOT_TOKEN` must start `xoxb-` (start fails otherwise, naming the setting only); unset means the channel is off and the service logs `SLACK_BOT_TOKEN is unset: Slack direct messages to app users are disabled` once. `SLACK_API_URL` (default `https://slack.com/api`) accepts https on `slack.com` or a subdomain, or http(s) on `localhost` and `127.0.0.1` for a fake Slack, so the token can only go to Slack or the machine itself.
- **Outcomes:** ok is sent. Retried: HTTP 429 (with `Retry-After`, capped at an hour; the dispatcher waits the longer of that and its own backoff, new `RetryAfterError`), 5xx, 408, a network error or timeout, an unreadable 200, and the codes `ratelimited`, `rate_limited`, `internal_error`, `fatal_error`, `service_unavailable`, `request_timeout`. Permanent (job dead at once, code kept in `last_error`): `invalid_auth`, `not_authed`, `account_inactive`, `token_revoked`, `channel_not_found`, `user_not_found`, `msg_too_long`, `invalid_blocks`, any other 4xx and any unknown code.
- **Routing:** `Dispatcher.WithTenantSlack(provider, links)`. A tenant job on `slack` always uses the bot (never the workspace webhook provider, which still serves only workspace jobs) and is a permanent failure when no bot is configured or the person has no Slack id now. The user id is read from the contact at send time (`contacts.Service.Address(..., "slack")`, which 40a-1 already supported; email-based lookup stays in milestone 47). Buttons come from `ActionLinker.ActionLinks` (new; `actions.Decorator` implements it by reading the stored notification, like the email decorator), so a job never holds a link or id, and a failed read retries. In `pipeline`, a standard tenant event queues one job per possible channel (`email`, `slack`): Slack is possible when `Tenants.Slack` is set, `slack` is allowed by the request and rule, and the person has a Slack id. Quiet hours delay both, the budget is counted once per event, and an event that can only go to Slack is queued instead of held. A hold reason now reads "webhook is not delivered to app users, or there is no email or Slack address or provider".
- **Critical path (sacred invariant):** `deliverTenantCritical` runs the inline email exactly as before and, only after the email succeeded and the event was saved, `handleTenant` calls `sendCriticalSlack`, which builds the buttons (guarded by `recover`), then sends in a goroutine with its own 10-second context (`context.WithoutCancel`), reading the Slack id there, so nothing about Slack can precede, wait for or change the email, nor delay the answer to the app. Its failure (an error, a panic, a hang) is logged redacted and recorded as a dead direct delivery on channel `slack`; it is never returned and never queued, and `Outbox.Enqueue` still returns 0 for critical. A critical event gets a Slack DM to every person with a Slack id when the bot is configured, whatever the request's or rule's `channels`; no classifier, budget, preference or dedup change. `Pipeline.WaitBackground` waits for these sends (tests and shutdown).
- **Hardening after the invariant review (same phase):** (1) `handleTenant` starts the critical Slack DM only after `eventRepo.Save` succeeded, so a failed Save (the app retries) sends no Slack message and no action links for an event that was never stored; the inline email path is unchanged (still before Save, so a retry can email twice: at-least-once, as before). (2) `recordCriticalSlack` writes the delivery-log row with a fresh 5-second context (`context.WithoutCancel`), so a Slack call that used its whole 10 seconds still leaves its dead direct row. (3) `Server.closeAll` first calls `Pipeline.WaitBackgroundFor(10s)`, before the database closes; on timeout it logs a count only. (4) At most 16 critical Slack sends run at once (`maxCriticalSlackSends`); beyond that the DM is skipped and a count-only warning is logged, never blocking or failing the email. (5) `NewSlackBotProvider` itself refuses a base URL that is not https on slack.com or a subdomain (http(s) on localhost or 127.0.0.1), with user info, a query or a fragment; it shares `config.ValidateSlackAPIURL` with the configuration, so the rules cannot drift.
- **Known limits (40d-2):**
  1. **Trust assumption: one bot, one workspace.** All tenants share the operator's single bot and Slack workspace, and `contacts.slackUserId` is supplied by the app and not verified. An app can register any Slack user id of the operator's workspace and make the bot DM that person app-chosen text with the app's own server-minted buttons. This is acceptable for a single-workspace, self-hosted operator and **not** acceptable for hosted multi-tenant use: a per-tenant bot or workspace binding belongs to milestone 50 (noted in its risks).
  2. **A revoked or invalid bot token dead-letters every pending tenant Slack job** (`invalid_auth`, `not_authed`, `token_revoked`, `missing_scope` are permanent) and those jobs are not retried after the operator fixes the token. The runbook has the requeue statement.
  3. **A Slack rate-limit burst consumes attempts** like any retryable failure, so standard DMs can be dead-lettered after the attempt limit even though each wait honours `Retry-After`.
  4. **mrkdwn formatting characters in the title** (`*`, `_`, `~`, backticks) are left as they are; `&`, `<` and `>` are escaped, so mentions and links are neutralised. Harmless.
  5. **Cosmetic:** the decision reason says "in-app only" for a critical event with no email address even when a Slack DM is also sent.
- **Built differently from the plan, to confirm:**
  1. **A Slack failure does not fail a critical delivery.** The plan said it would, "in the same way as other channels". The task's rule is stricter: a slow, failing or blocked Slack must never block, delay or fail the inline email, so the DM is best-effort and runs after the email. A person with a Slack id but no email gets in-app plus a best-effort DM; if that DM fails the app is not told (the log and the delivery log row are the record).
  2. **Retry-After is honoured** through a new error type the dispatcher reads; the plan only said "retried with backoff".
  3. **No per-tenant rate limit** (the plan: "if cheap"; it is not, and Slack's own 429 plus the queue's backoff is enough at this scale).
  4. **The hold reason changed** (see Routing); one existing test string and the old "tenant deliveries are email only" test (now "email and slack only", the channel loop without `slack`) were updated.
  5. **Two small extras in `delivery`:** `ActionLinker` and `WithTenantSlack` instead of overloading `MessageDecorator`, because the Slack message needs structured links, not text.
- **Not changed:** the workspace Slack webhook, `/api/channels` (a test compares the list with and without a bot token), `/notify`, the callback sender, tenant email, the contract suite (no file; the contract environment has no Slack), the schema and Java.
- **Tests:** `delivery/slack_bot_provider_test.go` (request body, escaping, action ids, auth header, previews off, the outcome table of 21 cases, redaction of token, user id, link and hostile codes, network error and timeout, no redirects, bad constructor input), `delivery/tenant_slack_test.go` (send with buttons, id read at send time, no contact or bot, permanent, 5xx backoff and dead at the limit, 429 `Retry-After`, links failure retries, workspace Slack and tenant email unchanged, critical never queued), `delivery/tenant_slack_integration_test.go` (PostgreSQL: a queued tenant job reaches the fake Slack as one DM with its button while a workspace Slack job still reaches the webhook; a permanent error makes the job dead without the secret in `last_error`), `pipeline/tenant_slack_test.go` (queued email and Slack, Slack only, held without a bot or id, budget once, critical inline then best-effort, **a blocked Slack does not delay Handle**, failing, panicking, timing-out, rate-limited and permanent Slack never fail the critical event, broken links and contacts, a failed email sends no Slack, a workspace event never uses the bot, no model or budget call), `server/slack_dm_test.go` (end to end through `/v1/notify`, the dispatcher and a fake Slack: DM links equal the email's, no secret in logs, a permanent error kills only the Slack job, no token means email only, the channel list unchanged, critical inline plus DM, a hanging and a failing and an unreachable Slack API), `config/slack_config_test.go`, `actions` (ActionLinks).
- **Acceptance:** the fake Slack receives the correct `chat.postMessage` with buttons for queued and for critical tenant events; retried and permanent outcomes follow the table; the token appears in no log or error (assertions in the provider, pipeline and server tests); workspace Slack unchanged (existing tests green); docs updated.
- **Real Slack check: not done.** The owner decided (2026-12-05) that the fake API closes this phase and the real check is optional and the owner's. To do it: (1) create a Slack app, add the bot scope `chat:write`, install it to a test workspace and copy the Bot User OAuth Token (`xoxb-...`); (2) start the service with `SLACK_BOT_TOKEN`, `ACTIONS_PUBLIC_BASE_URL`, `ACTIONS_SIGNING_SECRET`, `ACTIONS_CALLBACK_SECRET` and a callback URL for the tenant; (3) `PUT /v1/tenants/{tenantId}/users/{userId}/contact` with your own member id (profile, "Copy member ID") as `slackUserId`; (4) `POST /v1/notify` an event with `actionUrls` (`complete`, `view`) and a type no rule narrows: the DM arrives from the bot with buttons; (5) click a button: the browser opens the confirmation page (`GET` changes nothing), press the button there and the callback and feedback follow; (6) repeat with a critical event (`payload.priority: p1_critical` and a rule): email at once, DM a moment later; (7) revoke the token and send again: the job dies with `token_revoked` or `invalid_auth` and the email path is unaffected. Record the result here.
- **Slice 40d review checklist (for the owner):**
  - [ ] 40d-1: feed statuses and ordering, keyset paging, held items shown with `decisionStatus`, tenant isolation of every feed read, action links per item. (40d-1 is a separate PR.)
  - [ ] 40d-2: with `SLACK_BOT_TOKEN` unset nothing changes; with it set a standard event produces an email job and a Slack job; the DM has buttons whose `action_id` is `ap_action_<key>`; the token is in no log, `last_error`, metric or span.
  - [ ] 40d-2: a critical event is still emailed at once; the Slack DM follows in the background; with Slack down the email and the answer are unaffected.
  - [ ] The `slackUserId` stored must belong to the deployment's one Slack workspace (`channel_not_found` is permanent otherwise); per-tenant workspaces are milestone 50.
  - [ ] Settings for a real deployment: `SLACK_BOT_TOKEN` (never `SLACK_API_URL`), the `chat:write` scope, `ACTIONS_*` for buttons.
  - [ ] Optional real-workspace check above, still open.
- **Gates:** gofmt clean, `go vet -tags integration ./...` clean, golangci-lint v2.15.0 0 issues, `go test ./...` green, total coverage 84.2 percent (gate 80; `pkg/delivery` 82.7, `pkg/pipeline` 96.0, `pkg/config` 95.7, `pkg/actions` 89.3, `pkg/server` 85.6, `pkg/notification` 100). Integration tests against a throwaway PostgreSQL 16 container. Not run: `-race` (no cgo), govulncheck, Java `mvn verify` (no Java change).

## Plans for the remaining phases (approved by the owner 2026-12-05)

### Overview
Slices 40b, 40c and 40d are split into phases the way 40a was: one PR per phase, base `master`, a stop after each one, and the slice review after the slice's last phase. No new infrastructure: new tables live in PostgreSQL, callbacks use the existing `delivery_jobs` queue, and Slack is a provider behind the existing interface. NATS stays unused. No console screen changes in any phase.

| Slice | Phase | Scope | Builds on |
|---|---|---|---|
| 40a | 40a-5 | Contract files 19 to 21 (Go-only, skipped by Java), roadmap renumbered (old 40 to 49 become 41 to 50), `docs/app-integration.md` (built with files 22 and 23 as well, see its record) | 40a-4 |
| 40b | 40b-1 | `POST /v1/feedback`: per-user feedback, attribution by `taskId`, tenant-aware feedback store | 40a-5 |
| 40b | 40b-2 | Tenant callback URL (`/v1/tenants/{tenantId}/callback`) and the signed, retried callback sender on the delivery queue | 40a-5 |
| 40b | 40b-3 | Action tokens and `GET`/`POST /v1/actions/{token}`: single use, callback and feedback in one transaction, token redaction | 40b-1, 40b-2 |
| 40b | 40b-4 | Action links in emails; `actionUrls` and `actionLabels` checked on `/v1/notify`; the slice's end-to-end click test | 40b-3 |
| 40c | 40c-1 | `GET /v1/analytics/feedback` (read only, done first because it is lower risk) | 40b-1 |
| 40c | 40c-2 | App-submitted learning suggestions, approval, tenant-scoped learned adjustments | 40b-1 |
| 40d | 40d-1 | In-app feed with keyset paging and action links per item | 40b-4 |
| 40d | 40d-2 | Slack direct messages through one bot token | 40b-4 |
| open | 40d-3? | Tenant digests: needs an owner decision (last section) | |

Proposed rows for the status table at the top of this record: replace the single 40b, 40c and 40d rows with the phase rows above, each "not started".

### Changes from the approved plan (approval asked together with these phases)
| Plan | Proposed | Why |
|---|---|---|
| Contract files `19-tenant-notify.json` to `22-tenant-feed.json` | Files 19 to 26, one per endpoint group, each with `"goOnly": true`; Java's runner skips them visibly | Each phase adds its own file. Java replays every file today, so a Go-only file would fail its build (38b skipped a file the same way) |
| `feedback` gains `user_id`, `signal`, `snooze_duration` | Only `snooze_duration` and `task_id`; the signal goes in the existing `action` column | `user_id` exists since milestone 24; a second signal column would duplicate `action` |
| `learning_adjustments` gains `origin`, `claimed_evidence`, `decided_by` | `origin` and `claimed_evidence` only; `decidedBy` is stored in `resolved_by` | `resolved_by` already holds who decided |
| `pkg/actions` holds tokens, the click flow and the callback signer | `pkg/callbacks` (tenant URL, signer, sender) and `pkg/actions` (tokens, the click flow) | 40b-2 ships the callback before tokens exist |
| Callback host checked against "the existing allow-list" | A separate setting `ACTIONS_CALLBACK_ALLOWED_HOSTS`, with the same matching and the same connect-time address check | Putting Taskify's host in `NOTIFY_ALLOWED_WEBHOOK_HOSTS` would also let `/notify` callers post to it |
| A token is valid for 7 days | 7 days from when the notification was stored, so the token is the same every time it is made | Email, Slack and the feed carry the same token for one action; one click anywhere uses it up, and a retried email has the same links |
| `action_tokens_used (token_hash, used_at)` | Adds `tenant_id` | Tenant data carries its tenant (agents.md section 5) |
| A click records `acted` | `snooze_2h` records `snoozed` with its duration; the other actions record `acted` | Analytics counts snoozed separately |
| Callback API: `PUT` only | `PUT`, `GET`, `DELETE` | Like contacts; lets the app check and remove its registration |
| Learning decisions: approve, reject | Also `retire` | Otherwise an approved app adjustment could never be switched off through `/v1` |
| 40c order: learning, then analytics | Analytics (40c-1), then learning (40c-2) | Read-only and low risk first; the two are independent |

### What these plans assume from 40a-4
- `event.Event` and the event stores (memory and PostgreSQL) carry `TenantID`, `RecipientID`, `IdempotencyKey` and `InApp`. `/v1/notify` stores `actionUrls`, title, body and payload as sent, without checking the action keys.
- Tenant preferences (quiet hours, mutes) at `/v1/tenants/{tenantId}/users/{userId}/preferences`, owner decision 2026-12-05.
- Tenant events that would go to a digest are held (decision `digest`) and kept out of the workspace digest. Nothing builds or reads a tenant digest.
- The Go dispatcher claims tenant jobs and looks up contact addresses when it sends. `delivery.Job` carries `TenantID` and `RecipientID`.
- A tenant standard event that no tenant rule gives a class reaches the heuristic when `ATTENTION_CLASSIFY` is on (it counts as adaptive). 40c-2 depends on this and re-checks it first.
- If 40a-4 lands differently, the affected phase says so in its record before building.

### Java across these phases
Go only, as the owner decided for milestone 40. Java parity for `/v1` needs its own approved plan (open question under 40a-5). Every migration below is additive with defaults, so Java's inserts, which don't name the new columns, keep working. Its reads, claims and upserts already filter `tenant_id = 'default'` (40a-3). The only Java change in milestone 40 after 40a-3 is the test-runner skip in 40a-5. Every phase runs Java `mvn verify` against a database migrated by that phase's Go code.

### Owner decisions (2026-12-05)
All eleven changes in the table above are approved.

**Fixes folded into the plans, to be built as written here:**
1. **40b-3, token expiry precision.** `evt.CreatedAt` is truncated on store write (`.UTC().Truncate(time.Microsecond)`) in both the memory and PostgreSQL stores, so `CreatedAt + 7d` and the token are identical across stores and round-trips. A test round-trips an event through PostgreSQL and compares tokens.
2. **40b-3, form action.** The confirmation page renders `<form method="POST">` with no `action` attribute (posts to the current URL), so an `ACTIONS_PUBLIC_BASE_URL` with a path prefix keeps working behind a proxy that strips it.
3. **40c-1, JSON type guard.** The `LATERAL jsonb_array_elements_text(e.payload->'labels')` join is guarded by `jsonb_typeof(e.payload->'labels') = 'array'`, and elements are filtered with `jsonb_typeof(elem) = 'string'`; malformed `labels` fall back to `label: null`. A test stores a scalar and an object `labels`.
4. **40c-2, score ceiling.** Tenant learned deltas obey the same non-critical ceiling as workspace tuning: no adjustment can ever make an event `critical` (test with `+20`). An omitted `source` defaults to `/v1/notify`'s default source constant, not a hard-coded `"taskify"`.
5. **40d-2, Slack buttons.** Every link button has `"action_id": "ap_action_" + link.Key`; Slack rejects buttons without one (`invalid_blocks`).
6. **40b-4, control characters.** `/v1/notify` refuses `
` and `
` in `actionUrls.view` and `actionLabels`, so plain-text email link lines can't be split or injected.

**Answers to the open questions:**

| Phase | Question | Decision |
|---|---|---|
| 40a-5 | Q1 Java parity placement | Not scheduled; listed as a post-40 backlog item in the roadmap |
| 40a-5 | Q2 Milestone 39 forward references | Left untouched, like archived records |
| 40a-5 | Q3 `attentionClass` and `decisionStatus` in the `/v1/notify` 202 answer | Yes; raised with 40a-4 so `21-tenant-notify.json` asserts the critical invariant over HTTP |
| 40b-1 | Q1 Feedback fields and `idempotencyKey` | Confirmed (`opened`, `acted`, `dismissed`, `snoozed`, `muted`, `snoozeDuration`); Taskify should always send `idempotencyKey` |
| 40b-1 | Q2 `muted` feedback writes a preference mute | No; feedback stays observational, Taskify calls the preferences API |
| 40b-2 | Q1 `ACTIONS_CALLBACK_ALLOWED_HOSTS` | Agreed |
| 40b-2 | Q2 12 attempts (about 5 hours) | Agreed |
| 40b-3 | Q1 One token per action across channels, 7 days from notification time | Agreed |
| 40b-3 | Q2 Single use per action (no repeat snooze) | Agreed |
| 40b-4 | Q1 Unknown action key | 400 (fail fast) |
| 40b-4 | Q2 Novu links | Text body only |
| 40c-1 | Q1 Metric definitions | Confirmed |
| 40c-1 | Q2 Held digest items count as not delivered | Acceptable for now |
| 40c-2 | Q1 Rule-scoped suggestions | Deferred; event-pattern scope only |
| 40c-2 | Q2 `retire` decision | Accepted |
| 40c-2 | Q3 Status names `PENDING_APPROVAL`, `APPROVED`, `REJECTED`, `RETIRED` | Confirmed |
| 40c-2 | Q4 Default `source` | `/v1/notify`'s default source constant |
| 40d-1 | Q1 Show muted, held and delayed items with `decisionStatus`; omit merged | Yes to both |
| 40d-1 | Q2 Read state stored here | No; Taskify tracks read state and sends `opened` feedback |
| 40d-2 | Q1 Real Slack workspace needed to close 40d-2 | No; the fake API is enough for acceptance, the real check is optional and manual |


---

## Phase 40a-5 plan: contract files, roadmap renumbering, app integration guide

### 1. Goals
- Pin the 40a API in three shared contract files, so later phases can't change it unnoticed and a Java parity milestone has a ready target: `/healthz`, Bearer auth, contacts, tenant rules, `/v1/notify` and tenant preferences.
- Keep Java's build green: its contract runner skips files marked Go-only and reports them as skipped.
- Renumber the roadmap and every living document (old 40 to 49 become 41 to 50). Add milestone 40's section, and take into it the parts of old 46 (per-person delivery) and old 49 (multi-tenancy) it delivers.
- Write `docs/app-integration.md`, which lets an app developer integrate with 40a without reading the code.
- Close slice 40a in this record and ready it for the slice review. No product code changes.

### 2. Architecture decisions
- **Files:**
  - `19-tenant-basics.json`: `/healthz` without a key; `X-API-Key` and `Authorization: Bearer`; a wrong key and a wrong scheme; contacts `PUT`, `GET`, `DELETE`; `null` clears a field; all-empty deletes; an identical repeat; each field refused with Taskify's sample values; bad tenant and user ids; `default` in three letter cases on every verb.
  - `20-tenant-rules.json`: Taskify's three default rules created, repeated (same id) and listed in order; a name conflict (409); an unknown key (400); a catch-all critical rule refused; another tenant's rule is 404 on delete.
  - `21-tenant-notify.json`: 202, then 200 duplicate with the same id; the same key in two tenants gives two ids; every refusal; preferences `PUT`, `GET`, `DELETE`. If 40a-4's 202 body includes the class and decision status, it also pins the critical rule over HTTP: a rule-made critical event with `channels: ["digest"]` is sent; `priorityHint: critical` alone stays standard; `bypassDigest` is never background; a muted critical event is still sent. Otherwise these stay in Go tests and file 26 (40d-1) pins them through the feed.
  - Steps use only known action keys, so 40b-4's stricter check does not change any step.
- **Go-only marker:** a top-level `"goOnly": true`. Go's runner ignores the key and runs every file. Java's `ContractTest` aborts such a file with `Assumptions.abort("Go only until a Java parity milestone")`, so it shows as skipped. The contract README lists the Go-only files.
- **Contract environment:** no new settings unless 40a-4 needs some (memory stores, logging provider). If it does, they go in the README table.
- **Renumbering:** a text change in living documents only. Archived records, the milestone 39 plan and record, `docs/releases/0.39.0.md` and existing CHANGELOG entries stay as written. The roadmap and the new CHANGELOG entry carry the old-to-new table. "Milestone 40" meaning this tenant API stays; "milestone 40" meaning delivery channels becomes 41.

  | Old | New | Milestone |
  |---|---|---|
  | 40 | 41 | Delivery channels |
  | 41 | 42 | Metrics |
  | 42 | 43 | Inbox and read path (F10) |
  | 43 | 44 | SDK foundation |
  | 44 | 45 | Security, edge hardening, critical double send (F1, F2, F11, F12, F6, L1) |
  | 45 | 46 | Core resilience and audit |
  | 46 | 47 | Identity and console; per-person delivery now notes what 40 delivered (send-time contact lookup and per-person preferences for tenants) |
  | 47 | 48 | Queue and scale |
  | 48 | 49 | Production readiness |
  | 49 | 50 | Hosted product; multi-tenancy now notes what 40 delivered (tenant as a column, `/v1`). Still to do: per-tenant API keys, per-tenant Slack workspaces (OAuth), billing, console for tenants |

- **`docs/app-integration.md` outline:**
  - Base URL and auth (Bearer; sessions refused).
  - Ids (tenant, user and idempotency key rules; `default` reserved; case-sensitive, never trimmed).
  - Quick start (curl: contact, rule, notify).
  - Contacts.
  - Rules: `matchAny`, the order (workspace locked critical rules first, then the tenant's in creation order), a critical rule needs a real condition, channel narrowing, `bypassDigest`.
  - Notify: fields, idempotency (202 or 200 with the same id), channels, `priorityHint`, what "held" means today.
  - Preferences.
  - What is guaranteed for critical events.
  - Errors table; what to retry (429 and 503 with `Retry-After`, 5xx; never 400); limits.
  - "Coming next" for 40b to 40d, marked not yet available.
  - Linked from `docs/README.md`, the root README and `architecture.md`.
- **Critical events and AI:** no runtime change. The existing invariant suites in Go and Java run unchanged.
- **Java parity:** deferred. The only Java change is the test-runner skip.

### 3. Database changes
None. Java: nothing.

### 4. APIs
No new or changed endpoint. The contract pins the statuses as built:

| Endpoint | Statuses pinned |
|---|---|
| `GET /healthz` (no key) | 200 |
| `PUT /v1/tenants/{tenantId}/users/{userId}/contact` | 200, 400 (field named, bad ids, `default`), 401 (no key, wrong key, wrong scheme), 405 |
| `GET` / `DELETE` same path | 200 or 404 / 204; 400; 401 |
| `POST /v1/rules`; `GET /v1/rules?tenantId=`; `DELETE /v1/rules/{id}?tenantId=` | 201, 400, 401, 409 / 200, 400 / 204, 400, 404 |
| `POST /v1/notify` | 202, 200 (duplicate), 400, 401 (429 and 503 can't be reproduced in the contract; Go tests cover them) |
| `PUT` / `GET` / `DELETE /v1/tenants/{tenantId}/users/{userId}/preferences` | As built in 40a-4 |

### 5. Folder changes
- New: `docs/contract/19-tenant-basics.json`, `20-tenant-rules.json`, `21-tenant-notify.json`, `docs/app-integration.md`.
- Changed:
  - `docs/contract/README.md` (Go-only marker, file list, 21 files).
  - `java-server/notification-service/src/test/java/com/agentpulse/notification/interfaces/ContractTest.java` (skip; test code only).
  - `docs/roadmap.md`, `docs/implementation-sync.md`, root `README.md`, `docs/architecture.md` (tenancy section, `/v1` route table), `docs/java-service.md`, `docs/deployment.md`, `docs/README.md`, `docs/milestones/README.md`, this record, `docs/CHANGELOG.md`, `agents.md` section 7.

### 6. Risks
- **Renumbering mistakes**, such as a stale number, a number changed twice, or "40" read as delivery channels. Mitigation: one pass driven by a search for `milestone 4[0-9]`, `M4[0-9]` and `(4[0-9])` in living documents, each hit reviewed by hand; the old-to-new table; the PR lists every file and its hits; records left untouched.
- **The contract pins behaviour a later phase must change.** Mitigation: only known action keys; error text asserted only where the plan fixes it.
- **Go-only files never run in Java.** Mitigation: the skip is reported with its reason, the README lists the files, and the roadmap gets a Java parity entry (open question 1).
- **The guide drifts from the code.** Mitigation: every curl example runs against `docker compose up` before commit; relative links checked.

### 7. Tests
- **Unit:** none new (no product code). The Java runner change is checked by its result: 18 files run, 3 skipped.
- **Integration (`-tags integration`):** the Go suite runs unchanged and green. Then replay 19 to 21 with `CONTRACT_BASE_URL` against the Go binary on PostgreSQL 16, to prove the memory and PostgreSQL stores agree. Record the result.
- **Contract:** Go `TestContract` passes 21 files; Java `ContractTest` runs 18 and skips 3.
- **Critical path:** file 21's invariant steps (if 40a-4 exposes the decision); the Go and Java invariant suites unchanged and green.

### 8. Acceptance criteria
- [ ] Go `TestContract` passes with 21 files; Java `mvn verify` passes with 18 run and 3 reported skipped.
- [ ] Files 19 to 21 cover every 40a endpoint's success and every refusal in section 4, `default` in at least three letter cases, both auth headers, and `/healthz` without a key.
- [ ] Replaying 19 to 21 against the Go binary on PostgreSQL passes (result in the record).
- [ ] The roadmap has milestone 40's section, milestones 41 to 50 as mapped, updated scopes for 47 and 50, and the old-to-new table. A search of living documents finds no stale number (hits listed in the PR).
- [ ] `docs/app-integration.md` exists, is linked from `docs/README.md`, the root README and `architecture.md`, and every example in it ran.
- [ ] This record marks 40a-5 built and slice 40a ready for review; CHANGELOG entry; `agents.md` section 7 updated.
- [ ] The diff touches only docs, contract JSON and `ContractTest.java`.

### Open questions
1. Where does Java parity for the `/v1` tenant API go: its own milestone after 40, inside 50 (hosted product), or "not scheduled" for now? Proposed: "not scheduled" until you choose.
2. The milestone 39 plan and record are not archived yet. Should their forward references (for example "milestone 41 metrics") stay as written, like archived records? Proposed: yes.
3. Should 40a-4's 202 body include `attentionClass` and the decision status, so the contract can pin the critical rule over HTTP? To raise with the 40a-4 plan.

---

## Phase 40b-1 plan: per-user feedback (`POST /v1/feedback`)

### 1. Goals
- Taskify records what one user did with a notification (R4): `opened`, `acted`, `dismissed`, `snoozed` (with a duration) or `muted`.
- Feedback may name the notification, or only the task. With only the task, it is attributed to that user's latest notification for the task. Unattributed feedback is kept but never counted.
- Feedback is stored per tenant and user. Another tenant's or another user's notification is a 404. The console's feedback, learning and Java never see tenant feedback.
- The memory and PostgreSQL feedback stores hold the tenant and pass one contract.

### 2. Architecture decisions
- **Request:** `{tenantId, userId, notificationId?, taskId?, signal, snoozeDuration?, reason?, idempotencyKey?}`, decoded strictly like `/v1/rules` (an unknown key is a 400).
  - `signal` is one of `opened`, `acted`, `dismissed`, `snoozed`, `muted`, stored in the existing `feedback.action` column. These values appear only on tenant rows; console actions are unchanged.
  - `snoozeDuration` is required for `snoozed` and refused otherwise: `^[1-9][0-9]{0,3}[mhd]$` (`2h`, `30m`, `1d`), stored as sent.
  - An empty `notificationId` means the same as leaving it out. At least one of `notificationId` and `taskId` is required. `taskId` is a string of 1 to 128 printable characters.
  - With `notificationId`: looked up by tenant and user. Unknown, another tenant's and another user's notification all answer 404 `notification not found`. When both ids are sent, the notification wins and the task id is also stored.
  - With `taskId` only: the user's latest notification in the tenant whose `payload.taskId` is that exact JSON string. A number never matches, in memory or in SQL. Ties go to the higher id. If none matches, the feedback is stored unattributed (empty `event_id`, `task_id` set) and is never counted by analytics (40c-1) or learning evidence (40c-2).
  - `reason` is at most 1000 characters (`MaxReasonLength`).
  - `idempotencyKey` is optional, validated by `tenant.ValidateIdempotencyKey`. With it, the feedback id is `f-` plus 32 hex characters of SHA-256(tenantId, NUL, key), inserted with `ON CONFLICT (id) DO NOTHING`, so a repeat is a no-op answered with the same 202. The first body wins. Console and Java feedback ids are 24 random hex characters and never start with `f-`. The guide recommends always sending a key.
- **Signals are only signals.** No override, preference or mute is created or changed; mutes belong to the 40a-4 preferences API. This phase never writes a tenant `scope_key` to `overrides`.
- **Layers:** the handler decodes, calls `feedback.TenantService.Record` and encodes 202. The service depends on two interfaces defined in `pkg/feedback`:
  - `TenantEvents`: `GetForRecipient(ctx, tenantID, userID, eventID)` and `LatestForTask(ctx, tenantID, userID, taskID)`, implemented by both event repositories.
  - `TenantStore`: `AddTenant(ctx, tenantID, f) (bool, error)` and `ListTenant(ctx, tenantID, Filter)`, implemented by `MemoryStore` and `PostgresStore`. The tenant is always an explicit parameter.
  - The console `Store.Add` and `List` keep writing and reading `default`; the memory `List` now returns `default` rows only. Wired in `server.go`.
- **Critical events and AI:** feedback on a critical notification is stored as a signal and changes nothing. No override, no preference, no class change, no pipeline call. Learning keeps ignoring feedback on critical events. This is layer 4; no AI.
- **Java parity:** deferred; no Java change.
- **Route label:** `/v1/feedback`.

### 3. Database changes (`pkg/db/migrate.go`, appended, idempotent)
- `ALTER TABLE feedback ADD COLUMN IF NOT EXISTS snooze_duration TEXT NOT NULL DEFAULT ''` (owned by `pkg/feedback`)
- `ALTER TABLE feedback ADD COLUMN IF NOT EXISTS task_id TEXT NOT NULL DEFAULT ''`
- `CREATE INDEX IF NOT EXISTS events_tenant_task_idx ON events (tenant_id, recipient_id, (payload->>'taskId'), created_at DESC) WHERE recipient_id IS NOT NULL` (owned by `pkg/event`, for the attribution lookup)
- Java: nothing. Its inserts don't name the new columns, and its feedback reads filter `default`.

### 4. APIs
`POST /v1/feedback`: API key (`X-API-Key` or Bearer); a session is refused.
```json
{"tenantId":"tenant_dev","userId":"u-1","taskId":"T-42","signal":"snoozed","snoozeDuration":"2h","idempotencyKey":"fb-7f3a"}
```
| Status | When |
|---|---|
| 202 `{"status":"recorded"}` | Stored (attributed or not), or a repeat of an idempotency key |
| 400 | Invalid JSON; unknown key; bad or `default` tenantId; bad userId; neither notificationId nor taskId; unknown signal; snoozeDuration missing, unexpected or malformed; taskId or reason too long; bad idempotencyKey. The message names the field |
| 401 | No key, wrong key, or a session |
| 404 `notification not found` | notificationId unknown, another tenant's, or another user's |
| 405 | Not `POST` |
| 413 | Body over `MAX_BODY_BYTES` |
| 500 | Store failure (logged without the body) |

### 5. Folder changes
- `pkg/feedback`:
  - `tenant.go` (new): `TenantService`, `TenantEvents`, `TenantStore`, signal constants.
  - Changed: `model.go` (`SnoozeDuration`, `TaskID`), `postgres.go` (tenant methods, `snooze_duration`, `task_id`), README.
  - Tests: `tenant_store_contract_test.go`, `postgres_integration_test.go`.
- `pkg/event`: the two tenant lookups in memory and PostgreSQL, with contract and integration tests.
- `pkg/server`: `tenant_feedback_handlers.go` and tests, route in `handlers.go`, `knownRoutes` in `middleware.go`, wiring in `server.go`.
- `pkg/db/migrate.go`, and its migration test.
- Docs: `docs/contract/22-tenant-feedback.json` (Go-only), contract README, `app-integration.md`, `architecture.md` route table, this record, CHANGELOG, package READMEs.

### 6. Risks
- **Reading or attributing across tenants or users.** Mitigation: tenant and user in every lookup; one 404 answer for all three cases; two-tenant, two-user tests on memory and PostgreSQL.
- **Tenant feedback reaching console learning, insights or Java.** Mitigation: console reads filter `default` (PostgreSQL since 40a-3, memory now); `pkg/db/tenant_isolation_integration_test.go` gains a tenant row written through the new path.
- **Outbox retries counted twice.** Mitigation: optional `idempotencyKey`; the guide recommends it.
- **Attribution picks an unexpected notification.** Mitigation: "latest by time, then id" is documented and tested with ties.
- **Memory and SQL disagree on JSON types.** Mitigation: the string-only `taskId` rule is in the shared contract.
- **Reason text or payload in logs.** Mitigation: the handler logs neither; a log-capture test.

### 7. Tests
- **Unit (`pkg/feedback`):** every refusal; empty and missing `notificationId` behave the same; snooze rules; attribution with ties; unattributed stored; idempotent repeat; one 404 for unknown, other tenant and other user; the console `List` never returns tenant rows.
- **Store contract:** on memory, and under `-tags integration` on PostgreSQL (`dbtest.Open`, `dbtest.Clear` of `feedback` and `events`): two tenants, two users, idempotent insert. Event lookup contract on both stores (string versus number `taskId`, ties, recipient scoping).
- **Server:** both auth headers, session refused, `default` in any case, route label, no body in logs.
- **Contract:** `22-tenant-feedback.json`: notify, then feedback by id, by task and unattributed; a keyed repeat; each 400; 404 for another tenant and another user; `default` refused; 401.
- **Critical path:** a rule-made critical tenant event gets `muted` and `dismissed` feedback. The next identical critical event is still critical, delivered inline and not merged, and no override or preference row exists. Invariant suite green.
- **Java:** `mvn verify` on the migrated database.

### 8. Acceptance criteria
- [ ] Every status in section 4 has a test.
- [ ] Rows hold tenant, user, signal and duration, plus the notification's id, source and type when attributed. Unattributed rows keep the task id with an empty event id.
- [ ] Two tenants and two users can't read or attribute to each other's notifications (memory and PostgreSQL).
- [ ] Existing feedback, learning and insights tests pass unchanged; Java green on the migrated database.
- [ ] The critical-path test passes.
- [ ] Coverage at least 80 percent in changed packages; contract 22 passes in Go and is skipped in Java; docs updated.

### Open questions
1. Confirm Taskify's R4 field names and signal list (`opened`, `acted`, `dismissed`, `snoozed`, `muted`, `snoozeDuration`), and whether it sends an idempotency key.
2. Should `muted` feedback also write a per-user mute? Proposed: no; the app calls the preferences API itself, so a signal never quietly changes routing.

---

## Phase 40b-2 plan: tenant callback URL and the signed callback sender

### 1. Goals
- An app registers where AgentPulse calls it back: `PUT`, `GET`, `DELETE /v1/tenants/{tenantId}/callback`.
- A durable, signed, retried callback sender on the existing delivery queue. Each attempt is signed again with a fresh timestamp; the body and `callbackId` stay the same on every retry. Calls go through the connect-time address check and a dedicated host allow-list.
- Nothing creates callback jobs yet (40b-3 does); tests enqueue them directly.

### 2. Architecture decisions
- **`pkg/callbacks`:** `Store` (memory, PostgreSQL, one contract), `Service` (validate, set, get, delete), `Signer` (`sha256=` plus hex HMAC-SHA256(secret, `<ts>.<body>`)), and `Sender`, which reads the tenant's URL when it sends, signs and posts the stored body bytes unchanged.
- **URL rules:** https; the host matches `ACTIONS_CALLBACK_ALLOWED_HOSTS` (exact or `*.suffix`, compared lower-case; no default, so an empty list refuses every URL); no user info, no fragment; at most 2048 characters; stored as sent.
  - The address is checked when connecting (loopback, private and link-local refused) and redirects are not followed. The dialer is moved out of `WebhookProvider` into a shared guarded-client constructor in `pkg/delivery`.
  - For local development, `ACTIONS_CALLBACK_ALLOW_INSECURE=true` allows http and private addresses and warns at start, like `ALLOW_UNSIGNED_WEBHOOKS`.
- **Secret:** `ACTIONS_CALLBACK_SECRET`, shared with the app, at least 32 bytes, one per deployment (per-tenant secrets later). Unset means no callback sender is registered, and 40b-3 refuses clicks before using anything.
- **A callback is a `delivery_jobs` row:**
  - `channel = 'callback'`.
  - `event_id` = the `callbackId` (`cb-` plus 32 hex characters, one per click). The existing `UNIQUE (event_id, channel)` then makes the enqueue idempotent.
  - `tenant_id`, `recipient_id`; `title` = the action key; `message` = the exact JSON body; empty class.
  - The URL is never stored. The body holds ids only.
  - `delivery.ParseChannels` and tenant rules refuse `callback` as a routing channel.
- **Dispatcher hook:** `pkg/delivery` gains `JobSender` (`Send(ctx, Job) error`), registered per channel with `WithJobSender`. It is used before the targets and provider path and before 40a-4's contact lookup. If 40a-4 already added a job-level hook for tenant jobs, the sender plugs into that one instead.
- **Retries:** per-channel attempt limit `WithMaxAttempts(channel, n)`. Callbacks get 12 attempts: doubling from 30 seconds up to the one-hour cap is about five hours of retries.
  - 2xx: sent.
  - 408, 429, 5xx, network errors, and "no callback URL set": retried.
  - Any other 4xx: permanent (dead).
- **Visibility:** tenant jobs are hidden from the console (40a-3). A dead callback is logged (`tenant_id`, `callback_id`, attempts, redacted error; never the URL path, body or signature) and counted in a new `/metrics` counter, `callbacks_dead_total`.
- **Audit:** `PUT` and `DELETE` are written to the audit trail with the host only.
- **Critical events and AI:** the pipeline is untouched. Critical events are delivered inline and never queued, so the hook and the per-channel limit never see one. No AI.
- **Java parity:** deferred. Java never claims tenant jobs; no change. Callbacks need the Go dispatcher on (`DISPATCHER_ENABLED=true` on Go); the service warns at start if the secret is set and the dispatcher is off.

### 3. Database changes
- `CREATE TABLE IF NOT EXISTS tenant_callbacks (tenant_id TEXT PRIMARY KEY, url TEXT NOT NULL, updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`, owned by `pkg/callbacks`.
- `delivery_jobs` is unchanged; callback jobs use existing columns.
- Java: nothing.

### 4. APIs
| Method and path | Request | Statuses |
|---|---|---|
| `PUT /v1/tenants/{tenantId}/callback` | `{"url":"https://taskify.example.com/api/v1/webhooks/agentpulse"}` (strict) | 200 `{url, updatedAt}` (an identical repeat leaves `updatedAt` alone); 400 (bad or `default` tenant, url missing, not https, host not allowed, user info, fragment, too long, unknown key, bad JSON); 401; 405; 413 |
| `GET` same path | none | 200 `{url, updatedAt}`; 404 `callback not set`; 400; 401 |
| `DELETE` same path | none | 204; 400; 401 |

Outbound, not an endpoint: `POST <url>` with `Content-Type: application/json`, `X-AgentPulse-Timestamp: <unix seconds>`, `X-AgentPulse-Signature: sha256=<hex>`, and the stored body (format in 40b-3).

### 5. Folder changes
- New `pkg/callbacks`: `callbacks.go`, `memory.go`, `postgres.go`, `signer.go`, `sender.go`, contract and integration tests, README with a signature test vector.
- `pkg/delivery`: `JobSender` and the per-channel limit in `dispatcher.go`, the guarded client, the `ChannelCallback` constant, README.
- `pkg/config`: the three settings and their tests. `pkg/metrics`: one counter.
- `pkg/server`: the callback route in `tenant_handlers.go`, `initCallbackStore`, dispatcher wiring.
- `pkg/db/migrate.go`.
- Docs: `docs/contract/23-tenant-actions.json` (Go-only); contract README (`ACTIONS_CALLBACK_ALLOWED_HOSTS=callbacks.contract.test`); `deployment.md` (settings, allow-list, Go dispatcher); `runbook.md` ("Callbacks are not arriving", including requeueing dead callbacks with SQL); `app-integration.md` (registering, verifying signatures); `architecture.md`; CHANGELOG; this record.

### 6. Risks
- **A callback URL pointing inside the network.** Mitigation: https, a dedicated allow-list that is empty by default, the private-address check at connect time, no redirects, set only by the API key holder; a test with a host that resolves to 127.0.0.1.
- **The URL path, body or signature leaking.** Mitigation: `RedactError` on every error; body and headers never logged; a log-capture test.
- **The receiver deduplicates on the wrong thing.** Mitigation: a constant `callbackId` and body per job; a test that two attempts differ only in timestamp and signature, and both verify.
- **Long app outages lose clicks.** Mitigation: 12 attempts (about five hours); dead callbacks logged and counted; the runbook shows how to requeue them.
- **The dispatcher change breaks existing channels.** Mitigation: the hook only runs for registered channels; the per-channel limit defaults to the global one; existing dispatcher tests unchanged.

### 7. Tests
- **Unit:** URL validation table; store contract on memory (two tenants, identical repeat); signer against a fixed vector in Taskify's format; sender outcome mapping; the dispatcher's `JobSender` routing, per-channel limit, a constant body and a fresh signature per attempt (injected clock); `ParseChannels` refuses `callback`.
- **Integration (`-tags integration`):**
  - The PostgreSQL store contract.
  - A callback job claimed by the dispatcher and posted to an httptest app, which checks the signature. This test uses `dbtest.OpenIsolated`, because the dispatcher claims across tenants.
  - The isolation test adds a callback row the console claim never returns.
- **Contract:** `23-tenant-actions.json` (callback steps): `PUT`, `GET`, `DELETE`, every 400, `default` refused, 401.
- **Critical path:** a critical tenant event is delivered inline and logged as direct while the callback sender fails every attempt and the queue holds dead callbacks. No queued job is made for it. Invariant suite green.
- **Java:** `mvn verify` on the migrated database.

### 8. Acceptance criteria
- [ ] `PUT`, `GET` and `DELETE` answer as in section 4; an empty allow-list refuses every URL.
- [ ] On PostgreSQL, a 503 then a 200 from a fake app gives two attempts with the same body and `callbackId`, different timestamps and signatures, both valid.
- [ ] A callback goes dead after 12 attempts or a permanent 4xx, is logged without the URL path, body or signature, and the counter goes up.
- [ ] Existing delivery and invariant tests unchanged and green; Java green.
- [ ] Coverage at least 80 percent in `pkg/callbacks`; docs include a signature-check example for app developers.

### Open questions
1. A dedicated `ACTIONS_CALLBACK_ALLOWED_HOSTS` rather than reusing `NOTIFY_ALLOWED_WEBHOOK_HOSTS`: agreed?
2. Twelve attempts (about five hours): enough for Taskify's outages?

---

## Phase 40b-3 plan: action tokens and the click flow

### 1. Goals
- `GET /v1/actions/{token}` shows a confirmation page and changes nothing. `POST` acts once: one signed callback queued and one feedback signal recorded, in the same transaction that marks the token used.
- Forged, malformed, expired and replayed tokens do nothing and say so plainly.
- The token never appears in logs, metric labels, spans or errors.
- Only tests mint tokens in this phase. Links reach messages in 40b-4, so no link exists before its route, its redaction and its single-use check.

### 2. Architecture decisions
- **`pkg/actions`:** the fixed action table (key, callback action, duration, required id, default label: `complete`, `snooze_2h`, `approve`, `reject`, `unblock`, `view`), token minting and checking, `Service` (`Inspect`, `Act`), and a single-use `Store` (memory, PostgreSQL, one contract).
- **Token:** `v1.<claims>.<mac>`.
  - `claims` = base64url of `{"t":tenantId,"u":userId,"n":notificationId,"a":actionKey,"e":expiryUnix}`.
  - `mac` = base64url(HMAC-SHA256(`ACTIONS_SIGNING_SECRET`, `"v1." + claims`)).
  - Checks in order: length (at most 1024) and characters; the signature, compared in constant time before the claims are decoded; the action key; the expiry.
  - Expiry is the notification's stored time plus 7 days, so the token is the same every time it is made. The duration comes from the action key, never from the token.
  - The claims are signed, not encrypted: the link shows the tenant and user ids to whoever holds it.
- **Settings:**
  - `ACTIONS_PUBLIC_BASE_URL`: https; http only for `localhost` or `127.0.0.1`; no query, fragment or user info; a path prefix is allowed.
  - `ACTIONS_SIGNING_SECRET`: at least 32 bytes, required when the base URL is set, and different from `ACTIONS_CALLBACK_SECRET` (start fails otherwise).
  - With the base URL unset there are no links, logged once at start.
- **Single use:** `token_hash` = hex SHA-256 of the token. `Store.Redeem(ctx, use, job, feedback) (bool, error)`.
  - PostgreSQL, in one transaction: `INSERT INTO action_tokens_used ... ON CONFLICT (token_hash) DO NOTHING`. If a row was inserted, then `delivery.(*PostgresStore).EnqueueTx(ctx, tx, job)` and `feedback.(*PostgresStore).AddTenantTx(ctx, tx, tenantID, fb)`, then commit. Each table's SQL stays in its own package.
  - Memory: one lock around check, mark, enqueue and add.
  - `Used(ctx, hash)` serves the GET page.
- **`callbackId`** = `cb-` plus the first 32 hex characters of SHA-256(`"callback"`, NUL, token).
- **Callback body**, built here and sent byte for byte by 40b-2, with a fixed key order:
  `{"callbackId":"cb-...","tenantId":"tenant_dev","userId":"u-1","notificationId":"n-...","action":"snooze","duration":"2h","taskId":"T-42","occurredAt":"2026-12-05T10:00:00Z"}`.
  `duration` appears only for snooze; `taskId` or `jobId` as the table says. Both are read from the stored event (by tenant, user checked) and must be non-empty strings.
- **Feedback per click:** `snooze_2h` records `snoozed` (`2h`); the other actions record `acted`, attributed to the notification.
- **Pages:**
  - `html/template`, sentence-case copy, no JavaScript, no external resources, inline CSS.
  - Headers: `Cache-Control: no-store`, `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, and `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'`.
  - The confirmation page shows the action label and the escaped notification title, plus a form that posts back with a hidden `csrf` value: 32 hex characters of HMAC(signing secret, `"csrf"`, NUL, token).
  - The "done" page links to the `view` URL, if any, with `rel="noreferrer noopener"`.
- **No API key:** `/v1/actions/` is registered outside the auth and service-only checks (logging and timeout only, no CORS). The form body is limited to 4 KB.
- **Redaction:** `routeLabel` maps every `/v1/actions/...` to `/v1/actions/{token}`, which also names the span `GET /v1/actions/{token}`. `loggingMiddleware` logs `path` through a new `loggedPath` that returns that template for this prefix and the real path for everything else. Service errors carry fixed text. Handlers never log the token, claims, csrf or hash. No new span attribute.
- **Ready to act:** `Act` answers 503 and leaves the token unused when `ACTIONS_CALLBACK_SECRET` is unset or the tenant has no callback URL.
- **Critical events and AI:** a click is a layer-4 signal and an outbound callback. It never calls the pipeline and never changes an event's class or decision, and it works the same on a critical notification. No AI.
- **Java parity:** deferred; no change.
- **Rate limiting** this route belongs to milestone 45 (F1; it was 44 before 40a-5). Until then the signature is checked before any database access.

### 3. Database changes
- `CREATE TABLE IF NOT EXISTS action_tokens_used (token_hash TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, used_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`, owned by `pkg/actions`. The only lookup is the primary key.
- No purge: one row per click. Rows older than 8 days could be removed safely, because an expired token is refused before the table is read; that is left to milestone 46 housekeeping.
- Java: nothing.

### 4. APIs (no API key; the token is the authority; answers are HTML)
| Method | Status | When |
|---|---|---|
| `GET /v1/actions/{token}` | 200 | Valid and unused: confirmation page with the form |
| | 200 | Valid and already used: "This was already done", no form |
| | 404 | Malformed, forged, unknown action, notification gone, or not this user's: "This link isn't valid" |
| | 410 | Expired: "This link has expired" |
| `POST /v1/actions/{token}` (form `csrf=...`) | 200 | Acted: "Done" (callback queued, feedback recorded) |
| | 200 | Replay: "This was already done"; nothing queued |
| | 400 | Unreadable form |
| | 403 | csrf missing or wrong |
| | 404 / 410 | As for `GET` |
| | 413 | Form over 4 KB |
| | 503 | Callbacks not configured, or the tenant has no callback URL; the token stays usable |
| | 500 | Store failure; transaction rolled back, token still usable |
| Any other method | 405 | With `Allow: GET, POST` |

The order of checks is method, format and signature, expiry, csrf (`POST`), event, readiness, redeem.

### 5. Folder changes
- New `pkg/actions`: `actions.go`, `token.go`, `service.go`, `memory.go`, `postgres.go`, `pages.go` (embedded templates), tests, README.
- `pkg/delivery`: `EnqueueTx`. `pkg/feedback`: `AddTenantTx`. `pkg/config`: the two settings.
- `pkg/server`: `action_handlers.go`, the public route in `handlers.go`, `routeLabel` and `loggedPath` in `middleware.go`, wiring.
- `pkg/db/migrate.go`.
- Docs: contract 23 (a garbage token without a key gives 404 HTML; `PUT` gives 405); contract README environment (`ACTIONS_PUBLIC_BASE_URL=https://actions.contract.test`, both secrets); `deployment.md` (settings; the proxy must let `/v1/actions/` through without a key; secret rotation voids open links); `runbook.md` ("Action links say not valid"); `app-integration.md`; `architecture.md` (the auth exemption); CHANGELOG; this record.

### 6. Risks
- **Token leaks through logs, metrics, spans or errors.** Mitigation: the template label, `loggedPath`, fixed error text. A capture test runs `GET` and `POST` (valid, forged, expired, replay) with a log buffer, the `/metrics` output and an in-memory span exporter, and finds no token, hash, csrf or claims text.
- **Token leaks through the Referer header.** Mitigation: `no-referrer`, no external resources, and the view link opened with `noreferrer`.
- **Link scanners or previews acting.** Mitigation: `GET` never writes; `POST` needs the page's csrf.
- **Double clicks and concurrent posts.** Mitigation: one conditional insert inside a transaction. Test: 20 concurrent posts give exactly one job and one feedback row, in memory and on PostgreSQL.
- **A crash between marking and enqueueing.** Mitigation: one transaction. Test: an enqueue failure rolls back the mark, and the link works again.
- **Forgery.** Mitigation: HMAC-SHA256 with a secret of at least 32 bytes, checked before parsing; tests for altered claims, a swapped signature, another secret and truncation.
- **Retention removes the event before a click.** Mitigation: a 404 page, and a start-up warning when `EVENT_RETENTION` is shorter than 7 days while actions are on.
- **Clickjacking.** Mitigation: `frame-ancestors 'none'` and `X-Frame-Options`.

### 7. Tests
- **Unit (`pkg/actions`):** mint and check round trip; the same token every time for one action; each tamper; expiry; unknown key; limits; csrf binding; `callbackId` stable per token; the body builder; `Inspect` and `Act` against fakes; the signal per action.
- **Store contract:** memory, plus PostgreSQL under `-tags integration`: redeem once; second redeem false; concurrent redeems; rollback on enqueue failure; `Used`.
- **Integration:** on PostgreSQL, the token mark, the callback job (claimed by the Go dispatcher, never by the console claim) and the feedback row are written in one transaction. End to end with an httptest app: mint a token for a stored tenant event, `GET` 200, `POST` 200, one valid signed callback arrives, a second `POST` says already done and queues nothing.
- **Server:** no key is not a 401; every header; 405, 413, 403, 503; route label, log path and span name.
- **Contract:** file 23 additions.
- **Critical path:** "approve" on a critical tenant notification queues one callback and one `acted` signal; the event's class and decision stay as they were; the next critical event is still inline. Invariant suite green; run `critical-invariant-guard`.
- **Java:** `mvn verify` on the migrated database.

### 8. Acceptance criteria
- [ ] For a minted token: `GET` writes nothing; `POST` queues one callback (received signed by a fake app) and records one signal; a second `POST` queues nothing.
- [ ] Forged gives 404, expired 410, a missing csrf 403. With no callback configured the answer is 503 and the token is still usable afterwards.
- [ ] 20 concurrent posts give one job and one feedback row on PostgreSQL.
- [ ] The capture test finds no token, hash or csrf in any log, metric label or span.
- [ ] The route needs no key; every other `/v1/` route still does (existing tests).
- [ ] Coverage at least 80 percent in `pkg/actions`; existing tests unchanged; Java green.

### Open questions
1. Same token every time it is made (expiry from the notification's time; one use per notification, user and action across channels) rather than a fresh token per message: agreed?
2. Should an action be usable again on the same notification after it was used once (for example a second "Snooze 2h")? Proposed: no.

---

## Phase 40b-4 plan: action links in messages

### 1. Goals
- Every email about a tenant notification carries its action links (`Mark done: https://.../v1/actions/<token>`) and `view` as a plain link. Slack buttons come in 40d-2, feed actions in 40d-1.
- `/v1/notify` refuses an unknown action key or a missing id with a 400 naming it (from the plan), and checks `payload.actionLabels`.
- Slice 40b's end-to-end acceptance: notify, email, click, one signed callback.

### 2. Architecture decisions
- **Checks on `/v1/notify`,** in 40a-4's request mapper:
  - Keys must be in the action table.
  - `complete`, `snooze_2h` and `unblock` need `payload.taskId`; `approve` and `reject` need `payload.jobId`. Each is a non-empty string of at most 128 characters.
  - `view` must be an https URL of at most 2048 characters.
  - The values of the other keys are unused (AgentPulse replaces them with signed links) and only need to be strings.
  - `payload.actionLabels` keys must be known action keys; values are 1 to 40 printable characters on one line.
  - Messages: `actionUrls.acknowledge is not a known action`, `payload.taskId is required for actionUrls.complete`.
- **Rendering:** `actions.Links(evt) []Link{Key, Label, URL}` is a pure function with no I/O. It returns nothing when the settings are unset or the event has no `actionUrls`. The order is fixed.
- **Where links are added:** at send time only, through one `MessageDecorator` interface, called by 40a-4's tenant path in the dispatcher (queued email) and by the tenant critical inline path. The decorator appends an "Actions" block to the plain-text body, one link per line, each line under 998 characters. Nothing is stored, so `delivery_jobs.message` never holds a token. Only email gets links (tenant channels are email, Slack, in-app and digest). Novu gets the same text body.
- **Critical events and AI:** rendering is pure computation that can't fail or block. A critical tenant event gets its links inline the same way, and with actions unconfigured it is delivered exactly as before. The checks run at ingest, before rules, like every other field check; a 400 is the sender's error to fix, not a suppressed alert (risk below). No AI.
- **Java parity:** deferred; no change.
- **Client-visible change:** 40a-4 accepted any key; `acknowledge` now gets a 400. Taskify agreed to rename it before 40b.

### 3. Database changes
None. Java: nothing.

### 4. APIs
`POST /v1/notify`: only the checks change. New 400s, each naming the field: unknown action key; missing or non-string `taskId` or `jobId`; bad `view` URL; bad `actionLabels` key or text. Every other status is as built in 40a-4 (202, 200 duplicate, 400, 401, 413, 429 and 503 with `Retry-After`). No new endpoint.

### 5. Folder changes
- `pkg/actions`: `links.go`, `validate.go`, tests.
- 40a-4's notify mapper calls the check; the tenant send path in `pkg/delivery` and the tenant critical path in `pkg/pipeline` gain the decorator hook, wired in `server.go`.
- Docs: contract 21 (refusal steps added); `app-integration.md` (actions complete); CHANGELOG; this record, including the slice 40b review checklist.

### 6. Risks
- **A critical alert refused because of a bad action key.** Mitigation: the 400 is the same every time for a given payload shape and names the field; the contract and Taskify's client tests catch it before production. The alternative is open question 1.
- **Tokens stored at rest.** Mitigation: links are added at send time only; a test checks that no `delivery_jobs.message` contains `/v1/actions/`.
- **Long URLs broken in plain-text email.** Mitigation: one link per line, under the 998-character limit; a test checks line length.
- **Latency on the critical path.** Mitigation: the decorator's only dependencies are the secret and the base URL (its constructor proves it does no I/O).

### 7. Tests
- **Unit:** the validation table (each key, missing ids, a number `taskId` refused, `view` rules, labels); `Links` (default and overridden labels, order, none when unconfigured, view as a plain link); the decorator's format and line length.
- **Integration:** a queued tenant email on PostgreSQL reaches a fake SMTP server with links; the stored job has none.
- **End to end (the slice acceptance), on memory and PostgreSQL:** `/v1/notify` for a user with an email contact; the fake SMTP server receives the email; the test takes the "Mark done" link, `GET` 200, `POST` 200; a fake Taskify receives one valid signed `complete` with `taskId`; a second `POST` sends nothing.
- **Contract:** file 21 refusals.
- **Critical path:** a tenant event made critical by a tenant rule, with `actionUrls` and `channels: ["digest"]`, is delivered inline to the email contact with links, never queued or held. With actions unset it is delivered the same way without links. Invariant suite green.
- **Java:** `mvn verify` on the migrated database.

### 8. Acceptance criteria
- [ ] A tenant notification email has one line per action with the default or overridden label and `view` as a plain link; none when unconfigured.
- [ ] No action URL or token is stored in `delivery_jobs`.
- [ ] An unknown key, a missing id or a bad label gets a 400 naming it.
- [ ] The end-to-end click test passes on memory and PostgreSQL (slice 40b acceptance).
- [ ] The critical-path test passes; docs updated; slice 40b review checklist in this record.

### Open questions
1. Keep the plan's 400 for an unknown action key, or accept the notification and drop the key, so a client typo can never stop an alert? Proposed: keep the 400 (agreed with Taskify).
2. Novu: links only in the text body, or also as structured actions in Novu's payload? Proposed: text only.

---

## Phase 40c-1 plan: feedback analytics

### 1. Goals
- `GET /v1/analytics/feedback?tenantId=&since=` (R7): for one tenant, by event type and label, counts of delivered, acted, dismissed, muted and snoozed notifications and distinct users. One grouped SQL query on PostgreSQL, a plain loop in memory. The counts match a hand-counted fixture.

### 2. Architecture decisions
- **Definitions** (documented in the guide, pinned by the fixture):
  - Population: the tenant's notifications stored at or after `since` (the notification's time, not the feedback's).
  - One row per event type and each string value of `payload.labels`. A notification with two labels counts in both rows; with no labels, an empty list or a non-list it counts once under `label: null`; non-string items are ignored.
  - `delivered`: decision status `sent` or `queued`. Held for a digest, muted, delayed and merged do not count.
  - `acted`, `dismissed`, `muted`, `snoozed`: notifications in the row with at least one such attributed signal, so repeats count once. Unattributed feedback is excluded.
  - `users`: distinct recipients in the row.
  - Critical notifications are counted like any other.
- **`since`:** RFC 3339, default 30 days ago; not in the future and at most 366 days back (bounds the cost).
- **Output:** sorted by event type, then label (`null` first); at most 1000 rows, with `truncated: true` beyond that.
- **Layers:** `insights.TenantFeedback` service (definitions, checks), with a `TenantFeedbackStore` interface in `pkg/insights`. The PostgreSQL implementation is one statement: `LEFT JOIN LATERAL jsonb_array_elements_text` for labels, a `LEFT JOIN feedback` on the tenant and event id, `COUNT(DISTINCT ...) FILTER (...)`. The memory implementation loops over the tenant-scoped event and feedback lists. The existing indexes `events_tenant_idx` and `feedback_event_idx` serve it.
- **Critical events and AI:** read only. No pipeline call, nothing can change a decision, no AI.
- **Java parity:** deferred; no change.

### 3. Database changes
None. Java: nothing.

### 4. APIs
`GET /v1/analytics/feedback?tenantId=tenant_dev&since=2026-11-01T00:00:00Z`
| Status | Body or when |
|---|---|
| 200 | `{"tenantId":"tenant_dev","since":"...","groups":[{"eventType":"task.assigned","label":"backend","delivered":12,"acted":5,"dismissed":2,"muted":0,"snoozed":1,"users":4}],"truncated":false}`; `groups: []` when there is nothing |
| 400 | `tenantId` missing, invalid or `default`; `since` malformed, in the future or more than 366 days back |
| 401 | No key, wrong key, or a session |
| 405 | Not `GET` |
| 500 | Query failure |

### 5. Folder changes
- `pkg/insights`: `tenant_feedback.go`, memory and PostgreSQL stores, contract test, integration test, README.
- `pkg/server`: `tenant_analytics_handlers.go`, route, `knownRoutes` entry `/v1/analytics`.
- Docs: `docs/contract/24-tenant-analytics.json` (Go-only), `app-integration.md` (definitions), `architecture.md`, CHANGELOG, this record.

### 6. Risks
- **Memory and SQL disagree** (labels, nulls, repeats). Mitigation: one hand-counted fixture run on both.
- **Another tenant's or the console's data counted.** Mitigation: the tenant is an explicit parameter; the fixture includes another tenant and console rows that must not count.
- **Cost on large tenants.** Mitigation: bounded `since`, the tenant index, and the query plan for a 100,000-event table recorded in the PR.
- **Too many labels.** Mitigation: the 1000-row cap with `truncated`.

### 7. Tests
- **Unit:** the fixture on memory (several labels, none, empty, non-string, merged and held not delivered, repeats counted once, unattributed excluded, critical included, `since` inclusive); handler parameters, auth, `default`.
- **Integration (`-tags integration`):** the same contract on PostgreSQL (`dbtest.Open` with unique tenant ids).
- **Contract:** `24-tenant-analytics.json`: notify with labels, feedback, then the expected counts.
- **Critical path:** a critical tenant notification and its feedback are counted, and every class and decision is the same before and after the call. Invariant suite green.
- **Java:** `mvn verify` on the migrated database.

### 8. Acceptance criteria
- [ ] The hand-counted fixture matches on memory and PostgreSQL.
- [ ] Other tenants and the console are never counted.
- [ ] Each 400 is tested; an empty tenant gets 200 with no groups.
- [ ] The PostgreSQL implementation is one SQL statement; coverage at least 80 percent; docs; Java green.

### Open questions
1. Confirm the definitions with Taskify: delivered means `sent` or `queued`; signals are counted once per notification; users are distinct recipients; the period follows the notification's time.
2. Notifications held for a digest count as not delivered until tenant digests exist (last section): acceptable?

---

## Phase 40c-2 plan: app-submitted learning suggestions

### 1. Goals
- R6: an app proposes a bounded score shift for one kind of its events. Nothing changes until the app's admin approves it through `/v1`. Once approved, it shifts the score of that tenant's matching non-critical events only. Reject and retire are supported.
- AgentPulse shows its own counted evidence next to the app's claimed evidence.
- Critical scopes are refused; the console and other tenants are never affected.

### 2. Architecture decisions
- **Storage:** a `learning_adjustments` row with the tenant, `origin = 'app'` and status `proposed`. The app's `{signalCount, rationale}` go in `claimed_evidence`; `decidedBy` goes in `resolved_by`. The `evidence` column stays `{}` for app rows; counted evidence is computed when read.
- **Ids and keys never collide with console values** (landmine):
  - Id: `ta-` plus 24 hex characters of SHA-256(tenantId, NUL, source, NUL, eventType). Console ids are 16 hex characters.
  - `scope_key`: `"t"`, `\x1e`, tenantId, `\x1e`, then the console `ScopeKey(source, eventType, "")`. Console keys never contain `\x1e`: sources are `[a-z0-9_.-]`, event types `[A-Za-z0-9_.-]`, repositories GitHub names.
  - So Go's and Java's `ON CONFLICT (id)` upserts and the unique `scope_key` never meet a tenant row.
- **Scope:** `eventPattern {source?, eventType}`, matched exactly and without case, as console adjustments are. `source` defaults to `/v1/notify`'s default source. No wildcards. Rule scope is open question 1.
- **`delta`:** a non-zero whole number, at most `LEARNING_MAX_ADJUSTMENT` (20) either way.
- **Status names on `/v1`:** `PENDING_APPROVAL` (proposed), `APPROVED` (active), `REJECTED`, `RETIRED`.
- **Submitting:**
  - No row yet: proposed (201).
  - Pending and identical (same delta and claimed evidence): 201 with the same id, safe to retry.
  - Pending and different: 409.
  - Approved: 409, retire it first.
  - Rejected or retired: proposed again with the new values (201).
- **Decisions:** `approve` (proposed to active; guardrail checked again, version raised, snapshot refreshed), `reject` (proposed to rejected), `retire` (active to retired, snapshot refreshed). Any other transition is a 409. Every decision is audited with `decidedBy` as the actor.
- **Guardrail**, checked at submit, at approve and at every snapshot refresh. Refused (403, the console's message) when:
  - a workspace locked or critical rule covers the source and type (as 38b does), or
  - a tenant critical rule has an entry that matches every event of that type (its event types match and it has no `payloadMatch`).
  A critical entry that depends on a payload value doesn't block, because critical events never reach the heuristic: the shift can only touch the non-critical events of that type. Adjustments shift scores only; they never change a rule, locked or not.
- **Applying:**
  - `attention.Tuning` gains a tenant: tenant adjustments are keyed by tenant, and the lookup uses `evt.TenantID`. A tenant event never sees a workspace adjustment and the reverse. Each tenant has its own version for the `heuristic-v1+tuned-N` label.
  - The tuner's refresh loads the console set (filtered, as today) plus every active app adjustment across tenants (`ListActiveApp`). That is a deliberate cross-tenant read used only to build the in-memory snapshot, added to the 40a-3 exception list. The refresh checks each tenant's guardrail against its tenant rules.
  - The live path still only reads the in-memory map, and a stale snapshot still means no adjustment.
- **Counted evidence:** from the tenant's attributed feedback within `LEARNING_LOOKBACK` (30 days) on non-critical events of that source and type: positive (`acted`, `opened`), negative (`dismissed`, `muted`), snoozed, signals, people. One grouped query per list call; the SQL lives in `pkg/feedback`, behind an interface defined in `pkg/learning`.
- **Precondition:** this only has a visible effect if tenant standard events reach the heuristic (assumption above). Check it before building; if 40a-4 did otherwise, stop and ask.
- **Critical events and AI:** layer 2 only. Critical tenant events never reach the classifier (the pipeline is unchanged), so no adjustment can touch one; fully critical scopes are refused.
- **Java parity:** deferred. Java's tuning reads filter `default`, so it never loads app adjustments; its upserts can't meet `ta-` ids. No change.

### 3. Database changes
- `ALTER TABLE learning_adjustments ADD COLUMN IF NOT EXISTS origin TEXT NOT NULL DEFAULT 'learned' CHECK (origin IN ('learned','app'))` (owned by `pkg/learning`)
- `ALTER TABLE learning_adjustments ADD COLUMN IF NOT EXISTS claimed_evidence JSONB NOT NULL DEFAULT '{}'`
- `CREATE INDEX IF NOT EXISTS learning_adjustments_tenant_idx ON learning_adjustments (tenant_id, status, updated_at DESC) WHERE tenant_id <> 'default'`
- No `decided_by` column (`resolved_by` holds it). Java: nothing; its inserts get the defaults.

### 4. APIs
| Method and path | Request | Statuses |
|---|---|---|
| `POST /v1/learning/suggestions` | `{tenantId, eventPattern:{source?, eventType}, delta, signalCount?, rationale?}` (strict) | 201 `{suggestion}` (also for an identical repeat); 400 (ids, `default`, eventType missing or invalid, delta zero or out of range, negative signalCount, rationale over 1000 characters, unknown key); 401; 403 guardrail; 409 (a different pending one, or an approved one exists); 413 |
| `GET /v1/learning/suggestions?tenantId=&status=` | none | 200 `{suggestions:[...]}` newest first, at most 500; 400; 401 |
| `POST /v1/learning/suggestions/{id}/decision` | `{tenantId, decision: approve, reject or retire, decidedBy}` | 200 `{suggestion}`; 400 (no tenantId, unknown decision, decidedBy missing or over 128 characters); 401; 403 guardrail at approve; 404 (unknown id **or another tenant's**, same answer); 409 (wrong state) |

A suggestion looks like `{id, tenantId, eventPattern, delta, status, claimedEvidence:{signalCount, rationale}` (marked "claimed by the app")`, countedEvidence:{positive, negative, snoozed, signals, people, windowDays}, createdAt, updatedAt, decidedBy?, decidedAt?}`.

### 5. Folder changes
- `pkg/learning`: `app_suggestions.go` (new), `tuning_model.go` (origin, claimed evidence, tenant), tenant methods and `ListActiveApp` in the memory and PostgreSQL stores, `tuning.go` (refresh with the app set and the tenant guardrail), tests, README.
- `pkg/attention/tuning.go`: the tenant dimension, with tests and README.
- `pkg/feedback`: the grouped tenant signal count (SQL plus memory).
- `pkg/server`: `tenant_learning_handlers.go`, routes, `knownRoutes` entry `/v1/learning`.
- `pkg/db/migrate.go`.
- Docs: `docs/contract/25-tenant-learning.json` (Go-only), `app-integration.md`, `architecture.md`, `implementation-sync.md` (the new exception), CHANGELOG, this record.

### 6. Risks
- **Tenant keys colliding with console keys in the unfiltered upsert or unique index.** Mitigation: `ta-` ids and `\x1e` scope keys; a test that generates console keys over the allowed characters; a PostgreSQL test with a console and an app adjustment for the same source and type side by side.
- **An adjustment reaching workspace or other-tenant events.** Mitigation: the tenant-keyed snapshot; a test with the same source and type in the console, tenant A and tenant B, where only A's events shift.
- **Touching critical events.** Mitigation: the pipeline is unchanged; guardrail tests; the critical-path test below.
- **Apps gaming the claimed evidence.** Mitigation: claims are labelled and never used by AgentPulse; only an admin's decision applies; the shift is bounded at 20.
- **Refresh cost with many tenants.** Mitigation: one query for all active app adjustments, plus tenant rules only for tenants that have one; if it grows, it is noted for milestone 48 (queue and scale).
- **No visible effect.** Mitigation: the precondition check above.

### 7. Tests
- **Unit:** validation; every submit transition; the decisions; guardrail cases (workspace locked, workspace critical, tenant critical entry without a payload condition refused, with one allowed); id and key formats and non-collision; the tenant lookup in `Tuning`; a refresh dropping an adjustment whose scope became protected; counted evidence on memory.
- **Integration (`-tags integration`):** the PostgreSQL store contract with tenant methods. `ListActiveApp` uses `dbtest.OpenIsolated`, because it reads every tenant. Console `List`, `Get` and `MaxVersion` never return app rows (the isolation test is extended). Counted evidence on PostgreSQL matches memory on one fixture.
- **Server:** auth, `default`, 404 for another tenant, audit rows.
- **Contract:** `25-tenant-learning.json`: submit, list (`PENDING_APPROVAL`), identical repeat, 409 for a conflict, approve (`APPROVED`), a second approve 409, retire, another tenant 404, guardrail 403 (with a tenant critical rule made in the file), refusals.
- **Critical path:** with -20 approved for `task.assigned` in tenant A:
  - a tenant-A critical `task.assigned` (critical by a payload rule) stays critical, inline and never classified, with no "learned adjustment" reason;
  - a standard one is classified with the shift and the tuned label;
  - console and tenant-B events of the same source and type are unchanged.
  Invariant suite green; run `critical-invariant-guard`.
- **Java:** `mvn verify` on the migrated database.

### 8. Acceptance criteria
- [ ] A suggestion changes nothing until approved (same score before approval). After approval, matching non-critical tenant events show the shift and `heuristic-v1+tuned-N`; after retire they are back to unchanged.
- [ ] The console and other tenants are unaffected, critical events untouched, protected scopes refused (403) at submit and approve.
- [ ] The id and key non-collision test passes; Java green.
- [ ] Counted evidence is shown next to claimed evidence.
- [ ] Contract 25 passes in Go; coverage at least 80 percent; docs updated.

### Open questions
1. Rule-scoped suggestions (the plan's "or the rule's scope"): does Taskify need them now? Proposed: event-pattern scope only, rule scope when asked.
2. Accept the `retire` decision (not in the plan)?
3. Confirm the `/v1` status names and fields against Taskify's R6.
4. When `source` is left out, default to `/v1/notify`'s default source (`taskify`)?

---

## Phase 40d-1 plan: in-app feed

### 1. Goals
- R8: `GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed?limit=&cursor=` returns one user's in-app items, newest first, with keyset paging that never skips or repeats an item when new ones arrive. The payload and signed action links are included.

### 2. Architecture decisions
- **Rows:** events with that tenant and recipient where `in_app`, served by `events_in_app_feed_idx` (40a-1). Merged duplicates are left out (they repeat an item already shown). Everything else 40a-4 marked in-app is shown, including held, muted or delayed items, with `decisionStatus` so the app can de-emphasise them (open question 1). Critical items are always shown.
- **Paging:** order by `created_at DESC, id DESC`. The cursor is the existing opaque `pagination` cursor (the same one `/events` uses), and the next page is `WHERE (created_at, id) < ($1, $2)`. `limit` defaults to 20, at most 100. The query fetches one extra row so `nextCursor` is only sent when more rows exist.
- **Item:** `{id, eventType, title, body, payload, attentionClass, decisionStatus, createdAt, actions:[{key, label, url}]}`. Actions come from 40b-4's `Links`; `view` is included; the list is empty when actions are not configured.
- **No read state;** the app sends `opened` feedback (open question 2).
- **Layers:** `pkg/feed` (new) has a `Service` that checks ids, limit and cursor and builds items, depending on a `FeedReader` interface. `pkg/event` gains `ListFeed(ctx, tenantID, userID, cursor, limit)` on memory and PostgreSQL, with one contract.
- **Contract runner (Go):** a request `path` may be an absolute URL saved from an earlier answer; the runner uses its path. That lets file 26 open a feed item's action URL.
- **Critical events and AI:** read only. Critical items are never filtered out, there is no pipeline change and no AI.
- **Java parity:** deferred; no change.

### 3. Database changes
None (the index exists since 40a-1). The PR records the query plan showing `events_in_app_feed_idx`. Java: nothing.

### 4. APIs
`GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed?limit=20&cursor=...`
| Status | When |
|---|---|
| 200 | `{items:[...], nextCursor?}`; `items: []` for a user with nothing |
| 400 | Bad or `default` tenant; bad user; `limit` not 1 to 100; invalid cursor (the same message as `/events`) |
| 401 | No key, wrong key, or a session |
| 405 | Not `GET` |

### 5. Folder changes
- New `pkg/feed` (service, mapping, tests, README).
- `pkg/event`: `ListFeed` on memory and PostgreSQL, with contract and integration tests.
- `pkg/server`: the `in-app-feed` route in `tenantsHandler`, wiring; `contract_test.go` (absolute-URL paths).
- Docs: `docs/contract/26-tenant-feed.json` (Go-only), contract README (the runner rule), `app-integration.md`, `architecture.md`, CHANGELOG, this record.

### 6. Risks
- **Items skipped or repeated when times are equal.** Mitigation: the `(created_at, id)` keyset; a test with 50 rows sharing one timestamp, pages of 7, and inserts between pages.
- **Memory and PostgreSQL time precision differ.** Mitigation: the same contract runs on both.
- **One user or tenant reading another's items.** Mitigation: tenant and recipient in the WHERE clause; tests.
- **The signed URLs returned to the app backend.** Mitigation: documented as for that user only.

### 7. Tests
- **Unit (`pkg/feed`):** limit and cursor checks; mapping; actions present and absent.
- **Store contract:** memory, and PostgreSQL under `-tags integration`: order, ties, stable paging, merged left out, other users and tenants and non-in-app rows not shown.
- **Server:** auth and `default`.
- **Contract:** `26-tenant-feed.json`: three in-app items, one email-only item and one for another user; pages of 2 with `nextCursor`; the first item's action URL gives 200 without a key; a `POST` without csrf gives 403. The full `POST` stays in 40b-4's Go end-to-end test, because the contract can't read the csrf out of HTML.
- **Critical path:** a critical tenant event marked in-app is first in the feed with class critical, even while the user has that type muted and is in quiet hours. Reading the feed changes nothing. Invariant suite green.
- **Java:** `mvn verify` on the migrated database.

### 8. Acceptance criteria
- [ ] A user's feed shows only their in-app items, newest first; the paging test with equal times passes on memory and PostgreSQL.
- [ ] Items include the payload and, when configured, action links.
- [ ] The query plan in the PR uses the feed index.
- [ ] Contract 26 passes in Go; coverage at least 80 percent; docs updated.

### Open questions
1. Should the feed show items that were muted, held for a digest or delayed by quiet hours (proposed: yes, with `decisionStatus`), and should it leave out merged duplicates (proposed: yes)?
2. Does Taskify need read or unread state stored here? Proposed: no; it keeps its own and sends `opened` feedback.

---

## Phase 40d-2 plan: Slack direct messages

### 1. Goals
- A tenant notification routed to `slack` reaches the person as a direct message from one bot (`SLACK_BOT_TOKEN`), with link buttons for the actions and the view link. Critical tenant events go inline; others go through the queue with retries.
- The workspace's Slack (incoming webhooks) is unchanged.

### 2. Architecture decisions
- **Provider:** `delivery.SlackBotProvider` behind the existing `Provider` interface. `notification.NotificationRequest` gains `SlackUserIDs` and `Actions` with `json:"-"`, so only the server fills them and the public `/notify` body can't. 40a-4's tenant path fills them from the contact when it sends.
- **Call:** `POST {SLACK_API_URL}/chat.postMessage` (default `https://slack.com/api`), Bearer token, body `{channel: <slackUserId>, text, blocks: [section, actions with url buttons], unfurl_links: false, unfurl_media: false}`. Text is escaped for Slack (`&`, `<`, `>`). The bot needs the `chat:write` scope.
- **Outcomes:**
  - `ok: true`: sent.
  - HTTP 429, `ratelimited`, 5xx and network errors: retried.
  - `invalid_auth`, `not_authed`, `account_inactive`, `token_revoked`, `channel_not_found`, `user_not_found`, `msg_too_long`, `invalid_blocks` and unknown codes: permanent, with the code kept in the job's last error.
- **Client:** its own `http.Client` with a 10-second timeout, no redirects and no proxy from the environment. `SLACK_API_URL` is for tests (https unless localhost). The token must start with `xoxb-`, is checked at start, never logged, and errors are redacted.
- **Routing:** tenant jobs on `slack` use this provider when the token is set and the contact has a `slackUserId`. Without them the channel is skipped, as 40a-4 does for missing contacts. A critical tenant event goes inline to every channel the person can be reached on, now including a Slack DM. A Slack failure fails the critical delivery in the same way as other channels.
- **Link previews:** Slack's preview fetches can't act, because `GET` only confirms.
- **One Slack workspace per deployment;** per-tenant workspaces belong to milestone 50.
- **Critical events and AI:** no classifier, dedup or suppression change. The only effect on critical events is one more inline channel when it is configured. No AI.
- **Java parity:** deferred. Java has no tenant delivery; no change.

### 3. Database changes
None. Java: nothing.

### 4. APIs
No endpoint. New settings: `SLACK_BOT_TOKEN`, `SLACK_API_URL`. Outbound: `chat.postMessage` as above. The `slack` channel in tenant rules now delivers for tenants.

### 5. Folder changes
- `pkg/delivery`: `slack_bot_provider.go`, tests against a fake Slack API, README.
- `pkg/notification/model.go`: the two server-only fields.
- `pkg/config`: the two settings. `pkg/server`: wiring into the tenant queued and critical paths.
- Docs: `deployment.md` (creating the Slack app, the `chat:write` scope, the token); `runbook.md` ("Slack DMs are not arriving", by error code); `app-integration.md` (`slackUserId` must belong to the deployment's Slack workspace); CHANGELOG; this record, including the slice 40d review checklist and the manual check result.

### 6. Risks
- **Token leaks.** Mitigation: never logged; errors redacted; a capture test.
- **Slack rate limits.** Mitigation: queue retries with backoff; critical sends are rare.
- **A user id from another Slack workspace.** Mitigation: `channel_not_found` is permanent; covered in the runbook.
- **Slack adds latency to critical delivery.** Mitigation: the 10-second timeout, as for other inline channels. The existing open question F3 is unchanged.
- **The fake API differs from the real one.** Mitigation: a manual check against a real test workspace, recorded in this record.

### 7. Tests
- **Unit:** the request body (blocks, escaping, buttons, previews off); the auth header; the outcome table (ok, each error, 429, 5xx, timeout); no token in errors or logs.
- **Integration (`-tags integration`):** a queued tenant Slack job on PostgreSQL reaches the fake Slack as one DM to the contact's user id; a permanent error makes it dead; a workspace Slack job still goes to the webhook.
- **Contract:** none (outbound only; the contract environment has no Slack).
- **Critical path:** a critical tenant event for a user with an email and a Slack id is delivered inline to both (fake SMTP and fake Slack) and never queued; a Slack failure fails the critical delivery; a standard event is queued. Invariant suite green; run `critical-invariant-guard`.
- **Manual:** a DM with buttons in a real test workspace; a click opens the confirmation page.
- **Java:** `mvn verify` on the migrated database.

### 8. Acceptance criteria
- [ ] The fake Slack receives the correct `chat.postMessage` with buttons for queued and for critical tenant events.
- [ ] Retried and permanent outcomes follow the table.
- [ ] The token appears in no log or error.
- [ ] Workspace Slack is unchanged (existing tests).
- [ ] A DM reached a real test workspace, recorded here, or the record says it was not done.
- [ ] Docs updated; slice 40d review checklist in this record.

### Open questions
1. Is a real Slack test workspace available for the manual check, or is the fake API enough for 40d?

---

## Tenant digests: decided (owner, 2026-12-05)
Option (b): scheduled per-person digests are folded into milestone 47 (identity and console, per-person delivery). Milestone 40 stays at the nine phases above. Until then, held `digest` items show in the person's in-app feed with `decisionStatus: "digest"` (40d-1), and `docs/app-integration.md` says so and points to milestone 47 for scheduled email and Slack digests. A phase 40d-3 is added only if Taskify needs proactive digest emails or DMs before milestone 47. Critical events are never held.
