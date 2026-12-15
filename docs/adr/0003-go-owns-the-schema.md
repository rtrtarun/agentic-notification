# 0003. The Go service owns the schema; the Java service never migrates

Status: accepted (milestone 34).

## Context

Two services (Go and Java) can use one PostgreSQL database. If both change the schema, two sets of migrations can disagree. A deployment can then fail in a way that is difficult to see.

## Decision

- `go-server/notification-service/pkg/db/migrate.go` is the only schema source. It is an ordered list of statements.
- Each statement is idempotent and additive (`CREATE TABLE IF NOT EXISTS`, `ADD COLUMN IF NOT EXISTS`, `CREATE INDEX IF NOT EXISTS`). A destructive change needs its own approved milestone.
- `MigrateLocked` runs the list in one transaction under `pg_advisory_xact_lock`. Replicas can start together.
- The Java service has no DDL. It waits up to 60 seconds for the schema, and then refuses to start if a column is missing.

## Consequences

- Upgrade the Go service first. A Java-only deployment on an old schema fails.
- If the Java service needs a column, a Go migration adds it first, in the same pull request or an earlier one.
- Both services must not run the delivery queue with different channels on one database. A job goes to the first service that claims it.
- Evidence: `TestMigrateStatementsAreIdempotent`, `TestMigrateLockedIsSafeUnderConcurrentStartup`, `TestMigrateLockedRollsBackOnFailure`.
