# preferences

What a person asked for: quiet hours and muted sources and repositories. Deterministic Layer 1 policy; no AI.

- `Decide` applies them to an event the rules already classified. **Critical events are never adjusted** (pinned by tests in this package and in `pkg/pipeline`).
- Muted source or repository: the event becomes `background` with status `digest` ("muted in your preferences").
- Quiet hours (standard events only): status `delayed` with the time the window ends. Windows may cross midnight and use any IANA zone; `time/tzdata` is embedded so this works in minimal containers.
- `Service` caches the current value for the pipeline and replaces it atomically on `Update`. `Normalise` validates zone, clock times, patterns and limits (50 entries, 100 characters).
- `KeepFresh` calls `Refresh` at each `CONFIG_REFRESH_INTERVAL`. A change from a different replica thus applies here (milestone 48c). A failed read keeps the cached value.
- Stores: `MemoryStore`, `PostgresStore` (single row in `preferences`).

## Digest schedule (milestone 47e)
`Preferences.Digest` (`DigestSchedule`) tells when a person's own digest arrives and where: `every` (`off`, `daily`, `weekdays`, `weekly`), `at` (`HH:MM`), `weekday` (`mon` to `sun`, needed for `weekly`) and `channels` (`email`, `slack`). The default is off. A body with no `digest` means off.

- `Normalise` validates it. The error names the field: `digest.every`, `digest.at`, `digest.weekday` or `digest.channels`. An active schedule needs at least one channel.
- `Preferences.NextDue(after)` gives the first time after `after` at which a digest is due. The time is `at` in the zone of the quiet hours. It follows a summer time change, and a time that does not exist on a day moves forward with the clock. A time inside the quiet hours moves to the end of the window.
- Only personal preferences use the schedule. `Service.Update` (the workspace) always stores an off schedule.
- The schedule never applies to a critical event: a digest holds no critical event.

## Tenant preferences (milestone 40a-4a)

One person's choices inside an app integration (such as Taskify), per tenant and user. They are separate from the workspace preferences above: workspace preferences never apply to tenant events, and tenant preferences never apply to the console workspace. **Nothing in the pipeline evaluates them yet** (that arrives in 40a-4c).

- `TenantPreferences{QuietHours *TenantQuietHours, MutedEventTypes []string}`. `NormaliseTenant` validates strictly and trims nothing; the first bad field comes back as a `*ValidationError` (wraps `ErrInvalid`) whose message never repeats the value:
  - `quietHours.start` / `quietHours.end`: `^([01][0-9]|2[0-3]):[0-5][0-9]$`, and they must differ. `quietHours.timezone`: required, an IANA zone (`time.LoadLocation`); `Local` is refused.
  - `mutedEventTypes`: at most 50 entries, each 1 to 100 characters, no control characters, a valid `path.Match` pattern, no repeats. Matching is case-sensitive, against the event type (`task.*`, `*`).
- `(TenantPreferences).Decide(evt, now)`: **a critical event is never adjusted**, even with mute `*` and quiet hours covering now. A muted event type becomes `background` with status `digest` ("muted in this person's preferences"). A `standard` event inside quiet hours becomes `delayed` with `Adjustment.Until` set to the end of the window. A `background` event is never delayed by quiet hours.
- `TenantService`: `Replace` (whole object; nothing set deletes the row; an identical repeat changes nothing, not even `updated_at`), `Get` (`ErrTenantNotFound` when none), `Delete` (fine when none), `DecideFor(ctx, tenantID, userID, evt)` (no row = no adjustment; a critical event returns before the store is read). Tenant `default` is refused in any letter case. `WithClock` injects the clock.
- Stores share one contract (`tenant_contract_test.go`): `MemoryTenantStore` and `PostgresTenantStore` (PostgreSQL run needs `-tags integration`).

### Table `tenant_preferences`

| Column | Type | Notes |
|---|---|---|
| `tenant_id` | `TEXT NOT NULL` | part of the primary key |
| `user_id` | `TEXT NOT NULL DEFAULT ''` | part of the primary key; `''` is reserved for a later tenant-wide row |
| `quiet_start`, `quiet_end`, `quiet_timezone` | `TEXT NOT NULL DEFAULT ''` | all empty (no quiet hours) or all set, enforced by a `CHECK` |
| `muted_event_types` | `JSONB NOT NULL DEFAULT '[]'` | a JSON array of strings, enforced by a `CHECK`; order is kept |
| `updated_at` | `TIMESTAMPTZ NOT NULL DEFAULT NOW()` | changes only when the stored values change |

`Put` is `INSERT … ON CONFLICT (tenant_id, user_id) DO UPDATE … WHERE (…) IS DISTINCT FROM (EXCLUDED…)`. The primary key serves every lookup, so there is no extra index. Created in `pkg/db/migrate.go`.
