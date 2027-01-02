# attention

Layer 2, Attention Intelligence. The only place judgement about a notification (as opposed to a rule) lives. AI is never used anywhere else.

Promises, enforced in code:

1. **A critical event never reaches it.** `Guarded` refuses critical events before calling the wrapped classifier; the pipeline, the digest generator and the summariser all exclude them.
2. **It can only move an event between standard and background.** `Guarded` rejects any other class and any score or confidence out of range.
3. **The service works without it.** `Heuristic` is deterministic and offline; a model is an optional replacement behind the same interfaces.

## Pieces
- `Classifier`, `Summarizer`, `Explainer` — the interfaces. `Heuristic` implements all three. `ModelHeuristic` (`heuristic-v1`) is recorded on every decision it takes part in.
- `Heuristic.Classify` — scores 0 to 100 from the event type, action, sender and a few payload fields, with a reason for every point. Below 35 is background.
- `Generator` — writes a `Digest` of events whose outcome is `digest`, `delayed` or `budget_exceeded` since the previous digest (never critical, never merged repeats), grouped by repository and source, with up to three highlights. Stores it and hands it to a `Notifier` (the delivery outbox).
- `Scheduler` — runs the generator on an interval; a zero interval never runs. Replicas that share `Generator.WithLeases` (`pkg/schedule`) make one digest in each interval. `Generate` returns `ErrDigestInProgress` while the lease is held.
- `Events` is the read that the generator needs: `Held`. `event.Repository` supplies it. The generator removes `critical` and merged events again after the read.
- `DigestRecorder` (set with `Generator.WithRecorder`) is told about each stored digest. It feeds `/metrics`.
- `DigestStore` — `MemoryDigestStore` and `PostgresDigestStore` (table `digests`).

## The digest window (owner decision H5)
A digest window ends at a cursor: a creation time (`To`) and an event id (`ToID`, JSON `toId`). The order is the creation time, then the bytes of the id. The generator keeps these rules:

1. A full read (more than 500 events) ends at the cursor of the last event read, also when a person's choices removed that event. The next digest starts after that event, also inside one creation time.
2. A read that is not full ends at the current time truncated to microseconds, with an empty `ToID`. An empty `ToID` means that each event at `To` is covered. Old rows and Java rows that are not full have no `toId`.
3. The next digest starts at `(To, ToID)` of the latest digest of the same scope: the workspace, or one person.
4. If the read, the summary or the store fails, no digest is stored. The cursor does not move, and the next run reads the same events.

A model is provided by `pkg/attention/llm` (Ollama or Claude, milestone 26): it implements these interfaces, is wrapped by `Guarded`, and falls back to `Heuristic` on any failure. `SourcedExplainer` and `SourceOf` let an API say whether the heuristic or a model wrote something.

Tests cover classification, determinism, the guard, summaries, explanations, digest selection and windows, bounds and the scheduler.

## Learned score adjustments (milestone 38b)
`Tuning` is an in-memory snapshot of the adjustments an admin approved (see `pkg/learning`). `Heuristic.WithTuning` makes `Classify` add the matching offset (a repository-specific one beats one for the whole type), add the reason `learned adjustment -14: 5 of 5 signals from 2 people were negative`, and name the version on the decision (`heuristic-v1+tuned-N`; `SourceOf` still says "heuristic"). The live path only does a map lookup. With no snapshot, an empty one or a stale one (older than `DefaultTuningMaxAge`) scores are exactly what they were. Offsets are clamped to ±`MaxTuningDelta` (50) whatever a store holds. A critical event never reaches the heuristic, so it is never adjusted.

## Tenant-keyed adjustments (milestone 40c-2)
`Adjustment` has a `TenantID` and a `Version`. A tenant's adjustment is stored under the key `t`, `\x1e`, the tenant (compared with case), `\x1e`, source and event type (no repository), and `lookup` uses it only for an event whose `TenantID` is not the default: **a tenant event never meets a workspace adjustment, a workspace event never meets a tenant's, and one tenant never meets another's.** A tenant's tuned label carries its own version, the highest `Version` among that tenant's adjustments. Offsets are clamped to ±`MaxTuningDelta` for tenants as for the workspace, and the heuristic never answers `critical` (a critical event is refused with `ErrCritical` before any adjustment is looked up), so no adjustment can make or unmake `critical`. The pipeline gives the tenant heuristic the same snapshot through `pipeline.Tenants.Tuning`.

## Personal digests on a schedule (milestone 47e)
`PersonalRunner` makes each console person's digest at the time that the person chose (`preferences.DigestSchedule`), and queues it for the chosen channels.

- `ScheduleStore` keeps the due times in the table `digest_schedules`: `MemoryScheduleStore` and `PostgresScheduleStore`. Both run one contract (`digest_schedule_contract_test.go`; the PostgreSQL run needs `-tags integration`). Every statement filters `tenant_id = 'default'`.
- `Claim` takes the due rows with `FOR UPDATE SKIP LOCKED` and sets a lease of 5 minutes. Two replicas never get the same row. `Complete` sets the next due time and ends the lease. `Retry` counts a failure and sets a later time.
- `Run` looks at the table every 30 seconds. `Tick` claims 10 rows at a time until none is due. A digest that is late is never dropped.
- For each row the runner reads the preferences and the account. It calls `Generator.GenerateFor` with the mutes and the "never" choices of the person, and then `DigestSender.Send`. An empty digest sends nothing, and the schedule still advances.
- `DigestSender.Available` returns `ErrDeliveryOff` when personal delivery is off or the service has no dispatcher. The runner then makes no digest and advances the schedule. The held events wait for the next digest.
- After the fifth failed run the runner skips to the next due time.
- `Sync` makes the row agree with saved preferences: an active schedule gets a row, an off schedule loses it.
- **The critical invariant:** the runner never calls the pipeline. A personal digest holds no critical event (`Generator.held` refuses one).

### Table `digest_schedules`
| Column | Type | Notes |
|---|---|---|
| `tenant_id` | `TEXT NOT NULL DEFAULT 'default'` | part of the primary key. Only `default` is served until phase 47f |
| `user_id` | `TEXT NOT NULL` | part of the primary key |
| `next_due_at` | `TIMESTAMPTZ NOT NULL` | indexed for the claim |
| `lease_until` | `TIMESTAMPTZ` | set by `Claim` |
| `last_digest_at` | `TIMESTAMPTZ` | set by `Complete` when a digest was made |
| `attempts` | `INT NOT NULL DEFAULT 0` | failed runs since the last good run |
| `updated_at` | `TIMESTAMPTZ NOT NULL DEFAULT NOW()` | |

The migration is in `pkg/db/migrate.go`. The migration also adds the index `digests_person_idx` for `ListFor`.
