# rules

Manage the Layer 1 policy rules while the service runs. No AI here.

- `Service` lists, creates, updates, deletes, reorders and dry-runs rules (`Test` / `Evaluate`).
- `Store` keeps the ordered list: `MemoryStore`, or `PostgresStore` (table `policy_rules`, replaced in one transaction).
- Every change is handed to the engine through `Applier` (`*policy.Engine.SetRules`), so it affects the next event with no restart.
- `KeepFresh` calls `Refresh` at each `CONFIG_REFRESH_INTERVAL`. A change from a different replica thus applies here (milestone 48c). `Refresh` gives the list to the engine only when the content changed.
- A failed read keeps the rules in force. `Refresh` also refuses a list that removes, unlocks, disables or changes a locked rule in force (`ErrSuspectRules`).
- Each local save (`Create`, `Update`, `Delete`, `Reorder`) runs the same guard before it writes (phase 48c-2). A refused save returns `ErrSuspectRules`, writes nothing and keeps the rules in force. The HTTP layer answers `409`.
- A save stores and applies the rules with the locked rules first, as `Refresh` and `NewService` do. No other sort is done.
- `Refused` reports whether the last check (a reload or a save) refused the stored rules. The gauge `rules_stored_list_refused` reads it. The guard writes one warning for each different refused stored list, and one information line when the stored rules are accepted again.
- **Locked rules** (set by the built-in defaults or `locked: true` in the rules file) cannot be edited, disabled or removed, always run first, and cannot be forged through the API.
- On start-up the store is seeded from the rules file or defaults. After that the stored rules win, except locked rules: the rules file wins for those. A locked rule that is missing is added back. A stored rule of the same name that is unlocked, disabled or changed is replaced and keeps its ID. A second stored rule of that name is dropped. The locked rules follow the file order, and the service logs one warning with the key `rule` for each change.

## Tenant rules (milestone 40a-2)

`TenantService` manages the rules an app integration registers through `/v1/rules`, one list per tenant. They are separate from the console's rules: they live in `tenant_rules`, never in `policy_rules` (which both services replace as a whole), so neither side can list, change or delete the other.

- `Create` validates and appends. An identical rule under the same name returns the stored one, so a lost response can be retried; a different rule under a taken name is `ErrConflict`. Names compare with case.
- A critical rule needs a real condition in every `matchAny` entry.
- Channels are `email`, `slack`, `in_app`, `digest`. At most 1000 rules per tenant, 20 entries per rule.
- `TenantStore` takes the tenant on every call: `MemoryTenantStore` and `PostgresTenantStore` share one contract test.
- Matching and evaluation order are in `pkg/policy`.
