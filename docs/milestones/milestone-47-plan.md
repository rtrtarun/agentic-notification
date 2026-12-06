# Milestone 47 plan: Identity and console

Status: **approved by the owner 2026-12-05.** Each phase is one PR against `master` (branch `feature/m47<x>-<slug>`), and work stops after each for review. Numbering follows decision 1 of the approved [tenant API plan](tenant-api-plan.md): this is roadmap milestone 46 in the old numbering, and [roadmap.md](../roadmap.md) is renumbered in phase 40a-5.

Roadmap scope: account lifecycle (email verification, password reset, single sign-on in Java); per-person delivery (addresses resolved at send time, personal digests, personal schedules and budgets); console screens for rule predicates, per-rule channels, channels, personal preferences and "my digest"; translations for the newer screens; component tests.

Convention for the API tables: every endpoint can also answer 500 `internal error` (detail only in logs, keyed by `X-Request-ID`) and 405 for a wrong method; protected routes answer 401 without auth.

## Where this starts (master at 7169ee7)
- **Accounts, both services:** argon2id, server-side sessions with CSRF, roles, sign-up with admin approval (`AUTH_SIGNUP=approval`), `403` with `code` `pending` or `rejected`, and an in-process sign-in lock-out. There is no email verification or password reset, and no account mail is ever sent.
- **Single sign-on, Go only** (`pkg/auth/oidc.go`): authorization code with PKCE and nonce, RS256 only, a JWKS cache, and the transaction in a signed cookie (`AUTH_SECRET`). Settings: `OIDC_*`, `ENTRA_TENANT_ID`, `PUBLIC_URL`, `CONSOLE_URL`. Outcomes return to the console as `?signin=failed|denied`.
- **Personal, Go only:** `user_preferences` (quiet hours, mutes) through `GET|PUT /api/me/preferences`. Personal digests through `GET /api/digests?scope=me` and `POST /api/digests/generate?scope=me` are stored but never delivered: jobs hold no address and targets come from configuration. Java has no preferences and refuses `scope=me`.
- **From milestone 40:** `contacts (tenant_id, user_id)` and its `/v1` API (40a-1); `delivery_jobs.recipient_id` (40a-1); recipient-aware pipeline, budget keys and send-time contact lookup (40a-4, next); Slack direct messages with `SLACK_BOT_TOKEN` and the in-app feed (40d). Tenant preferences and tenant digests were deferred (questions 1 and 2 before 40a-4).
- **Console:** 15 screens. Rule predicates, per-rule channels, personal preferences and "my digest" are API only. Screens from milestone 16 on are English only: `en.ts` has about 480 keys the other eight languages lack. There is no DOM test runner, and routing uses `HashRouter`.

## Overlap with milestone 40, and the reuse
47 builds one personal-delivery model keyed on `(tenant_id, user_id)`: console people are `('default', users.id)` and app users are `(tenantId, userId)`. Nothing from 40 is rebuilt.

| From 40 | Reused in 47 as |
|---|---|
| `contacts` and its `/v1` API | The only address store for app users. Console people get no contact row: their email is their (now verifiable) account email, and their Slack target is looked up from it (D2). One `recipients.Resolver` serves both |
| `delivery_jobs.recipient_id` and 40a-4's send-time lookup | The same job shape for console people's personal digests (`tenant_id = 'default'`, `recipient_id = users.id`) |
| `tenant_preferences` (planned in 40a, deferred) | Created in 47f with the 40a shape and the same `preferences.Preferences` body as `user_preferences`. One `PersonalStore` keyed `(tenant, user)`. `user_preferences` stays as it is for console people (no key change) |
| Tenant events held for a digest nobody builds (40a-3 question 2) | Built in 47f by the same personal digest runner as console people's (47e) |
| Per-recipient budget keys (40a-4) | Keys unchanged. 47f lets a person's preferences set the limit (`budget.Store.Slide` already takes a limit per call) |
| Slack bot provider (40d) | Delivers personal digests by direct message |

## Guardrails (every phase)
1. **The sacred invariant.** Critical events never reach AI, and are never merged, muted, delayed, budgeted, put in a digest or queued; they are delivered inline. 47 does not change the critical branch of `pipeline.Handle`. Phases that touch the pipeline (47f) or delivery (47d, 47e) carry a test proving this. Personal preferences never apply to a critical event, and a personal digest never contains one.
2. **No address, token or secret in logs, spans, errors or jobs.** Reset and verification tokens are stored hashed. Addresses are read at send time.
3. **Nothing changes for existing users** until a setting turns a feature on (`AUTH_EMAIL_VERIFICATION`, `PERSONAL_DELIVERY`). Every existing contract file passes unchanged.
4. **Java on a shared database keeps working** after every phase. Where Java must change, the phase says so and proves it with a Java PostgreSQL test.

## Phases
| Phase | Scope | Services | Depends on | Owner |
|---|---|---|---|---|
| 47a | Password reset and email verification | Go, console | an email provider, to try it | D1, Q10 |
| 47b | The same in Java | Java | 47a | |
| 47c | Single sign-on in Java | Java | | |
| 47d | Address resolution for console people; personal delivery switch | Go, one Java filter | 40a-4, 40d | D2, D3, D4; **[owner-only]** Slack app scope |
| 47e | Personal digests on each person's schedule (console people) | Go | 47d, 43 (F10) | D5 |
| 47f | App users' preferences and digests | Go | 47e | D6 |
| 47g | Component test harness | console | | D7 |
| 47h | Rule predicates and per-rule channels on the Rules screen | console | 47g | |
| 47i | My preferences, my digest, channels | console | 47e, 47g | |
| 47j | Translations for screens since milestone 16 | console | 47h, 47i | D8 |

47c and 47g can run in parallel with the rest. 47d needs 40a-4 and 40d merged.

---

## Phase 47a: password reset and email verification (Go, console)

### 1. Goals
- A person who forgot their password gets a link by email and sets a new one; all their sessions end.
- With `AUTH_EMAIL_VERIFICATION=required`, a self sign-up must prove its address before it can sign in.
- No answer, timing or log reveals whether an email has an account.

### 2. Architecture decisions
- **Mail behind an interface.** `auth.Mailer` (`Send(ctx, to, subject, text string) error`) is in `pkg/auth`, and `pkg/server` wires an adapter over the configured email `delivery.Provider` (SMTP or Novu). Account mail is transactional: it is not an event, and it never goes through the pipeline, the queue, the budget, a digest or the delivery list.
- **Sent after the answer.** Handlers answer 202 at once and hand the mail to a bounded in-process sender: one goroutine, a buffer of 100, a 10 s send timeout, drained on shutdown with a deadline. Existing and unknown accounts then answer in the same time.
- **Tokens like sessions.** 32 random bytes, base64url, with only the SHA-256 stored in `auth_tokens`. Reset links last 30 minutes and verification links 48 hours (named constants). A token works once, atomically: `UPDATE auth_tokens SET used_at = $now WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > $now RETURNING user_id`. A new reset link voids the person's earlier unused ones.
- **Links open the console:** `{CONSOLE_URL}/#/reset-password?token=…` and `#/verify-email?token=…`. Because of `HashRouter`, the token sits in the fragment and never reaches the static host or a `Referer`. Without `CONSOLE_URL` or an email provider, both features are off, `GET /api/auth/status` says so, and the console hides the links.
- **Uniform answers.** Asking for a reset or a new verification link always gets 202 with one body. Nothing is sent for unknown, disabled, pending, rejected or SSO-only (no password) accounts. An account gets at most three mails per hour, capped silently. The 429 is keyed by client address only, so it reveals nothing about accounts.
- **Verification policy [D1].** `AUTH_EMAIL_VERIFICATION=off|required`, default `off`. With `required`, sign-up stores the account pending and unverified and sends a link. Signing in to an unverified account answers `403` `code: unverified`, checked after the password so it reveals nothing to someone without it. Admin-created, bootstrap and SSO accounts count as verified. Admins see `emailVerified` on each user.
- **Reset effects:** a new password under the existing rules (12 to 256 characters, argon2id); every session of that person ended; `password_reset` written to the audit log with no address in `detail`.
- **Forward compatible.** The `purpose` check also allows `invite`, reserved for milestone 50's organisation invites, so the constraint never has to change.
- **Critical path:** untouched. Account mail shares only the email provider. It runs in its own sender with its own timeout, so a critical delivery never waits for it.

### 3. Database changes (Go `pkg/db/migrate.go`; additive, idempotent)
```sql
-- Account email links (milestone 47a). See pkg/auth.
ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified BOOLEAN NOT NULL DEFAULT TRUE;
CREATE TABLE IF NOT EXISTS auth_tokens (
    token_hash TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    purpose    TEXT NOT NULL CHECK (purpose IN ('verify_email','reset_password','invite')),
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS auth_tokens_user_idx ON auth_tokens (user_id, purpose, created_at DESC);
```
- Existing rows, and rows Java inserts without naming the column, are verified (`TRUE`), so nothing changes until Go creates an unverified account. The retention loop also deletes `auth_tokens` rows used or expired more than 7 days ago.
- **Java:** nothing to run. Until 47b, Java's own sign-ups count as verified. So if Go is set to `required` on a shared database, turn Java's sign-up off (`AUTH_SIGNUP=off` on Java) or wait for 47b. This goes in `java-service.md` and `deployment.md`.

### 4. APIs (Go)
| Method and path | Auth | Request | Answers |
|---|---|---|---|
| `POST /api/auth/password-reset` | public | `{email}` | 202 `{"status":"requested"}` always; 400 bad JSON or no `email`; 413; 429 with `Retry-After` (client address); 503 `password reset is not configured` |
| `POST /api/auth/password-reset/confirm` | public | `{token, password}` | 204; 400 `this link is invalid or has expired` (unknown, used and expired alike); 400 password rule; 413; 429; 503 |
| `POST /api/auth/verify-email` | public | `{token}` | 204; 400 `this link is invalid or has expired`; 413; 429; 503 `email verification is off` |
| `POST /api/auth/verify-email/resend` | public | `{email}` | 202 always; 400; 413; 429; 503 |
| `POST /api/auth/login` (changed) | public | unchanged | adds 403 `{"error":…,"code":"unverified"}` |
| `POST /api/auth/signup` (changed) | public | unchanged | 202 as today; the message says to check email when verification is required |
| `GET /api/auth/status` (changed) | public | | adds `passwordReset` (bool) and `emailVerification` (`off` or `required`) |
| `GET /api/users`, `PATCH /api/users/{id}` (changed) | admin | | each user adds `emailVerified` |

Tokens travel in request bodies, never in paths, so route labels need no redaction.

### 5. Folder changes
- `pkg/auth`: `tokens.go`, `mailer.go` (interface, bounded sender); `Service.RequestReset`, `ConfirmReset`, `RequestVerification`, `Verify`; token methods on `Store`, `MemoryStore` and `PostgresStore`; `store_contract_test.go` extended.
- `pkg/server`: `auth_handlers.go`, routes in `handlers.go`, mailer wiring in `auth_setup.go`. `pkg/config`: `AUTH_EMAIL_VERIFICATION`. `pkg/db/migrate.go`; token purge in the retention loop.
- `apps/web`: "Forgot your password?" on `LoginPage`, new `ResetPasswordPage` and `VerifyEmailPage`, the `unverified` sign-in state, calls in `lib/auth.ts` through `lib/api.ts`, and demo mode simulated (nothing sent).
- `docs/contract/NN-password-reset.json` (next free number), which Java joins in 47b.
- Docs: milestone record, `deployment.md` (settings; turning verification on with Java), `runbook.md` ("reset emails do not arrive"), `pkg/auth/README.md`, `implementation-sync.md`, `CHANGELOG.md`.

### 6. Risks
- **Account enumeration** by answer, status or time. Mitigation: one body and status for every account state, mail sent after the answer, and 429 by client address only. A test compares the answers for all six account states.
- **Token theft** from logs, history or the host. Mitigation: hashed at rest; carried only in the fragment and request bodies; single use; short-lived; every session ended on reset. A log-capture test finds neither the token nor the address.
- **Mail flooding someone.** Mitigation: three mails per account per hour, capped silently, plus the per-address 429.
- **Provider outage.** Mitigation: still 202; the failure is logged without the address; the person can ask again; a runbook entry.
- **Java sign-ups skipping verification** on a shared database. Mitigation: documented order (47b first, or Java sign-up off); 47b closes it.

### 7. Tests
- **Unit:** token issue, use, expiry, reuse and voiding. Uniform answers for unknown, active, disabled, pending, rejected and SSO-only accounts. A blocking fake mailer proves the handler answers before sending. With verification required: sign-up is unverified, and sign-in gets `403 unverified` only after a correct password. Admin-created and SSO accounts count as verified. A reset ends sessions. Both limits. Configuration validation.
- **Integration (`-tags integration`):** the auth store contract, tokens included, on PostgreSQL; the migration run twice.
- **Contract:** `NN-password-reset.json` covers every refusal, the uniform 202 bodies, the 503s when off, and the new `status` fields. The happy path needs the mailed token, so each service tests it with a fake mailer.
- **Critical path:** the Go invariant suites run unchanged. A reset request enqueues nothing and writes no event. A critical event delivered while the mail sender is blocked is not delayed.
- **Web:** `lib/auth` tests for request, confirm, verify, the `unverified` state and demo mode.

### 8. Acceptance criteria
- [ ] With SMTP pointed at a local mail catcher, a reset link sets a new password and ends old sessions, and a second use answers 400.
- [ ] With verification required, a new sign-up cannot sign in until its link is opened.
- [ ] Unknown and existing emails get identical status and body.
- [ ] No token or address appears in logs (log-capture test).
- [ ] All existing Go tests and contract files pass, and Java `mvn verify` passes on the migrated database.
- [ ] Docs and CHANGELOG are updated in the same commit.

---

## Phase 47b: password reset and email verification in Java

### 1. Goals
- Java answers the 47a endpoints exactly as Go does, and a link issued by one service works on the other.

### 2. Architecture decisions
- `Accounts` gains the token flow. A `Mailer` port in `application/Ports` has an adapter over Java's SMTP provider, or over Novu if milestone 41 brought Novu to Java, chosen as in Go. Mail is sent after the answer on a single-thread executor with a bounded queue, with the same limits and messages.
- Tokens are SHA-256 hashed into the shared `auth_tokens` table, and Java uses the same consume statement as Go, so a token is used once even across services.
- `AUTH_EMAIL_VERIFICATION` and the same status fields. Java's sign-up writes `email_verified = false` when verification is required.
- **Critical path:** `Pipeline` is not touched, and `SacredInvariantTest` runs as it is.

### 3. Database changes
None; Java uses the 47a tables. Java's start-up schema check waits (its existing 60 s) for `auth_tokens`, as it does for `events.tenant_id`. Upgrade Go first.

### 4. APIs (Java, matching Go)
The four new endpoints and three changed answers of 47a, with identical statuses, bodies and messages.

### 5. Folder changes
- Java: `application/Accounts.java`, `application/Ports.java`, `infrastructure/PostgresAccountStore.java`, `MemoryAccountStore.java`, `Providers.java` (mail adapter), `Config.java`, `interfaces/AuthApi.java`, `Main.java`.
- Contract: `NN-password-reset.json` replayed by `ContractTest`.
- Docs: `java-service.md`, milestone record, CHANGELOG.

### 6. Risks
- **The services drifting apart** (encoding, hashing, expiry). Mitigation: a cross-service test issues a link through Go and uses it through Java, and the reverse.
- **Java's SMTP success path is unproven (F9).** Mitigation: tested here against a local fake SMTP server, and against real SMTP in 49c.

### 7. Tests
- **Unit (Java):** 47a's unit cases, ported.
- **Integration:** `PostgresAccountStore` token methods with `TEST_DATABASE_URL`, and the cross-service use test.
- **Contract:** `NN-password-reset.json` green in `ContractTest` and `TestContract`.
- **Critical path:** `SacredInvariantTest` unchanged and green.

### 8. Acceptance criteria
- [ ] The contract file passes in both services.
- [ ] A Go-issued link works on Java and the reverse, and a second use fails on either.
- [ ] Java `mvn clean verify` on a Go-migrated database passes with the coverage gates met.

---

## Phase 47c: single sign-on in Java

### 1. Goals
- Java signs people in through any OpenID Connect provider exactly as Go does, closing the single sign-on gap.

### 2. Architecture decisions
- **Port Go's flow; don't invent a new one.** Authorization code with PKCE (S256) and nonce, RS256 only. Issuer, audience, expiry and nonce are checked; the JWKS is cached and refetched once on an unknown `kid`; `alg:none` and HMAC are refused.
- **Plain JDK only:** `java.net.http.HttpClient` (explicit timeouts, redirects not followed, https required except `localhost` in tests), `java.security.Signature("SHA256withRSA")`, RSA keys from JWK `n` and `e`, Jackson. **No new dependency.**
- **Go's cookie format** (`base64url(JSON) + "." + HMAC-SHA256` with `AUTH_SECRET`), so a sign-in started on one service can finish on the other behind one address.
- **Go's settings and provisioning:** `OIDC_ISSUER`, `OIDC_NAME`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `OIDC_ALLOWED_DOMAINS`, `ENTRA_TENANT_ID`, `AUTH_SECRET`, `PUBLIC_URL`, `CONSOLE_URL`. As in `LoginFederated`: link by `(issuer, subject)` in `user_identities`, create by allowed domain, refuse otherwise.
- **Critical path:** not involved.

### 3. Database changes
None (`user_identities` exists).

### 4. APIs (Java, matching Go)
| Method and path | Request | Answers |
|---|---|---|
| `GET /api/auth/oidc/start` | | 302 to the provider with the sealed cookie; 302 to the console with `signin=failed` if discovery fails; 404 `single sign-on is not configured` |
| `GET /api/auth/oidc/callback` | `?code=&state=` or `?error=` | 302 to the console with a session cookie; 302 with `signin=denied` or `failed`; 404 when not configured |
| `GET /api/auth/status` (changed) | | `sso` is `{enabled, name, startPath}` as in Go |

### 5. Folder changes
- Java: new `application/Oidc.java` (flow and token checks) and `infrastructure/OidcHttp.java` (discovery, JWKS); changes to `AuthApi`, `Accounts`, `Config`, `Main`. A fake OpenID provider in the Java tests that signs real RS256 tokens.
- Contract: `NN-sso.json`, covering what needs no browser: `status` with SSO on and off; the `start` redirect parameters (`response_type=code`, `code_challenge_method=S256`, `state`, `nonce`, `redirect_uri`); and callback refusals (`error=`, missing cookie, bad state). The runner gets a fake issuer address from the environment.
- Docs: `java-service.md` (gap closed), `deployment.md`, CHANGELOG.

### 6. Risks
- **A gap in the token checks.** Mitigation: Go's negative cases ported one for one: `alg:none`, HS256 signed with the public key, wrong issuer, wrong audience, expired, wrong nonce, tampered state, unknown `kid`.
- **Cookie format mismatch.** Mitigation: a cross-service test seals in Go and opens in Java, and the reverse.

### 7. Tests
- **Unit (Java):** all of the above; provisioning by domain; linking by identity; a disabled account refused.
- **Integration:** `user_identities` writes on PostgreSQL; the cross-service cookie.
- **Contract:** `NN-sso.json` in both services.
- **Critical path:** `SacredInvariantTest` unchanged.

### 8. Acceptance criteria
- [ ] The contract file passes in both services, and Java's negative token cases match Go's.
- [ ] A person signs in to Java through the fake provider. Real providers are checked in 49d.
- [ ] `java-service.md` no longer lists single sign-on as missing.

---

## Phase 47d: address resolution for console people (Go, one Java filter)

### 1. Goals
- One resolver finds a person's address at send time, for console people and app users alike, and nothing stores it.
- A signed-in person can see where their personal messages go and send themselves a test.
- Neither service ever sends a personal job to workspace targets.

### 2. Architecture decisions
- **`pkg/recipients`:** `Resolver.Resolve(ctx, tenantID, userID) (Address, error)`, where `Address{Email, SlackUserID}` is held in memory only.
  - Tenant `default`: reads the account, which must be active, approved and verified (otherwise `ErrUnreachable`), and uses its email. The Slack target comes from `SlackLookup.ByEmail` through the 40d bot (`users.lookupByEmail`, cached in process for an hour) **[D2]**.
  - Any other tenant: reads `contacts` (40a).
  - Console people have no phone **[D3]**.
- **The dispatcher resolves every job with a recipient,** for any tenant (40a-4 built this for app tenants). If the person can't be reached on the job's channel, the job is dead-lettered as permanent with `person has no <channel> address`, never with the address.
- **Off by default.** `PERSONAL_DELIVERY=off|on`. While off, nothing creates personal jobs, so replicas on mixed versions are safe. Turn it on only once every Go replica runs 47d and Java runs the filter below.
- **Java filter (Java's only change in 47d to 47f):** Java's dispatcher claim adds `AND recipient_id IS NULL`. Java can't resolve people, and would otherwise send a personal job to workspace targets. List, counts and manual retry are unchanged, and a retried personal job is claimed by Go.
- **Not in 47 [D4]:** sending every workspace event to each person immediately. That needs several jobs per event and channel, which `UNIQUE (event_id, channel)` forbids, and changing that key is a destructive migration needing its own approved plan. Personal delivery in 47 is personal digests (47e) and app users' own events (40a-4, 47f).
- **Critical path:** this code never creates recipient jobs for critical events, and the critical branch is not touched.

### 3. Database changes
None. `delivery_jobs.recipient_id` and `delivery_jobs_tenant_idx` (40a-1) serve both claims.
**Java:** the claim filter. A PostgreSQL test inserts a tenant-`default` job with a recipient using plain SQL and finds it unclaimed.

### 4. APIs (Go)
| Method and path | Auth | Request | Answers |
|---|---|---|---|
| `GET /api/me/delivery` | signed-in person | | 200 `{enabled, channels:{email:{reachable, address:"a***@example.com"}, slack:{reachable:false, reason:"no Slack account uses your email"}}}`, masked as `pkg/channels` does; 400 for a service key (`personal views are for signed-in people…`) |
| `POST /api/me/delivery/test` | signed-in person, CSRF | `{channels?:["email","slack"]}` | 202 `{queued:[…], unreachable:[…]}`; 400 unknown channel or service key; 403 bad CSRF; 409 `personal delivery is off`; 429 with `Retry-After` (one test per person per 10 s) |

### 5. Folder changes
- New `pkg/recipients` (resolver, Slack lookup interface, cache, README, tests). Changes to `pkg/delivery` (the dispatcher uses the resolver; 40d's Slack client gains lookup by email), `pkg/server` (handlers, wiring) and `pkg/config` (`PERSONAL_DELIVERY`).
- Java: the claim in `infrastructure/PostgresDeliveryStore.java`, the same rule in `MemoryStores`, and a new `PostgresRecipientJobsTest`.
- Docs: `deployment.md` (the switch and upgrade order, and the Slack scope `users:read.email` **[owner-only: add it to the Slack app]**), `java-service.md`, `pkg/delivery/README.md`, record, CHANGELOG.

### 6. Risks
- **A personal job sent to a workspace channel** by Java or by an older Go. Mitigation: the switch is off by default; Java has the filter and its test; the dispatcher refuses a recipient job it can't resolve rather than falling back to workspace targets (tested).
- **The wrong person reached on Slack.** Mitigation: lookup by the verified account email only; no self-entered Slack ID; unverified accounts are unreachable.
- **Address leaks.** Mitigation: masked in the API, absent from jobs, errors and logs (log-capture test).

### 7. Tests
- **Unit:**
  - The resolver for each account state, with no bot token, with a lookup failure, and after the cache expires.
  - A recipient job for tenant `default`: resolved, unreachable, never sent to workspace targets.
  - With the switch off, nothing is created; masking.
- **Integration:** the dispatcher with PostgreSQL and a recipient job; Java's claim test.
- **Contract:** none (Go only, personal endpoints); covered by Go server tests.
- **Critical path:** the invariant suites run unchanged. A test send writes no event and takes no budget, and a critical event sent at the same moment is delivered inline.

### 8. Acceptance criteria
- [ ] With the switch on, a person's test message arrives by email (local catcher) and by Slack DM (fake Slack API), and no job row or log holds an address.
- [ ] Java never claims a recipient job (the test is seen to fail without the filter).
- [ ] With the switch off, behaviour and contract files are unchanged.

---

## Phase 47e: personal digests on each person's schedule (console people, Go)

### 1. Goals
- A signed-in person chooses when their digest arrives (daily, weekdays or weekly, at a local time) and on which channels. It is built and delivered on time, once, by whichever replica is free.
- Personal quiet hours move a digest to the end of the quiet window.

### 2. Architecture decisions
- **Schedule in the person's preferences.** `preferences.Preferences` gains `digest: {every: "off"|"daily"|"weekdays"|"weekly", at: "HH:MM", weekday?: "mon".."sun", channels: ["email","slack"]}`, in the zone of the existing quiet hours. The default is off. It lives in the existing JSONB body of `user_preferences`, so no column changes.
- **A due-time queue.** `digest_schedules` holds one row per person with a schedule. Saving preferences upserts the row with the next due time, and `off` deletes it. A runner claims due rows with `FOR UPDATE SKIP LOCKED` and a lease, so replicas share it.
- **One generator.** For each claimed person the runner calls the existing `Generator.GenerateFor`: the held workspace events since their last digest, minus their mutes and "never" choices. It stores the digest as today (tenant and `body.userId`) and enqueues one recipient job per chosen channel (`event_id` = digest id, `recipient_id` = person). An empty digest sends nothing but still advances the schedule.
- **No model spend by default [D5]:** personal digests use heuristic wording only.
- **Reads by SQL:** depends on milestone 43 replacing the 1000-event window (F10).
- **Critical path:** the generator already excludes critical events (tested), and the runner never calls the pipeline.

### 3. Database changes
```sql
-- Personal digest schedule (milestone 47e): one row per person with a schedule. See pkg/attention.
CREATE TABLE IF NOT EXISTS digest_schedules (
    tenant_id      TEXT NOT NULL DEFAULT 'default',
    user_id        TEXT NOT NULL,
    next_due_at    TIMESTAMPTZ NOT NULL,
    lease_until    TIMESTAMPTZ,
    last_digest_at TIMESTAMPTZ,
    attempts       INT NOT NULL DEFAULT 0,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, user_id)
);
CREATE INDEX IF NOT EXISTS digest_schedules_due_idx ON digest_schedules (next_due_at);
CREATE INDEX IF NOT EXISTS digests_person_idx ON digests (tenant_id, (body->>'userId'), created_at DESC);
```
**Java:** nothing. Its digest list already excludes personal digests (`COALESCE(body->>'userId','') = ''`), and its claim skips recipient jobs (47d).

### 4. APIs (Go)
| Method and path | Change | Answers |
|---|---|---|
| `GET|PUT /api/me/preferences` | body gains `digest` | 200; 400 naming the field (`digest.at`, `digest.channels`…); 403 CSRF on PUT |
| `GET /api/digests?scope=me` | adds `schedule` and `nextDueAt` | 200; 400 for a service key |
| `POST /api/digests/generate?scope=me` | gains `?deliver=true` to send it now | 201 or 200 as today; 409 `personal delivery is off` with `deliver=true`; 429 (one per person per minute) |

### 5. Folder changes
- `pkg/preferences` (schedule type, validation, next due time across daylight saving), `pkg/attention` (`PersonalRunner`, `ScheduleStore` with memory and PostgreSQL implementations and one contract test), `pkg/server`, `pkg/db/migrate.go`.
- Docs: `pkg/attention/README.md`, `pkg/preferences/README.md`, `architecture.md` (per-person delivery is no longer "not built"), record, CHANGELOG.

### 6. Risks
- **One digest sent twice by two replicas.** Mitigation: the SKIP LOCKED claim with a lease longer than any send; digest jobs are idempotent per digest id and channel.
- **Time zones and daylight saving.** Mitigation: the next due time comes from the IANA zone, with table tests across DST changes and quiet hours that cross midnight.
- **Load at popular times** (everyone at 09:00). Mitigation: claims in batches of 10, so a digest may arrive minutes late but is never dropped; measured in 48a.

### 7. Tests
- **Unit:** validation; next due time across DST, weekdays, weekly schedules and quiet hours; an empty digest sends nothing but advances; mutes and "never" excluded; channels honoured; switch off.
- **Integration:** the `ScheduleStore` contract on PostgreSQL; two runners on one database deliver each due digest once.
- **Contract:** none (Go only, personal).
- **Critical path:** a critical event inside the window never appears in a personal digest; a digest run does not delay a concurrent critical delivery; the invariant suites are unchanged.

### 8. Acceptance criteria
- [ ] `daily 09:00 Europe/London` produces one digest a day at 09:00 local time, including across a DST change (clock-injected test).
- [ ] Two runners never send one digest twice.
- [ ] The workspace digest is unchanged.

---

## Phase 47f: app users' preferences and digests (Go; only if D6 says yes)

### 1. Goals
- An app sets quiet hours, mutes, an interruption budget and a digest schedule for each of its users, and for the whole tenant. The pipeline applies them to that user's events, and held events reach the user's digest. This answers 40a-3's questions 1 and 2.

### 2. Architecture decisions
- **`tenant_preferences` in the 40a shape:** `(tenant_id, user_id DEFAULT '')`, where an empty user is the tenant-wide default. The body is the same `preferences.Preferences` as console people's, plus `mutedEventTypes` and `mutedLabels`, since app events carry an event type and labels rather than a source and repository.
- **Lookup for a recipient event:** the person's row, then the tenant's row, then none. Workspace preferences never apply to tenant events.
- **Budget per person.** `budgetPerHour` (1 to 1000; absent means the workspace default) is passed per call to the existing `budget.Store.Slide`, and 40a-4's per-recipient keys are unchanged.
- **Digests.** The 47e runner also claims tenant rows. `GenerateForRecipient` reads that user's events held as `digest` or `budget_exceeded` since the last digest, by SQL through a partial index. Delivery is by email and Slack DM through `contacts`, via the 47d resolver.
- **PUT replaces the whole body,** as for contacts, so an app's outbox retries are safe.
- **Critical path:** `Decide` already refuses critical events. A recipient's critical event skips preferences, budget and digest and is delivered inline to every channel the person can be reached on (40a-4's rule).

### 3. Database changes
```sql
-- App users' preferences (milestone 47f), shape from the milestone 40 plan; empty user_id is the tenant-wide default. See pkg/preferences.
CREATE TABLE IF NOT EXISTS tenant_preferences (
    tenant_id  TEXT NOT NULL,
    user_id    TEXT NOT NULL DEFAULT '',
    body       JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, user_id)
);
CREATE INDEX IF NOT EXISTS events_recipient_held_idx ON events (tenant_id, recipient_id, created_at)
    WHERE recipient_id IS NOT NULL AND decision_status IN ('digest','budget_exceeded');
```
- **Java:** nothing; it never reads tenant rows.
- The index on `events` is built inside the migration transaction and blocks writes to `events` while it builds. On a large table, run `go run ./cmd/migrate` in a quiet period; 49a measures how long it takes.

### 4. APIs (Go; API key only; tenant `default` refused, as on every `/v1/` route)
| Method and path | Request | Answers |
|---|---|---|
| `PUT /v1/tenants/{tenantId}/users/{userId}/preferences` | `{quietHours?, mutedEventTypes?, mutedLabels?, budgetPerHour?, digest?}` | 200 with the stored body; 400 naming the field; 413 |
| `GET` same path | | 200; 404 when none |
| `DELETE` same path | | 204; 404 |
| `PUT|GET|DELETE /v1/tenants/{tenantId}/preferences` | same body (tenant-wide) | same answers |
| `GET /v1/tenants/{tenantId}/users/{userId}/digests?limit=` | | 200 `{digests:[…]}` newest first; 400 bad limit |

### 5. Folder changes
- `pkg/preferences` (`TenantStore` in memory and PostgreSQL, one contract test, `ForRecipient`), `pkg/pipeline` (recipient preferences and budget limit), `pkg/budget` (limit per call), `pkg/attention` (`GenerateForRecipient`), `pkg/server` (`/v1` handlers), `pkg/db/migrate.go`.
- Contract: `NN-tenant-preferences.json`, marked Go-only.
- Docs: `docs/app-integration.md`, package READMEs, record, CHANGELOG, `implementation-sync.md` (questions 1 and 2 answered).

### 6. Risks
- **Settings leaking across tenants.** Mitigation: the tenant is an explicit parameter; isolation tests with two tenants on memory and PostgreSQL.
- **Mutes hiding something important.** Mitigation: mutes and quiet hours never touch critical events (tested), and muted events go to the digest instead of being dropped.
- **A shape Taskify doesn't want.** Mitigation: D6, with the body agreed with Taskify first.

### 7. Tests
- **Unit:** lookup order; validation; replace semantics; mutes by event type and label; budget limit per person; the digest of held recipient events.
- **Integration:** the `TenantStore` contract and isolation on PostgreSQL; an `EXPLAIN` check that the held-events read uses the partial index.
- **Contract:** `NN-tenant-preferences.json`: success, replace, every refusal, tenant `default`, both auth headers.
- **Critical path:** a critical recipient event is delivered inline to every reachable channel and never put in a digest, even when the person is in quiet hours, muted on that type, over budget, and set to digest-only channels.

### 8. Acceptance criteria
- [ ] Taskify's client sets preferences, and its users' quiet hours and budgets change their events, with two tenants independent.
- [ ] An app user's held events arrive in their digest on schedule.
- [ ] The invariant test above passes, and the existing contract files are unchanged.

---

## Phase 47g: component test harness (console)

### 1. Goals
- Components can be rendered in tests, so the screens of 47h to 47j are tested at component level. The first tests cover the UI's part of the invariant.

### 2. Architecture decisions
- **[D7] Two dev-only dependencies:** `jsdom` and `@testing-library/react`. No runtime dependency and no UI component library, so the bundle is unchanged.
- Component tests opt in per file (`// @vitest-environment jsdom`), so the existing `lib/` tests keep the node environment.
- Tests query by role and label, with no snapshots. Components never call `fetch`; data comes from the `lib/` clients' demo variants or injected fakes. A `src/test/render.tsx` helper wraps the providers (language, router, app state).
- **Critical path (UI):** the first test pins that a critical event's sheet never offers "Never notify me" and says why.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
- `apps/web/package.json` (dev dependencies), the test section of `vite.config.ts`, `src/test/render.tsx`, and the first `*.test.tsx` files: event sheet, sign-in states including `unverified`, welcome screen and demo banner.
- Docs: `frontend.md` (how to write a component test), `apps/web/README.md`, CHANGELOG.

### 6. Risks
- **Slow or flaky tests.** Mitigation: jsdom only where needed, fake timers, and CI time recorded before and after.
- **Dependency risk.** Mitigation: dev only, versions pinned, `npm audit` in the web job.

### 7. Tests
- **Unit:** the existing `lib/` tests, unchanged.
- **Component:** the files above.
- **Integration and contract:** none.
- **Critical path:** the critical event sheet test.

### 8. Acceptance criteria
- [ ] `npm test` runs node and jsdom tests in CI, and the `npm run build` output size is unchanged.
- [ ] The critical sheet test fails if "Never notify me" is offered for a critical event.

---

## Phase 47h: rule predicates and per-rule channels (console)

### 1. Goals
- On the Rules screen, an admin edits a rule's payload predicates and channels and dry-runs it against a sample payload, without calling the API by hand.

### 2. Architecture decisions
- The existing API is used unchanged:
  - `/api/rules` with the milestone 30 body: up to five `payloadMatch` predicates (`eq`, `ne`, `gt`, `gte`, `lt`, `lte`, `exists`) over a dotted path, with the `branch`, `author` and `severity` aliases, and an optional `channels`.
  - `/api/rules/test` with a sample payload.
  - `/api/channels` for the channel choices.
- Validation is mirrored in `src/lib/rules.ts` for fast feedback, but the server's 400 message is the one shown.
- **Critical path (UI):** for a critical rule the channel picker is disabled, with "Critical events go to every channel", and the save body carries no channels. Locked rules are read-only. The server already refuses otherwise (contract file 11).
- Demo mode supports predicates and channels on sample rules.

### 3. Database changes
None.

### 4. APIs
None new.

### 5. Folder changes
- `src/lib/rules.ts` and its tests; `src/pages/RulesPage.tsx`; new `features/manage/PredicateEditor.tsx` and `ChannelPicker.tsx` with component tests; demo data; new keys in `en.ts` (other languages in 47j).
- Docs: `frontend.md` (no longer API only), CHANGELOG.

### 6. Risks
- **Client and server validation disagreeing.** Mitigation: the `lib` tests reuse contract file 11's refusal cases, and the server's message wins.
- **A confusing editor.** Mitigation: one predicate per row, plain copy, and examples built from the aliases.

### 7. Tests
- **Unit:** predicate validation and serialisation; the channel rules.
- **Component:** adding, editing and removing a predicate; the dry-run result; the critical rule's picker disabled; a locked rule read-only.
- **Contract:** none (the API is unchanged).
- **Critical path:** the critical rule component test.

### 8. Acceptance criteria
- [ ] An admin builds `severity gte 7` and `branch eq main` with channel `slack`, dry-runs it and saves it, and the service stores the same body the API would.
- [ ] Works in demo mode, with labels on every field.

---

## Phase 47i: my preferences, my digest and channels (console)

### 1. Goals
- Every signed-in person can edit their own quiet hours, mutes and digest schedule, see where their digest goes, send a test, and read or make their own digest.
- The Channels screen shows the channels added since milestone 19 (Slack DMs, SMS mode, Novu) and whether personal delivery is on.

### 2. Architecture decisions
- **No new routes.** Preferences and Digests each get "Workspace" and "Mine" tabs. A service-key session sees an explanation on "Mine" ("Sign in as a person to set your own").
- Clients in `src/lib/preferences.ts`, `digests.ts` and a new `delivery.ts`, all through `lib/api.ts`, with demo variants for every call.
- **Critical path (UI):** "Mine" says "Critical alerts always reach you, whatever you choose here", and no control could mute a critical event (the server refuses anyway).

### 3. Database changes
None.

### 4. APIs
None new. Uses `/api/me/preferences`, `/api/digests?scope=me`, `POST /api/digests/generate?scope=me`, `/api/me/delivery`, `/api/me/delivery/test` and `/api/channels`.

### 5. Folder changes
- `src/pages/PreferencesPage.tsx`, `DigestsPage.tsx`, `ChannelsPage.tsx`, new feature components, the `src/lib` clients and their tests, demo data, `en.ts`.
- Docs: `frontend.md`, CHANGELOG.

### 6. Risks
- **Confusing personal settings with the workspace's.** Mitigation: tabs named "Mine" and "Workspace", a sentence on what each affects, and workspace changes for admins only.
- **Time zone mistakes.** Mitigation: a zone picker from `Intl.supportedValuesOf('timeZone')`, defaulting to the browser's zone.

### 7. Tests
- **Unit:** `lib` clients, form mapping, the schedule summary text.
- **Component:** saving a schedule; the test-send states (sent, unreachable, off, too soon); my digest list and "make one now"; the explanation for a service key.
- **Contract:** none.
- **Critical path:** the "critical alerts always reach you" text is present on "Mine".

### 8. Acceptance criteria
- [ ] A person sets "weekdays at 08:30" on Slack, sends a test, and later sees the digest under "Mine".
- [ ] All three screens work in demo mode and at 390 px wide.

---

## Phase 47j: translations for the newer screens (console)

### 1. Goals
- Every screen, including those added since milestone 16 and in 47h and 47i, in all nine languages.

### 2. Architecture decisions
- `en.ts` is the source. **[D8]** The other eight files are completed with machine-drafted translations, labelled as such in the CHANGELOG and `frontend.md` and spot-checked by the owner or a native speaker before merging. Alternatively, the owner narrows the list of languages.
- `i18n.test.ts` gains three checks: every language has every key; `{placeholders}` match; and no value equals the English one unless allow-listed (product and channel names). Arabic keeps the existing right-to-left styles.
- If one PR is too long to review, split it in two: European languages first, then Hindi, Arabic, Chinese and Japanese.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
`src/lib/i18n/*.ts`, `src/lib/i18n.test.ts`; docs: `frontend.md`, CHANGELOG.

### 6. Risks
- **Poor translations.** Mitigation: a native spot-check (D8), short plain source strings, and the label in the docs.
- **Longer strings breaking the layout.** Mitigation: component tests at 390 px in German and Arabic on the busiest screens.

### 7. Tests
- **Unit:** the completeness test.
- **Component:** the Rules and Preferences screens rendered in German and Arabic.
- **Contract:** none.
- **Critical path:** the 47g critical sheet test runs in every language.

### 8. Acceptance criteria
- [ ] The completeness test passes for all nine languages.
- [ ] No English shows on any screen in another language, apart from allow-listed names.

---

## Open questions and decisions for the owner
| # | Question | Recommendation | Phase |
|---|---|---|---|
| D1 | Email verification `off` by default and `required` opt-in for self sign-ups, with admin-created, bootstrap and SSO accounts counting as verified? | Yes | 47a |
| D2 | Find console people's Slack target from their verified account email (`users.lookupByEmail`, which needs `users:read.email` on the 40d Slack app **[owner-only]**), rather than a self-entered ID? | Lookup | 47d |
| D3 | No personal SMS for console people in 47, since a phone number would need its own verification? | Yes | 47d |
| D4 | Keep immediate per-person delivery of workspace events out of 47? It needs a destructive change to `delivery_jobs`' unique key, with its own migration milestone. | Yes | 47d |
| D5 | Personal digests use heuristic wording only, with no model calls per person? | Yes | 47e |
| D6 | Build `/v1` preferences and digests for app users now, or wait until Taskify asks and agrees the body? | Ask Taskify; skip 47f until then | 47f |
| D7 | Add the dev dependencies `jsdom` and `@testing-library/react`? | Yes | 47g |
| D8 | Machine-drafted translations with a native spot-check, or fewer languages? | Drafted plus spot-check | 47j |
| Q9 | Taskify's user IDs fit `^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$` (implementation-sync question 5)? Must be confirmed before 47f. | Confirm | 47f |
| Q10 | Add a local mail catcher (Mailpit) as a new image in an optional Compose profile, for 47a and 49c? **[owner decision: local infrastructure]** | Yes, optional profile only | 47a |

---

## Owner decisions (2026-12-05)
All recommendations in the open questions above were accepted, with these explicit choices.

- **Accepted as recommended:** D1 email verification off by default, `required` opt-in for self sign-ups, admin-created, bootstrap and SSO accounts count as verified; D2 Slack lookup by verified email (**owner action:** add the `users:read.email` scope to the 40d Slack app); D3 no personal SMS in 47; D4 immediate per-person delivery of workspace events stays out; D5 heuristic-only personal digests; D6 **wait for Taskify** before building 47f (tenant digests and `/v1` preferences for app users); D7 add `jsdom` and `@testing-library/react`; D8 machine-drafted translations with a native spot-check; Q9 confirm Taskify's user id format `^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$` before 47f; Q10 an optional Mailpit Compose profile.
