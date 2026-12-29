# pkg/inbox

What a person does with events: read, archive, snooze, acknowledge, resolve, delete, change priority.

- **Never changes an event.** It reads through `event.Repository` and writes only `notification_state` and `event_trail`. The pipeline stays the only author of decisions.
- **Four display levels** (`LevelOf`): critical stays critical and cannot be lowered or raised by anyone; standard shows as High when the pipeline sent it, otherwise Normal; background shows as Low. A person's override applies below critical only.
- **Outcomes** (`OutcomeOf`): delivered, held, suppressed, merged, recorded, derived from the stored decision.
- **Trail.** User actions are recorded. Earlier steps (received, classified, rules, dedup, outcome) are *reconstructed* from stored fields and flagged `reconstructed`, because the store keeps one timestamp per event.
- **Delete** hides the notification; the event stays for audit and retention.
HTTP routes are in `pkg/server/inbox_handlers.go`. See [milestone 15](../../../../docs/archived/milestones/milestone-15.md) for the API.

## Stores

| Interface | Contents | Implementations |
|---|---|---|
| `Store` | The reads over all retained events (`Page`, `Counts`, `Find`, `Get`) and `MarkAllRead` | `MemoryStore`, `PostgresStore` |
| `Repository` | The state of each event and the trail of actions | `MemoryRepository`, `PostgresRepository` |

The tables are `notification_state` and `event_trail`. The PostgreSQL queries read one workspace: tenant `default`, or the hosted tenant of a `ForTenant` store (milestone 50d). `PostgresStore.ForTenant` and `PostgresRepository.ForTenant` scope the reads. For a memory store, give `NewMemoryStore` a `ForTenant` view of the events. For a hosted tenant, the PostgreSQL writes (`Save`, `AppendTrail` and the actions) change a row only when the event is in that tenant. Else they give `ErrNotFound` (MVP step 4). The memory store keeps one shared state: write through `Find` on the view of the workspace.

## Queries (milestone 43d)

- The list, the counts, one notification and the actions reach events of all ages.
- `Page` uses two statements: one for the exact total and one for the page. The total and the tab counts take longer when there are more events.
- Numbered pages use `OFFSET`. A `cursor` uses `(created_at, id)`. Ids compare byte by byte (`COLLATE "C"`).
- The text search reads each row. Each term must be in the text. `%` and `_` have no special function. There is no `pg_trgm` extension.
- The text search and the source and repository filters use the PostgreSQL `lower` function. With the database locale `C`, only ASCII letters become lower-case.
- `Get` finds related events with a `UNION` of a maximum of three limited probes: thread, dedup key and repository.
- `MarkAllRead` is one statement.
- `levelExpr`, `outcomeExpr` and `searchExpr` in `postgres_store.go` must agree with `LevelOf`, `OutcomeOf` and `searchText`. A change to one needs a change to the other. The equivalence test compares the two stores.

`Items` supplies analytics and activity. It still reads the newest `event.DefaultListLimit` (1,000) events. Milestone 43e replaces it.
