# Milestone 47: identity and console

Plan: [milestone-47-plan.md](milestone-47-plan.md), approved 2026-12-05. Each phase is one PR. The PR targets `master`. Work stops after each phase for review.

**State (2027-01-02): phases 47a, 47g and 47h are merged. Phases 47c, 47d and 47e are built and wait for review.** Phase 47f waits for Taskify (owner decision D6). The other phases are not started.

| Phase | Scope | Services | Status |
|---|---|---|---|
| 47a | Password reset and email verification | Go, console | merged (PR #97) |
| 47b | The same in Java | Java | not started |
| 47c | Single sign-on in Java | Java | built. Waits for review (branch `feature/m47c-java-sso`) |
| 47d | Address resolution for console people; personal delivery switch | Go, one Java filter | built. Waits for review (branch `feature/m47d-address-resolution`). Needs the Slack app scope (owner action D2) |
| 47e | Personal digests on each person's schedule | Go, console | built. Waits for review (branch `feature/m47e-personal-digests`) |
| 47f | App users' preferences and digests | Go | waits for Taskify (D6) |
| 47g | Component test harness for the console | console | merged |
| 47h | Rule predicates and per-rule channels on the Rules screen | console | merged |
| 47i | My preferences, my digest, channels | console | not started |
| 47j | Translations for the screens added since milestone 16 | console | not started |

## Phase 47g: what was built

### Goals
- Console components can be rendered in tests. This lets the screens in 47h to 47j have component tests.
- The first tests check the part of the critical invariant that the interface controls. A critical event never offers "Never notify me".

### What was built
- **Dev dependencies, pinned (owner decision D7):** `jsdom` 26.1.0 and `@testing-library/react` 16.3.3 are in `apps/web/package.json`. The lockfile also has `@testing-library/dom` 10.4.2, a peer dependency.
  - No runtime dependency is added. The bundle does not change.
  - No UI component library is added.
- **Environment per file:** Vitest uses the `node` environment by default (`apps/web/vite.config.ts`).
  - A component test uses jsdom. Its first line is `// @vitest-environment jsdom`.
  - The `src/lib/` tests run as before.
- **Render helper, `apps/web/src/test/render.tsx`:** `renderWithProviders` wraps the language, router, app state and toast providers. It starts in demo mode.
  - It replaces `fetch` with a stub that fails. A test can then check that nothing was requested.
  - After each test, it resets browser storage and the demo inbox.
- **Component tests (24 in four files):**
  - `features/inbox/NotificationDrawer.test.tsx` (7 tests). For each demo critical event, the detail sheet does not offer "Never notify me". It says why. It offers no way to lower the priority, also after other feedback. A standard event (`demo-pr`) offers both "Never notify me" and a priority choice. This control proves that the absence test is real.
  - `components/LoginPage.test.tsx` (14 tests). Both fields are required before sign-in. A successful sign-in passes the person on. A pending account shows an explanation, and it clears the password. The single sign-on link appears when the service offers it. A sign-up request follows the answer of the service, and so does the "no account yet" state. No test covers the case with no single sign-on link.
  - `components/Welcome.test.tsx` (1 test). The welcome screen explains the three attention classes. It offers two ways forward.
  - `pages/InboxPage.test.tsx` (2 tests). The demo banner says that the data is a sample. It offers to connect. It makes no network request. It is not shown on a connected console.
- **Documentation:** `docs/frontend.md` gains "Writing a component test". Its known-limits line is corrected. `apps/web/README.md` says that `npm test` runs both kinds of test.

### Decisions made while building
- **Tests find elements by role and label.** The tests use no snapshots. A markup change does not break a test that checks behaviour.
- **Components do not call `fetch` in tests.** Data comes from the demo clients in `lib/`, or from a fake that is passed as a prop. No stubbed response is used.
- **Absence needs a control.** A test that checks for absence also checks that the same query finds the item where it should be. See `NotificationDrawer.test.tsx`.
- **jsdom has no layout engine.** Layout, motion and touch behaviour are still checked in a browser, as before.

### Tests
- `npx vitest run` in `apps/web`: **262 tests in 29 files pass**. The run was on 2026-12-27 in this worktree. 24 of these are the component tests above. The rest are the existing `src/lib/` and page tests.
- `npm run build` passes. The engineer reports that the output is the same as on master. This record does not repeat the size comparison.
- Not run: `-race` and the Go suite. No Go code changed.
- CI: the web job already runs `npm ci && npm test && npm run build`. The component tests run in CI after this branch is pushed. CI time before and after is not recorded yet.

### Not done in this phase
- **The `unverified` sign-in state test.** The state needs the email verification of 47a. 47a is not built.
- **An `npm audit` step in CI.** `npm audit` already reports 14 advisories in the tree, 3 of them critical. A gate would fail on master.
  - This phase adds 2 high advisories. They come only from the dev dependencies (`parse5` through `jsdom` 26).
  - They are not in the runtime bundle.
- **The `react-router` advisory.** One runtime advisory already exists in `react-router` (`react-router-dom` 6). The fix is a major upgrade to v7. The owner must decide on it.
- **Browser checks.** No browser check was done for this phase. The component tests run in jsdom.

### Review checklist
- [ ] `npm ci && npm test && npm run build` passes in `apps/web` (262 tests).
- [ ] The critical sheet test fails if "Never notify me" is offered for a critical event. Check it: remove the guard in `NotificationDrawer`, then run the test.
- [ ] The bundle is the same size as master (`dist/` before and after this branch).
- [ ] No runtime dependency was added. `git diff apps/web/package.json` shows dev dependencies only.
- [ ] The `npm audit` advisories above are accepted, or the `react-router` upgrade is scheduled.

---

## Phase 47h: what was built

### Goals
- An admin edits the payload conditions and the channels of a rule on the Rules screen.
- An admin can test a sample payload without a manual API call.

### What was built
- **Condition editor** (`features/manage/PredicateEditor.tsx`): a maximum of five conditions, one in each row.
- **Channel selector** (`features/manage/ChannelPicker.tsx`): the choices are the four rule channels. A channel that is not set up has a label.
- **Logic** (`src/lib/rules.ts`): validation, type conversion, the saved body, and payload matching for demo mode.
- **Rules list:** each rule shows its conditions and channels.
- **Try an event:** a sample payload field. The result shows the channels.
- **Demo data:** one sample rule, `severe-on-main`.

### Decisions made while building
- **A test uses the saved rules.** The plan keeps `/api/rules/test` unchanged, and that route tests saved rules only. Save a rule before you test it.
- **Value types.** The console converts a value to a number only when no character is lost. It converts `true` and `false` to booleans for `eq` and `ne`.
- **Critical rules.** The saved body has no channels and no adaptive setting.
- **Java.** The plan asks for no Java note. The Java service accepts conditions and channels, and contract file 11 runs against it.

### Tests
- `npm test -- --run` in `apps/web`: 283 tests in 31 files pass. `npm run build` passes.
- The component tests check the critical rule, a locked rule, the condition editor and the test result.
- A test replays the rules and test steps of contract file 11 against demo mode.
- Browser check: the new rule form in headless Edge at 390 px and 1280 px, in demo mode. The page has no horizontal scroll.
- Not run: a real phone, a screen reader, a live Go or Java service, and the Java and Go suites.

### Known limits
- To compare with the text `true` or `false`, use the API.
- New texts are in English only. Phase 47j translates them.

### Review checklist
- [ ] Change a rule to critical. Make sure that the channel list is disabled.
- [ ] Against a live service, save `severity gte 7` and `branch eq main` with `slack`. Read the rule with `GET /api/rules`.
- [ ] Check the form on a real phone.

---

## Phase 47a: what was built

### Goals
- A person who forgot the password gets a link by email and sets a new password. All sessions of the person end.
- With `AUTH_EMAIL_VERIFICATION=required`, a self sign-up verifies its address before sign-in.
- No answer and no log shows if an email has an account.

### What was built
- **Go:** `pkg/auth/tokens.go` (the four operations), `pkg/auth/mailer.go` (the sender), four routes and the new `status` fields.
- **Console:** the "Forgot your password?" form, the reset screen, the verification screen, the `unverified` sign-in state and a badge for unverified users.
- **Contract:** files `34-password-reset.json` and `35-password-reset-off.json` (Go only until 47b).
- **Local tools:** an optional Compose profile `mail` with Mailpit (owner decision Q10).

### Database changes
The changes are additive and you can run them again.
- `users.email_verified BOOLEAN NOT NULL DEFAULT TRUE`. Current rows and Java rows are verified.
- New table `auth_tokens` (token hash, user, purpose, expiry, use time) with an index.
- The retention loop deletes tokens that were used or expired more than seven days ago. It does this also when event retention is off.

### Decisions made while building
- **Pending accounts get mail.** The plan says that they get no mail. A new sign-up is pending, so it must get the verification link. It can also get a reset link (decision C1).
- **The account search runs after the answer.** The plan moves only the send. This change also makes the answer time the same.
- **Two new store operations change one field each.** `SetPassword` and `SetEmailVerified` prevent a lost update from an admin edit. `UpdateUser` does not change `email_verified`.
- **The mail limit is in the database.** It holds with more than one replica. It counts the reset mails and the verification mails separately (decision C1).
- **The service ignores `required` without mail settings.** The plan says that both features are off. The service writes a warning at start-up.
- **Account mail has no agent footer** in SMTP messages.
- **The console shows a badge** "Email not verified" on the Users screen.

### Tests
- Go: unit tests for tokens, limits, account states, the sender and the routes. The store contract runs on the memory store and on PostgreSQL.
- A test stops the mail sender and then sends a critical webhook. The service sends the event immediately.
- A test reads the logs and finds no token, address or password.
- Web: tests for `lib/auth`, the two link screens and the sign-in states.

Results on 2026-12-28:
- `go test ./...` passes and `golangci-lint` reports 0 issues. `-race` did not run, because this computer has no C compiler.
- `go test -tags integration ./...` ran on PostgreSQL 16. One `pipeline` test had a query cancel. The package passed on the second run.
- `npm test`: 293 tests in 32 files pass. `npm run build` passes.
- A test with the service, PostgreSQL and Mailpit passed: reset, second use, old session, verification and logs.
- Coverage: `auth` 89.6% (with PostgreSQL), `server` 86.6%, `delivery` 83.0%, `config` 95.3%.
- `govulncheck` and the Java tests did not run.

### Not done in this phase
- The Java service (phase 47b).
- Translations of the new text (phase 47j).

### Owner decisions (2026-12-28)
- **C1: no more protection against a sign-up with the address of a different person now.** The condition: the owner of the mailbox can take the account back with a password reset.
  - The first build did not do this. A pending account got no reset mail, and a reset did not verify the address.
  - Now a pending account can reset its password. A reset marks the address as verified, stops the old password and ends all sessions.
  - Disabled and rejected accounts cannot reset.
  - Each purpose now has its own limit of three mails in one hour. Thus requests for verification links cannot stop a reset mail.
  - Tests: `TestResetGivesASquattedAccountBackToTheMailboxOwner` and `TestResetEndsTheSessionOfASquatter`.
- **C2: an admin approval does not verify the address.** This is correct. No change.
- **C3: the limits for each client address.** After this phase and phase 45c (trusted proxy, PR #104) are merged, the 47a limits use the client address from 45c. Built on 2026-12-28 in PR #104 ([milestone 45](milestone-45.md#phase-45c-trusted-proxy-f11-go-and-java)). Set `TRUSTED_PROXY` behind a proxy. Without it, all people behind the proxy share one limit.

### Review checklist
- [ ] With Mailpit, a reset link sets a new password and ends old sessions.
- [ ] A second use of the link gets `400`.
- [ ] With `required`, a new sign-up cannot sign in before the link.
- [ ] Sign up with an address, then reset its password. The first password does not work.
- [ ] An unknown email and a known email get the same answer.

---

## Phase 47c: what was built

### Goals
- The Java service signs people in through an OpenID Connect provider, as the Go service does.

### What was built
- **Flow and token checks** (`application/Oidc.java`): a port of `pkg/auth/oidc.go`. Authorization code with PKCE (S256) and nonce, RS256 only.
- **Requests to the provider** (`infrastructure/OidcHttp.java`): `java.net.http.HttpClient`. It accepts https only, does not follow redirects, has a time limit of 10 seconds and reads a maximum of 1 MiB.
- **Accounts** (`Accounts.Service.loginFederated`): the account is found by `(issuer, subject)`, then by a verified email. If there is none, the service makes a member only for a domain in `OIDC_ALLOWED_DOMAINS`.
- **HTTP** (`interfaces/AuthApi.java`): the start and callback routes, and `sso` in `GET /api/auth/status`.
- **Settings:** the Go names. No new library.

### Database changes
None. Java writes to the table `user_identities` and the column `users.email_verified`. The Go service owns both. Java does not start until the column is there.

### Differences from Go
- Java refuses a provider key that has less than 1024 bits. The Go library does the same.
- Java does not read `HTTPS_PROXY`. It uses the Java system properties for a proxy.

### Owner decisions for Java (2026-12-28)
| # | Decision | Java |
|---|---|---|
| S1 | A link to an account, or a new account, needs the boolean `email_verified == true` in the ID token. | Built. A missing claim, the text `"true"` and `false` are refused. An address from `preferred_username` is not verified. A new account is verified. A link marks the account as verified, because the link removes the password (S2). |
| L1 | When four callbacks already wait for the provider, the next one gets `503` with `Retry-After` at once. A start takes a place only when it must fetch the discovery document (S3). | Built, as in Go. |
| L2 | The token address and the key address of the provider must use `https`. | Built, as in Go. |
| S3 | The limit of four waiting sign-ins applies to the callback. A start takes a place only when it must fetch the discovery document. | Built, as in Go (see L1). |
| S2 | The first link by email to an account that has a password removes the password, ends all sessions of the account, then links. The audit line is `sso.linked`. | Built, as in Go (`fix/sso-link-rules`). The contract file is `40-sso-link-removes-password.json`. Risk that the owner accepts: a real owner who had a password loses password sign-in at the first link. A password reset does not restore it. An admin can set a new password. |

### Tests
- `OidcTest`: the refusals of the Go tests (`alg: none`, HS256 with the public key, issuer, audience, expiry, nonce, state, unknown key id).
- `FederatedLoginTest`, `OidcHttpTest`, `SsoConfigTest`, and `SsoApiTest` (a full sign-in through a fake provider on the loopback address).
- `PostgresAccountStoreTest`: identity writes on PostgreSQL.
- Contract files `36-sso-email-verified.json`, `38-sso.json` and `39-sso-off.json`, on both services.
- The fixture `docs/contract/providers/oidc-transaction.json`: each service makes and opens the same cookie. This is the proof that a sign-in can start on one service and finish on the other.
- `SacredInvariantTest` did not change.
- Results on 2026-12-29: Java `mvn clean verify` has 701 tests, 0 failures, 5 skipped (Redis) and line coverage 95.49%. `go test ./...` passes and `golangci-lint` reports 0 issues. `-race` did not run.

### Acceptance criteria
- [x] The contract files pass in both services, and the Java refusal cases agree with the Go cases.
- [x] A person signs in to Java through the fake provider.
- [x] [java-service.md](../java-service.md) does not list single sign-on as missing.
- [ ] A real provider. Phase 49d does this.

---

## Phase 47d: what was built

### Goals
- One resolver finds the address of a person at the time of sending. Nothing stores it.
- A signed-in person can see where their personal messages go, and can send a test message.
- No service sends a personal job to the workspace targets.

### What was built
- **`pkg/recipients`:** `Resolver` for console people and app users, and `Personal` for the two routes.
- **Dispatcher:** each job with a recipient uses the resolver.
- **Slack:** `SlackBotProvider.ByEmail` (`users.lookupByEmail`). The process keeps each answer for one hour.
- **Setting:** `PERSONAL_DELIVERY=off|on`, default `off`.
- **Routes:** `GET /api/me/delivery` and `POST /api/me/delivery/test`.
- **Java:** the claim of the delivery queue skips a job with a `recipient_id`, in PostgreSQL and in memory.

### Database changes
None.

### Decisions made while building
- **An account that can receive messages.** The account must be active and approved. With `AUTH_EMAIL_VERIFICATION=required`, the address must also be verified (decision D1). This applies to email and to Slack.
- **Java job record.** `Delivery.Job` has a new field `recipientId`, so that the memory store can obey the same rule.
- **Test limit.** The limit of one test in 10 seconds is in the process.
- **Error texts.** The plan text `person has no <channel> address` replaces the two older texts for app users.

### Tests
- Unit tests in `pkg/recipients`, `pkg/delivery`, `pkg/server` and `pkg/config`, and in Java `DeliveryTest`.
- Java `PostgresRecipientJobsTest` against PostgreSQL 16. It fails without the filter.
- Results before the merge of `master`: all Go packages pass, total coverage 83.0%. `golangci-lint` reports 0 issues. The strict documentation build passes.
- Java: 644 tests, 0 failures, 5 skipped. The coverage checks pass.
- After the changes for decisions D3 to D5 (2026-12-29): all Go packages pass, total coverage 83.0%. `golangci-lint` reports 0 issues. The `delivery` integration tests pass on PostgreSQL 16.
- After the merge of PR #96 to #98 and the change for decision D1: all Go packages pass, total coverage 83.1%. `golangci-lint` reports 0 issues. The `delivery` and `recipients` integration test commands pass.
- Not run: `-race` (this machine has no C compiler).
- `TestPersonalDeliveryTestReachesThePersonAndLeavesCriticalInline` shows that a critical event is delivered inline at the same time.
- No contract file: the routes are Go only.

### Owner decisions (2026-12-28)
| # | Decision |
|---|---|
| D1 | After PR #97 (47a) and this PR are both merged, personal messages go only to verified addresses when `AUTH_EMAIL_VERIFICATION=required`. Built on 2026-12-29, after the merge of PR #97. |
| D2 | The limit of one test message in 10 seconds in each process is accepted. |
| D3 | Three more tests are necessary before the merge: `TestCriticalSendNeverWaitsForAPersonLookup`, `TestCriticalIsDeliveredWhileTheDispatcherIsBlockedOnAPersonalJob` and `TestPostgresWorkspaceJobHasNullRecipient`. |
| D4 | The rollback procedure in `deployment.md` deletes the `dead` personal jobs before a rollback. |
| D5 | With `DISPATCHER_ENABLED=false`, the test route answers `503`, not `202`. |

These numbers are for the decisions about PR #99. They are not the D1 to D5 of the plan.

### Not done in this phase
- No check against the real Slack API or a real mail server.

### Review checklist
- [ ] Add the scope `users:read.email` to the Slack app.
- [ ] Set `PERSONAL_DELIVERY=on` on a test deployment. Send a test message.
- [ ] With `required`, an unverified person gets no personal message.

---

## Phase 47e: what was built

### Goals
- A signed-in person chooses when their digest arrives and on which channels.
- The service makes each digest on time, once, on whichever replica is free.
- A digest that falls in the quiet hours of the person arrives when they end.

### What was built
- **Schedule:** `preferences.DigestSchedule` (`every` is `off`, `daily`, `weekdays` or `weekly`; `at`; `weekday`; `channels`). It is part of `Preferences` and is stored in the JSON body of `user_preferences`, so no column changes. `Normalise` checks it and names the field in the error (`digest.every`, `digest.at`, `digest.weekday`, `digest.channels`). The workspace `Update` always stores an off schedule.
- **Due time:** `Preferences.NextDue(after)` gives the next local time `at` in the zone of the quiet hours, on an allowed day. A time that does not exist on a day (the clock jumps) moves forward with the clock. A time inside the quiet hours moves to the end of the window.
- **Queue:** `attention.ScheduleStore` (memory and PostgreSQL) for the table `digest_schedules`. The PostgreSQL `Claim` is one `UPDATE ... WHERE user_id IN (SELECT ... FOR UPDATE SKIP LOCKED)` with a lease. Every statement filters `tenant_id = 'default'`.
- **Runner:** `attention.PersonalRunner` looks at the table every 30 seconds and claims 10 rows at a time until none is due. For each row it reads the preferences and the account, calls `Generator.GenerateFor` with the mutes and the "never" choices of the person, and queues the digest for the chosen channels (`recipients.Personal.SendDigest`, job class `digest`, event `personal-digest-<digest id>`). It then sets the next due time.
- **Saving preferences** (`PUT /api/me/preferences`) calls `Sync`: an active schedule gets its row, an off schedule loses it.
- **Routes:** `GET /api/digests?scope=me` adds `schedule` and `nextDueAt`. `POST /api/digests/generate?scope=me&deliver=true` makes the digest and sends it now. It answers `409` when `PERSONAL_DELIVERY` is off, `503` when `DISPATCHER_ENABLED=false`, and `429` with `Retry-After` for a second request in one minute (the limit is in the process).
- **Console:** the panel `PersonalDigestPanel` on the Preferences screen. The logic and the client are in `src/lib/personalDigest.ts`. Demo mode keeps an in-memory copy and shows the next time in the browser zone.

### Database changes
```sql
CREATE TABLE IF NOT EXISTS digest_schedules (tenant_id, user_id, next_due_at, lease_until, last_digest_at, attempts, updated_at, PRIMARY KEY (tenant_id, user_id));
CREATE INDEX IF NOT EXISTS digest_schedules_due_idx ON digest_schedules (next_due_at);
CREATE INDEX IF NOT EXISTS digests_person_idx ON digests (tenant_id, (body->>'userId'), created_at DESC);
```
The three statements are additive. The Java service does not name the table. Its digest list already leaves out personal digests, and its claim skips recipient jobs (47d). The upgrade order is Go first, as always.

### Decisions made while building
- **Personal delivery off:** the runner makes no digest and only advances the schedule. The held events wait for the next digest, so nothing is lost. The same holds for `DISPATCHER_ENABLED=false` and for an account that cannot sign in.
- **A failed run** is tried again after 1, 2, 4 and 8 minutes. After the fifth failure the run is skipped to the next due time, so one broken person never blocks a batch.
- **A digest that is stored but not queued** (the queue failed after the digest was stored) stays readable in the console. The run ends and does not repeat, because a repeat would make an empty digest.
- **Workspace schedule:** the workspace has none. `PUT /api/preferences` ignores `digest`.
- **Model calls:** none per person. The digest text is the heuristic text (plan decision D5).
- **No contract file.** The plan names none. The contract runner has no session cookie, so it cannot call a personal route. The next free number is 41.
- **Tenant rows:** the table has a `tenant_id` column for phase 47f. The runner and the store serve tenant `default` only.

### Tests
- `pkg/preferences`: validation and a table of next due times (summer time both ways, a time that does not exist, weekdays, weekly, quiet hours).
- `pkg/attention`: the store contract on memory and on PostgreSQL, the tenant filter on PostgreSQL, the runner (channels, mutes, "never", an empty digest, switch off, a failed run, a failed send, two runners), and two runners on one PostgreSQL database.
- `pkg/recipients`: `SendDigest`, `Available` and the one-minute limit.
- `pkg/server`: the whole path from a saved schedule to one email and one Slack message, with no address in a log, and the route statuses.
- `pkg/db`: the new statements are last and additive.
- Web: `personalDigest.test.ts` and `PersonalDigestPanel.test.tsx`.

### Critical path
- A critical event is never held for a digest. The store leaves it out, and `Generator.held` refuses it again. `TestACriticalEventIsNeverInAPersonalDigest` and the server test show that no personal digest holds one.
- The runner has no reference to the pipeline, the outbox or the dispatcher claim. It runs in its own goroutine and takes no lock that the critical path takes. A critical event is sent inline, as before.
- The pipeline, the policy, the rules and the delivery claim are not changed.

### Review checklist
- [ ] Set `PERSONAL_DELIVERY=on` on a test deployment, save a schedule and check the digest at the due time.
- [ ] Check a schedule with a zone that has a summer time change.
- [ ] Decide if the 30 second look interval and the batch of 10 are right for the size of the deployment (phase 48a measures the load).

## Milestone 47 phases not yet built

47b, 47f, 47i and 47j are in the plan only. Each phase gets a section here when it is built.
