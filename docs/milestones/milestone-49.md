# Milestone 49: production readiness

Plan: [milestone-49-plan.md](milestone-49-plan.md). The owner approved the plan on 2026-12-05. The owner decisions are at the end of that file.

Each phase has its own pull request against `master`. Each phase stops for review.

**State (2026-12-28): 49g is merged (PR #72). 49h is merged (PR #81). 49b is built. It awaits review** (branch `feature/m49b-language-models`). The other phases are not started.

**49a (2026-12-28):** the repository part is built (branch `feature/m49a-managed-stores`). Nothing was run against a managed service.

| Phase | Scope | Status |
|---|---|---|
| 49a | Managed PostgreSQL and Redis; migration lock time | repository part built, awaiting review; owner actions open |
| 49b | Language models: Ollama and Claude | check tools built, awaiting review; real runs are owner actions |
| 49c | Delivery providers: SMTP, Novu, SNS | built, awaiting review; real checks not run |
| 49d | OpenID providers: Keycloak and one hosted provider | not started |
| 49e | SLOs, alert rules and dashboard | not started |
| 49f | Load tests against the SLOs | not started |
| 49g | Backup and restore drills (self-hosted) | merged (PR #72) |
| 49h | Security review and scanning | merged (PR #81) |
| 49i | AWS deployment templates and guide | not started |
| 49j | AWS deployment, drills and smoke checks (owner-run) | not started |

## Phase 49a: managed PostgreSQL and Redis

### What was built
- **Concurrent index builds** (`pkg/db/indexes.go`). Eight indexes moved out of the migration transaction. They are all the indexes that release 0.40.0 does not have. `db.BuildIndexes` builds them with `CREATE INDEX CONCURRENTLY`. It removes an invalid index and builds it again.
- **Migration lock.** `MigrateLocked` now tries the advisory lock again and again, and it also waits while an index build runs. `cmd/migrate` and the Go service build the indexes after the migration. `cmd/migrate` has a limit of 2 hours (before: 60 seconds).
- **`scripts/verify_managed_db.sh`** runs the Go integration suite, the Go contract suite and the Java tests against managed services. It stops at the production host. It never prints a URL.
- **Go contract suite on PostgreSQL** (`CONTRACT_ON_DATABASE`): one new database for each contract file.
- **Java Redis over TLS.** `rediss://` now checks that the certificate names the host.
- **Outage tests** (`pkg/server/outage_integration_test.go`): a TCP proxy cuts Redis or PostgreSQL while the service runs.
- **Lock-time test** (`pkg/db/lock_time_integration_test.go`), opt-in.
- **Kubernetes:** the Go deployment has a startup probe of 30 minutes. The secret example uses `sslmode=verify-full` and `rediss://`.
- Docs: `deployment.md` "Managed PostgreSQL and Redis", `runbook.md`, `configuration.md`, `manual/`, `EDGE_CASES.md`, `pkg/db/README.md`.

### Decisions made while building
- **The service builds the indexes before it listens.** This is the simplest option. A build in the background needs its own lifetime control. For a large table, run `./migrate` before the rollout.
- **A failed build does not stop the service.** No index in the list is unique, and no query needs one to be correct. `cmd/migrate` fails on the same error.
- **Only the indexes after release 0.40.0 moved.** A deployed database has the older indexes already.
- **The lock queries have no parameter.** With a parameter, `lib/pq` keeps a portal open in the transaction. The portal keeps a snapshot, and the concurrent build waits for it for ever. A test found this.
- **The indexes planned in 47f and 50b** go into `largeTableIndexes` when those phases add them. A unique index must not go there.
- **The script requires `PRODUCTION_DATABASE_HOST`.** It cannot know the production host by itself. The pooled and the direct host of one Neon endpoint count as one host.
- **The Java Redis timeout did not change.** A Redis that hangs can still delay a `critical` event in Java (see `java-service.md`). That fix needs its own change.

### Database changes
No schema change. Eight indexes are now built by `db.BuildIndexes`, not in the migration transaction. Java has no change to its SQL.

### APIs
None.

### Lock-time measurements
The test writes one `critical` event at a time while the indexes build. The table gives the longest time of one write.

| Events | Plain `CREATE INDEX` in one transaction: build | Longest write wait | `CREATE INDEX CONCURRENTLY`: build | Longest write wait |
|---|---|---|---|---|
| 1,000,000 | 45.7 s | 45.7 s | 46.7 s | 1.2 s |
| 5,000,000 | 2 min 18 s | 2 min 18 s | 2 min 10 s | 2.6 s |
| 10,000,000 | 1 min 55 s | 1 min 55 s | 2 min 26 s | 2.4 s |

Measured on 2026-12-28 and 2026-12-29: `postgres:16-alpine` with default settings, Docker on Windows 11. Other containers and builds ran on the machine at the same time, so the times are high and not exact. For example, the 10 million row run was faster than the 5 million row run. A managed service gives different times. The result does not depend on that: the plain build is far above the limit of 5 seconds in the plan.

### Results on managed services

| Service | Path | Date | Version | Passed | Failed | Fix PR |
|---|---|---|---|---|---|---|
| Local PostgreSQL 16 with `binary_parameters=yes` | direct | 2026-12-29 | `postgres:16-alpine` | most packages | `attention`, `db`, `learning`, `preferences`, `rules`, `server` (finding MS5) | to come (MS5) |
| Neon PostgreSQL | direct | not run | | | | |
| Neon PostgreSQL | pooler | not run | | | | |
| Managed Redis | `rediss://` | not run | | | | |

### Owner actions
0. **First:** look at the production `DATABASE_URL`. If it has `binary_parameters=yes` and the service does not have the MS5 fix, remove the parameter (or deploy the fix). Then save a rule in the console and confirm that it is kept.
1. Make a Neon project or branch that holds no real data. Use a role with `CREATEDB` and `CREATEROLE`.
2. Make a managed Redis with TLS and a password that supports `EVAL` (the plan names Upstash).
3. Run `scripts/verify_managed_db.sh` with the direct host. [The guide](../deployment.md#managed-postgresql-and-redis-milestone-49a) gives the command.
4. After the merge of the MS5 fix, run it again with the pooled host and `LIVE_POOLED=1`.
5. Optional: add `MIGRATION_LOCK_ROWS=1000000,5000000,10000000`. Check the storage and compute cost of the plan first.
6. During a load run, restart the managed database and then the Redis. Send `critical` events during each restart. Each one must arrive, or the sender must get a `5xx`.
7. Record the results in the table above. Give each finding an ID in `implementation-sync.md`.
8. Set `sslmode=verify-full` in the production `DATABASE_URL`. If you add Redis in production, use `rediss://`.
9. Before you upgrade production from 0.40.0, run `./migrate` as a one-off job.

### Open questions
- **Java contract suite on the managed database.** The Java runner can use a running service only for all files together, and the files need an empty store each. Recommendation: keep the Java store tests (action 3) and add this later if it is necessary.

### Owner decisions (2027-01-01)
- **MS5:** fix it now, in a separate `fix/` PR.
- **P1:** the pooled Neon host is not supported until the MS5 fix is merged and tested with `LIVE_POOLED=1`. Use the direct host.
- **P3:** `agents.md` section 5 says that a new index on a large table goes into `pkg/db/indexes.go`.

### MS5 fix (`fix/jsonb-binary-parameters`)
- **Cause:** with `binary_parameters=yes`, lib/pq sends a `[]byte` parameter as binary data. PostgreSQL then reads the first byte as the `JSONB` version.
- **Fix:** each PostgreSQL store passes JSON as a `string`. This is correct in the text mode and in the binary mode. The reads did not change.
- **Database changes:** none.
- **APIs:** none.
- **Tests:** `dbtest.OpenBinary` opens a separate database with the parameter. The contracts of the `JSONB` stores also run on it. The tests for rules, preferences, digests and learning failed before the fix.
- **Not tested:** a pooler, and a managed service.

### Not done in this phase
- No managed service was used. All tests ran on local containers.
- No failover was done on a managed database. The outage tests cut the connection only.
- TLS to PostgreSQL was not tested. No local server had a certificate.

### Tests
- **Unit:** the index list is concurrent and not unique, and the definitions are fixed (`migrate_test.go`). `JedisKeyStoreTlsTest` (Java).
- **Integration:** `TestBuildIndexesRebuildsAnInvalidIndex`, `TestMigrateAllIsSafeUnderConcurrentStartup`, `TestCriticalWritesContinueDuringAnIndexBuild`, `TestMigrationLockTime`.
- **Critical path:** `TestCriticalIsDeliveredWhileRedisIsDown`, `TestCriticalIsNeverAcceptedWithoutDeliveryWhileTheDatabaseIsDown`, and the write during a build.
- **Local results (2026-12-29):** Go integration suite on PostgreSQL 16 and Redis 7, without `-race`. `pkg/db` coverage is 80.0 percent and the total is 91.1 percent (measured before the merge of `master`). Go contract suite on PostgreSQL: all files pass. Java `mvn clean verify`: 647 tests, none skipped.

## Phase 49g: backup and restore drills (self-hosted)

### What was built
- **`scripts/backup_postgres.sh`** makes one backup.
  - It runs `pg_dump -Fc` in the `postgres:16` image. A local PostgreSQL client is not necessary.
  - It writes `attention-<UTC time>.dump` and a `.sha256` checksum file. It writes to a `.partial` file first, so a failed dump leaves no backup.
  - It reads the archive back with `pg_restore --list` before it keeps the file.
  - It deletes its own backups that are older than `BACKUP_KEEP_DAYS` (default 14, decision D9). It does not delete other files.
  - It works with a plain `DATABASE_URL` and with the Compose database. A `localhost` host becomes `host.docker.internal`. `BACKUP_DOCKER_NETWORK` runs `pg_dump` on a Docker network.
  - The password goes to the container as an environment variable, not as an argument. The files are made with `umask 077`.
- **`scripts/restore_drill.sh`** restores a backup into a new container and proves that the service runs on it. It times each step:
  1. the checksum;
  2. a new `postgres:16` container (name `attention-restore-drill-<time>`, port on `127.0.0.1` only, a random password);
  3. `pg_restore` in one transaction;
  4. the build of `cmd/migrate` and `cmd/notification-service`;
  5. the migrate command, which must not change the schema (a `pg_dump --schema-only` fingerprint before and after);
  6. the Go service, without Redis, delivery providers, a model, the dispatcher or retention;
  7. the smoke checks: `/health`, the event count, the latest event time, a contract subset, sign-in with a test account, and a critical event that is `sent` inline.
- It prints each time, the RTO (all steps) and the backup time (for the RPO). It removes the container. It exits with 0 only when all checks pass.
- `.gitignore` ignores `backups/` and `*.dump`.
- Docs: `runbook.md` "Backup and recovery" (make a backup, restore from backup, restore a live install), `deployment.md` "Backups (milestone 49g)".

### Decisions made while building
- **The drill builds the Go commands, then runs them.** The plan names `go run ./cmd/migrate`. A build first separates the compile time from the migrate time. The behaviour is the same.
- **A contract subset in shell, not the Go contract runner.** The contract runner starts its own service in memory. The drill must test the restored database. The subset uses the steps of contract files 02, 03, 05, 06 and 10 that do not change shared state. Each new event has a unique delivery id.
- **The drill service sends nothing to people.** The script removes every provider, Redis, model and sign-in setting from the environment of the service. It sets `DISPATCHER_ENABLED=false`, so the restored queue stays as it is. A critical event goes to the logging provider. This proves the inline path on the restored database without a real send.
- **Retention is off in the drill (`EVENT_RETENTION=0`).** Otherwise an old backup loses events at start-up, and the event count check fails.
- **The sign-in check is optional.** A self-hosted install has its own accounts. The drill uses `DRILL_LOGIN_EMAIL` and `DRILL_LOGIN_PASSWORD` for an account in the backup. Without them, the drill reports the check as skipped.
- **Encryption is the job of the storage, not of the script (D9).** The runbook requires encrypted storage and a copy away from the database host. The script adds no key management.
- **No weekly CI run.** The plan makes it optional. It is a follow-up.

### Database changes
None.

### APIs
None.

### Drill log

| Date | Service | Versions | Passed | Failed | Fix PR |
|---|---|---|---|---|---|
| 2026-12-27 | Go service (this branch, release 0.40.0 code) on PostgreSQL | `postgres:16` (16.16), Docker 28.3.0, Go 1.26.12, Windows 11 and Git Bash | 10 smoke checks, migrate no-op | 0 | none |

The drill on the owner's machine:
1. A throwaway `postgres:16` container `pg-m49g` on port 55435. `go run ./cmd/migrate` made the schema in 13.1 s (including the compile).
2. The Go service put in one admin account (`AUTH_BOOTSTRAP_EMAIL`, a test address) and 4 events: 3 standard pull requests (queued) and 1 critical advisory (`sent`).
3. `scripts/backup_postgres.sh` made a 43,134-byte backup with 22 tables with data, in 6 s (6.8 s wall clock).
4. `DROP DATABASE attention` removed the source data.
5. `scripts/restore_drill.sh` with `DRILL_EXPECT_EVENTS=4` and the test account passed every check. The container was removed after the drill.

| Step | Time |
|---|---|
| 1 Verify checksum (and read the archive header) | 3.2 s |
| 2 Start a new PostgreSQL container | 12.3 s |
| 3 `pg_restore` | 5.1 s |
| 4 Build migrate and service | 18.6 s |
| 5 Migrate (no-op, schema fingerprint the same) | 5.9 s |
| 6 Start the service | 2.8 s |
| 7 Smoke checks | 18.4 s |
| **RTO (all steps)** | **68.7 s** (target: less than 1 hour) |

- **RPO:** the backup time was 2026-12-27 09:54:44 UTC. The latest restored event was at 09:54:32 UTC. All 4 events were in the restored database. With a nightly backup, the RPO is at most 24 hours (D9). With managed point-in-time recovery, the target is 5 minutes. This phase does not measure that; 49a and 49j do.
- **Scale:** the database was small. On a large database, steps 3 and 7 take longer. `pg_restore` time grows with the size of the data and its indexes. Record the time of each drill on real data in this table.
- **Negative checks:** a backup with one extra byte stopped at step 1 (checksum). A wrong password stopped the backup, and no file was left. The retention step deleted a 20-day-old backup and its checksum. It kept a 13-day-old backup and a file with a different name.

### Not done in this phase
- **No weekly CI drill.** The plan makes it optional.
- **No drill on real or large data.** The owner runs the drill on a copy of a real backup and records the times above.
- **Managed point-in-time recovery** (Neon, RDS) is not drilled. 49a and 49j cover it.
- **The Java service is not started on the restored database.** Java never migrates, and the plan names the Go service.
- The scripts were run in Git Bash on Windows only. They use POSIX `sh` and common tools. Linux and macOS are not run yet. On macOS, `date +%s%3N` is not available, so the times are in whole seconds.
- `shellcheck` is not installed on the owner's machine, so it did not run. `sh -n` passed for both scripts.

### Tests
- **Integration:** the drill above, run by hand.
- **Contract:** the subset in the drill (files 02, 03, 05, 06 and 10).
- **Critical path:** the smoke step sends a critical advisory to the restored service. The answer is `critical` and `sent` inline.
- No product code changed, so no Go, Java or web test changed.

### Review checklist
- [ ] The drill can only remove the container that it created (`attention-restore-drill-<time>`).
- [ ] The drill service has no provider, Redis or dispatcher setting, so it sends nothing to people.
- [ ] The retention step deletes only `attention-*.dump` and `attention-*.dump.sha256` files in `BACKUP_DIR`.
- [ ] No password is in a script, a doc or an argument list (the drill password is random, and the URL goes through the environment).
- [ ] The runbook targets match D9: nightly, encrypted, 14 days; RPO one interval or 5 minutes; RTO less than 1 hour.
- [ ] Decide on the optional weekly CI drill.

## Phase 49h: security review and scanning

### What was built
- **The review** in `docs/security/`:
  - [review.md](../security/review.md): the scanners, their local results, the concrete checks and the findings S1 to S12, each with evidence, severity, state and a proposed fix.
  - [threat-model.md](../security/threat-model.md): STRIDE for each entry point and trust boundary. It links to the threat register (`TM-nn`).
  - [asvs-l2.md](../security/asvs-l2.md): a selected OWASP ASVS level 2 checklist. 22 pass, 5 partial, 2 gaps, 2 operator items.
- **Scanners (owner decision D4):**
  - CI job `security` in `ci.yml`: gitleaks v8.30.1 on the whole history; Trivy 0.77.0 on the Go and npm dependencies; the Go and Java images built and scanned by Trivy.
  - The web job: `npm audit --omit=dev --audit-level=critical` (gate) and a full `npm audit` (report only).
  - New workflow `zap-baseline.yml`: ZAP 2.17.1 baseline of the Go and Java services in the Compose stack, each night and on demand, report only, reports as an artifact.
  - Allow-lists with reasons: `.gitleaksignore` (fingerprints) and `.trivyignore.yaml` (a statement and an expiry date for each entry).
- **Least-privilege database roles (owner decision D5):**
  - New setting `MIGRATE_ON_START` (default `true`). With `false`, the Go service does not migrate at start (`Config.MigrateOnStartDisabled`, `server.go` `initEventRepository`).
  - New operator file `deploy/postgres/runtime-role.sql`: the role `attention_runtime` with `SELECT`, `INSERT`, `UPDATE`, `DELETE` and sequence use only, and default privileges for new tables. It is idempotent and has no password.
  - The Go image now contains `./migrate`, for a one-off job before each rollout.
  - Docs: `deployment.md` "Least-privilege database roles", `configuration.md`, `manual/environment.md`, `pkg/config/README.md`.
- `THREAT_MODEL.md`: a link to the review, TM-25 updated, new TM-28 (a compromised service changes tables).
- `implementation-sync.md` section 6: the findings S1 to S12.

### Decisions made while building
- **Finding IDs start with `S`.** Other phases of milestones 48 and 49 add `F` findings at the same time. A separate prefix prevents a clash.
- **gitleaks scans the history of the checked-out commit only (`--log-opts=HEAD`).** By default it scans every fetched branch. Then an unmerged branch could fail every pull request.
- **The Trivy image, not the Trivy action.** The image is pinned by version and digest, so it cannot change. An action tag can move.
- **Maven dependencies are scanned in the Java image.** Trivy resolves `pom.xml` from Maven Central, which answered `429 Too Many Requests` in the local run. The jar in the image holds every Maven dependency.
- **`npm audit` has no allow-list.** So it gates only critical runtime issues. Trivy gates high runtime issues with its allow-list. The full `npm audit` is report only until the tool chain is upgraded (S7).
- **The field is `MigrateOnStartDisabled`, not `MigrateOnStart`.** A `Config` built in code (many tests do this) then keeps today's behaviour, like `DispatcherDisabled`.
- **The migrator is in the Go image.** Before 49h, `cmd/migrate` was not in the image, so a one-off migrate job needed the source.
- **The SQL file keeps the owner role as the migrator.** It adds a runtime role only. No table changes owner, so the change is additive and can be undone with `DROP ROLE`.
- **ZAP starts at `/docs` for Go and `/health` for Java.** `/` answers 404, and the spider then finds nothing.
- **No product fix for the findings in this phase** (plan, section 6). The exception is D5, which the plan puts in this phase.

### Database changes
None to the schema. `deploy/postgres/runtime-role.sql` is for the operator to run **[owner-only]**. The test runs it on a throwaway database only.

### APIs
None. One new setting: `MIGRATE_ON_START`.

### Scan log

| Date | Scanner | Versions | Passed | Failed | Fix PR |
|---|---|---|---|---|---|
| 2026-12-27 | gitleaks, whole history | v8.30.1 | after `.gitleaksignore`: 0 findings | 8 before on `master`, 1 on branch `chore/m46a-audit` (all fixtures or examples, S12) | none necessary |
| 2026-12-27 | Trivy, Go and npm dependencies | 0.77.0 | with `.trivyignore.yaml` | 12 high before (S5, S6) | to come (S5, S6) |
| 2026-12-27 | Trivy, Go image | 0.77.0, `alpine:3.21.9` | with `.trivyignore.yaml` | 1 high OS, 11 high Go (S8, S5) | to come (S8) |
| 2026-12-27 | Trivy, Java image | 0.77.0, Ubuntu 22.04, Jackson 2.17.2 | with `.trivyignore.yaml` | 8 high (S9) | to come (S9) |
| 2026-12-27 | `npm audit` | npm 11.16.0, Node 24 (CI: Node 20) | runtime gate (critical) | full: 3 critical, 7 high (S7) | to come (S7) |
| 2026-12-27 | ZAP baseline, Go service | 2.17.0 locally (CI: 2.17.1) | 0 fail | 8 warnings (S1, S11) | to come (S1, S11) |

The local commands: gitleaks with `GOTOOLCHAIN=go1.26.12 go run github.com/zricethezav/gitleaks/v8@v8.30.1 git --redact`; Trivy and ZAP in Docker; the Go service image on port 18080 against a throwaway PostgreSQL 16 container.

### Not done in this phase
- **No fix for S1, S2, S4 to S11.** Each gets a `fix/` PR. The proposed order is in the review.
- **The ZAP scan of the Java service** did not run locally (port 8080 was in use by another project). The nightly workflow scans it.
- **The CI jobs did not run on GitHub.** The branch is not pushed. Each scanner ran locally with the same flags and passed with the allow-lists.
- **The runtime role is not used in production yet.** The owner runs the SQL file and changes the deployment (49j for AWS; optional on Render and Neon).
- **The `-race` flag** was not used locally (no C compiler on Windows). CI runs it.

### Tests
- **Unit:** `TestMigrateOnStartDefaultsOnAndCanBeTurnedOff`; `MIGRATE_ON_START=maybe` is refused (`TestLoadConfigRejectsInvalidValues`); `TestEveryEnvironmentVariableIsDocumented`; `TestDocumentsNameRealTests` now covers `docs/security/`.
- **Integration (PostgreSQL 16):** `TestRuntimeRoleWithoutDDLRunsTheServiceOnlyWithMigrateOnStartOff` runs the SQL file twice, starts the service with the runtime role (migrations on: `permission denied`; off: it starts), and checks that `CREATE`, `ALTER`, `DROP` and `TRUNCATE` fail for the role.
- **Critical path:** the same test sends a critical event as the runtime role. It is `sent` inline. The pipeline did not change.
- **Contract:** unchanged; no header changed in this phase.

### Review checklist
- [ ] The allow-list reasons are true (each `.trivyignore.yaml` statement, each `.gitleaksignore` comment).
- [ ] The expiry dates are acceptable: 2027-01-31 for S8 and S9, 2027-02-28 for S5 and S6.
- [ ] The severities and the order of the fix PRs in the review.
- [ ] `MIGRATE_ON_START` defaults to `true`; nothing changes for current deployments.
- [ ] `runtime-role.sql` gives row rights only, and contains no secret.
- [ ] Decide when production moves to the runtime role (D5: AWS in 49j).

## Phase 49b: language models (Go)

### What was built
- **Live tests** (build tag `live`). CI does not run them.
  - `pkg/attention/llm/live_test.go`: classify, summarize and explain; redaction of a canary email, token and secret in each outbound prompt; zero calls for a critical event; a timeout, the breaker and the rate cap.
  - `pkg/ollama/live_test.go`: a JSON answer and its latency.
  - `pkg/claude/live_test.go`: an accepted request, and an unknown model that gives the status only.
- **The recording wrapper** (`recorder_test.go`). It records each prompt before the real client gets it. It refuses more than 20 calls for each provider and test.
- **`scripts/verify_models.py`** checks a running service: classify, explain, digest, a critical event, latency, fallback rate and, with `--breaker`, the breaker. It sends a maximum of 20 events to classify. It fails if a run makes more than 200 calls.
- **Compose:** the `verification` profile has `ollama` (port on `127.0.0.1` only) and `ollama-pull`. The Go service gets the model settings from the shell.
- Docs: [deployment.md](../deployment.md#language-models-milestone-49b-go-only), `configuration.md`, package READMEs.

### Decisions made while building
- **The fallback did not change.** The adapters, the redaction, the rate cap and the breaker exist since milestone 26. Only the Claude client changed (decision E3).
- **The model stays a setting.** `ATTENTION_MODEL` chooses the Claude model. Without it, the service keeps its default, `claude-haiku-5-5`.
- **The script does not check redaction.** It cannot see the outbound prompt. The live test checks it with the recording wrapper.
- **The script does not force an invalid answer.** A real model cannot do that on demand. Unit tests cover invalid answers.
- **The `verification` profile has Ollama only.** Phases 49c and 49d add Mailpit and Keycloak.

### Database changes
None.

### APIs
None.

### Results
No real model was called. The owner fills this table.

| Date | Provider and model | Latency (median, slowest) | Fallback rate | Breaker | Redaction | Calls | Passed | Failed | Fix PR |
|---|---|---|---|---|---|---|---|---|---|
| not run | Ollama | | | | | | | | |
| not run | Claude | | | | | | | | |

### Owner actions
1. Run the Ollama check: [deployment.md](../deployment.md#language-models-milestone-49b-go-only), "Check Ollama". It downloads an image and a model.
2. Create an Anthropic API key for this check. Set a spend limit for it in the Anthropic Console.
3. Run the Claude check: the same section, "Check Claude". It costs money. The cap is 200 calls (D1).
4. Write the results in the table above. Write the service, the version and the date only. Do not write a key.
5. If a check fails, open a `fix/` pull request and give the finding an ID in `implementation-sync.md`.
6. Delete the API key after the check, if no deployment uses it.

### Tests
- **Unit:** `TestRecorderKeepsEachPromptAndStopsAtItsLimit`.
- **Critical path:** `TestProviderAdaptersGetNoCallForACriticalEvent`, for both provider clients.
- **Fallback:** `TestHeuristicAnswersWhenAProviderFailsOrTimesOut`, for both provider clients.
- **Claude request and answer (E3):** `TestCompleteDisablesThinkingAndSendsNoSamplingValues`, `TestCompleteSkipsAThinkingBlock`, `TestCompleteFailsOnACutOrRefusedAnswer` and `TestHeuristicAnswersWhenClaudeCutsOrRefusesTheAnswer`.
- **Against a fake Ollama on this machine:** the live tests and `verify_models.py` with `--breaker` passed. This checks the tools, not a model.

### Owner decisions (2026-12-28)
- **E1:** the Ollama check uses `llama3.2:1b`.
- **E2:** `claude-haiku-5-5` stays the default Claude model.
- **E3:** change the Claude client before the owner runs the live check.
  - It sends `thinking: {"type": "disabled"}` and `max_tokens` 600 in each request. It sends no `temperature`, `top_p`, `top_k` or `output_config`.
  - It reads `text` blocks only.
  - The stop reasons `max_tokens` and `refusal` are model failures, so the heuristic answers.
  - There is one request shape. `claude-opus-5-6` and `claude-sonnet-5-6` reject disabled thinking with HTTP 400. With them, the heuristic answers each event.

The facts about the API in E3 come from the Claude API reference. No real request proved them yet. The live check does that.

## Phase 49c: delivery providers

This pull request has the repository part only. No real provider was called.

### What was built
- **Go live tests** (build tag `live`): `pkg/delivery/live_test.go` and `pkg/sms/live_test.go`.
  - SMTP: a send with STARTTLS required, a critical event and a wrong password.
  - Novu: a trigger, a critical event, a wrong API key, an unknown workflow and the fallback to SMTP.
  - SNS: an accepted signature, a wrong secret and a critical event.
  - A critical event with real email and real SMS together.
- **Java live tests** (tag `live`, Maven profile `live`): `application/LiveDeliveryTest.java`, with the same checks. The default build does not run them.
- **`scripts/verify_delivery.py`:** the channel list, one channel test for each channel, a critical event that is `sent` inline, the delivery log, and a search of the service log for contact values and secrets.
- Docs: `runbook.md` (the steps), `deployment.md`, `configuration.md`, the package READMEs and `java-service.md`.

### Decisions made while building
- **One delivery change: the Novu reply check** (decision N1). The other providers did not change.
- **No new contract file.** The shared fixture `contract/providers/novu-trigger.json` has the new reply cases.
- **The live tests use `LIVE_*` variables, not the service settings.** A shell with service settings cannot start a real send by accident.
- **The script sends only with `--send`.**
- **No new Mailpit profile.** Milestone 47a added a `mail` profile with Mailpit. A local mail catcher does not prove a real provider.

### Difference from the plan
The plan says that Go counts a critical event as sent when one channel succeeds. The code does not do that. Since milestone 35, both services fail the delivery when one channel fails. The live tests and the docs follow the code. `architecture.md` and `manual/flows.md` are corrected.

### Owner decisions (2026-12-28)

| # | Decision | Result in this pull request |
|---|---|---|
| N1 | Do not wait for the live test. Novu returns 201 also when the workflow fails. Both services must read the reply. | A trigger counts only when `data.acknowledged` is true and `data.status` is `processed`. Each other reply fails the send, with the status in the error |
| N2 | 5 tries for a number that SNS does not accept are permitted for now. | No change |
| N3 | CI must compile the live tests. | The job `go-service` runs `go vet -tags live ./...` |
| N4 | A critical delivery fails when one channel fails. This is correct. | The corrections in `architecture.md` and `manual/flows.md` stay |

**Choice made for N1:** a reply that is not `processed` is not a permanent failure. Novu sent nothing, so a new try is safe, and the operator can activate the workflow. A reply that cannot be read, or that is larger than 64 KiB, also fails the send, with `status unknown`. An error takes a status from the reply only if it has the form `[a-z_]{1,64}`, so no address can get into a log. The limit of 10 seconds includes the reply.

**Risk:** if Novu runs a workflow but its reply does not arrive, the send counts as failed. The fallback or a new try can then send the email a second time.

**Accepted choices for N1 (decision N5, 2027-01-01).** The owner accepted these choices and the risk above. The code on `master` matches each one:
- A reply that is not `processed` is a temporary failure. The dispatcher retries it, and SMTP is the fallback (`pkg/delivery/novu.go`, `FallbackProvider`).
- A reply that cannot be read, or that is over 64 KiB, fails with `status unknown`.
- An error shows the Novu status only if the status matches `[a-z_]{1,64}`.
- The 10 second limit includes the reply. The HTTP client timeout covers the body read.
- Java uses the same rules (`Providers.java`: the 64 KiB limit, the status pattern and the 10 second timeout).

### Database changes
None.

### APIs
None.

### Owner actions
1. Set up a real mailbox for the sender, with STARTTLS on port 587.
2. Publish the SPF and DKIM records of the sender domain.
3. Make a Novu cloud account (free tier), an API key and the workflow `attention-orchestration` with one email step.
4. Make an AWS account or user that can publish to SNS. Keep the SMS sandbox. Choose a region.
5. Check the rules of India for the origin of text messages (decision Q10). Verify a `+91` test number.
6. Run the Go live tests: [runbook](../runbook.md#check-the-delivery-providers-with-real-accounts).
7. Run the Java live tests.
8. Run `scripts/verify_delivery.py --send` against each service, with `SMS_DAILY_LIMIT=5`.
9. Do the manual checks of the runbook: inbox or spam, Novu subscribers, the daily cap, an unverified number and the service log.
10. Write the results in the table below. Give each failure an ID in [implementation-sync.md](../implementation-sync.md) and a `fix/` pull request.

### Results

| Provider | Service | Version | Date | Passed | Failed | Fix PR |
|---|---|---|---|---|---|---|
| SMTP | Go | not run | | | | |
| SMTP | Java | not run | | | | |
| Novu | Go | not run | | | | |
| Novu | Java | not run | | | | |
| SNS | Go | not run | | | | |
| SNS | Java | not run | | | | |

Finding F9 stays open for these providers until the table is complete.

### To check in the real run
- **The Novu reply.** Check that a real trigger gives `acknowledged` true and `processed`. If it does not, each email goes to the fallback.
- **SNS has no permanent status.** Both services try again after each status that is not 2xx, for example for a number that is not verified (decision N2).

### Tests
- **Unit:** the fixture reply cases and the size limit, in Go and Java. Java also tests a reply that stalls.
- **Live:** skipped, because no real account is set. The script and the Go Novu test ran against local fakes on 2026-12-28.
- **Critical path:** a critical event goes to SMTP inline when Novu answers `trigger_not_active`, in Go and Java. Without SMTP, the Go delivery fails and the sender tries again. Each live test group also sends a critical event.
- **Contract:** `contract/providers/novu-trigger.json` has `okReply` and `replies`. Both services run them.

## Fix after 49c: the SMTP reserve (`fix/novu-smtp-budget`, questions CG1 and CG4)

### What was built
- `FallbackProvider` keeps a reserve of 15 seconds (`delivery.SMTPReserve`) of the request deadline for SMTP. The primary provider stops before the reserve starts. If less than 30 seconds are left, the reserve is half of the time that is left.
- Before, the Novu loop used 10 seconds for each recipient. With 6 or more recipients and a hanging Novu, it used all 60 seconds of the critical delivery, and SMTP was not called. Now all Novu recipients share 45 seconds at most.
- The Novu loop stops when its time is over.
- The comment on `FallbackProvider`, the comment in `pkg/server/server.go` and the comment in Java `Providers.java` said that a recipient is never sent two emails. This is false. If Novu fails for some recipients only, SMTP sends to all of them. A recipient that Novu accepted gets a second email. No alert is lost. The three comments are corrected.

### Tests
- `TestCriticalEmailReachesSMTPWhenNovuHangsForManyRecipients` (pipeline): a hanging Novu, 6 recipients, a critical event. It failed before the change (SMTP was not called) and passes now.
- `TestFallbackKeepsAReserveForTheFallback` (delivery).
- `TestCriticalDeliveryDeadlineBoundsAHangingProvider` now uses the blocking provider alone. Before, it expected that the fallback does not run after the deadline. That is no longer the rule.
- Critical events still go inline, with no AI and no suppression. The existing critical tests pass.

### Database changes
None.

## Fix after 49h: single sign-on link rules (`fix/sso-link-rules`, questions S2 and S3)

### Why
- S2: a person can sign up with the address of a different person and choose a password. An admin approves the account. A later single sign-on with the same verified address linked to that account. Both persons then had access to one account. `AUTH_EMAIL_VERIFICATION` is `off` by default, so this applies to every account that has a password.
- S3: the limit of four waiting sign-ins also applied to `/api/auth/oidc/start`. While four requests were slow, no other person could start a sign-in.

### What was built
- The first link of an identity by email to an account that has a password now does these steps in this order, in Go and in Java:
  1. Remove the password (`SetPassword` with an empty hash in Go, `clearPassword` in Java).
  2. End all sessions of the account.
  3. Link the identity.
  4. Write the audit line `sso.linked`.
- The service always ends all sessions of the account at the first link to an existing account, also when the account has no password (review finding F1). A stopped earlier link can have removed the password and not ended the sessions. The retry then ends them.
- If a step fails, the service does not link and the sign-in fails. The service writes the audit line `sso.link_failed`. The detail names the step (`password removal failed`, `session end failed` or `link failed`) and holds no address, token or password.
- The service writes `sso.linked` for each first link, also for an account without a password. The detail says whether the password was removed.
- After the link, the account is marked as verified, because the account has no password.
- A later sign-in with a linked identity changes nothing and ends no session.
- Risk that the owner accepts: a real owner who had a password loses password sign-in at the first link. A password reset does NOT restore it, because an account without a password cannot reset. An admin can set a new password with `PATCH /api/users/{id}`.
- `email_verified == true` from S1 is not changed.
- S3: `Begin` (Go) and `begin()` (Java) take a waiting place only when they must fetch the discovery document. After that, the service keeps the document and a start needs no place. The callback always takes a place, because it calls the token address of the provider. Go reads the document with an atomic pointer, and Java with a `volatile` field, so a start never waits for a key fetch.

### Tests
- Go `pkg/auth`: `TestTheFirstLinkToAnAccountWithAPasswordRemovesThePasswordAndTheSessions` (order of the three store calls, the old session, the old password, the audit line, no change at the next sign-in), `TestTheFirstLinkToAnAccountWithoutAPasswordEndsNoSession`, `TestAFailedPasswordRemovalStopsTheLink`, `TestAStartWithoutADiscoveryDocumentTakesAPlace`. `TestOnlyFourSignInsWaitForTheProvider` and `TestAnSSOLinkVerifiesTheAccountAndRemovesAnyPassword` changed.
- Go `pkg/server`: `TestTheFifthWaitingCallbackGets503AtOnce` (was `TestTheFifthWaitingSignInGets503AtOnce`): the callback answers `503`, the start answers `302`.
- Java: `FederatedLoginTest` (the first link, the failed removal, the verified mark) and `OidcTest.aStartWithACachedDiscoveryDocumentTakesNoPlaceButACallbackDoes`.
- Contract file `40-sso-link-removes-password.json` runs on both services. Its audit step is Go only, because Java has no `GET /api/audit`.
- These tests failed before the change: the three link tests in each service and the start test in each service.
- Critical events: no pipeline code changed. Critical events do not use these routes.

### Database changes
None.

### Review follow-up and open points (fix-after-49h link rules)
- F1 is fixed as above. F4 (the Java PostgreSQL store uses separate connections for `clearPassword` and `deleteUserSessions`) is safe for the same reason: a stopped link leaves no session that the retry does not end. Test `clearPasswordChangesNothingElse` runs on PostgreSQL.
- **Finding that changes the accepted risk.** A password reset does not restore password sign-in after the link. `canReset` refuses an account without a password, so no reset mail goes out. Test `TestAResetAfterTheLinkDoesNotRestorePasswordSignIn` shows this. An admin restores password sign-in with `PATCH /api/users/{id}` and a password. The owner accepted the risk on the belief that a reset restores it. The owner must confirm this, or decide to allow a reset for an account that has a linked identity.
- **F2, open.** A password login that runs at the same moment as the link can start a session after the session end. The steps run as separate calls, not in one SQL transaction. The window is small. The next first-link retry and the next sign-in do not close it. A later change can put the three steps in one transaction.
- **F3, open (owner decision).** The audit line holds the full email address as the actor, like the existing `login` lines. It is not changed here.
- Tests added: `TestAFailedSessionEndAfterPasswordRemovalStillEndsSessionsOnTheRetry`, `TestTheLinkEndsSessionsEvenWhenTheAccountHasNoPassword`, `TestALinkToADisabledAccountRemovesThePasswordAndDeniesTheLogin`, `TestTheAuditLineOfALinkHasNoTokenOrPassword` (Go and Java), and `TestAResetAfterTheLinkDoesNotRestorePasswordSignIn` (Go). `OidcTest.aSlowProviderCannotHoldEveryServerThread` already proves that a start without a discovery document gets `503` when the places are full.

## Phase 49e-2: Prometheus and Grafana in the `observability` profile (`chore/m49e2-observability-profile`, workshop decision D2)

### Why
The example Prometheus file and the dashboard had no container. The owner had to install both.

### What was built
- `docker-compose.yml`: services `prometheus` (`prom/prometheus:v3.5.0`) and `grafana` (`grafana/grafana:12.1.0`) in the profile `observability`. Both ports bind to `127.0.0.1`. Config files mount read-only.
- `deploy/prometheus/prometheus.compose.yml`: scrapes `go-notification-service:8080` and `java-notification-service:8080`. The start command of Prometheus writes `API_KEY` to `/tmp/attention-api-key`.
- `deploy/grafana/provisioning/`: the data source `Prometheus` and a provider that loads `attention-overview.json`.
- The variable `GRAFANA_ADMIN_PASSWORD` (default `admin`, local development only).

### Database changes
None.
