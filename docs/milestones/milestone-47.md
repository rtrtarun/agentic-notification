# Milestone 47: identity and console

Plan: [milestone-47-plan.md](milestone-47-plan.md) (approved 2026-12-05). Each phase is one PR against `master`; work stops after each phase for review.

**State (2026-12-27): phase 47g is built and awaiting review. No phase is merged.** Phase 47f waits for Taskify (owner decision D6). The other phases are not started.

| Phase | Scope | Services | Status |
|---|---|---|---|
| 47a | Password reset and email verification | Go, console | not started |
| 47b | The same in Java | Java | not started |
| 47c | Single sign-on in Java | Java | not started |
| 47d | Address resolution for console people; personal delivery switch | Go, one Java filter | not started (needs the Slack app scope, owner action D2) |
| 47e | Personal digests on each person's schedule | Go | not started |
| 47f | App users' preferences and digests | Go | waiting for Taskify (D6) |
| 47g | Component test harness for the console | console | built, awaiting review (branch `chore/m47g-component-tests`) |
| 47h | Rule predicates and per-rule channels on the Rules screen | console | not started |
| 47i | My preferences, my digest, channels | console | not started |
| 47j | Translations for the screens added since milestone 16 | console | not started |

## Phase 47g: what was built

### Goals
- Console components can be rendered in tests, so the screens in 47h to 47j get component tests. The first tests pin the part of the critical invariant that the interface controls: a critical event never offers "Never notify me".

### What was built
- **Dev dependencies, pinned (owner decision D7):** `jsdom` 26.1.0 and `@testing-library/react` 16.3.3 in `apps/web/package.json`. The lockfile also gains `@testing-library/dom` 10.4.2 as a peer dependency. Nothing is added to the runtime dependencies, so the bundle is unchanged. No UI component library was added.
- **Environment per file:** Vitest keeps the `node` environment by default (`apps/web/vite.config.ts`). A component test opts into jsdom with `// @vitest-environment jsdom` on its first line, so the `src/lib/` tests run as before.
- **Render helper, `apps/web/src/test/render.tsx`:** `renderWithProviders` wraps the language, router, app state and toast providers, starts in demo mode, replaces `fetch` with a stub that fails (so a test can check that nothing was requested), and resets browser storage and the demo inbox after each test.
- **Component tests (24 in four files):**
  - `features/inbox/NotificationDrawer.test.tsx` (7 tests): a critical event's detail sheet never offers "Never notify me" and says why, for each demo critical event; it offers no way to lower the priority, and still does not after other feedback; a standard event (`demo-pr`) does offer "Never notify me" and a priority choice (the control that proves the absence test is real).
  - `components/LoginPage.test.tsx` (14 tests): both fields are required before sign-in; a successful sign-in hands over the person; a pending account explains itself and clears the password; the single sign-on link appears when the service offers it; sign-up requests and the "no account yet" state follow the service's answer. The case with no single sign-on link is not tested.
  - `components/Welcome.test.tsx` (1 test): the welcome screen explains the three attention classes and offers two ways forward.
  - `pages/InboxPage.test.tsx` (2 tests): the demo banner says the data is a sample and offers to connect, with no network request; it is not shown on a connected console.
- **Documentation:** `docs/frontend.md` gains "Writing a component test" and the known-limits line is corrected; `apps/web/README.md` describes `npm test` as covering both kinds of test.

### Decisions made while building
- **Tests query by role and label.** No snapshots, so a markup change does not break a test that is about behaviour.
- **Components never call `fetch` in tests.** Data comes from the demo clients in `lib/` or from a fake passed as a prop. A stubbed response is never used.
- **Absence needs a control.** A test that says something is absent also checks that the same query finds the item where it should be (in `NotificationDrawer.test.tsx`).
- **jsdom has no layout.** Layout, motion and touch behaviour are still checked in a browser, as before.

### Tests
- `npx vitest run` in `apps/web`: **262 tests in 29 files pass** (run on 2026-12-27 in this worktree). Of these, 24 are the component tests above. The rest are the existing `src/lib/` and page tests.
- `npm run build`: passes; the engineer reports that the output is identical to master's. This record does not repeat the size comparison.
- Not run: `-race` and the Go suite (no Go code changed).
- CI: the web job already runs `npm ci && npm test && npm run build`, so the component tests run in CI once this branch is pushed. CI time before and after is not recorded yet.

### Not done in this phase
- **The `unverified` sign-in state test.** The state needs the email verification of 47a, which is not built.
- **An `npm audit` step in CI.** `npm audit` reports 14 advisories already in the tree (3 critical), so a gate would fail on master. This phase adds 2 high advisories that come only from the dev dependencies (`parse5` through `jsdom` 26). They are not in the runtime bundle.
- **The `react-router` advisory.** One runtime advisory already exists in `react-router` (`react-router-dom` 6). The fix is a major upgrade to v7, which needs an owner decision.
- **Browser checks.** No browser check was done for this phase; the component tests run in jsdom.

### Review checklist
- [ ] `npm ci && npm test && npm run build` passes in `apps/web` (262 tests).
- [ ] The critical sheet test fails if "Never notify me" is offered for a critical event (try it by removing the guard in `NotificationDrawer` and running the test).
- [ ] The bundle is the same size as master (`dist/` before and after this branch).
- [ ] No runtime dependency was added (`git diff apps/web/package.json` shows dev dependencies only).
- [ ] The `npm audit` advisories above are accepted, or the `react-router` upgrade is scheduled.

---

## Milestone 47 phases not yet built

47a to 47f, 47h to 47j are in the plan only. Each gets its own section here when it is built.
