# Milestone 46 plan: Core resilience and audit

Status: **approved by the owner 2026-12-05.** One pull request per phase against `master`, stopping after each.

Numbering: this is the roadmap's milestone 45, renumbered by the approved [tenant API plan](tenant-api-plan.md). It covers findings L2 to L5 from [implementation-sync.md](../implementation-sync.md#6-audit-findings), the coverage housekeeping and the Kubernetes directories.

## What exists today
- **L2 to L5** were logged on 2026-11-07 and never done:
  - L2: unbounded `SELECT`s
  - L3: N+1 queries in the inbox and analytics
  - L4: query plans of heavy queries
  - L5: discarded errors
- **SQL lives in repositories only:** about 15 Go files under `pkg/` and 9 Java classes under `infrastructure/`. `event.List` (Go) and `listRecent` (Java) are capped at 1000 rows; that window is finding F10, milestone 43.
- **Lint:** golangci-lint v2 runs `errcheck` with the `std-error-handling` exclusion preset, so some ignored errors (for example `Close`) are excluded by design. A rough count finds 19 explicit `_ =` discards in non-test Go code.
- **Coverage:** the CI gate is the **total** of the Go race and integration run (at least 80 percent). Per-package numbers aren't checked. Locally, without a database, `db`, `event`, `feedback`, `inbox`, `mail`, `delivery`, `rules` and `auth` are under 80 percent. Java has its own 80 percent gate, with its PostgreSQL classes excluded.
- **There are three Kubernetes directories, not two:**
  - **Root `k8s/`:**
    - One Deployment runs the Go and Java containers in one pod, both on container port 8080. Containers in a pod share a network namespace, so one of them can't bind.
    - The images (`notification-service-go:latest`, `notification-service-java:latest`) aren't the published GHCR names.
    - No `DATABASE_URL` or `REDIS_URL` reaches the pod, although the example Secret defines them, so two replicas would each keep events in memory.
    - There is no security context and no resource limits.
  - **`go-server/notification-service/k8s/`:** the most complete (non-root, probes, resources, ConfigMap via `envFrom`, every secret from the Secret), but its image is `notification-service:latest`.
  - **`java-server/notification-service/k8s/`:** `SMTP_PASSWORD: "password"` in a ConfigMap and inline in the Deployment (45g moves it to the Secret), and no API key, database, probes or security context.
  - Docs point at `k8s/` (`deployment.md`, `runbook.md`, `architecture.md`). Nothing runs the manifests in CI.

## Guardrails
1. **The sacred invariant holds.** No phase is meant to touch the pipeline. If a 46b fix does, it gets the invariant suite and `critical-invariant-guard`.
2. **The audit is read-only.** Fixes are small and come in their own phase, each with a regression test.
3. **Additive schema only.** An index on `events` needs the owner's explicit approval (see 46b).

## Phases
| Phase | Scope | Branch |
|---|---|---|
| 46a | The audit of L2 to L5 in Go and Java: a results table, with no product code change | `chore/m46a-audit` |
| 46b | Fixes the owner approves from the table (provisional; may split into 46b-1, 46b-2) | `fix/m46b-audit-fixes` |
| 46c | Coverage: per-package numbers in CI, every Go package at 80 percent or more | `chore/m46c-coverage` |
| 46d | One Kubernetes directory that deploys what is published | `chore/m46d-k8s` |

46c and 46d don't depend on 46a or 46b; the owner may reorder them.

---

## Phase 46a: audit L2 to L5

### 1. Goals
- A written, reproducible results table covering every SQL statement and every discarded error in the Go and Java services.
- Every finding classified and routed: fix in 46b, track to a named milestone, or accept with a reason.

### 2. Architecture decisions
- **L2, unbounded reads.**
  - Find every statement by its call site: Go `QueryContext`, `QueryRowContext` and `ExecContext`; Java `prepareStatement`. Searching for the word `SELECT` would miss queries split across lines.
  - Classify each as one of:
    - bounded by `LIMIT`
    - bounded by key (a primary or unique key, or one event's child rows)
    - bounded by design (single-row tables)
    - unbounded, naming the table's growth driver and the endpoint that reaches it
- **L3, N+1 queries.**
  - Run PostgreSQL locally with `-c log_statement=all`, passed on the command line and not committed. Seed it, then call each read endpoint once: inbox, `/api/analytics`, `/api/activity`, digests, learning, traces, the MCP reads.
  - Count the statements per request. An N+1 is a count that grows with the number of rows.
- **L4, query plans.**
  - Run `EXPLAIN (ANALYZE, BUFFERS)` on the heaviest statements from L2, against a seeded database of its own: 200,000 events across 30 days and two tenants, with delivery jobs, feedback and trail rows.
  - The harness is a test in `pkg/db/audit_integration_test.go`, behind `//go:build integration && audit`, using `dbtest.OpenIsolated`.
  - It is run by hand (`go test -tags "integration audit" ./pkg/db -run TestAuditQueryPlans -v`), never by CI's tests. CI's `go vet` gains the `audit` tag so the harness keeps compiling.
  - Java's statements are run through the same seeded database with `psql`, and the commands are recorded.
- **L5, discarded errors.**
  - Go: `_ =`, `_, _ =`, `//nolint:errcheck`, the errors the `std-error-handling` preset hides (`Close`, `Rollback`), and errors that are logged and then ignored.
  - Java: empty or comment-only `catch` blocks, exceptions caught and ignored, and ignored return values.
  - Each is classified as fine (with the reason), "should log", or "should fail".
- **Results table** in `docs/milestones/milestone-46.md`, with the columns `ID | Area | Service | Location (file:line) | Finding | Severity | Proposed action`.
  - Anything about the 1000-row read window is routed to F10 (milestone 43), not fixed here.
  - The record also holds the PostgreSQL version, data sizes and exact commands, so the audit can be re-run.

### 3. Database changes
None. The seed runs only in an isolated test database. Java: nothing.

### 4. APIs
None.

### 5. Folder changes
- **Go:** `go-server/notification-service/pkg/db/audit_integration_test.go`, and a note in `pkg/db/README.md`.
- **CI:** `go vet -tags "integration audit"`.
- **Docs:** `docs/milestones/milestone-46.md` (the table), `implementation-sync.md` (L2 to L5 become "audited; see the table", and new findings are logged with ids), `CHANGELOG.md`.

### 6. Risks
- **Statements are missed.** Mitigation: search by call site, and count the call sites against the table's rows.
- **The seeded data isn't realistic.** Mitigation: its shapes and distributions are stated, and the conclusions are worded relative to them.
- **The harness rots.** Mitigation: it is compiled by CI's `vet`.
- **The audit turns into fixing.** Mitigation: the phase changes no product code.

### 7. Tests
- The harness runs. There are no behaviour tests.
- **Critical path:** no pipeline code changes. The invariant suites and every contract file pass unchanged.

### 8. Acceptance criteria
- [ ] Every SQL call site in both services, and every discarded error, has a row.
- [ ] Each row has a severity and an action.
- [ ] The commands to reproduce L3 and L4 are recorded.
- [ ] No product code changed, and CI is green.

---

## Phase 46b: fixes from the audit (provisional)

### 1. Goals
- Close every row the owner marks "fix in 46b", each with a regression test, in Go and Java where the behaviour is shared.

### 2. Architecture decisions
- **What qualifies:**
  - A small change: a bounded internal read (`LIMIT` or a keyset loop), one query instead of N, a discarded error that is now logged with stable keys or returned, or an additive index.
  - No change to an API answer, unless its row says so and the owner approved that row.
- **Size:** if the approved rows can't be reviewed in one sitting, the phase splits into 46b-1, 46b-2 and so on.

### 3. Database changes
- Possibly additive indexes (`CREATE INDEX IF NOT EXISTS`, with a comment naming the owning package).
- **Note for the owner.** Migrations run in one transaction (`MigrateLocked`), so `CREATE INDEX CONCURRENTLY` isn't possible there. A plain index build blocks writes to its table while it builds. On `events`, that delays critical inserts during an upgrade. Any index on `events` needs explicit approval, with the table's size at the time.
- Java uses the indexes and needs no change.

### 4. APIs
None expected. Any change is listed in the table with every status, and needs approval.

### 5. Folder changes
- As the approved rows require: repositories only for SQL changes, plus their tests.
- **Docs:** the record, `implementation-sync.md` (L2 to L5 closed or routed), `CHANGELOG.md`, package READMEs.

### 6. Risks
- **A behaviour change sneaks in.** Mitigation: every contract file stays unchanged, and only approved rows are fixed.
- **An index locks a table during an upgrade.** Mitigation: the approval rule above.
- **Go and Java drift.** Mitigation: shared fixes land in both services in one phase.

### 7. Tests
- **Each fix:** a regression test, plus an integration test for SQL changes.
- **N+1 fixes:** a query-count test using a counting wrapper of `SQLExecutor` (`event.PostgresRepository` already takes that interface).
- **Critical path:** if any fix touches `pkg/pipeline`, `pkg/delivery` or the event store, the invariant suite plus `critical-invariant-guard`. Otherwise, the invariant suites unchanged.

### 8. Acceptance criteria
- [ ] Every approved row is closed, with a test.
- [ ] `implementation-sync.md` marks L2 to L5 closed or routed.
- [ ] Every contract file passes unchanged, and CI is green.

---

## Phase 46c: coverage

### 1. Goals
- Per-package Go coverage is visible in CI, and every Go package is at 80 percent or more in the CI measurement, or on an approved exception list with a reason.

### 2. Architecture decisions
- **Measure what CI gates.** The race and integration run is the truth, because PostgreSQL code is only reached by the integration tests.
- **Visibility:** a per-package table goes into the job summary (parsed from the `coverage:` lines in `test.log`).
- **Raising coverage:** new tests target behaviour (error paths, validation, pure logic), not lines.
  - No SQL-mocking library.
  - A fake `SQLExecutor` only where a repository already takes an interface.
  - Packages that are under 80 percent only without a database are listed, not chased.
- **A per-package gate** with an exception file, `go-server/notification-service/coverage-exceptions.txt` (question 46c-2).

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
- Tests in the packages under 80 percent.
- The `ci.yml` coverage step, and the optional exception file.
- **Docs:** `implementation-sync.md` (the gates section and its coverage note), `CONTRIBUTING.md`, `CHANGELOG.md`.

### 6. Risks
- **Tests written for numbers.** Mitigation: each test name states the behaviour it checks.
- **CI time grows.** Mitigation: unit tests only.
- **The gate is too strict.** Mitigation: the exception file, with reasons.

### 7. Tests
- The new tests.
- **Critical path:** tests added to `pkg/pipeline` or `pkg/delivery` only add cases. The invariant suite is unchanged.

### 8. Acceptance criteria
- [ ] The CI summary shows per-package coverage.
- [ ] Every package is at 80 percent or more, or on the approved exception list.
- [ ] Total coverage stays at 80 percent or more, and CI is green.

---

## Phase 46d: one Kubernetes directory

### 1. Goals
- One `k8s/` directory that deploys the published images correctly: Go first, Java optional, the rules for two services on one database followed, and no secret outside a Secret.

### 2. Architecture decisions
- **Keep the root `k8s/`, which agents.md names.** Remove `go-server/notification-service/k8s/` and `java-server/notification-service/k8s/` with `git rm`, after moving what they do well.
- **Layout:**
  - `k8s/README.md`
  - `k8s/secret.example.yaml`
  - `k8s/go/` (`deployment.yaml`, `service.yaml`, `configmap.yaml`), taken from the Go service's manifests: non-root, probes, resources
  - `k8s/java/`, the same shape and optional
  - Applied with `kubectl apply -f k8s/go/`, then optionally `kubectl apply -f k8s/java/`
- **Images:** `ghcr.io/rtrtarun/agentic-notification/notification-service:<VERSION>` and `notification-service-java:<VERSION>`, pinned to the current release. The README says to bump them with each release.
- **Separate Deployments and Services.** Both read `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL`, `REDIS_URL` and `SMTP_PASSWORD` from the Secret, or from mounted files through 45g's `_FILE` settings. Nothing secret is in a ConfigMap.
- **Replicas:** two, which needs `REDIS_URL` for shared dedup. The README says to use one replica without Redis.
- **Java beside Go on one database:** Java's ConfigMap sets `DISPATCHER_ENABLED=false`, `ATTENTION_DIGEST_EVERY=0` and `LEARNING_TRAIN_EVERY=0`.
  - Go migrates when it starts.
  - Java waits 60 seconds for the schema, then exits, and Kubernetes restarts it until Go has migrated. This is documented; there is no init container.
- **Validation:** `kubeconform`, pinned, as a CI step. It is a single static binary and a CI tool, not infrastructure (question 46d-2). The alternative is a recorded manual run on Docker Desktop's Kubernetes.

### 3. Database changes
None. Java: nothing in code; only its manifests change.

### 4. APIs
None.

### 5. Folder changes
- **Kubernetes:**
  - `k8s/` restructured.
  - Removed: `go-server/notification-service/k8s/`, `java-server/notification-service/k8s/`.
- **CI:** optionally a `kubeconform` step in `ci.yml`.
- **Docs:** `deployment.md` (a Kubernetes section), `runbook.md` (the Secret path), `architecture.md` (section 9 and the housekeeping row), the root `README.md` tree, both service READMEs, `java-service.md`, `implementation-sync.md`, `CHANGELOG.md` (it names the removed paths).

### 6. Risks
- **Someone deploys from a removed path.** Mitigation: the `CHANGELOG.md` entry and READMEs point to the new place.
- **Pinned image tags get stale.** Mitigation: the release steps in `deployment.md` add "bump `k8s/` images".
- **Java's restart loop until Go migrates confuses an operator.** Mitigation: documented in the runbook.

### 7. Tests
- `kubeconform` over `k8s/`, if approved.
- **A manual run on Docker Desktop Kubernetes, recorded:** a throwaway PostgreSQL in the cluster, then Go applied, then Java.
  - `/health` answers on both.
  - **Critical path smoke check:** a signed `security_advisory` webhook to Go answers 202, `critical`, `sent`.

### 8. Acceptance criteria
- [ ] Exactly one Kubernetes directory remains.
- [ ] No secret value is in any ConfigMap or Deployment.
- [ ] The images match GHCR.
- [ ] The manifests validate, through `kubeconform` or the recorded manual run.
- [ ] A local cluster reached `/health` on both services, and the critical webhook smoke check answered `sent`.
- [ ] All links in the docs are valid.

---

## Not in this milestone
- The 1000-row read window (F10, milestone 43).
- Java coverage changes.
- Console test coverage.
- Production Kubernetes hardening (ingress, TLS, autoscaling; milestone 49).

## Open questions for the owner
**46a**
1. Keep the audit harness in the repository behind the `audit` tag (proposed), or run it ad hoc and keep only the results?
2. The seeded data size: 200,000 events (proposed), or 1,000,000?
3. Include the web console in the L5 search, or only the two services (proposed)?

**46b**

4. Which rows to fix: decided from the 46a table.
5. Any index on `events`: approve it per index, knowing it blocks writes during the migration?

**46c**

6. Measure coverage in CI with the integration tests (proposed), or locally without a database?
7. Add a per-package gate with an exception file (proposed), or keep only the total?

**46d**

8. The layout (`k8s/go/`, `k8s/java/`) and removing the two service-level directories?
9. `kubeconform` in CI (proposed), or a manual validation only?
10. Keep Java manifests at all, given that the Java service isn't deployed anywhere?

---

## Owner decisions (2026-12-05)
All recommendations in the open questions above were accepted, with these explicit choices.

- **Accepted as recommended:** the audit harness stays in the repository behind the `audit` build tag (compiled by CI `go vet`); 200,000 seeded events; the L5 search covers the two services only; fixes are chosen from the 46a results table; each new index on `events` is approved one at a time; coverage is measured in CI with the integration tests; a per-package 80 percent gate with a `coverage-exceptions.txt`; `kubeconform` in CI.
- **Kubernetes (46d):** one root `k8s/` with `k8s/go/` and `k8s/java/`; both service-level `k8s/` directories are deleted. `k8s/java/` stays as optional manifests configured with `DISPATCHER_ENABLED=false`, `ATTENTION_DIGEST_EVERY=0` and `LEARNING_TRAIN_EVERY=0`; the plaintext `SMTP_PASSWORD` in the Java ConfigMap becomes a Secret reference.
