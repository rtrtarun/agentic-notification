# schedule

This package makes a scheduled job run on one replica only. The other replicas of the Go and Java
services on the same database skip it (milestone 48d). No critical event passes through it.

## Leases

| Name | Job | Lease length |
|---|---|---|
| `digest:workspace` | The workspace digest, by schedule or by `POST /api/digests/generate` | 5 minutes |
| `learning:train` | The scheduled learning run | 10 minutes |
| `retention` | The event retention purge | 30 minutes |

`Take` gives the lease to one caller when the two conditions are true:

- No other caller holds the lease.
- The last run started at least one interval ago. A request uses a zero interval.

The caller releases the lease when the job ends. If the process stops first, the lease ends after
its length. A schedule looks at its lease at `PollEvery(interval)`: one tenth of the interval, and
one minute at most.

If the store fails, the caller skips the job and writes a log line.

## Table

`schedule_leases` has one row for each name: `holder`, `lease_until`, `last_run_at` and
`updated_at`. `pkg/db/migrate.go` makes it. It has no tenant column, because the schedules are for
the whole deployment. All times come from the database clock.

## Tests

`storeContract` runs on `MemoryStore` and, with `TEST_DATABASE_URL`, on PostgreSQL.
