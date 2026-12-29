# Contributing

Thank you for helping. This project is built in small, reviewable steps, and a few rules keep it safe to change. They come from [docs/rules/coding-standards.md](docs/rules/coding-standards.md) and [AGENTS.md](agents.md); read those for the full text.

## The one rule that matters most

A **critical** event (a security alert, an outage, a failed payment) must never touch AI, never be merged, muted, delayed, budgeted or deferred, and is always delivered inline to every configured channel. Only a rule makes an event critical, and an agent describing its own event as severe must not change that. If your change is anywhere near that path, add a test that proves the guarantee still holds. Existing examples: `pkg/pipeline/budget_async_test.go`, `pkg/learning/service_test.go`, `pkg/agentevents/agentevents_test.go`.

## Before you start

1. Open an issue, or comment on one, describing what you want to change and why. For anything larger than a fix, say which milestone-sized step it is.
2. Fork the repository and branch from `master`: `feature/<topic>` for new work, `fix/<topic>` for a bug.
3. Prefer one small vertical slice: the change should leave a system that builds, runs and passes its tests.

## What a good change looks like

- **Clean Architecture.** Handlers only decode, call one service and encode. No SQL outside repository implementations. Dependencies are injected in `server.NewServer`; no package-level mutable state or `init()` side effects.
- **Layer 1 stays deterministic.** No AI call outside Layer 2 (`pkg/attention`).
- **Go:** `gofmt -s` clean, `go vet` clean, exported identifiers documented, a `context.Context` first on anything that does I/O, errors wrapped with context, no `http.DefaultClient`, no magic values.
- **Stores get a contract test** that runs against the in-memory implementation always and against PostgreSQL under `-tags integration` (see `pkg/db/dbtest` and any `*_contract_test.go`).
- **Console:** strict TypeScript, no new runtime UI dependencies, all `fetch` calls inside `src/lib/api.ts`, logic in `src/lib/` with Vitest tests, and demo mode must keep working for every screen.
- **Write the test first, or at least with the change.** Every bug fix adds a regression test. Tests use fakes behind interfaces and inject clocks instead of sleeping.

## Run the checks

```bash
# Go
cd go-server/notification-service
gofmt -s -l .                          # prints nothing when clean
go vet ./... && go vet -tags integration ./...
go test -cover ./...
# CI also runs, and you can too if you have a C compiler, PostgreSQL and Redis:
TEST_DATABASE_URL=postgres://... TEST_REDIS_URL=redis://... go test -race -tags integration ./...

# Console
cd apps/web && npm test -- --run && npm run build

# Python SDK
cd sdk/python && python -m unittest
```

CI (`.github/workflows/ci.yml`) also runs golangci-lint, govulncheck and two Go coverage gates of 80 percent. One gate is for the total. One gate is for each package.

If a package must be below 80 percent, add it to `go-server/notification-service/coverage-exceptions.txt` with a reason. The owner approves each line.

To apply the package gate locally, run these commands in the service directory:

```bash
TEST_DATABASE_URL=postgres://... TEST_REDIS_URL=redis://... go test -tags integration -cover ./... > test.log
bash scripts/coverage-gate.sh test.log coverage-exceptions.txt
```

Delete `test.log` after the run. Without PostgreSQL, the gate fails for the packages that need the integration tests.

If you cannot run a check locally, say so in the pull request.

## Document the change in the same commit

- Add an entry at the top of [`docs/CHANGELOG.md`](docs/CHANGELOG.md).
- Releasing a service change? Edit the `VERSION` file (pre-1.0 the minor number follows the milestone, for example `0.40.0`) and write `docs/releases/<VERSION>.md` (it becomes the "Changes included" part of the GitHub Release); the publish workflow builds both images and tags them with it, `/health` reports it, and a GitHub Release `v<VERSION>` is created on the default branch (once per version, so bump it for each release). See [`docs/deployment.md`](docs/deployment.md#releases-and-images).
- For a milestone-sized change, add or update `docs/milestones/milestone-N.md` (goals, decisions, database and API changes, risks, tests, acceptance, known limits). For a package, update its `README.md`.
- If you decided something the design did not say, or could not verify something, record it in [`docs/implementation-sync.md`](docs/implementation-sync.md).
- New settings go in the service README; new routes in `docs/architecture.md` section 19.

Never write that something is verified unless you ran it. A check that could not run is listed as **not verified**.

## Commits and pull requests

- Commit messages are short and imperative, and mention the milestone or area (`feat: ...`, `fix: ...`, `docs: ...`, `test: ...`). **Do not add a `Co-Authored-By` trailer.**
- One milestone per pull request, reviewed before the next begins.
- In the description, say what changed, which commands you ran and their results, and anything you could not verify.
- Do not commit build output (`dist/`, `*.tsbuildinfo`, binaries, `__pycache__`), secrets or `.env` files.
- The secrets in the Compose files are published defaults for local development only. Set your own values in your shell or in a `.env` file; `deploy/env.example` lists the names. A new secret setting goes in the list of secret settings (`pkg/config/secrets.go`, and `Config.java` if Java reads it), so that it accepts `<NAME>_FILE`.

## Security

Please report a vulnerability through a private security advisory on the repository, not a public issue. Do not include real keys, tokens or webhook URLs in issues, logs or tests.

## Licence of contributions

The project uses the [MIT License](LICENSE). When you send a contribution, you agree that it is released under that licence.

## Code of conduct

All people who take part in the project must obey the [code of conduct](CODE_OF_CONDUCT.md). To report a problem, follow the steps in its "Enforcement" section.
