# 0005. Workers poll PostgreSQL; no message broker

Status: accepted (milestones 22 and 29). NATS is in the intended stack, but it is not used.

## Context

The platform needs a delivery queue, an attention worker and schedules. A broker (NATS, Kafka, SQS) adds a system to operate, to secure and to pay for. The project is maintained by one developer and must run with Docker Compose.

## Decision

- The queue is a PostgreSQL table (`delivery_jobs`). Workers claim jobs with `SELECT ... FOR UPDATE SKIP LOCKED` and a lease.
- A failed job gets `next_attempt_at` with an exponential wait. A job whose lease ends goes back to the queue.
- The attention worker claims pending events from `events` in the same way.
- Redis is optional. It holds only the dedup window and the budget counts, which must be shared across replicas.

## Consequences

- One durable system. Backups include the queue. A job and its event are in the same database.
- Throughput is limited by polling (each 2 seconds, 20 jobs). This is sufficient for human-scale notifications.
- Add a broker only in a milestone that needs it, for example for a much higher throughput.
- Evidence: `TestPostgresCompetingWorkersNeverClaimTheSameEvent`, `TestAnEventTheWorkerFailedOnIsRetriedAfterItsLeaseExpires`, the delivery store contract.
