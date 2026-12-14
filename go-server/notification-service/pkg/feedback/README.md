# feedback

Layer 4: records what people do with a notification (opened, dismissed, undo, always notify, never notify, replies) as stored, attributed signals, and turns "always" and "never" into overrides. Feedback never changes a critical event.

- `Service.Record` validates the action and scope, looks the event up, copies its source, type and repository onto the row, and stores it. `always` and `never` create an override through `pkg/overrides` (scope `type`, `repository` or `source`), unless the caller may not (`allowOverride=false`), in which case only the signal is kept. `never` on a critical event is refused. `undo` removes the override the same person's latest always or never created.
- `Service.RecordOpened` notes an open once per person and event.
- `Store` — `MemoryStore` (bounded) and `PostgresStore` (table `feedback`). `List` takes a `Filter` (event, person, since, limit) and returns newest first, which is what the learning layer reads.

Tests cover signals with context, scope mapping, critical refusal, signal-only callers, undo rules and store filters.

## App integration feedback (milestone 40b-1)

`POST /v1/feedback` records what one person of an app integration did with a notification. It is layer 4 only: a signal is stored and nothing else changes.

- `TenantService.Record` validates a `TenantInput` (tenant, person, `notificationId` and/or `taskId`, `signal`, `snoozeDuration`, `reason`, `idempotencyKey`) and stores one row. Signals: `opened`, `acted`, `dismissed`, `snoozed` (needs `snoozeDuration`, `^[1-9][0-9]{0,3}[mhd]$`), `muted`. `muted` is observational: it never writes a preference, a mute or an override, and a critical notification is never touched.
- Attribution: a `notificationId` is looked up by tenant and person (`TenantEvents.GetForRecipient`); unknown, another tenant's and another person's all give `ErrNotificationNotFound`. With only a `taskId`, the person's latest notification for that task (`TenantEvents.LatestForTask`, newest first, ties to the higher id, `payload.taskId` must be a JSON string); with none, the row is kept unattributed (empty `event_id`, task id set) and must not be counted by analytics or learning.
- `idempotencyKey` (optional, recommended): the row id is `f-` plus 32 hex characters of SHA-256(tenant, NUL, key) and the insert is `ON CONFLICT (id) DO NOTHING`, so a retry is a no-op and the first body wins.
- `TenantStore` (`AddTenant`, `ListTenant`) is implemented by `MemoryStore` and `PostgresStore`; the tenant is always an argument. The console `Store` (`Add`, `List`) reads and writes tenant `default` only, so tenant rows never reach learning, tuning or the console.
- Table `feedback` gains `snooze_duration` and `task_id` (`NOT NULL DEFAULT ''`); tenant rows reuse `tenant_id`, `user_id` and `action`. `tenantStoreContract` runs on memory and, under `-tags integration`, on PostgreSQL.

**`PostgresStore.AddTenantTx` (40b-3)** is `AddTenant` on the caller's transaction (`Execer`): `pkg/actions` records a click's signal in the transaction that marks the link used. The memory store's `AddTenant` is used the same way.

**Counted evidence (40c-2):** `SignalCounts` and `SignalScope` describe what a tenant's people did with one source and event type: `Positive` (`opened`, `acted`), `Negative` (`dismissed`, `muted`), `Snoozed`, `Signals` and `People` (a number, never an id). `PostgresStore.CountTenantSignals` computes it in one grouped query (feedback joined to the tenant's own non-critical events, within a window, grouped by lower-cased source and type); `TenantSignalCounter` does the same over any `TenantStore` and `TenantEvents` (the memory store). One fixture (`signalCounterContract`) runs on both. `pkg/learning` reads it through its own `EvidenceCounter` interface; it is a count shown to an admin, never an input to routing.
