# Milestone 48: queue and scale

Plan: [milestone-48-plan.md](milestone-48-plan.md) (approved 2026-12-05). One PR for each phase. This record has only the phases that are built on its branch.

| Phase | Scope | Status |
|---|---|---|
| 48a | Measure: queue metrics, a load generator, the NATS gate (Go tools) | built, in review |
| 48c | Configuration refresh across replicas (Go and Java) | merged (PR #93) |
| 48c-2 | A local rule save cannot drop or weaken a locked rule (Go and Java) | built, in review |
| 48d | One schedule per cluster (Go and Java) | built, in review |
| 48f | Live updates across replicas (Go) | merged |

## Phase 48a: what was built

**Behaviour.** The service has new queue timing series. A new tool measures throughput and queue wait with one command. No pipeline or critical-path code changed.

- `cmd/loadgen run`: an open-model load at a fixed arrival rate. It sends signed webhooks and `/api/events` calls, with chosen shares of critical, standard and background events, to several targets in turn. It reads `delivery_jobs` afterward and writes a JSON report. The report fails the run if a critical row that is not `direct` is in `delivery_jobs`.
- `cmd/loadgen sink`: an SMTP server with a set delay.
- `deploy/bench/`: `docker-compose.bench.yml`, `run.sh` and a README. PostgreSQL has `pg_stat_statements` in this Compose file only.
- New metrics: `delivery_queue_wait_seconds`, `delivery_send_seconds`, `delivery_claim_seconds`, `delivery_jobs_claimed_total`. The dispatcher reports them through the optional `delivery.Timer` interface.
- Not built: `attention_work_wait_seconds`. It needs a change in the attention worker, which is on the pipeline. It moves to a later phase, with the owner's approval.

**Database changes.** None. **API changes.** None. **New settings.** None.

**Baseline.** Not recorded yet. The benchmark was not run for this PR (no Docker run in the build session). Run `deploy/bench/run.sh` at 1 and 3 Go replicas plus 1 Java, and write the numbers and the hardware here.

**The NATS gate (for the owner to confirm, D1 and D5).** Take all measures from a 15-minute steady run at the target load, with the sink delay at 100 ms.

| Gate | Measure | NATS may be worth it when |
|---|---|---|
| G1 | Standard jobs' queue wait, due to claimed | p95 above 5 s or p99 above 15 s while send workers are not all busy |
| G2 | Claim statement time | p99 above 50 ms |
| G3 | Share of database time spent claiming and polling | above 25 % |
| G4 | Idle polling cost, all replicas, no load | above 5 % CPU of the smallest supported database |
| G5 | Dead rows in `delivery_jobs` or `events` | dead/live above 0.2 while autovacuum is continuously busy |
| G6 | Scaling | a fourth replica adds less than half of one replica's sends per second, with the database not saturated |
| G7 | Product need | events must reach a consumer other than this service (fan-out), or delivery must cross regions |

Critical latency is not a reason for NATS: critical events are inline and never queued. Cheaper fixes come first: more send workers (48b), batch size and interval, the `delivery_jobs` index and autovacuum settings, then a `LISTEN/NOTIFY` wake-up.

**Known limits.** `pg_stat_statements` gives a mean and a maximum for the claim statement, not a p99, so G2 needs the `delivery_claim_seconds` histogram from `/metrics`. The Java replica has no timing metrics; it is measured from the database.

## Review checklist (48a)

- [ ] The report of a run on your machine shows sends per second and queue wait.
- [ ] The gates G1 to G7 are correct.
- [ ] `attention_work_wait_seconds` can move to a later phase.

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
2. Closed by phase 48c-2. This problem is older than this phase. A local create, update, delete or reorder writes back the stored list without a locked-rule check. Thus the replica that edits drops a locked rule that was deleted or weakened in the database.

**Not verified.**

- The race detector did not run on the owner's machine (no cgo). CI runs it.
- No automated test runs Go and Java together on one database. Phase 48g does that.
- The load on the database is not measured. Phase 48a gives the tools.

## Review checklist (48c)

- [ ] A reload cannot remove or change a locked rule.
- [ ] A failed reload keeps the last good set.
- [ ] A local change still applies immediately.
- [ ] The integration tests pass in CI.

## Phase 48c-2: what was built

This phase closes follow-up 2 of phase 48c.

**Owner decisions.**

- H6: refuse a local save of rules that would drop or weaken a locked rule in force. This applies to create, update, delete, reorder and "apply suggestion". The save answers `409`. A health signal shows the refused state (gauge `rules_stored_list_refused`).
- H7: keep the file order. The only move is the stable partition "locked rules first". The service does not sort rules in a different way.
- H8: one warning for each different refused stored list, not one at each interval.

**Design.** Two designs went to an arena: one from the `engineering-architect` role and one from the `low-level-designer` role. The judge gave each design 49 points. The judge broke the tie on the sacred invariant: the guard is in `save`, the one function that writes. Thus no write path can skip it. The owner accepted the judge's build brief (owner's waiver of the rule that sends a tie back to the owner). The brief took these parts from the second design: one gauge and no counter, one shared `409` response in `openapi.yaml`, and the message that tells the reader to repair the stored rules.

**Behaviour.**

- Each local save runs the 48c guard on the new list before it writes. The guard compares the new list with the locked rules in force.
- A refused save answers `409` and writes nothing. The engine keeps the rules in force. A retry fails until a person repairs `policy_rules`.
- The check order is: `401` and `403`, then `404`, then the locked-rule `409`, then `400`, then the guard `409`. Thus a request that is not correct gets the `400` that the client can repair.
- "Apply suggestion" answers `409` for this cause. The suggestion stays pending.
- A save stores and applies the rules with the locked rules first, as a reload and the start do. Before this phase, a save gave the engine the stored order.
- The gauge `rules_stored_list_refused` is `1` while the last check (a reload or a save) refused the stored rules. It reads an atomic value, so a scrape never waits for a rule read.
- The service writes the warning `the stored rules are refused; keeping the rules in force` with the key `rule` (the name of the first locked rule that fails). It writes the warning one time for each different stored list. The reload and the save share this rule. When a check accepts the stored rules again, the service writes `the stored rules are accepted again` one time.
- A failed read of the store still writes its warning at each interval. That is not a refused list.

**Code.** Go: `guard`, `Refused` and `firstMissingLocked` in `pkg/rules/refresh.go`; a new `save(ctx, stored, next)` in `pkg/rules/service.go`. `Update` and `Delete` now change a copy of the list that they read. `rulesFailed` and `learningFailure` in `pkg/server` map `ErrSuspectRules` to `409`. `SetRulesRefused` in `pkg/metrics`. Java: `RulesService.guard`, `RulesService.save`, `RulesService.refused`, `ConfigRefresh`, `RulesApi`, `LearningApi`, `Metrics.withRulesRefused` and `Main`.

**Database changes.** None. **New setting.** None. **New route.** None.

**API changes.** `POST /api/rules`, `PUT /api/rules/{id}`, `DELETE /api/rules/{id}`, `POST /api/rules/reorder` and `POST /api/learning/suggestions/{id}/apply` can answer `409` with `{"error":"the stored rules drop or weaken a locked rule that is in force; repair the stored rules"}`. `openapi.yaml` has the new shared response `RulesConflict`. It also documents the locked-rule `409`, which was not documented before.

**Contract.** `30-metrics.json` checks the new gauge lines on both services. The shared render fixture `providers/metrics-render.txt` has the new lines. No contract step sends a request that the guard refuses: only a direct database write can make a suspect list, and the contract sends HTTP only.

**Tests.**

- Go, `pkg/rules`: each of create, update, delete and reorder over a stored list that drops, unlocks, disables, weakens or narrows the locked rule is refused, with no write and no new rules in the engine. A refused create keeps `security_advisory` critical. A save writes and applies the locked rules first. One warning for each different refused list, and one information line on recovery. `Update` and `Delete` do not change the list that they read.
- Go, pipeline: after a refused rule save, a `critical` event is still sent inline.
- Go, server: the four rule routes answer `409` with the exact body; then a `security_advisory` webhook is `critical` and `sent`, and `/metrics` shows `rules_stored_list_refused 1`. "Apply suggestion" answers `409` and the suggestion stays pending.
- Go, metrics: the gauge is `0` without a setter and `1` with a refused state. The fixture test and the `docs/metrics.md` test pass.
- Go, integration: a locked rule deleted in `policy_rules` makes `POST /api/rules` answer `409`. The table does not change, the gauge is `1`, and a `critical` event is sent inline.
- Java: the same service tests in `ConfigRefreshTest`, the rule routes and "apply suggestion" in `LearningApiTest`, and the gauge and fixture in `MetricsTest`.

**Open points for the owner (not built).**

1. Follow-up 1 of phase 48c (the order of the locked rules) is closed by the fix `fix/locked-rule-order` (below).
2. A restart accepts a weakened locked rule. `NewService` does not run the guard. Should the rules file win for locked rules at start?
3. An example alert rule in `deploy/` for `max(rules_stored_list_refused) == 1`, or only the runbook text?

**Not verified.**

- The race detector did not run on the owner's machine (no cgo). CI runs it.

## Review checklist (48c-2)

- [ ] No local save can drop or weaken a locked rule in force.
- [ ] A refused save writes nothing and keeps `critical` events inline.
- [ ] The warning comes one time for each different refused list.
- [ ] Go and Java render the same `/metrics` bytes.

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

## Phase 48d: what was built

**Behaviour.** The workspace digest, the scheduled learning run and the event retention run one time in each interval. This applies to all replicas on one database. The learning run and retention apply to the two services. The scheduled digest is a Go job only (decision K1).

- Each schedule has a lease row: `digest:workspace`, `learning:train` or `retention`.
- One statement takes the lease. It succeeds only if no replica holds the lease and the last run started one interval ago or more.
- The holder releases the lease when the job ends. If the holder stops first, the lease ends by itself: digest 5 minutes, learning 10 minutes, retention 30 minutes.
- All times come from the database clock.
- A replica looks at the lease at one tenth of the interval, and at least one time each minute.
- On Go, `POST /api/digests/generate` takes `digest:workspace` with a zero interval. It answers `409` `a digest is being made; try again in a minute` while the lease is held.
- On Java, the request does not take a lease. It answers `409` only while the same process makes a digest.
- A Java digest run that is longer than 5 minutes stores nothing.
- Personal digests (`?scope=me`) do not use the lease.
- Without a database, each process has its own leases.

- Each Go replica deletes old account link tokens at start and then each hour, as before. This job does not use the lease, because Java does not delete these tokens.

**Critical events.** No critical path uses a lease. A lease store that fails skips one run. Ingestion and critical delivery continue.

**Code.** Go: `pkg/schedule`; `pkg/attention/digest.go`; `pkg/learning/tuning.go`; `pkg/server/retention.go`; `pkg/server/server.go`. Java: `application/Leases`, `infrastructure/ScheduleLeases`, `Digests`, `Tuning.Background`, `Retention`, `AttentionApi`, `Database`, `Main`.

**Database changes.** `pkg/db/migrate.go` adds the table `schedule_leases` (`name`, `holder`, `lease_until`, `last_run_at`, `updated_at`). It has no tenant column. The Java service has no schema change. It waits for the table when it starts.

**API changes.** `POST /api/digests/generate` can answer `409`. No contract file changed, because one file cannot send two requests at the same time.

**Changes in behaviour.**

- The first scheduled digest or learning run on a new database starts in one minute or less. Before, it started one interval after start. A restart does not start a run again.
- A digest on request starts the interval of the scheduled digest again.
- A run that fails uses its interval. The next run is one interval later.
- Retention no longer purges at each start. It purges at start only if no replica purged in the last hour.

**Differences from the plan.**

- The SQL uses `NOW()` for all times, as the risk table of the plan says, not the parameters `$4` and `$5`.
- The memory store obeys the same lease rules. It does not always give the lease.
- The Java lease interface and memory store are in `application/Leases`. `infrastructure/ScheduleLeases` has the PostgreSQL store.
- No automated test runs the Go and Java schedulers together. Phase 48g does that. The Go integration test runs three Go schedulers on one database.
- The plan gives the digest lease to the two services. Java does not take it (decision K1).

**Owner decisions (2026-12-28).**

- **K1.** Java digest delivery is a separate parity phase for a later time. Until then, Java never takes the `digest:*` lease. With a database, Java makes no scheduled digest. Thus no setting is necessary on Java.
- **K2.** A note in [deployment.md](../deployment.md) is sufficient for settings that all replicas must share, for example `EVENT_RETENTION`.
- **K3.** The differences from the plan in this record are accepted.
- **K4.** Add a Java test for a critical event when the lease store fails, a Java test for a schema without `schedule_leases`, the table name in the `agents.md` upgrade landmine, and a time limit for the Java digest.

**Limit after K1.** Java can run at the same time as a Go digest. The later parity phase removes this limit.

**Later fix: decision K5.** With a database, a Java request (`POST /api/digests/generate`) answers `501` and stores no digest, because Java stores a digest but cannot send it. Before, the next Go digest did not include those events. Without a database, Java keeps the old answers (`200`, `201`), so contract files 13 and 15 are the same. The Go behaviour is the same. A Java test (`AttentionApiTest`) proves the `501`, the checks that run first, and that no digest is stored.

## Review checklist (48d)

- [ ] Two replicas do not make two digests in one interval.
- [ ] A lease store failure does not affect ingestion or critical delivery.
- [ ] The integration tests pass in CI.

## Fix after 48: the rules file wins for locked rules at start (`fix/locked-rules-start-guard`)

Questions R2, R3 and R4 of the security review.

### Problem
`mergeSeed` added a locked seed rule only when no stored rule had its name. A stored rule of that name counted as present, even when it was unlocked, disabled or changed. Thus a weakened locked rule went live after a restart.

### Code
- Go `pkg/rules/service.go` (`NewService`, `mergeSeed`) and Java `RulesService.java`: for each locked seed rule, a stored rule of the same name that is not locked, or that differs in effect, is replaced by the seed rule. The replaced rule keeps its ID. One warning for each replaced rule has the key `rule` and no rule body.
- The locked rules at the start of the list follow the order of the seed. A locked rule that the seed does not name stays after them. A locked rule that is not in the file is not touched.
- The service writes the store again when a rule was replaced. A second stored rule with the name of a locked seed rule is dropped (finding of the invariant guard).
- No new route and no new field. The behaviour cannot be seen over HTTP, so there is no new contract file. Go and Java tests prove it.

### Deploy
- `deploy/prometheus/alerts.yml` holds the alert `LockedRulesRefused`: `max(rules_stored_list_refused) == 1` for 5 minutes. `deploy/prometheus/prometheus.yml` loads it with one `rule_files` line.
- CI has no `promtool`. A Go test (`pkg/rules/alerts_file_test.go`) reads the file and checks the name, the expression and `for`.

### Tests
- Go: `TestAStartRepairsAWeakenedStoredLockedRule` (unlocked, disabled, weakened, narrowed), `TestAStartKeepsAnUnknownStoredLockedRule`, `TestAStartSetsTheLockedOrderFromTheSeed`, `TestAStartLogsTheRepairWithoutTheRuleBody`, `TestAStartWithAnIntactStoreWritesNothing`.
- Invariant: `TestACriticalEventStaysCriticalAfterARestartOverAWeakenedLockedRule` in `pkg/pipeline`. After a restart over a weakened locked rule, a critical event is critical, is sent inline and is not merged, held or muted, with preferences, budget and async attention on.
- Java: `aStartRepairsAWeakenedStoredLockedRuleAndKeepsItsId` and `aStartKeepsAnUnknownStoredLockedRuleAfterTheSeedRulesInSeedOrder`.

### Decision
ADR 0014 is accepted ([0014](../adr/0014-refuse-rule-saves-that-weaken-locked-rules.md)). The follow-up on the order of locked rules in the guard and in `Reorder` (question R1) is a separate PR.

### Known limits
- A rules file that is weaker than the stored rule is accepted at start. The file is in the repository and is reviewed.
- Replicas with different rules files make one replica refuse the reload. The alert shows it.

## Fix after 48: the locked rules keep their order (`fix/locked-rule-order`)

### Problem
The first matching rule decides the class of an event. A custom rules file can hold a broad locked `standard` rule below a locked `critical` rule. `POST /api/rules/reorder` accepted a swap of the two, and the guard checked only that each locked rule was present and unchanged. After the swap the `standard` rule matched first and demoted a critical event. A direct write to `policy_rules` had the same effect.

### Code
- `Reorder` (Go) and `reorder` (Java) refuse a request that changes the relative order of the locked rules. The answer is `400` with `locked rules must keep their order`. Nothing is written.
- The guard (`firstSuspectLocked`) also checks that the locked rules in force keep their relative order in the new list. A violation is `ErrSuspectRules` (`409`). It applies to each save and to `Refresh`. The refused gauge and the one-time warning work as before.
- The guard also refuses a list that puts a new locked rule (not in force) before a locked rule in force, and a list with a duplicate rule name (ignoring case), wherever the duplicate sits.
- At start, `NewService` writes one warning (`the rules file puts a locked rule that is not critical before a locked critical rule`, key `rule`, no rule body) for a bad seed order. It does not refuse the start: the rules file is in the repository and is reviewed.
- The start sets the locked order from the rules file, so a valid store is not refused after an upgrade.

### Tests
- Go (`pkg/rules/order_guard_test.go`): `TestReorderRefusesASwapOfLockedRules`, `TestReorderKeepsTheSameLockedOrder`, `TestGuardRefusesAStoredListWithLockedRulesInAnotherOrder` (reload and save), `TestACriticalEventKeepsItsClassWithABroadLockedStandardRule`.
- Go, added after the invariant review: `TestGuardRefusesANewLockedRuleAboveACriticalLockedRule`, `TestReorderRefusesALockedRuleAfterAnUnlockedRule`, `TestGuardRefusesADuplicateRuleNameInAReloadedList`, `TestAStartWarnsWhenTheFilePutsALockedRuleBeforeACriticalOne`, and in `pkg/server` `TestCriticalEventStaysCriticalAfterARefusedRulesReorder` (a swap gives `400`, then a security advisory is critical and sent inline, with a custom rules file that has a broad locked standard rule).
- Java (`RulesOrderGuardTest`): the same four cases, plus `aNewLockedRuleAboveTheCriticalRuleIsRefusedOnReload` and `aDuplicateRuleNameIsRefusedOnReloadWhereverItSits`. The Java seed warning has no test.
- Contract: step `locked rules must keep their order` in `docs/contract/08-rules.json` (`400` on both services).

### Known limits
- A person who wants another order of locked rules changes the rules file and restarts. The API cannot do it.
- The invariant review by `critical-invariant-guard` is a separate step of the coordinator.
