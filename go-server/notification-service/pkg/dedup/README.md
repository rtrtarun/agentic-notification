# dedup

Deterministic deduplication and threading (Layer 1, no AI).

- `Deduper` — interface the pipeline depends on: `Check` records an event and reports duplicates, `Forget` releases an entry after a failed save.
- `MemoryDeduper` — in-process sliding window, bounded to 100k keys (stops recording, never suppresses, when full). Fine for one replica.
- `RedisDeduper` — same semantics shared across replicas (enabled by `REDIS_URL`). Fails open on a Redis error.
- `DedupKey` / `ThreadID` — derived from source, repository, PR/issue number, event type, action and, for pushes, the head commit (`after`), so different pushes are never merged.

Critical events are tagged with a thread but never merged (enforced in `pkg/pipeline`).

## Tenant events (milestone 40a-4b)

An event with a non-default `TenantID` gets its own keys, which start with `t|` (workspace sources never contain `|`, so they cannot collide):

- thread: `t|<tenant>|<user>|<source>:<subject>`
- key: `t|<tenant>|<user>|<source>|<eventType>|<subject>|<first 16 hex of sha256(title NUL body)>`
- subject: `payload.taskId`, else `payload.jobId`, else empty.

So the same person, task and text merge, while different text is a new fact. Workspace keys are unchanged byte for byte (golden test), as the Java service shares them through Redis.
