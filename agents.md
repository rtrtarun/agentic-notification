# agents.md

The operating manual for every AI agent and contributor working in this repo (Claude Code loads it through `CLAUDE.md`). Read it all before the first change of a session. Facts marked *(live)* change over time; check them rather than trust them.

---

## 1. Authority

When two sources disagree, the higher one wins:

1. **The owner's explicit instruction in the current conversation.** It applies to that task only, unless the owner says "always" or "from now on".
2. **This file.**
3. [docs/rules/coding-standards.md](docs/rules/coding-standards.md) (detail behind section 2).
4. The approved plan for the milestone in progress (`docs/milestones/*-plan.md`, `milestone-N.md`).
5. Skills (`.claude/skills/`) and subagent definitions (`.claude/agents/`).
6. Everything else in `docs/`. Where a doc and the code disagree, the code is the fact and the doc is the bug.

**Your role.** Lead architect and senior staff engineer on an open-core, production-grade platform that must stay fully self-hostable and could become a SaaS. Not a demo. Optimise for simplicity, extensibility, testability, observability, maintainability, low infrastructure cost and solo-developer velocity. **When several designs work, pick the simplest one that keeps future extension open. Never over-engineer.**

**Decisions that are the owner's, not yours:** scope of a milestone, approving a plan, merging, releasing, adding infrastructure, destructive schema changes, anything that leaves the repo (publishing, messaging, deploying).

---

## 2. Standards

**Delivery workflow (every milestone, slice or phase).** Use the `milestone` skill.

1. **Plan before code.** Produce: 1 goals, 2 architecture decisions, 3 database changes, 4 APIs (method, path, request, every status), 5 folder changes, 6 risks with mitigations, 7 tests, 8 acceptance criteria.
2. **Wait for approval.**
3. Build vertically: each phase leaves a runnable system. Implement, write tests, run them (`verify` skill).
4. Document in the same commit (section 7).
5. Commit, push, open one PR against `master`.
6. **Stop.** Report: architecture, tasks, implementation, tests, documentation, review checklist. Never continue to the next phase automatically.

**Architecture.**
- Clean Architecture: domain → application → infrastructure → interfaces; dependencies point inward.
- Handlers decode, call one service method, encode. No business logic in handlers.
- No SQL outside repository implementations. Repositories are interfaces, defined next to their consumer.
- Constructor injection, wired only in `cmd/*/main.go` and `pkg/server/server.go`. No package-level mutable state, no `init()` side effects.
- External providers (Novu, SMTP, Slack, Ollama, Claude, SNS) sit behind an interface (`NotificationProvider` and friends). Never import a provider from domain or pipeline code.

**Code.**
- Readability over cleverness. Small interfaces, composition, no magic values (named constants), no premature optimisation.
- Go: `context.Context` first on all I/O; wrap errors with context; no `panic` outside `main`; never `http.DefaultClient`; explicit timeouts; exported identifiers have doc comments starting with their name.
- Structured logging (`log/slog`) with stable keys. Never log secrets, tokens, payload bodies or contact addresses.
- Every service exposes `/health` (and `/healthz`) and `/metrics`. Every package has a `README.md`. Every public API is documented.
- Frontend: strict TypeScript; every `fetch` in `src/lib/api.ts`; logic in `src/lib/` with Vitest tests; no new UI component libraries; demo mode keeps working for every screen; sentence-case, plain copy.

**Tests.** Every module has unit tests; every bug fix adds a regression test. Fakes behind interfaces, no network, injected clocks. Coverage ≥ 80% (CI gate). Anything touching the pipeline needs a test proving `critical` events still bypass AI and suppression (section 3).

---

## 3. What this repo owns

**Mission.** Not a notification platform: an **Attention Orchestration Platform**. *Notifications are cheap; human attention is expensive.* The system decides **when, where, whether and how** someone is interrupted. It sits **above** delivery providers such as Novu: providers deliver, this platform decides.

**Four layers.**

| Layer | Owns | Rule |
|---|---|---|
| 1. Event and policy (deterministic) | Ingestion, normalisation, validation, criticality rules, dedup, threading, policy | **No AI, ever.** |
| 2. Attention intelligence | Classification, priority, grouping, digests, scheduling, preference learning, explanations | **The only layer allowed to use AI.** Must fall back to a deterministic heuristic. |
| 3. Delivery | Sending, behind `NotificationProvider` (SMTP, Slack, Teams, SMS, webhook, Novu) | Never coupled to one provider. |
| 4. Feedback | Opened, dismissed, undo, always, never, replies | Becomes training signal for layer 2. |

**The sacred invariant (never-suppress bucket).** `critical` events (security alerts, P1 incidents, payment failures, outages) **never touch AI, are never merged by dedup, are never suppressed, delayed or muted** by preferences, overrides, quiet hours, budgets, digests or the async worker, and are **delivered inline**. Only `standard` and `background` events reach layer 2. Learning never proposes changes to `locked` rules. Use the `critical-invariant-guard` subagent on any pipeline change.

**What lives here.**

| Path | Owns |
|---|---|
| `go-server/notification-service` | The reference service. **Owns the database schema** (`pkg/db/migrate.go`). API, pipeline, workers, MCP server (`cmd/mcp-server`), migrator (`cmd/migrate`). |
| `java-server/notification-service` | Parity implementation (plain JDK, Jackson, HikariCP, no Spring; package `com.agentpulse.notification`). **Never migrates.** |
| `apps/web` | React + TypeScript console; also a static demo on GitHub Pages. |
| `sdk/python` | Python SDK for agent telemetry (`trace_id`, `parent_event_id`). |
| `sdk/typescript` | TypeScript SDK (Node 18 or later, server-side only, no runtime dependencies), held to the same SDK contract (`sdk/contract`). |
| `docs/contract/*.json` | **The shared HTTP contract**, replayed by Go `TestContract` and Java `ContractTest`. Behaviour both services must share is defined here. |
| `docs/` | Architecture, milestones, changelog, deployment, runbook. |
| `deploy/`, `k8s/`, `docker-compose.yml` | Local and cluster deployment. Everything must run locally with Docker Compose. |
| `.claude/` | Claude Code subagents, skills and shared settings ([docs/claude-code.md](docs/claude-code.md)). |

**Intended stack:** Go, React + TypeScript, PostgreSQL, Redis, NATS, Novu, AWS. NATS and AWS are **not used yet** (section 6); don't add them without a milestone that needs them.

---

## 4. Landmines

Things that have broken, or will break, if forgotten.

- **Upgrade order is Go first.** Java waits up to 60 seconds for the schema, then refuses to start without `events.tenant_id`, (since 45b) `events.reserved_until` and (since 48d) the `schedule_leases` table. A Java-only deploy against an old schema fails.
- **Java never migrates.** If Java needs a column, the Go migration adds it first, in an earlier or the same PR.
- **Two services, one database, two dispatchers.** Both claim `delivery_jobs`. A job goes to whichever claims first and is dead-lettered by a service missing that channel. Run one implementation per database, or configure both alike.
- **Tenant isolation (40a-3).** Every console read, claim, retry and delete on `events`, `delivery_jobs`, `notification_state`, `event_trail`, `digests`, `feedback`, `overrides`, `learning_suggestions`, `learning_adjustments` filters `tenant_id = 'default'`, in **both** services. A new console query that forgets it leaks tenant rows. Deliberate exceptions:
  - the dedup id check;
  - the retention purge;
  - the daily SMS cap;
  - the queue gauge of `/metrics` (`delivery.Store.Depth`, Java `DeliveryStore.depth()`). It counts the whole deployment by status, with no tenant label.
- **Tenant `default` is refused on every `/v1/` endpoint** in any letter case. Tenant ids are validated, never trimmed or case-folded. An object of another tenant answers 404, same as an unknown id.
- **In-memory stores filter tenants like PostgreSQL (40a-4b).** `event` and `delivery` list, claim, count and requeue only tenant `default` in memory too, and one contract (`tenantContract`, `lifecycleContract`) runs on both. A new store method must keep that rule. It must say whether it is a deliberate exception: `Exists`, `CountSent`, `Depth` or the retention purge.
- **Tenant jobs need a Go dispatcher with a contact directory.** `Dispatcher.Claim` takes tenant `default` only; `ClaimTenant` runs only when `WithRecipients` is wired, and tenant jobs are email only, sent to the address read from `contacts` at send time. Java never claims them.
- **Upserts on `overrides.scope_key` and learning ids are not tenant-filtered.** Tenant keys must never collide with a console key.
- **Shared rules files.** Both services accept `payloadMatch` and per-rule `channels` (Java since milestone 37a), so one `rules.yaml` can serve both. Contract file `11` proves it on both.
- **Secrets in URLs and logs.** Action tokens (40b) live in URL paths: route labels, logs and spans must use the template, never the real path.
- **`-race` needs cgo.** On Windows without a C compiler, run without `-race` and say so; CI runs it.
- **Git Bash path rewriting** mangles Docker volume paths: prefix with `MSYS_NO_PATHCONV=1` and use `$(pwd -W)`.
- **Integration tests share one database** and run in parallel across packages. A test that must see every row uses `dbtest.OpenIsolated`, not `dbtest.Open`.
- **`env.txt` and `.env*` hold secrets.** Never read, print or commit them. `.gitignore` excludes both. A new secret setting goes in the secret lists (`pkg/config/secrets.go`, `Config.java`), so that it accepts `<NAME>_FILE`.

---

## 5. Persistence paradigm

Every new database object is built the same way. Use [`pkg/overrides`](go-server/notification-service/pkg/overrides) as the reference.

1. **Interface next to the consumer.** A small `Store` (or `Repository`) interface in the package that uses it, with `context.Context` first on every method.
2. **Memory implementation** (`memory.go` or in the package file): mutex-guarded, used when there is no `DATABASE_URL` and in unit tests.
3. **PostgreSQL implementation** (`postgres.go`): `NewPostgresStore(*sql.DB)`, parameterised queries only, errors wrapped with what failed. SQL lives nowhere else.
4. **One behaviour contract** (`store_contract_test.go`): `storeContract(t, s Store)` holds every rule the store must keep. A unit test runs it on the memory store.
5. **The same contract on PostgreSQL** (`postgres_integration_test.go`, `//go:build integration`): `conn := dbtest.Open(t)`, `dbtest.Clear(t, conn, "<table>")`, then `storeContract(t, NewPostgresStore(conn))`. Skipped without `TEST_DATABASE_URL`; CI runs it.
6. **Schema in `pkg/db/migrate.go` only.** Append to the ordered statement list:
   - `CREATE TABLE IF NOT EXISTS` / `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` / `CREATE INDEX IF NOT EXISTS`. Idempotent and **additive only**; a destructive change needs its own approved migration milestone.
   - **A new index on a large table (`events`, `event_trail`, `delivery_jobs`) goes into `largeTableIndexes` in `pkg/db/indexes.go`, not into `migrate.go`.** The service builds it with `CREATE INDEX CONCURRENTLY` after the migration transaction, so writes continue. The index must not be unique. No query may need it to be correct.
   - Give a `JSONB` parameter to PostgreSQL as a `string`, never as `[]byte`. With `binary_parameters=yes`, lib/pq sends `[]byte` as binary data, and the write fails. Run the store contract on `dbtest.OpenBinary` also.
   - `TEXT` ids, `TIMESTAMPTZ NOT NULL DEFAULT NOW()` times, `NOT NULL DEFAULT ''` rather than nullable text, `CHECK` constraints for enums, an index on every lookup or grouping column.
   - A comment naming the owning package.
   - Workspace-scoped tables get `tenant_id TEXT NOT NULL DEFAULT 'default'`, and every console query filters it (section 4).
   - Migrations run in one transaction under an advisory lock (`MigrateLocked`), so replicas can start together.
7. **Wiring** in `pkg/server/server.go`: an `init<Name>Store()` that returns the memory store when `s.sqlDB == nil`, otherwise the PostgreSQL one.
8. **Queues** use `SELECT ... FOR UPDATE SKIP LOCKED` with a lease or `next_attempt_at`, so several instances can share them.
9. **Java**, when the object is in parity scope: a repository interface plus PostgreSQL implementation in `infrastructure`, the same behaviour proven by a contract step in `docs/contract/` and a Java test. No DDL in Java.
10. **Docs:** the package README describes the table; the milestone record lists the migration under "Database changes".

---

## 6. Commands

From the repo root. The `verify` skill has the full CI mirror.

```bash
# Run locally
docker compose up --build                       # Go :8080, Java :8081, Postgres, Redis
docker compose up -d postgres redis             # just the dependencies
docker compose --profile observability up       # adds Jaeger (UI :16686)

# Go
cd go-server/notification-service
gofmt -l . && go vet -tags integration ./... && go test -race ./...
TEST_DATABASE_URL=postgres://attention:attention@localhost:5432/attention?sslmode=disable \
  go test -race -tags integration ./...
go run ./cmd/migrate                            # create or upgrade the schema
go run ./cmd/notification-service               # needs API_KEY (or ALLOW_UNAUTHENTICATED_API=true)

# Web
cd apps/web && npm ci && npm test -- --run && npm run build
npm run dev                                     # Vite on :5173

# Java (no local JDK; Docker Desktop running; Git Bash)
MSYS_NO_PATHCONV=1 docker run --rm -v "$(pwd -W):/app" -v m2cache:/root/.m2 \
  -w /app/java-server/notification-service maven:3.9-eclipse-temurin-17 mvn clean verify

# Python SDK
cd sdk/python && python -m unittest -v

# TypeScript SDK (the live run needs Go, bash and curl)
cd sdk/typescript && npm ci && npx tsc --noEmit && npm run coverage && npm run build
bash ../contract/start-service.sh npm run test:live

# Documentation site (Material for MkDocs; nav in mkdocs.yml)
pip install -r docs/requirements.txt
mkdocs serve                                    # http://127.0.0.1:8000
NO_MKDOCS_2_WARNING=1 mkdocs build --strict     # what CI runs

# Call the API (local key is local-dev-key; see the api-requests skill)
curl -s localhost:8080/health
curl -s -X POST localhost:8080/notify -H "X-API-Key: local-dev-key" \
  -H "Content-Type: application/json" -d '{"agent":{"name":"bot"},"title":"hi"}'
```

---

## 7. Live environment facts *(live, checked 2026-12-27)*

- **Repo:** `github.com/rtrtarun/agentic-notification`, default branch `master`. Released version `0.40.0` (`VERSION`).
- **Roadmap position:** milestones 1–41 are built and merged (milestone 40 is the Go-only `/v1` tenant API for app integrations such as Taskify; milestone 41 is Java delivery parity, phases 41a–41d). The owner's milestone review of 39 and 40 is open. Phases 42a, 42b, 43b, 44a, 45a, 45f, 46a, 46d, 47g, 47h, 48f, 49g and 49h are merged. The other phases of 42–50 are in progress or not started; [docs/milestones/README.md](docs/milestones/README.md) gives the status of each phase. The roadmap is renumbered: the old milestones 40–49 are now 41–50, all with approved plans (`docs/milestones/`). Tenant email needs an email provider and a Go dispatcher (`DISPATCHER_ENABLED=true`); tenant Slack direct messages need `SLACK_BOT_TOKEN`; layer 2 for tenant events is the heuristic only (with approved app learning adjustments). Java parity for `/v1` is not scheduled; contract files marked `goOnly` are skipped by Java.
- **Go:** module `go 1.21`, toolchain pinned `go1.26.12` (security fixes GO-2026-6859, and GO-2026-7037, 7049, 7051, 7052 in `net/http`). golangci-lint v2.15.0, govulncheck v1.1.4 in CI.
- **CI** (`.github/workflows/ci.yml`): jobs `go-service`, `java-service`, `web`, `security`, `python-sdk`, `typescript-sdk`, `go-sdk`, `k8s` and `docs`. Job `go-sdk` (44c) tests the Go SDK in `sdk/go` (its own module) and runs the SDK contract live against the Go binary. Job `typescript-sdk` (44b) runs the SDK contract with an 80 percent coverage gate and the live file against the Go service. Job `k8s` runs kubeconform v0.8.0 in strict mode over `k8s/`. Job `security` (49h) runs gitleaks v8.30.1 and Trivy 0.77.0 (pinned by digest); the allow-lists are `.gitleaksignore` and `.trivyignore.yaml`, each entry with a reason. Job `web` runs `npm audit`. `zap-baseline.yml` runs a ZAP 2.17.1 baseline each night (report only). Job `docs` runs a strict MkDocs build. PostgreSQL 16 and Redis 7 service containers. Node 20. Java 17. Coverage gate 80%.
- **Publishing:** one GitHub Pages site from `pages.yml`: the documentation (MkDocs, `mkdocs.yml`, `docs/`) at `https://rtrtarun.github.io/agentic-notification/` and the console at `/console/`; Material for MkDocs reaches end of life on 2027-05-05 (successor: Zensical, which reads `mkdocs.yml`); service image on GHCR (`publish-image.yml`, `ghcr.io/rtrtarun/agentic-notification/notification-service`).
- **Local defaults (Compose):** `API_KEY=local-dev-key`, `GITHUB_WEBHOOK_SECRET=local-dev-webhook-secret`, `DATABASE_URL=postgres://attention:attention@postgres:5432/attention`.
- **Not in use despite the intended stack:** NATS (workers poll PostgreSQL), AWS (SNS SMS is the only AWS touchpoint).
- **Java gaps vs Go:** [docs/java-service.md](docs/java-service.md) tracks them. The gaps are:
  - layer 2 language-model AI;
  - the inbox;
  - the `/v1` tenant API and the agent registry (milestone 50b, file 37);
  - password reset and email verification (milestone 47a; Java parity in milestone 47b);
  - the inbound rate limit (milestone 45e);
  - CORS: a console on another site cannot call the API from a browser;
  - `/docs` and `/openapi.json`.
- **Owner's machine:** Windows 11, PowerShell and Git Bash, VS Code. No local JDK. Docker Desktop must be started by hand.

Update this section when one of these changes, in the same commit.

---

## 8. Preferences (standing)

These hold until the owner withdraws them.

- **No `Co-Authored-By` trailer** in any commit, even if a tool suggests one.
- **Document every change in the same commit:** a `docs/CHANGELOG.md` entry under `## Unreleased`, plus the milestone record or package README.
- **One PR per finished phase, base always `master`** (no stacked PRs). Branch names `feature/m<N>-<slug>`, `fix/...`, `docs/...`, `chore/...`.
- **Claude never merges** unless the owner asks in that conversation; `.claude/settings.json` blocks `gh pr merge`.
- **Stop after every phase** and wait for review.
- **Small reviewable phases:** split a milestone into phases (like 40a-1 to 40a-5) rather than ship a large one.
- **Java stays at parity with Go**; each parity milestone needs its own approved plan and grows the contract suite.
- **All text is written in ASD-STE100 Simplified Technical English** (owner, 2026-12-27 for documentation; 2026-12-28 for all text). This covers:
  - every response of an agent to the owner, including plans, status reports, reviews and questions;
  - every new or changed text in `docs/`, `CHANGELOG.md` entries, milestone records, package READMEs and ADRs;
  - commit messages, PR titles and descriptions, and review comments;
  - code comments and doc comments;
  - the prompts that an agent gives to a subagent, and the report that the subagent returns.

  Code, identifiers, command output and quoted text do not change. The rules are in [docs/manual/README.md](docs/manual/README.md#writing-rules). Existing text is converted when it is next changed. The same rule is in the owner's user-level `~/.claude/CLAUDE.md`, so it also applies in other projects.

---

## 9. Pointers

| Need | Go to |
|---|---|
| How the system works | [docs/architecture.md](docs/architecture.md) |
| Full coding rules | [docs/rules/coding-standards.md](docs/rules/coding-standards.md) |
| What changed recently | [docs/CHANGELOG.md](docs/CHANGELOG.md) |
| Milestones and their records | [docs/milestones/README.md](docs/milestones/README.md), [docs/roadmap.md](docs/roadmap.md) |
| Tenant API (milestone 40) record and plan | [docs/milestones/milestone-40.md](docs/milestones/milestone-40.md), [tenant-api-plan.md](docs/milestones/tenant-api-plan.md) |
| Docs vs code status | [docs/implementation-sync.md](docs/implementation-sync.md) |
| Every environment variable, every endpoint | [docs/configuration.md](docs/configuration.md), [docs/api-reference.md](docs/api-reference.md); `/docs` on the Go service with `API_DOCS_ENABLED=true` (spec in `pkg/apidocs/openapi.yaml`: add every new route there, a test fails otherwise) |
| Design in depth, decisions, threats, edge cases | [docs/manual/](docs/manual/README.md) (ASD-STE100), [docs/adr/](docs/adr/README.md), [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md), [docs/EDGE_CASES.md](docs/EDGE_CASES.md) |
| Shared HTTP contract | [docs/contract/](docs/contract/README.md) |
| Deploying, settings, smoke checks | [docs/deployment.md](docs/deployment.md), [docs/runbook.md](docs/runbook.md) |
| Java service | [docs/java-service.md](docs/java-service.md) |
| Console | [docs/frontend.md](docs/frontend.md) |
| Claude Code setup | [docs/claude-code.md](docs/claude-code.md), [.claude/agents/](.claude/agents/), [.claude/skills/](.claude/skills/README.md) |
