# Milestone 48: queue and scale

Plan: [milestone-48-plan.md](milestone-48-plan.md) (approved 2026-12-05). One PR for each phase. This record has only the phases that are built on its branch.

| Phase | Scope | Status |
|---|---|---|
| 48c | Configuration refresh across replicas (Go and Java) | built, awaiting review |
| 48f | Live updates across replicas (Go) | merged |

## Phase 48c: what was built

**Behaviour.** A rule or an override that a person changes on one replica applies on each replica of both services. A change to the workspace preferences applies on each Go replica. No restart is necessary.

- Each replica reads the store at each `CONFIG_REFRESH_INTERVAL` (default 10 seconds; `0` turns it off; minimum `1s`).
- A replica swaps its cache only when the content changed.
- The replica that makes a change applies it immediately, as before.
- A reload and a local change do not run at the same time. Thus an old read never replaces a new change.

**Critical events.**

- A failed read keeps the last good set.
- A replica ignores a stored rule list if a locked rule in force is missing, unlocked, disabled or changed. It writes a warning.
- A reload puts the locked rules before all other rules.
- A new `critical` rule reaches the other replicas in one interval or less (owner decision D2).

**Code.** Go: `Refresh` and `KeepFresh` in `pkg/rules`, `pkg/overrides` and `pkg/preferences`; `pkg/server/config_refresh.go`; `pkg/config`. Java: `ConfigRefresh`, `RulesService.refresh`, `Overrides.Service.refresh`, `Config`, `Main`.

**Database changes.** None. **API changes.** None. **New setting.** `CONFIG_REFRESH_INTERVAL`.

**Differences from the plan.**

- The plan says that a result without the seeded locked rules is suspect. A replica uses the locked rules in force, which include the seeded ones. It also refuses a locked rule that is changed or disabled.
- Java has no workspace preferences. Thus Java reloads two caches.

**Tests.**

- Two services on one store: a change on the first applies on the second (Go and Java).
- A store failure keeps the last good set (Go and Java).
- A rule list without the locked rules is ignored. A `critical` event is then still `critical`, and the service sends it inline (Go and Java).
- Integration (Go): two servers on one PostgreSQL database apply a rule, an override and a preference of each other.

**Manual check.** A Go service and a Java service used one PostgreSQL database with an interval of 2 seconds.

- A `critical` rule made on one service applied on the other service, in both directions.
- A "never" override made on Go sent a standard event to the digest on Java.
- A locked rule was deleted directly in the database. Both services wrote the warning, and they sent the `security_advisory` event as `critical`.

**Guard review.** The `critical-invariant-guard` subagent reviewed this phase. Its verdict: the invariant holds.

The review gave these corrections, which are done:

- The Java guard compared a predicate value that is not a number as text. Thus `true` was equal to `"true"`. A locked rule that changed in this way passed the guard and then matched no event. The guard now keeps the type, as Go does.
- The runbook told the operator to restart the replica. A restart can accept a weakened locked rule. The runbook now tells the operator to repair `policy_rules` first.

New tests from the review:

- Java: a locked predicate that changes type is refused (`aLockedPredicateThatChangesTypeIsSuspect`). A predicate without a value is accepted. A `critical` event ignores a reloaded override.
- Go: a `critical` event ignores reloaded overrides and preferences. A hung reload does not delay a `critical` send. A reload never replaces a newer rule edit or override.
- Go: the bad-reload test now also covers an unlocked, a disabled and a weakened rule.

**Follow-ups for the owner (not built).**

1. The guard does not check the order of the rules or new locked rules. It accepts a stored list that adds a broad locked rule that is not critical above a locked critical rule. Only a direct database write can make such a list.
2. This problem is older than this phase. A local create, update, delete or reorder writes back the stored list without a locked-rule check. Thus the replica that edits drops a locked rule that was deleted or weakened in the database. A possible fix: run the same guard before the save, answer 409, and add a metric or health signal for the refused state.

**Not verified.**

- The race detector did not run on the owner's machine (no cgo). CI runs it.
- No automated test runs Go and Java together on one database. Phase 48g does that.
- The load on the database is not measured. Phase 48a gives the tools.

## Review checklist (48c)

- [ ] A reload cannot remove or change a locked rule.
- [ ] A failed reload keeps the last good set.
- [ ] A local change still applies immediately.
- [ ] The integration tests pass in CI.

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
