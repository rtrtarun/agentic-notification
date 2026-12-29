# orgs

Workspaces for the hosted service (milestone 50c-lite). A workspace is an organisation. Each workspace has a console tenant and API keys.

- **Organisations.** `Service.CreateOrg` makes an organisation and its console tenant in one step. It needs `HOSTED_MODE=on`, else it gives `ErrHostedModeOff`. The id is `org_` and 26 base32 characters. The status is `active` or `suspended`. A name has 1 to 100 characters and no control characters.
- **Tenants.** The console tenant has the id `~` and 26 lowercase base32 characters. Every `tenant_id` column holds this id. A `~` id is never a valid external tenant id (`tenant.ValidateID`) and is never `default`. The deployment's own workspace (`default`) has no rows. It stays implicit.
- **Keys.** `Service.CreateKey` gives the key one time: `ak_`, 8 characters, `_` and a base32 secret of 32 random bytes. The store keeps only the SHA-256 hash (`HashKey`) and the prefix `ak_xxxxxxxx`. A key is bound to the console tenant of its workspace.
- **Authentication.** `Service.Authenticate` checks the form of the key, finds it by hash, and refuses a revoked key and a key of a suspended workspace with `ErrBadKey`. It gives a `Principal` with the organisation, the tenant and the key. It writes `last_used_at` a maximum of one time in each minute (`TouchInterval`).
- **Revocation.** `Store.RevokeKey` keeps the first revoke time. A key of another organisation gives `ErrNotFound`.
- **Sign-up (MVP step 3).** `Service.SignUp` makes an organisation, its console tenant and a membership (`owner`) for a new person in one step (`Store.CreateOrgForMember`). It refuses with `ErrSignupFull` when the limit of memberships is reached, or when the limit is 0. The PostgreSQL store takes an advisory lock, so the limit is exact with more than one replica. `Service.WorkspaceOf` gives the workspace of a person: `ErrNotFound` for a person of the deployment, `ErrSuspended` for a suspended organisation. It does not depend on `HOSTED_MODE`.
- **Keys of the owner (MVP step 4).** The owner of a hosted workspace manages its keys through `/api/workspace/keys` in `pkg/server`, with `CreateKey`, `ListKeys` and `RevokeKey`. `RevokeKey` refuses a key of another organisation with `ErrNotFound`.

## Storage

`Store` has a `MemoryStore` and a `PostgresStore` (tables `orgs`, `tenants`, `api_keys` and `memberships`; see `pkg/db/migrate.go`). Two contracts (`store_contract_test.go`, `members_test.go`) run on the two stores. The PostgreSQL test (`//go:build integration`) also checks isolation with rows from plain SQL and the schema constraints.

## Who uses it

`pkg/server` serves `/api/orgs` and `/api/workspace`, and its `authMiddleware` sends a key that starts with `ak_` to `Service.Authenticate`. A workspace principal reaches only the routes in `workspaceRoutes`. Do not run the Java service on a database that has hosted organisations.
