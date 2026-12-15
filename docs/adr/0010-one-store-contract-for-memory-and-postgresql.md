# 0010. Each store has a memory version and a PostgreSQL version, held to one contract

Status: accepted. `agents.md` section 5 gives the full pattern.

## Context

Unit tests must be fast and must not need a database. But a fake that behaves differently from PostgreSQL hides bugs, for example a missing tenant filter.

## Decision

- Each store is a small interface next to its consumer.
- A mutex-guarded memory version is used without `DATABASE_URL` and in unit tests.
- A PostgreSQL version holds the SQL, with parameters only.
- `storeContract(t, s Store)` holds each rule. It runs on memory in each `go test`, and on PostgreSQL with `-tags integration`.
- `server.go` selects the memory version when there is no database.

## Consequences

- The memory store must copy each PostgreSQL rule, also tenant filters and ordering.
- A new rule goes in the contract, so it applies to both versions.
- The service runs with no database for a demo, with the same behaviour.
- Evidence: the `*Contract` tests, for example `TestMemoryStoreContract` and `TestPostgresRepositoryContract`.
