# Milestone 50 plan: Hosted product

Status: **approved by the owner 2026-12-05.** One PR per phase against `master` (branch `feature/m50<x>-<slug>`), stopping after each. This is roadmap milestone 49 in the old numbering ([tenant API plan](tenant-api-plan.md), decision 1), which also moved per-tenant API keys and per-tenant Slack workspaces here.

Roadmap scope: multi-tenancy and billing for the hosted offering; event replay; an agent registry. It builds on milestone 40's tenant model.

Convention: every endpoint can also answer 500 and 405; protected routes answer 401 without auth.

## Where this starts (after milestone 40)
- **Tenancy is a column.** There is a `tenant_id` column on workspace-scoped tables, and tenant `default` is the console workspace. App tenants are implicit, and the one service key may act for any tenant. `/v1` refuses `default`.
- **Isolation (40a-3):** console reads and both dispatchers are limited to `default` in both services.
- **Not tenant-scoped yet:**
  - `users` (email unique across the deployment), `sessions` and `audit_log`;
  - `preferences`, a single row with `id = 1`;
  - `policy_rules`, which has no tenant and which both services replace as a whole;
  - channel targets, which are deployment environment variables;
  - `learning_runs`, with one running run across the whole database.
- **Finding F13:** an approved member sees every event (one workspace).
- **Replay and the agent registry** appear only in the vision notes: "If Slack failed: replay, retry, dead letter" and a list of registered agents. Dead-letter retry exists per job (`POST /api/deliveries/{id}/retry`), and agents appear only as `events.agent_name`.

## Guardrails (every phase)
1. **The sacred invariant.** For every tenant of every organisation, the deployment's locked critical rules run first, and critical events are never merged, muted, delayed, budgeted, digested, queued, limited by a plan or stopped by billing state. They are delivered inline to that tenant's channels. A tenant with no reachable channel fails the critical delivery loudly (5xx, sender retries), never silently. Replay never delivers anything.
2. **Isolation by construction.** Every repository takes the tenant as an explicit parameter. Each phase adds a two-organisation isolation test that inserts rows with plain SQL and is seen to fail without the filter (the 40a-3 method).
3. **Self-hosted is unchanged** unless `HOSTED_MODE=on`. All existing contract files pass in both services.
4. **Hosted is Go-only [D4].** Java stays the single-workspace self-hosted implementation and refuses to start on a hosted database.

## Phases
Replay and the registry come first: they help self-hosted users now and need few decisions, while the hosted phases wait on D3 to D9.

| Phase | Scope | Services | Depends on | Owner |
|---|---|---|---|---|
| 50a | Event replay (decision what-if; optional bulk dead-letter retry) | Go, console | 43 (F10) | D1 |
| 50b | Agent registry | Go, console | | D2 |
| 50c | Hosted tenancy foundation: organisations, tenant registry, organisation API keys | Go; Java refusal | 49 | D3, D4 |
| 50d | Workspace console, reads: memberships, the principal's tenant | Go | 50c | |
| 50e | Channels and secrets per workspace; Slack install per workspace | Go | 50d | D7, **[owner-only]** public Slack app |
| 50f | Workspace console, writes: rules, preferences, overrides, feedback, learning, schedules | Go | 50e | |
| 50g | Organisation lifecycle, usage metering, soft plan limits | Go | 50f | D6, D9 |
| 50h | Billing provider | Go | 50g | D5, **[owner-only]** account, pricing, legal |

Hosted launch after 50h is **[owner-only]**: production on AWS (49j), terms, privacy policy, a data processing agreement, data residency, pricing, publishing.

---

## Phase 50a: event replay (decision what-if)

### 1. Goals
- An admin sees what the current or a proposed rule set would have decided for past events, before saving a change, with nothing changed.
- Optionally, all dead letters of a channel can be retried at once after an outage.

### 2. Architecture decisions
- **Replay means re-deciding stored events in a dry run [D1]:**
  - It runs the deterministic policy engine with the proposed rules, after the locked critical rules exactly as in production.
  - The deterministic heuristic is optional.
  - There are no model calls, no dedup, budget or preferences, no delivery, no writes and no audit of decisions.
- **Reads:** keyset pages over `events` with `tenant_id` as a parameter (`default` today), using milestone 43's SQL reads. At most 31 days and 5000 events per call, answered synchronously.
- **The proposed rules** are validated exactly like `/api/rules`. Locked rules can't be replaced in a proposal.
- **Warning:** any event that would stop being critical is counted (`criticalLost`) and shown first.
- **Bulk retry (optional, D1):** `POST /api/deliveries/retry` requeues up to 500 dead jobs that match a channel and time range, admin only and audited. It uses the existing `Requeue` per job, with the tenant filter.
- **Go-only for now.** The contract file is marked Go-only; Java parity would be a separate parity phase.
- **Critical path:** replay is read-only. It never delivers, saves, merges or calls a model.

### 3. Database changes
None. `events_tenant_idx (tenant_id, created_at DESC)` serves the read.

### 4. APIs (Go)
| Method and path | Auth | Request | Answers |
|---|---|---|---|
| `POST /api/replay` | admin (API key or admin session), CSRF for sessions | `{from, to, rules: "current" | [rule…], heuristic?: bool, limit?: ≤5000}` | 200 `{examined, changed, criticalLost, truncated, items:[{eventId, title, before:{class, status, matchedRule}, after:{class, matchedRule}}]}`; 400 bad range (over 31 days), bad limit or invalid rule (named); 403 not admin; 413 |
| `POST /api/deliveries/retry` (optional) | admin, CSRF | `{channel?, since?, until?}` | 200 `{requeued: n}`; 400; 403; 429 (one per minute) |

### 5. Folder changes
- New `pkg/replay` (service; reader interface next to it), `pkg/delivery` (bulk retry), `pkg/server` (handlers).
- `apps/web`: "Preview on past events" on the Rules screen; "Retry all failed" on the delivery queue.
- Contract: `43-replay.json`, marked Go-only.
- Docs: `architecture.md` (feature 42 built), `frontend.md`, record, CHANGELOG.

### 6. Risks
- **Heavy reads.** Mitigation: range and limit caps, keyset paging, admin only.
- **Mistaken "safe" previews.** Mitigation: the `criticalLost` warning, and the dry run uses the same engine code as production.
- **Bulk retry flooding a recovered provider.** Mitigation: a cap of 500, the existing backoff, and admin only.

### 7. Tests
- **Unit:** replay with the current and with proposed rules; locked rules first; `criticalLost`; caps; heuristic on and off.
- **Integration:** keyset reads on PostgreSQL with tenant isolation (a tenant row is invisible).
- **Contract:** `43-replay.json`: success, every refusal, non-admin.
- **Critical path:** a replay covering critical events causes no provider call, no event write and no model call (counted by fakes).

### 8. Acceptance criteria
- [ ] An admin previews a rule change on 30 days of events and sees exactly which events change, with no side effects.
- [ ] The existing contract files are unchanged.

---

## Phase 50b: agent registry

### 1. Goals
- A list of the agents that report to the workspace, both registered and discovered, with owner, team, last seen time and recent health.

### 2. Architecture decisions
- **Descriptive only [D2].** The registry never gates ingestion: an unregistered agent's events are handled exactly as today. An agent's own severity stays data.
- **Discovered agents** come from one grouped, tenant-filtered query over `events.agent_name`: last seen, steps and failed steps in 24 hours, and the worst class in 24 hours.
- **Registered agents** add a display name, owner, team, description and status (`active`, `retired`).
- **No new MCP tool here.** Adding one changes `tools/list`, which contract file 17 pins for Java parity. Per-agent API keys come with organisation keys (50c).
- **Critical path:** not involved; ingestion is unchanged.

### 3. Database changes
```sql
-- Registered agents per tenant (milestone 50b). See pkg/agents.
CREATE TABLE IF NOT EXISTS agents (
    tenant_id    TEXT NOT NULL DEFAULT 'default',
    name         TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    owner        TEXT NOT NULL DEFAULT '',
    team         TEXT NOT NULL DEFAULT '',
    description  TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','retired')),
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, name)
);
CREATE INDEX IF NOT EXISTS events_agent_idx ON events (tenant_id, agent_name, created_at DESC) WHERE agent_name IS NOT NULL;
```
- **Java:** nothing.
- The `events` index blocks writes while it builds; follow 49a's guideline (concurrent step or a quiet period).

### 4. APIs (Go)
| Method and path | Auth | Request | Answers |
|---|---|---|---|
| `GET /api/agents` | key | | 200 `{agents:[{name, registered, displayName, owner, team, status, lastSeenAt, steps24h, failures24h, worstClass24h}]}` |
| `GET /api/agents/{name}` | key | | 200; 404 neither registered nor seen |
| `PUT /api/agents/{name}` | admin, CSRF | `{displayName?, owner?, team?, description?, status?}` | 201 created; 200 updated; 400 naming the field (name rules as in `/api/events`); 403 |
| `DELETE /api/agents/{name}` | admin, CSRF | | 204; 404; 403 |

### 5. Folder changes
- New `pkg/agents` (store interface, memory and PostgreSQL implementations, contract test, README); `pkg/server`; `pkg/db/migrate.go`.
- `apps/web`: an "Agents" tab on the Traces screen, with demo data.
- Contract: `NN-agents.json`, marked Go-only.
- Docs: `architecture.md` (feature 43 built), record, CHANGELOG.

### 6. Risks
- **The grouped query growing with events.** Mitigation: the partial index, and a 24-hour window for counts; last seen comes from the index.
- **The registry being mistaken for access control.** Mitigation: the docs and UI say it is descriptive; keys come in 50c.

### 7. Tests
- **Unit:** validation; merging registered and discovered agents.
- **Integration:** the store contract and the grouped query on PostgreSQL with tenant isolation.
- **Contract:** `NN-agents.json`.
- **Critical path:** an unregistered agent's step that a rule makes critical is delivered inline as before.

### 8. Acceptance criteria
- [ ] Agents seen in traces appear without registration, registering adds the owner and team, and ingestion behaviour is unchanged.

---

## Phase 50c: hosted tenancy foundation (Go; Java refusal)

### 1. Goals
- Organisations exist. Each one owns its tenants and API keys, and two organisations can use the same tenant name without ever meeting.
- Self-hosted deployments gain named, revocable and optionally tenant-scoped API keys.

### 2. Architecture decisions
- **Model [D3]: organisation, then tenants.** One `tenant_id` column stays the only filter everywhere.
  - `orgs` is the billing and access boundary.
  - `tenants` maps `(org_id, external_id)` to an internal id, and the internal id is what every `tenant_id` column holds.
  - Organisation `default` maps ids to themselves (internal id equals external id), so every existing row and the implicit tenants of 40 keep working.
  - Hosted organisations get internal ids of `~` followed by 26 random base32 characters. A `~` id can never equal a valid external id, which must start with a letter or digit, and never equals `default`.
- **Where mapping happens:** the services behind `/v1` resolve (the key's organisation, `tenantId`) to the internal id once per request, cached and refreshed as in 48c. Handlers still decode, call one method and encode.
- **Implicit tenants for hosted organisations.** A tenant is created on first use for the calling organisation (`INSERT … ON CONFLICT (org_id, external_id) DO NOTHING`, then read).
- **Keys:**
  - `API_KEY` from the environment stays the operator key, for organisation `default` and all its tenants.
  - Organisation keys are `ak_<prefix>_<secret>`. Only the SHA-256 is stored, the key is shown once, and lookup is by hash.
  - A key may be limited to one tenant.
  - `last_used_at` is written at most once a minute.
  - A key naming another organisation's tenant gets 404, the same as an unknown id.
- **`HOSTED_MODE=off|on`** (default off). While off, hosted organisations can't be created, and behaviour is identical to today apart from the new key management.
- **Java [D4]:** refuses to start when `orgs` holds any organisation other than `default`, with the message "this database serves hosted organisations; the Java service serves single-workspace deployments". A Java test covers it. Java needs nothing else.
- **Critical path:** `/v1/notify` for a hosted tenant runs the same pipeline. The deployment's locked critical rules come first, then the tenant's. Tests prove a hosted tenant's critical event is delivered inline.

### 3. Database changes
```sql
-- Organisations, their tenants and API keys (milestone 50c). See pkg/orgs.
CREATE TABLE IF NOT EXISTS orgs (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended','deleted')),
    plan       TEXT NOT NULL DEFAULT 'free',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO orgs (id, name) VALUES ('default', 'This deployment') ON CONFLICT (id) DO NOTHING;
CREATE TABLE IF NOT EXISTS tenants (
    id          TEXT PRIMARY KEY,
    org_id      TEXT NOT NULL REFERENCES orgs(id),
    external_id TEXT NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('console','app')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (org_id, external_id)
);
CREATE TABLE IF NOT EXISTS api_keys (
    id           TEXT PRIMARY KEY,
    org_id       TEXT NOT NULL REFERENCES orgs(id),
    name         TEXT NOT NULL DEFAULT '',
    prefix       TEXT NOT NULL,
    key_hash     TEXT NOT NULL UNIQUE,
    tenant_id    TEXT NOT NULL DEFAULT '',
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS api_keys_org_idx ON api_keys (org_id, created_at DESC);
```
For organisation `default`, tenants stay implicit, with no rows required. **Java:** only the start-up refusal.

### 4. APIs (Go)
| Method and path | Auth | Request | Answers |
|---|---|---|---|
| `POST /api/orgs` | operator (env key or `default` admin) | `{name}` | 201 `{id}`; 400; 403; 409 `hosted mode is off` |
| `GET /api/orgs` | operator | | 200 `{orgs:[…]}`; 403 |
| `PATCH /api/orgs/{id}` | operator | `{name?, status?}` | 200; 400; 403; 404 |
| `POST /api/orgs/{id}/keys` | operator, or that organisation's admin (50d) | `{name, tenantId?}` | 201 `{id, prefix, key}` (key shown once); 400; 403; 404 |
| `GET /api/orgs/{id}/keys` | same | | 200 (no secrets); 403; 404 |
| `DELETE /api/orgs/{id}/keys/{keyId}` | same | | 204 (revoked); 403; 404 |
| Every `/v1/` route (changed) | organisation key or env key | unchanged | adds 401 for a revoked key; a tenant of another organisation is 404 |

### 5. Folder changes
- New `pkg/orgs` (organisations, tenant registry, keys; memory and PostgreSQL; contract test; README).
- `pkg/server` (auth middleware resolves the key to an organisation; `/v1` services resolve tenants), `pkg/config` (`HOSTED_MODE`), `pkg/db/migrate.go`.
- Java: the start-up check, plus a test.
- Docs: `architecture.md` (tenancy model), `app-integration.md` (organisation keys), `deployment.md`, `implementation-sync.md`, record, CHANGELOG.

### 6. Risks
- **A key or tenant leak across organisations.** Mitigation: two organisations using the same external tenant id get separate data (isolation tests on every `/v1` route), and another organisation's tenant answers 404.
- **Key theft from the database.** Mitigation: hashes only, the key shown once, revocation.
- **Java on a hosted database.** Mitigation: the refusal and its test.
- **One shared Slack bot and workspace (from 40d-2).** `contacts.slackUserId` is app-supplied and unverified, so on a hosted service an app could make the shared bot DM any member of the operator's workspace. Mitigation: a per-tenant bot or workspace binding (and verification of the id) before hosted multi-tenant use; see the 40d-2 known limits in `milestone-40.md`.

### 7. Tests
- **Unit:** the id mapping (identity for `default`, generated for hosted, never a valid external id); key creation, lookup, revocation and scope; `HOSTED_MODE` off.
- **Integration:** `pkg/orgs` contract on PostgreSQL; two-organisation isolation across `/v1` contacts, rules and notify, seen to fail without the mapping.
- **Contract:** the existing files unchanged; `NN-org-keys.json`, Go-only.
- **Critical path:** a hosted tenant's critical `/v1/notify` is delivered inline to its contacts; the locked critical rule wins over a tenant rule.

### 8. Acceptance criteria
- [ ] Two hosted organisations both use tenant `tenant_dev` with no shared data.
- [ ] A revoked key fails at once.
- [ ] Java refuses a hosted database, and self-hosted behaviour is unchanged.

---

## Phase 50d: workspace console, reads (Go)

### 1. Goals
- Members of a hosted organisation sign in and see only their workspace's events, inbox, traces, analytics, digests, deliveries and audit log (closes F13 for hosted).

### 2. Architecture decisions
- **Memberships.** A person belongs to one organisation for now; the table allows several later.
  - In self-hosted mode membership is implicit (`default`), so there is no backfill and Java needs no change.
  - A hosted organisation's people have `users.role = 'member'` and are never in `default`. Operator-admin checks require the `default` tenant as well as `users.role = 'admin'` (tested).
- **The principal carries its tenant.** At sign-in the session row records the organisation's console tenant. The env key maps to `default`, and an organisation key maps to that organisation's console tenant. Every Go console read takes the tenant from the principal, replacing the `'default'` literal of 40a-3.
- **`audit_log` gains a tenant**, so a hosted admin sees only their own audit entries.
- **Writes for hosted workspaces wait until 50f.** Until then they answer 403 `not available for hosted workspaces yet`. Hosted mode isn't launched before 50h.
- **Critical path:** reads only.

### 3. Database changes
```sql
-- Workspace membership and the session's workspace (milestone 50d). See pkg/orgs and pkg/auth.
CREATE TABLE IF NOT EXISTS memberships (
    org_id     TEXT NOT NULL REFERENCES orgs(id),
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('admin','member')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (org_id, user_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS memberships_one_org_idx ON memberships (user_id);
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default';
ALTER TABLE audit_log ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default';
CREATE INDEX IF NOT EXISTS audit_log_tenant_idx ON audit_log (tenant_id, at DESC);
```
**Java:** nothing. Its session and audit inserts write `default`, which is correct for self-hosted.

### 4. APIs (Go)
No new routes. Every console read route (`/events`, `/api/notifications…`, `/api/traces…`, `/api/analytics`, `/api/activity`, `/api/digests`, `/api/deliveries`, `/api/audit`, `/api/stream` on channel `stream:<tenant>`) answers for the principal's tenant. Another workspace's id answers 404. Hosted writes answer 403 until 50f.

### 5. Folder changes
`pkg/event`, `pkg/inbox`, `pkg/insights`, `pkg/traces`, `pkg/attention` (digest store), `pkg/delivery` (list and counts), `pkg/auth` (session tenant), `pkg/stream`, `pkg/server`; the 40a-3 isolation test extended to two organisations; docs: `architecture.md`, record, CHANGELOG.

### 6. Risks
- **A missed literal leaking rows.** Mitigation: a grep-based test that fails on `tenant_id = 'default'` outside the allow-listed exceptions (retention, duplicate check, SMS cap), plus the two-organisation isolation test.
- **Privilege mix-up between hosted admins and operators.** Mitigation: the explicit operator check and its test.

### 7. Tests
- **Unit:** principal tenant resolution for session, env key and organisation key; the operator check.
- **Integration:** every console read with two organisations, using plain-SQL inserts, seen to fail without the parameter.
- **Contract:** the existing files, unchanged in self-hosted mode.
- **Critical path:** the invariant suites unchanged (reads only).

### 8. Acceptance criteria
- [ ] A hosted member sees only their workspace on every console screen.
- [ ] Self-hosted is unchanged, and Java's suite passes on the migrated database.

---

## Phase 50e: channels and secrets per workspace (Go)

### 1. Goals
- Each hosted workspace has its own Slack, Teams, email and SMS targets, its own Slack app install and its own GitHub webhook secret, stored encrypted.

### 2. Architecture decisions
- **`pkg/secrets`:** a `Sealer` (`Seal`, `Open`, with a key id) using AES-256-GCM. The key comes from `SECRETS_ENCRYPTION_KEY`, and the optional `SECRETS_ENCRYPTION_KEY_PREVIOUS` supports rotation (re-sealed on write) **[D7]**. KMS can come later behind the same interface.
- **Targets per tenant.** The dispatcher and the inline critical delivery resolve targets by the event's tenant.
  - `default` keeps the environment variables (an attempt to change them through the API answers 409).
  - Hosted tenants read `tenant_channels`.
  - The SSRF guard and host allow-list still apply.
- **Slack app install per workspace** (deferred from 40): OAuth v2 with a sealed state cookie, as for single sign-on. The bot token is stored sealed. **[owner-only: a distributable Slack app, its client id and secret.]**
- **GitHub webhooks per workspace:** `POST /webhooks/github/{webhookId}`, verified with that workspace's sealed secret. The route label is the template; the id never appears in metrics or logs.
- **Critical path:** a hosted workspace's critical event goes inline to all of its configured channels. If it has none, or a secret cannot be opened, delivery fails loudly with a 5xx so the sender retries. It is never recorded as sent.

### 3. Database changes
```sql
-- Delivery targets and webhook secrets per workspace, sealed (milestone 50e). See pkg/secrets and pkg/delivery.
CREATE TABLE IF NOT EXISTS tenant_channels (
    tenant_id  TEXT NOT NULL,
    channel    TEXT NOT NULL CHECK (channel IN ('email','slack','teams','sms','slack_bot')),
    sealed     TEXT NOT NULL,
    key_id     TEXT NOT NULL,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, channel)
);
CREATE TABLE IF NOT EXISTS tenant_webhooks (
    id         TEXT PRIMARY KEY,
    tenant_id  TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('github')),
    sealed     TEXT NOT NULL,
    key_id     TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS tenant_webhooks_tenant_idx ON tenant_webhooks (tenant_id);
```
**Java:** nothing (never on a hosted database).

### 4. APIs (Go)
| Method and path | Auth | Request | Answers |
|---|---|---|---|
| `GET /api/channels` (changed) | key | | 200 for the principal's workspace, masked |
| `PUT /api/channels/{id}` | workspace admin, CSRF | `{config}` per channel | 200 masked; 400 naming the field (allow-list, https, number format); 403; 409 `set in the environment for this workspace` (tenant `default`) |
| `DELETE /api/channels/{id}` | workspace admin | | 204; 404; 409 for `default` |
| `GET /api/integrations/slack/install` | workspace admin | | 302 to Slack; 503 `Slack install is not configured` |
| `GET /api/integrations/slack/callback` | public (sealed state) | `?code=&state=` | 302 to the console with `slack=connected|failed` |
| `POST /api/integrations/github/webhooks` | workspace admin | | 201 `{url, secret}` (secret shown once); 403 |
| `POST /webhooks/github/{webhookId}` | HMAC with the workspace secret | GitHub body | 202 or 200 `duplicate` as today; 401 bad signature; 404 unknown id |

### 5. Folder changes
- New `pkg/secrets`; `pkg/delivery` (targets per tenant), `pkg/channels`, `pkg/integrations` (Slack OAuth), `pkg/server` (routes, route labels, webhook verification), `pkg/config`, `pkg/db/migrate.go`.
- Docs: `deployment.md` (key generation and rotation), `runbook.md` ("a workspace's secret cannot be opened"), record, CHANGELOG.

### 6. Risks
- **Key loss making every secret unreadable.** Mitigation: the rotation procedure, a startup check that opens one canary value, and the runbook.
- **SSRF through a workspace's targets.** Mitigation: the same guarded client and allow-list as today.
- **Webhook ids in logs.** Mitigation: route templates, and a log-capture test.

### 7. Tests
- **Unit:** seal, open and rotation; masked output; per-tenant target resolution; Slack OAuth with a fake Slack; webhook verification per workspace.
- **Integration:** the stores on PostgreSQL with two-workspace isolation.
- **Contract:** the existing files unchanged; `44-workspace-channels.json`, Go-only.
- **Critical path:** a hosted critical event goes to that workspace's channels only; with no channel, or an unopenable secret, the answer is a 5xx and nothing is recorded as sent.

### 8. Acceptance criteria
- [ ] Two hosted workspaces deliver to their own Slack, never each other's.
- [ ] Secrets are unreadable in the database dump, and rotation works.

---

## Phase 50f: workspace console, writes (Go)

### 1. Goals
- Hosted workspaces edit their own rules, preferences, overrides, feedback and learning, and get their own digests and schedules.

### 2. Architecture decisions
- **Rules:** `policy_rules` gains `tenant_id`, and Go replaces one tenant's rows (`DELETE … WHERE tenant_id = $1`). Java's whole-table replace only ever runs on self-hosted databases, where every row is `default`. The deployment's locked critical rules always run first and can't be changed by a workspace. An engine per tenant is cached (least recently used, with a cap) and refreshed as in 48c.
- **Workspace preferences for hosted tenants** use `tenant_preferences` with an empty user (47f's table, created here if 47f was skipped). `preferences` (id 1) stays for `default`.
- **Overrides and learning** use tenant-prefixed scope keys and ids (`t:<tenant>|…`, the 40 decision), so they never collide with console keys.
- **Learning runs:** `learning_runs.tenant_id` is added. The existing unique index (one running run in the database) stays: one run at a time across workspaces, which is acceptable because runs are short.
- **Schedules:** 48d leases per tenant (`digest:<tenant>`, `learning:<tenant>`).
- **Critical path:** workspace rules can't remove, shadow or unlock locked critical rules; preferences and overrides never touch critical events (existing guards, retested per tenant).

### 3. Database changes
```sql
-- Console rules and learning runs per workspace (milestone 50f). See pkg/rules and pkg/learning.
ALTER TABLE policy_rules ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default';
CREATE INDEX IF NOT EXISTS policy_rules_tenant_idx ON policy_rules (tenant_id, position);
ALTER TABLE learning_runs ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT 'default';
```
`tenant_preferences` comes from 47f; if 47f was skipped, the same statement is added here. **Java:** nothing; its rows are `default`.

### 4. APIs (Go)
No new routes. `/api/rules…`, `/api/preferences`, `/api/overrides…`, `/feedback`, `/api/learning/…` and `POST /api/digests/generate` act on the principal's workspace. Another workspace's ids answer 404, and the 403 from 50d goes away.

### 5. Folder changes
`pkg/rules`, `pkg/policy` (engine per tenant), `pkg/preferences`, `pkg/overrides`, `pkg/feedback`, `pkg/learning`, `pkg/attention`, `pkg/schedule`, `pkg/server`, `pkg/db/migrate.go`; the isolation test extended; docs: record, CHANGELOG.

### 6. Risks
- **Engine memory with many tenants.** Mitigation: an LRU cap and lazy loading; measured with 49f's load generator.
- **A console edit deleting another workspace's rules.** Mitigation: the tenant-scoped delete, and a test that a `default` edit leaves hosted rules in place and the reverse.

### 7. Tests
- **Unit:** the per-tenant engine; locked rules first for every tenant; prefixed keys.
- **Integration:** every write path with two workspaces, seen to fail without the filter.
- **Contract:** the existing files unchanged in self-hosted mode.
- **Critical path:** a workspace rule that would make a security advisory `background` is shadowed by the locked critical rule, and the event is delivered inline.

### 8. Acceptance criteria
- [ ] Two hosted workspaces edit rules, preferences and overrides independently.
- [ ] Self-hosted Go and Java behave as before.

---

## Phase 50g: organisation lifecycle, usage metering and soft plan limits (Go)

### 1. Goals
- Hosted organisations can be invited, can export their data and can be deleted.
- Usage is metered per month, and plan limits apply without ever touching critical events.

### 2. Architecture decisions
- **Invite-only at first [D9]:** the operator creates an organisation and invites its first admin through 47a's token machinery (`purpose = 'invite'`, already allowed). An email that already has an account elsewhere is refused (409, one organisation per person for now).
- **Export:** `GET /api/org/export` streams NDJSON of events, rules, preferences, overrides, feedback, digests and contacts. It is admin only, one per hour and audited, and addresses are never logged.
- **Deletion:** the organisation moves to `deleted`, its keys are revoked and its sessions ended. After a grace period (7 days, D9), a leased purge job deletes its rows in batches. The operator can restore within the grace period.
- **Metering:** counts of events, deliveries, SMS and model calls per tenant per month. They are batched in memory per replica and flushed every 10 seconds with an additive upsert; up to 10 seconds of counts can be lost in a crash (D6).
- **Soft limits [D6]**, a deterministic Layer 1 step after classification, for standard and background events only:
  - over the monthly event quota: the decision becomes `digest` with the reason "plan limit reached; held for the digest";
  - over the SMS quota: SMS is left out for non-critical events;
  - over the model-call quota: the heuristic answers.
  Ingestion is never refused for quota (floods are handled by milestone 45's limits), and critical events are counted but never limited. Plans are named constants in code; prices are the owner's.

### 3. Database changes
```sql
-- Monthly usage per workspace (milestone 50g). See pkg/usage.
CREATE TABLE IF NOT EXISTS usage_counters (
    tenant_id TEXT NOT NULL,
    period    DATE NOT NULL,
    metric    TEXT NOT NULL CHECK (metric IN ('events','deliveries','sms','model_calls')),
    count     BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, period, metric)
);
ALTER TABLE orgs ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;
```
**Java:** nothing.

### 4. APIs (Go)
| Method and path | Auth | Request | Answers |
|---|---|---|---|
| `POST /api/org/invites` | organisation admin or operator, CSRF | `{email, role}` | 202 `{status:"invited"}`; 400; 403; 409 already in another organisation; 429 |
| `POST /api/auth/invite/accept` | public | `{token, name, password}` | 201 with a session; 400 `this link is invalid or has expired`; 413; 429 |
| `GET /api/org/export` | organisation admin | | 200 NDJSON stream; 403; 429 |
| `DELETE /api/org` | organisation admin (password re-entered) or operator | `{password}` | 202 `{deleteAfter}`; 400; 403 |
| `POST /api/orgs/{id}/restore` | operator | | 200; 404; 409 past the grace period |
| `GET /api/org/usage?period=YYYY-MM` | organisation member | | 200 `{period, metrics, limits}`; 400 |
| `GET /api/orgs/{id}/usage` | operator | | 200; 404 |

### 5. Folder changes
New `pkg/usage` (counter, flusher, limits), `pkg/orgs` (lifecycle, purge), `pkg/pipeline` (the soft-limit step), `pkg/auth` (invites), `pkg/server`; docs: `deployment.md` (hosted operations), `runbook.md`, record, CHANGELOG.

### 6. Risks
- **A limit hiding an alert.** Mitigation: the step runs only for standard and background events after classification; critical bypass is tested; held events go to the digest instead of being dropped.
- **Purge deleting the wrong rows.** Mitigation: deletes by the organisation's internal tenant ids only, a dry-run count first, and the grace period.
- **Counter contention.** Mitigation: in-memory batching and periodic upserts.

### 7. Tests
- **Unit:** invite flow; export contents; purge selection; counters; each soft limit.
- **Integration:** purge on PostgreSQL with two organisations (only one affected); counter upserts from two replicas add up.
- **Contract:** `45-org-lifecycle.json`, Go-only.
- **Critical path:** an organisation over every quota still gets its critical events delivered inline, and critical events are never held, dropped or sent to the heuristic for quota reasons.

### 8. Acceptance criteria
- [ ] An invited admin signs up, exports, and deletes the organisation, and its rows are gone after the grace period while others are untouched.
- [ ] Usage matches a hand-counted fixture.

---

## Phase 50h: billing provider (Go)

### 1. Goals
- Hosted organisations pay for a plan through a payment provider, and the plan in the database follows the provider's state.

### 2. Architecture decisions
- **`BillingProvider` interface:** `Checkout(ctx, org, plan) (url)`, `Portal(ctx, org) (url)`, `ParseWebhook(ctx, body, headers) (Event, error)` with the signature checked. Written in plain HTTP (no SDK), like Novu and SNS. The provider is chosen in D5.
- **Webhooks** are idempotent on the provider's event id (`billing_events`). They update the plan, status and period end, and limits follow (50g).
- **Payment state never stops critical delivery.** `past_due` falls back to the free limits after a grace period. Suspension is only a manual operator action with notice (D5).
- **Flat plans first;** metered billing later.

### 3. Database changes
```sql
-- Billing state per organisation (milestone 50h). See pkg/billing.
CREATE TABLE IF NOT EXISTS billing_accounts (
    org_id             TEXT PRIMARY KEY REFERENCES orgs(id),
    provider           TEXT NOT NULL,
    customer_ref       TEXT NOT NULL DEFAULT '',
    subscription_ref   TEXT NOT NULL DEFAULT '',
    plan               TEXT NOT NULL DEFAULT 'free',
    status             TEXT NOT NULL DEFAULT 'none' CHECK (status IN ('none','trialing','active','past_due','canceled')),
    current_period_end TIMESTAMPTZ,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS billing_events (
    id          TEXT PRIMARY KEY,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```
**Java:** nothing.

### 4. APIs (Go)
| Method and path | Auth | Request | Answers |
|---|---|---|---|
| `POST /api/billing/checkout` | organisation admin, CSRF | `{plan}` | 200 `{url}`; 400 unknown plan; 403; 503 `billing is not configured` |
| `POST /api/billing/portal` | organisation admin, CSRF | | 200 `{url}`; 403; 409 no customer yet; 503 |
| `GET /api/billing` | organisation admin | | 200 `{plan, status, currentPeriodEnd}`; 403 |
| `POST /webhooks/billing` | provider signature | provider body | 200 (also for a repeated event id); 400 malformed; 401 bad signature; 503 not configured |

### 5. Folder changes
New `pkg/billing` (interface, the chosen provider, store, README), `pkg/server`, `pkg/config` (provider keys, as secrets); console Billing screen; docs: `deployment.md`, `runbook.md` ("webhook failing"), record, CHANGELOG.

### 6. Risks
- **Forged webhooks.** Mitigation: signature and timestamp checks, idempotency, and the provider's IPs not trusted alone.
- **Losing a webhook.** Mitigation: the provider retries, plus a nightly reconcile reading the subscription state.
- **Tax and legal.** Mitigation: D5; a merchant of record takes on sales tax and VAT **[owner-only: legal]**.

### 7. Tests
- **Unit:** signature verification with the provider's documented test vectors; state transitions; idempotency.
- **Integration:** the store on PostgreSQL; the provider's test mode **[owner-only: test account]** in a `live` test.
- **Contract:** `NN-billing.json`, Go-only (refusals and the webhook's 401 and 400).
- **Critical path:** an organisation that is `past_due` or `canceled` still gets its critical events delivered inline.

### 8. Acceptance criteria
- [ ] In the provider's test mode, checkout changes the plan, cancellation returns it to free, and critical delivery is unaffected throughout.

---

## Open questions and decisions for the owner
| # | Question | Recommendation |
|---|---|---|
| D1 | Replay means a dry run of decisions on stored events, plus an optional bulk retry of dead letters, never re-sending delivered messages? | Yes |
| D2 | The agent registry is descriptive and never gates ingestion? | Yes |
| D3 | Hosted model: organisation with tenants, internal tenant ids (`~…`) for hosted organisations and identity ids for `default` (recommended), or one level where a workspace is a tenant with first-come ids (simpler, but two customers can't both use one tenant name)? | Organisation with tenants |
| D4 | Hosted is Go-only, with Java the single-workspace self-hosted implementation that refuses hosted databases? This departs from "Java stays at parity" for hosted features only. | Yes |
| D5 | Billing provider: Stripe (you handle tax, optionally with Stripe Tax) or a merchant of record (Paddle, Lemon Squeezy)? And what happens on non-payment (fall back to free limits, manual suspension only)? **[owner-only: account, pricing, legal]** | Merchant of record; free limits; manual suspension |
| D6 | Soft plan limits that never refuse ingestion or touch critical events, and accepting up to 10 s of usage counts lost in a crash? | Yes |
| D7 | Secrets at rest: an AES-GCM key from the environment now, KMS later behind the interface? | Yes |
| D8 | Hosted launch prerequisites: AWS production (49j), terms, privacy policy, data processing agreement, data residency, pricing page **[owner-only]** | |
| D9 | Invite-only hosted organisations first (self-serve sign-up after billing), and a 7-day deletion grace period? | Yes |
| Q10 | Should per-agent API keys (one key per agent within a tenant) come in 50c, or later? | Later, by demand |
| Q11 | A fair dispatcher claim across tenants, so one workspace's backlog can't delay another's standard deliveries? Not planned here; milestone 45's inbound limits per organisation reduce the risk. | Measure in 49f first |

---

## Owner decisions (2026-12-05)
All recommendations in the open questions above were accepted, with these explicit choices.

- **Accepted as recommended:** D1 replay is a dry run of decisions plus an optional bulk retry of dead letters, never re-sending delivered messages; D2 the agent registry is descriptive and never gates ingestion; D3 organisation containing tenants; D4 hosted features are Go only, Java stays the single-workspace self-hosted implementation; D5 a merchant of record (Paddle or Lemon Squeezy), soft downgrade to free limits, manual suspension; D6 soft plan limits that never refuse ingestion or touch critical events; D7 AES-GCM key from the environment now, KMS later; D8 the launch prerequisites (AWS production, terms, privacy policy, data processing agreement, data residency, pricing page) are the owner's; D9 invite-only organisations first, 7-day deletion grace period; Q10 per-agent keys later; Q11 measure cross-tenant dispatcher fairness in 49f first.

## Owner decisions (2026-12-29): MVP path
The owner wants people to sign up and use the hosted service with their own data now. These choices change the plan for the MVP path.

- **Open sign-up, not invite-only.** This replaces D9 for the MVP. Anyone can sign up. A setting limits the number of accounts (default 100). The owner can change it.
- **Sign-in with Google.** Sign-up and sign-in use the existing OIDC support with the owner's own Google OAuth client. The service accepts only an email that Google verified.
- **Alerts in the app only.** For a hosted workspace, the MVP sends alerts to the in-app inbox only, and urgent alerts too. The inbox is the critical channel for a hosted workspace. Slack and email for each workspace come later (50e).
- **Deployment rules, read-only.** A new workspace uses the rules of the deployment. The locked critical rules come first. A workspace cannot change rules in the MVP.
- **Order.** Four pull requests: 50c-lite (workspaces and keys), 50d (reads for the workspace of the caller), sign-up (50d and 50g), then inbox actions and the pipeline for a hosted workspace (50f). See the record in [milestone-50.md](milestone-50.md).
- **Live service.** A deploy or a migration of the live service is the owner's step. The agent asks first.

