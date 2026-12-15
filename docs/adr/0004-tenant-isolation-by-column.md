# 0004. Tenant isolation by a `tenant_id` column and a filter in each query

Status: accepted (milestone 40a).

## Context

App integrations (for example Taskify) share the database with the console workspace. One tenant must never see the data of a different tenant. The console must never see tenant data. Row-level security in PostgreSQL is one option, but the service also has memory stores that must behave the same.

## Decision

- Each workspace-scoped table has `tenant_id TEXT NOT NULL DEFAULT 'default'`.
- Each console read, claim, retry and delete filters `tenant_id = 'default'`, in both services.
- Each tenant store method takes the tenant as an argument and filters on it.
- The memory stores filter in the same way. One contract test runs on memory and on PostgreSQL.
- The `/v1/` API refuses the tenant `default` in each letter case. It never trims or changes the case of an id.
- An object of a different tenant answers `404`, the same as an unknown id.
- Three reads cross tenants on purpose: the dedup id check, the retention purge and the daily SMS count.

## Consequences

- A new console query that forgets the filter leaks tenant rows. The integration test `TestConsoleStoresNeverSeeTenantRows` inserts tenant rows with plain SQL and checks each console store. Add each new store method to it.
- Upserts on `overrides.scope_key` and learning ids are not filtered. Tenant keys use a different form (`t\x1e...`, `ta-...`), so they never meet a console key.
- Evidence: `TestConsoleStoresNeverSeeTenantRows`, `TestServiceRefusesDefaultTenantAndBadIDs`, `TestTenantPreferencesRefuseTenantDefaultOnEveryVerb`, `TestCallbackOfAnotherTenantIsNotVisible`, `TestActionTokenForAnotherTenantsEventIsInvalidAndWritesNothing`.
