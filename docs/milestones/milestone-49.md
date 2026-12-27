# Milestone 49: production readiness

Plan: [milestone-49-plan.md](milestone-49-plan.md). The owner approved the plan on 2026-12-05. The owner decisions are at the end of that file.

Each phase has its own pull request against `master`. Each phase stops for review.

**State (2026-12-27): 49g is built. It awaits review** (branch `chore/m49g-backup-drills`). The other phases are not started.

| Phase | Scope | Status |
|---|---|---|
| 49a | Managed PostgreSQL and Redis; migration lock time | not started |
| 49b | Language models: Ollama and Claude | not started |
| 49c | Delivery providers: SMTP, Novu, SNS | not started |
| 49d | OpenID providers: Keycloak and one hosted provider | not started |
| 49e | SLOs, alert rules and dashboard | not started |
| 49f | Load tests against the SLOs | not started |
| 49g | Backup and restore drills (self-hosted) | built, awaiting review |
| 49h | Security review and scanning | not started |
| 49i | AWS deployment templates and guide | not started |
| 49j | AWS deployment, drills and smoke checks (owner-run) | not started |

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
