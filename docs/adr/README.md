# Architecture decision records

These records describe the decisions that cost much to reverse. Each record has three parts: the context, the decision and the consequences. Each record also names the tests that prove the decision.

A new decision gets the next number. If a decision is reversed, mark it *Superseded by* and keep it.

The records use ASD-STE100 Simplified Technical English. The [technical manual](../manual/README.md) gives the full design.

| ADR | Decision | Status |
|---|---|---|
| [0001](0001-critical-events-bypass-everything.md) | Critical events bypass every layer that can hold or change them | Accepted |
| [0002](0002-ai-only-in-layer-2-with-heuristic-fallback.md) | AI only in layer 2, with a deterministic heuristic as the fallback | Accepted |
| [0003](0003-go-owns-the-schema.md) | The Go service owns the schema; the Java service never migrates | Accepted |
| [0004](0004-tenant-isolation-by-column.md) | Tenant isolation by a `tenant_id` column and a filter in each query | Accepted |
| [0005](0005-workers-poll-postgresql.md) | Workers poll PostgreSQL; no message broker | Accepted |
| [0006](0006-providers-behind-an-interface.md) | Delivery providers behind one interface | Accepted |
| [0007](0007-shared-http-contract.md) | One HTTP contract, replayed by the Go and Java services | Accepted |
| [0008](0008-action-tokens-stay-out-of-logs.md) | Action link tokens stay out of logs, metrics, spans and the database | Accepted |
| [0009](0009-tenant-rules-in-their-own-table.md) | Tenant rules in their own table, after the locked critical rules | Accepted |
| [0010](0010-one-store-contract-for-memory-and-postgresql.md) | Each store has a memory and a PostgreSQL version, held to one contract | Accepted |
| [0011](0011-standard-library-and-no-vendor-sdks.md) | Go standard library, and no vendor SDKs | Accepted |
| [0012](0012-learning-needs-admin-approval.md) | Learning proposes; only an admin approves | Accepted |
| [0013](0013-api-reference-embedded-and-off-by-default.md) | The API reference is embedded in the binary and off by default | Accepted |
| [0014](0014-refuse-rule-saves-that-weaken-locked-rules.md) | Refuse a rule save that drops or weakens a locked rule in force | Proposed |
