# Milestone 47: identity and console

Plan: [milestone-47-plan.md](milestone-47-plan.md), approved 2026-12-05. Each phase is one PR. The PR targets `master`. Work stops after each phase for review.

**State (2026-12-27): phase 47g is merged. Phase 47h is built and waits for review.** Phase 47f waits for Taskify (owner decision D6). Phase 47c is built and waits for review. The other phases are not started.

| Phase | Scope | Services | Status |
|---|---|---|---|
| 47a | Password reset and email verification | Go, console | not started |
| 47b | The same in Java | Java | not started |
| 47c | Single sign-on in Java | Java | built. Waits for review (branch `feature/m47c-java-sso`) |
| 47d | Address resolution for console people; personal delivery switch | Go, one Java filter | not started. Needs the Slack app scope (owner action D2) |
| 47e | Personal digests on each person's schedule | Go | not started |
| 47f | App users' preferences and digests | Go | waits for Taskify (D6) |
| 47g | Component test harness for the console | console | merged |
| 47h | Rule predicates and per-rule channels on the Rules screen | console | built. Waits for review (branch `feature/m47h-rule-predicates-ui`) |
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

## Phase 47c: what was built

### Goals
- The Java service signs people in through an OpenID Connect provider, as the Go service does.

### What was built
- **Flow and token checks** (`application/Oidc.java`): a port of `pkg/auth/oidc.go`. Authorization code with PKCE (S256) and nonce, RS256 only.
- **Requests to the provider** (`infrastructure/OidcHttp.java`): `java.net.http.HttpClient`. It accepts https only, does not follow redirects, has a time limit of 10 seconds and reads a maximum of 1 MiB.
- **Accounts** (`Accounts.Service.loginFederated`): the account is found by `(issuer, subject)`, then by email. If there is none, the service makes a member only for a domain in `OIDC_ALLOWED_DOMAINS`.
- **HTTP** (`interfaces/AuthApi.java`): the start and callback routes, and `sso` in `GET /api/auth/status`.
- **Settings:** the Go names. No new library.

### Database changes
None. Java writes to the table `user_identities`, which the Go service owns.

### Differences from Go
- Java accepts only https for the token and key addresses that the provider gives. Go examines only the issuer.
- A maximum of four sign-ins can wait for the provider at the same time. One more returns to the console with `signin=failed`. The Java service has a fixed number of HTTP threads, and `critical` events need them.
- Java refuses a provider key that has less than 1024 bits. The Go library does the same.
- Java does not read `HTTPS_PROXY`. It uses the Java system properties for a proxy.

### Tests
- `OidcTest`: the refusals of the Go tests (`alg: none`, HS256 with the public key, issuer, audience, expiry, nonce, state, unknown key id).
- `FederatedLoginTest`, `OidcHttpTest`, `SsoConfigTest`, and `SsoApiTest` (a full sign-in through a fake provider on the loopback address).
- `PostgresAccountStoreTest`: identity writes on PostgreSQL.
- Contract files `34-sso.json` and `35-sso-off.json`, on both services.
- The fixture `docs/contract/providers/oidc-transaction.json`: each service makes and opens the same cookie. This is the proof that a sign-in can start on one service and finish on the other.
- `SacredInvariantTest` did not change.

### Acceptance criteria
- [x] The contract files pass in both services, and the Java refusal cases agree with the Go cases.
- [x] A person signs in to Java through the fake provider.
- [x] [java-service.md](../java-service.md) does not list single sign-on as missing.
- [ ] A real provider. Phase 49d does this.

## Milestone 47 phases not yet built

47a, 47b, 47d to 47f, 47i and 47j are in the plan only. Each phase gets a section here when it is built.
