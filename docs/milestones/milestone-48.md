# Milestone 48: queue and scale

Plan: [milestone-48-plan.md](milestone-48-plan.md) (approved 2026-12-05). One PR for each phase. This record has only the phases that are built on its branch.

| Phase | Scope | Status |
|---|---|---|
| 48f | Live updates across replicas (Go) | built, awaiting review |

## Phase 48f: what was built

**Behaviour.** A console on one Go replica hears about events that other Go replicas decide.

- With `REDIS_URL` set, each replica publishes its cues on the Redis pub/sub channel `stream:default`.
- Each replica has one subscription. It gives the cues of other replicas to its own consoles.
- A cue is `event` (with the id and the class) or `inbox`. It also has a random id of the replica that sent it.
- A replica gives its own cues to its consoles immediately. It ignores them when they come back from Redis.
- Without `REDIS_URL`, nothing changes.

**When Redis fails.**

- Each console still hears its own replica.
- A replica drops the cues that it cannot publish. The console also polls, thus it finds the events later.
- A replica subscribes again with a back-off from 0.5 s to 30 s.
- A quiet subscription sends a ping after 10 s. No answer in 10 more seconds ends it.
- Start-up still fails if `REDIS_URL` is set and Redis does not answer.

**Critical events.** The pipeline does not wait for a publish. A buffer of 256 cues holds them, and a full buffer drops the oldest cue. Critical events do not pass through Redis to reach people.

**Code.** `pkg/stream`: `Bus` and `Feed` (`bus.go`), `MemoryBus`, `RedisBus` (`redis.go`), `Broker.WithBus` and `Broker.Run` (`replicate.go`). `pkg/server`: `initStream` and `Run`. The bus has its own Redis client. That client does not retry, and the context limits each publish.

**Difference from the plan.** The plan says that each replica subscribes and fans out. A replica also gives its own cues to its consoles directly. This keeps today's behaviour when Redis fails (plan guardrail 2).

**Database changes.** None. **API changes.** None.

**Tests.**

- One `Bus` contract runs on `MemoryBus` and, with `TEST_REDIS_URL`, on a real Redis.
- Unit tests use a fake Redis server for bad messages, a silent connection and a Redis that is down.
- Unit tests show that a full buffer drops the oldest cue, and that a cue has no other fields.
- `pkg/pipeline`: 300 critical events are sent and stored while publishing fails, never returns or hangs.
- `pkg/server` (integration): an event on replica A reaches a stream client on replica B in less than 2 s.

**Not verified.**

- The race detector did not run on the owner's machine (no cgo). CI runs it.
- The acceptance criterion with `go-1` and `go-3` on one database is not run. Phase 48g does that.
- The Java service does not publish cues. A console hears of Java's events only when it polls.

## Review checklist (48f)

- [ ] Critical events are inline, and they do not wait for Redis.
- [ ] A cue has no notification content, and the logs have none.
- [ ] The integration tests pass in CI against Redis.
