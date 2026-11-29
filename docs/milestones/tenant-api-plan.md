# Milestone 40 plan: tenant notification API for app integrations (Taskify)

Status: **approved by the owner on 2026-11-23 ("start the implementation phase wise"). Building now; progress is in [milestone-40.md](milestone-40.md).** Build order: 40a, 40b, 40c, 40d, stopping after each slice for review. Slice 40a is built in five phases (40a-1 to 40a-5), each committed and reviewed before the next; the isolation work comes before `/v1/notify`. See the record.

Source: Taskify's blockers document (option B, decided by the owner on 2026-11-22). It asks AgentPulse to add R1 to R9: tenants, a per-recipient `/notify` that goes through the attention pipeline, signed action callbacks, per-user feedback, a per-tenant rules API, learning suggestions an app can submit, feedback analytics, a per-user in-app feed, and `/healthz`.

## What exists today
- One workspace per deployment. Rules, preferences, budget, digests, overrides, feedback and learning are workspace-wide. Personal preferences exist only for people signed in to AgentPulse.
- `POST /notify` is a plain send (`agent`, `title`, `message`, email and Slack/Teams webhook targets). It skips rules, dedup, budget and digest, and stores no event.
- The attention pipeline (`pipeline.Handle`) runs only for `/webhooks/github` and `POST /api/events`. Channel targets are set on the server; rules pick channels (`then.channels`), never people.
- Slack and Teams are incoming webhooks, which can't send a direct message to one person. Novu (`pkg/delivery/novu.go`) is a provider with one workflow and no subscriber per person.
- Learning: suggestions generated from feedback (`/api/learning/suggestions`, apply or dismiss) and score adjustments of at most ±20 per source and event type (`/api/learning/adjustments`, milestone 38b).
- **The Java service shares the Go-owned schema.** Its SQL relies on these keys: `events(id)`, `delivery_jobs(event_id, channel)`, `overrides(scope_key)`, `learning_adjustments(id)`, `learning_suggestions(id)` and the partial unique index on `learning_runs(status)`. It writes `events`, `delivery_jobs`, `digests`, `feedback`, `overrides`, `policy_rules`, the learning tables, `users`, `sessions` and `audit_log`. It doesn't write the preferences tables.

## Owner decisions (2026-11-22)
1. **Numbering:** this is milestone 40, built as slices 40a to 40d. Today's milestones 40 to 49 become 41 to 50. Their scopes are updated where this milestone delivers part of them: per-person delivery (old 46, new 47) and multi-tenancy (old 49, new 50). The roadmap and the other living documents are renumbered in 40a's commit. Archived records are left as written.
2. **Go only,** provided the 40a migrations don't break Java's reads, writes or key assumptions when both services share a database. How that's guaranteed is under "Java on a shared database" below.
3. **Tenant rules may set `critical`,** but only with at least one non-empty match condition. No catch-all critical rule is accepted.
4. **Slack bot token in 40d.** See the Slack decision below for single workspace versus per tenant.

## Guardrails
1. **The sacred invariant holds.** `priorityHint: critical` and `payload.bypassDigest` are inputs to rules, never a verdict. Only a rule can make an event critical. A critical event is never merged, budgeted, held for a digest or delayed, and it never reaches AI.
2. **Tenants can't see each other.** Each tenant's rules, preferences, budget, digest, feedback, learning, feed and contacts are filtered by `tenant_id` in the repository layer. Every read path has a test that one tenant can't read another's data. That includes the Java read paths on a shared database.
3. **Nothing changes for existing users.** The console, `/webhooks/github`, `/api/events`, today's `/notify` and `/feedback`, and every existing contract file keep working unchanged as tenant `default`.
4. **No secret, token or address leaves through logs, spans or errors.** That covers callback secrets, action tokens (including the token in the action URL path) and contact addresses.

## 1. Goals (four slices, each a runnable system, stopping for review after each)
- **40a (R1, R2, R5, R9 and auth):** tenants, a contacts directory, the per-recipient pipeline `/v1/notify`, the per-tenant rules API with `matchAny`, `/healthz` and Bearer auth. Taskify can send a notification for one user and it's decided and delivered by email and in-app, or held for that user's digest.
- **40b (R3, R4):** signed action links in every message, the signed callback to Taskify, and per-user feedback. A click on "Mark done" in an email reaches Taskify as a signed `complete`.
- **40c (R6, R7):** app-submitted learning suggestions (stored next to the 38b adjustments, approved by an admin) and feedback analytics by event type and label. Unblocks Taskify's M11.
- **40d (R8, plus Slack per person):** the per-user in-app feed, and Slack direct messages to one person through a Slack bot token. Unblocks Taskify's M14-06.

## 2. Architecture decisions
> **Changed while building 40a-2** (details in [milestone-40.md](milestone-40.md#changes-from-the-plan)): tenant rules are their own type in a new `tenant_rules` table, not `policy.Rule` rows in `policy_rules`; they have `matchAny` only (no `when`), in Taskify's `{eventTypes, payloadMatch}` shape. Where the text below or section 3 says otherwise, the record is current.
- **Tenancy as a column, not a database per tenant.** A `tenant_id TEXT NOT NULL DEFAULT 'default'` column on events, policy rules, overrides, feedback, digests, learning suggestions and adjustments, and delivery jobs. Everything existing becomes tenant `default`. Repositories take the tenant as an explicit parameter (no tenant in `ctx`, no global state), so a missed filter fails a test.
- **Tenant ids are validated strictly, never rewritten.** `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`, compared case-sensitively. There's no trimming or case folding, so one id can never become two tenants, and anything else gets a 400. `default` (in any letter case) is refused on every `/v1/` endpoint, so an app can't read or write the console's workspace.
- **Tenants are implicit.** A tenant exists once something is sent for it. Today's single service API key may act for any tenant: the app is a trusted backend, and per-tenant keys belong to milestone 50 (hosted product).
- **The new `/notify` is the attention pipeline with a recipient.** A notification becomes an `event.Event` with `source` (default `taskify`), `tenant_id`, `recipient_id`, title, body and payload, and goes through `pipeline.Handle`. Dedup, budget, quiet hours, preferences, digest and overrides are keyed on `(tenantId, userId)`. No second pipeline is built.
- **Id mapping.** The `idempotencyKey` (up to 320 printable ASCII characters) is stored as given, unique per tenant. The event id is `n-` plus the first 32 hex characters of `SHA-256(tenantId + "\x00" + idempotencyKey)`. Neither part can contain a NUL byte (the tenant id pattern and the printable-ASCII rule both exclude it), so no two `(tenant, key)` pairs produce the same input. The id fits the existing event id rules.
- **Rule order.** The workspace's **locked critical rules are evaluated first**, then the tenant's own rules in their order, then the default (`standard`). The workspace's unlocked rules don't apply to tenant events. So a tenant rule can never shadow a locked critical rule.
- **Per-tenant rules.** These are the existing `policy.Rule` with a `tenant_id` and a new optional `matchAny` (a list of conditions, where any one may match). The existing all-of `when` is unchanged. Tenant rules may set `attentionClass`, including `critical`, but a critical rule must have **at least one non-empty condition in every `matchAny` entry**. An empty entry, or one whose only patterns are `*`, matches everything and is refused for critical rules (400). `adaptive` stays forbidden on critical rules.
- **Channels.** A request's `channels` is the most that may be used, and a rule's `channels` narrows it further. A critical decision overrides both and uses every channel that person can be reached on, inline. `digest` alone means "hold for this person's digest" unless the event is critical. `in_app` sets `events.in_app = true` and stores the item for the person's feed (40d reads it; 40a already writes it).
- **`bypassDigest` and `priorityHint`.** `bypassDigest: true` means the event is never classed `background`, so it's never held for the digest. The budget and quiet hours still apply, and it never makes an event critical. `priorityHint` is stored and matchable (`payloadMatch` on `priorityHint`); a tenant rule decides what it means.
- **Reaching a person.** A contacts directory: `PUT /v1/tenants/{tenantId}/users/{userId}/contact` with `{email, slackUserId, phone}`. **PUT replaces the whole contact:** a field that is `null` or missing is cleared, and a contact with all three empty is deleted. A repeated PUT with the same body is a no-op, so Taskify's outbox retries are safe. Formats, agreed with Taskify so a contact Taskify accepts is never refused here:
  - `email`: a plain address of at most 254 characters, with no display name. It must parse with Go's `net/mail.ParseAddress` to exactly the address that was sent.
  - `slackUserId`: `^[UW][A-Z0-9]+$`, at most 32 characters.
  - `phone`: E.164, `^\+[1-9][0-9]{1,14}$`.

  One bad field refuses the whole PUT with a 400 naming the field; nothing is half-saved. Addresses are looked up at send time and never copied into delivery jobs (the planned per-person delivery decision, old milestone 46). A user with no contact gets `in_app` and `digest` only, and the decision says so.
- **Action links (R3).**
  - **Public base URL:** a new setting `ACTIONS_PUBLIC_BASE_URL` (https, validated at start). Links are `{ACTIONS_PUBLIC_BASE_URL}/v1/actions/{token}`. When it's unset, messages carry no action buttons (only `view`), and that is logged once at start.
  - **Token:** HMAC-SHA256 with a server secret (`ACTIONS_SIGNING_SECRET`) over `{tenantId, userId, notificationId, action, duration, exp}`, valid for 7 days.
  - **No API key:** `GET` and `POST /v1/actions/{token}` are explicitly outside API-key auth, because the person clicking has no key. The token is the authority. `GET` shows a confirmation page and changes nothing, so link scanners and previews can't trigger an action. `POST` (the button on that page, with a CSRF value bound to the token) acts.
  - **Redaction:** the route's log, metric and span label is the template `/v1/actions/{token}`, never the real path, and the token is never logged or put in an error.
  - **Single use, atomically:** on `POST`, `INSERT INTO action_tokens_used (token_hash, used_at) ... ON CONFLICT DO NOTHING`. If no row was inserted, it's a replay, so the page says "already done" and nothing is queued. If a row was inserted, the callback job is enqueued **in the same transaction**, so a crash can't leave a used token without a callback. The memory store does the same under one lock.
  - **Actions (agreed with Taskify):** a fixed map from the `actionUrls` key to the callback, with default button text that `payload.actionLabels` may override:

    | Key | Callback `action` | Ids sent | Default text |
    |---|---|---|---|
    | `complete` | `complete` | `taskId` | Mark done |
    | `snooze_2h` | `snooze`, `duration: "2h"` | `taskId` | Snooze 2h |
    | `approve` | `approve` | `jobId` | Approve |
    | `reject` | `reject` | `jobId` | Reject |
    | `unblock` | `unblock` | `taskId` | Unblock and set In Progress |
    | `view` | none: a plain link to the URL sent | | View |

    From 40b, an unknown key (such as `acknowledge`) gets a 400 naming it, and so does a key whose id (`payload.taskId` or `payload.jobId`) is missing. In 40a the keys are only stored.
  - **Callback:** it runs on the existing durable delivery queue with retries, through the SSRF-guarded client (https, allow-list), to the tenant's callback URL (Taskify's is `{PUBLIC_BASE_URL}/api/v1/webhooks/agentpulse`; the operator adds its host to the allow-list). The body carries a **`callbackId`**, made once at click time from the token hash (`cb-` plus 32 hex characters) and stored in the job, so **every retry of one click has the same `callbackId`** and the same body. Each attempt is signed again with a fresh `X-AgentPulse-Timestamp` and `X-AgentPulse-Signature: sha256=hex(HMAC(secret, "<ts>.<body>"))`, so a retry passes the 5-minute timestamp check. Receivers deduplicate on `(tenantId, callbackId)`, not on the signature. A click also records `acted` feedback.
- **App-submitted learning (R6).** Stored as a 38b adjustment with `origin: "app"` and status `proposed`. It's shown as `PENDING_APPROVAL` on the `/v1` API, and approving it applies the same bounded score shift (±20) as a learned one. The scope is the tenant plus `eventPattern` (`source` and `eventType`), or the rule's scope. App-claimed evidence (`signalCount`, `rationale`) is stored and labelled as "claimed by the app"; AgentPulse also shows its own counted evidence for the scope next to it. Critical scopes are refused, as today.
- **Feedback analytics (R7).** One grouped query over the tenant's events and feedback since a time, by `eventType` and each value of `payload.labels` (`null` when there are none), counting delivered, acted, dismissed, muted, snoozed and distinct users. It's SQL in the PostgreSQL repository and a plain loop in the memory one.
- **In-app feed (R8).** Keyset paging on `(created_at, id)`, newest first. The cursor is an opaque encoding of the last row's `(created_at, id)`, and the next page is `WHERE (created_at, id) < (cursor)`. It's served by a partial index on `in_app` (see database changes). No offset paging, and no 1000-event window (finding F10 doesn't apply to this path).
- **Slack (40d): one Slack workspace per deployment.** One `SLACK_BOT_TOKEN` in the environment, with messages sent by `chat.postMessage` to the contact's `slackUserId` behind `NotificationProvider`. That covers a company running its own Taskify and AgentPulse. Per-tenant Slack workspaces need an OAuth install flow per tenant and encrypted token storage. That's **not** in this milestone; it's added to the hosted-product milestone (50). Question 7 below asks Taskify which model it needs.
- **Calls by id are tenant-scoped.** Every `/v1/` call that names a stored object by id (a rule, a suggestion, a notification) requires `tenantId`, and an object of another tenant answers 404, exactly like an unknown id.
- **Paths.** The new endpoints live under `/v1/`, because `/notify` and `/feedback` already exist with other shapes and must keep working (question 1 below).
- **Go only.** Contract files are written so Java can follow in a later parity milestone.
- **Not in this plan:** per-tenant API keys, per-tenant Slack workspaces and billing (50); Teams and SMS per person; NATS; console screens for tenants.

## Java on a shared database (owner condition for "Go only")
- **No existing key changes.** 40a only adds columns with defaults (`tenant_id DEFAULT 'default'`, nullable `recipient_id` and `idempotency_key`, `in_app DEFAULT false`), new indexes and new tables. No existing primary key, unique constraint or `ON CONFLICT` target is altered or dropped. Java's inserts, which don't name the new columns, keep working and write tenant `default`.
- **Tenant data never collides with Java's keys.**
  - Event ids for tenant events start with `n-`. GitHub and agent ids never do.
  - A tenant override's `scope_key` and a tenant adjustment's id include the tenant (`t:<tenantId>|...`). The `default` tenant keeps today's format, so the rows Java writes and reads are unchanged.
- **Java must not see or act on tenant rows. This is the only Java code in milestone 40,** and it's small. Java's event, inbox, digest, feedback, learning and trace reads add `tenant_id = 'default'`. Java's queue dispatcher claims only `delivery_jobs` with `tenant_id = 'default'`, so it never delivers a tenant job without the contacts lookup. Tested by a Java PostgreSQL test that inserts tenant rows with plain SQL and finds them invisible and unclaimed.
- **Composite keys on the new tables** use `user_id TEXT NOT NULL DEFAULT ''`, so a workspace-level row (empty user) and per-person rows share one primary key without nullable key columns.
- **Proof:** the Java build and its contract suite run against a database migrated by the 40a Go code (CI's `java-service` job with `TEST_DATABASE_URL`).

## 3. Database changes (idempotent migrations in `pkg/db`)
- **40a:**
  - `tenant_id TEXT NOT NULL DEFAULT 'default'`, with an index, on the tenant-scoped tables listed above.
  - On `events`: `recipient_id TEXT`, `idempotency_key TEXT` with a unique partial index on `(tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL`, and `in_app BOOLEAN NOT NULL DEFAULT false` with a partial index on `(tenant_id, recipient_id, created_at DESC, id DESC) WHERE in_app`.
  - `policy_rules.match_any JSONB`.
  - New `contacts (tenant_id, user_id, email, slack_user_id, phone, updated_at, PRIMARY KEY (tenant_id, user_id))`.
  - New `tenant_preferences (tenant_id, user_id TEXT NOT NULL DEFAULT '', quiet hours and mutes, PRIMARY KEY (tenant_id, user_id))`. Per-person budget keys gain the tenant and user in Redis and in memory.
- **40b:** `action_tokens_used (token_hash TEXT PRIMARY KEY, used_at)`; `tenant_callbacks (tenant_id PRIMARY KEY, url, updated_at)` (the secret is in the environment, with per-tenant secrets as a later option); `feedback` gains `user_id TEXT NOT NULL DEFAULT ''`, `signal` and `snooze_duration`.
- **40c:** `learning_adjustments` gains `origin TEXT NOT NULL DEFAULT 'learned'`, `claimed_evidence JSONB` and `decided_by`.
- **40d:** none (the feed index exists from 40a).

## 4. APIs
Every `/v1/` endpoint needs the API key, as `X-API-Key` or `Authorization: Bearer`, except `/v1/actions/{token}`. Every `/v1/` endpoint refuses tenant `default`.
- **40a:**
  - `POST /v1/notify` (R2 fields): 202 `{id, duplicate:false}`; 200 `{id, duplicate:true}`; 400; 401; 429 or 503 with `Retry-After` when the queue is full or the database is down.
  - `PUT`/`GET`/`DELETE /v1/tenants/{tenantId}/users/{userId}/contact`.
  - `POST /v1/rules` with `{tenantId, name, matchAny, channels?, bypassDigest?, attentionClass?}`, where `attentionClass` is `critical`, `standard` or `background` (when it's left out, the rule only chooses channels and the class falls through to the default). Answers 201 `{id}`. Also `GET /v1/rules?tenantId=` and `DELETE /v1/rules/{id}?tenantId=`.
  - `GET /healthz`: the same answer as `/health`, which stays.
- **40b:**
  - `GET /v1/actions/{token}`: a confirmation page.
  - `POST /v1/actions/{token}`: performs the action once; a replay shows "already done"; expired or forged gets a plain error page.
  - `POST /v1/feedback` (R4): 202 `{status:"recorded"}`. `notificationId` is optional, and an empty string means the same as leaving it out. At least one of `notificationId` or `taskId` is required (400 otherwise).
    - Without a notification, the feedback is attributed to that user's most recent notification in the tenant whose `payload.taskId` matches. It then counts in learning and analytics under that notification's event type and labels.
    - If no such notification exists, the feedback is stored as unattributed. It is kept, but not counted in learning or analytics, because AgentPulse has no event type for it.
    - A `notificationId` that names another tenant's or another user's notification is a 404.
  - `PUT /v1/tenants/{tenantId}/callback` `{url}`. The callback itself is outbound only.
- **40c:** `POST /v1/learning/suggestions` (201), `GET /v1/learning/suggestions?tenantId=`, `POST /v1/learning/suggestions/{id}/decision` with `{tenantId, decision, decidedBy}` (200; 409 when already decided; 400 without `tenantId`; **404 for a suggestion of another tenant**, the same answer as an unknown id, so nothing reveals that it exists); `GET /v1/analytics/feedback?tenantId=&since=`.
- **40d:** `GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed?limit=&cursor=` (newest first, `nextCursor`, payload included).
- Unchanged: every existing route and contract file.

## 5. Folder changes
- **Go, new packages:** `pkg/tenant` (tenant id validation), `pkg/contacts`, `pkg/appnotify` (maps the `/v1/notify` request to an event and back), `pkg/actions` (tokens, the click flow, the callback signer), `pkg/feed`. Each gets a README.
- **Go, changed:** `pkg/event`, `pkg/pipeline` (recipient-aware dedup, budget and preferences), `pkg/rules` and `pkg/policy` (`matchAny`, tenant scope, rule order, the critical-condition check), `pkg/feedback`, `pkg/learning`, `pkg/insights`, `pkg/delivery` (a recipient on a job; Slack bot provider in 40d), `pkg/server` (`/v1` handlers, Bearer in auth middleware, the auth exemption and route label for actions), `pkg/telemetry` (route templates for spans), `pkg/config` (`ACTIONS_PUBLIC_BASE_URL`, `ACTIONS_SIGNING_SECRET`, `SLACK_BOT_TOKEN`), `pkg/db/migrate.go`.
- **Java (40a only):** `tenant_id = 'default'` filters in the event, inbox, digest, feedback, learning and trace stores and in the queue claim, plus the shared-database test.
- **Contract:** `docs/contract/19-tenant-notify.json` to `22-tenant-feed.json`, marked Go-only until the Java parity milestone.
- **Docs:** this plan, a milestone record per slice, `roadmap.md` (renumbering and updated scopes), `implementation-sync.md`, `architecture.md` (tenancy, the route table), `java-service.md`, `deployment.md` (the new settings), `CHANGELOG.md`, package READMEs, and an integration guide for app developers (`docs/app-integration.md`).

## 6. Risks
- **A missed tenant filter leaks data between tenants.** Mitigation: tenant is an explicit repository parameter; a shared test suite runs every repository with two tenants and asserts no cross-reads, on memory and PostgreSQL.
- **Java on a shared database reading or delivering tenant rows.** Mitigation: the Java filters and the shared-database test above.
- **Recipient-aware budget and dedup changing workspace behaviour.** Mitigation: an empty recipient keeps today's keys exactly; all existing tests and contract files must pass unchanged.
- **Action tokens forged, replayed, leaked through logs, or triggered by link scanners.** Mitigation: HMAC and expiry; the atomic single-use insert in the same transaction as the enqueue; a `GET` that only confirms while the `POST` acts; redacted route labels; tests for each, including a log and span capture that must not contain the token.
- **Callback to an internal address (SSRF).** Mitigation: the existing guarded client and allow-list; the callback URL is set by the API key holder only.
- **A client hint or tenant rule sneaking past the invariant.** Mitigation: invariant tests. `priorityHint: critical` without a rule stays standard. `bypassDigest` never yields critical. A catch-all critical rule is refused. A tenant rule can't shadow a locked critical rule. A critical tenant decision ignores `channels: ["digest"]` and is delivered inline to every reachable channel.
- **Size.** This is the biggest change since accounts. Four slices, each reviewed; I'll stop and ask if one runs long.

## 7. Tests
- **Unit:**
  - Ids: tenant id validation (including `default` in any letter case and the length limit); id mapping, with a test that `("a", "b\x00c")`-style splits can't collide.
  - Rules: `matchAny` (any, none, mixed with all-of `when`); critical rules with empty or `*`-only conditions refused; rule order (a locked critical rule wins over a tenant rule).
  - Delivery choices: channel narrowing; `bypassDigest` and `priorityHint` handling.
  - Actions: token sign, verify, expire and reuse; the action map, unknown keys and missing ids; callback signature (matching Taskify's verifier: `"<ts>.<body>"`, `sha256=` prefix); a retried callback has the same `callbackId` and body but a new timestamp and signature.
  - Contacts: PUT replaces the whole contact; `null` clears a field; all-empty deletes; field validation using Taskify's sample values (`+919876543210`, `U0123ABCD`, `W0123ABCD`), plus refusals (a display name, lower-case Slack ids, a missing `+`).
  - Feedback: an empty and a missing `notificationId` behave the same; attribution by `taskId` to the latest matching notification; unattributed feedback is stored but not counted; another tenant's notification is a 404.
  - Tenant scoping by id: a rule, suggestion or notification of tenant A, named in a call for tenant B, answers 404.
  - Feedback mapping; analytics grouping including `label: null`; feed keyset paging (ties on `created_at` broken by `id`, no skipped or repeated rows across pages).
- **Invariant:** the tests listed under risks, plus critical tenant events never reaching AI, the budget or the digest.
- **Isolation:** every new and changed repository with two tenants, on memory and PostgreSQL (`-tags integration`).
- **Java shared database:** tenant rows invisible to Java's reads and never claimed by its dispatcher; Java's contract suite green on a 40a-migrated database.
- **Contract:** files 19 to 22 cover each endpoint's success, duplicate, every refusal message (including tenant `default`), auth with both headers, the action routes without a key, and `/healthz`.
- **End to end:** `/v1/notify` for a user with an email contact through the real pipeline to a fake mail server; the email's action link clicked (`GET` then `POST`), and a fake Taskify receiving one correctly signed callback; a second `POST` queues nothing. Taskify's own client and webhook tests run against this service (their task M0-07) when 40b is done.

## 8. Acceptance criteria
- **40a:**
  - Taskify's notify and rules client tests pass against AgentPulse with only the base URL and paths changed.
  - Two tenants' rules, budgets and digests are independent, and tenant `default` is refused on `/v1/`.
  - All existing Go tests and contract files pass unchanged, and Java's build and contract suite pass on the migrated database.
  - Coverage is at least 80 percent on new packages.
- **40b:**
  - A click in an email reaches a fake Taskify once, as a signed, verifiable callback.
  - A replayed or expired link does nothing, and the token appears in no log or span.
  - Feedback is stored per user.
- **40c:** an app suggestion changes nothing until approved; once approved, it shifts the score of that tenant's matching non-critical events. Analytics match a hand-counted fixture.
- **40d:** a user's feed shows only their in-app items, newest first, with stable keyset paging. A Slack DM reaches a test workspace (or a fake Slack API in CI).
- **Every slice:** the invariant tests pass, and docs and CHANGELOG are updated in the same commit.

## Answers to Taskify's questions
1. **Auth:** keep `Authorization: Bearer <key>`. AgentPulse will accept it as well as `X-API-Key` (40a).
2. **`matchAny`:** supported natively, so Taskify sends one rule with several entries. A critical rule needs a real condition in every entry.
3. **Health:** `/healthz` will be added and `/health` stays. Taskify keeps `/healthz`.
4. **Order:** 40a (R1, R2, R5, R9), 40b (R3, R4), 40c (R6, R7), 40d (R8).

## Taskify's answers (approved by the Taskify owner, 2026-11-22)
1. **Paths:** agreed. Every new endpoint is under `/v1/`, including R8 at `/v1/tenants/{t}/users/{u}/in-app-feed`. Taskify moves its client and mock.
2. **Contacts:** agreed. Each Taskify user sets their own contact, and Taskify forwards it through a retrying outbox, sending all three fields every time with `null` for unset. **Confirmed here: PUT replaces the whole contact** (architecture decisions).
3. **Action URLs:** agreed, with the map in the action-links decision. Taskify renames `acknowledge` to `complete` before 40b. `payload.actionLabels` overrides button text.
4. **Callback ids:** `payload.taskId` and `payload.jobId` confirmed. **Taskify's added request, accepted:** a `callbackId` that stays the same for every retry of one click; Taskify deduplicates on `(tenantId, callbackId)`.
5. **`bypassDigest`:** accepted as described. Taskify's default rules make `p1_critical` tasks, manual blocks and `task.escalated` critical, with a real condition in every entry. **R5 rules carry `attentionClass`** (`critical`, `standard` or `background`), as in the APIs section.
6. **Learning units:** confirmed, the same heuristic score shift as AgentPulse's learned adjustments.
7. **Slack:** one workspace per deployment is fine for now.
8. **Tenant ids:** Taskify enforces the same pattern, case-sensitive and never trimmed, and refuses `default`. Development uses `tenant_dev`; production ids come from Taskify's identity provider, not yet chosen.

Deployment note from Taskify: its callback URL is `{PUBLIC_BASE_URL}/api/v1/webhooks/agentpulse`, https in production, with the host added to the allow-list by the operator.
