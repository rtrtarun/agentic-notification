# Milestones

Records for the **current milestone** only. Finished milestones, 1 to 38, with their plans, are in [../archived/milestones/](../archived/milestones/); what is still to come is in [../roadmap.md](../roadmap.md).

| Milestone | State |
|---|---|
| [40](milestone-40.md) Tenant notification API (Taskify) | Plan approved 2026-11-23 ([plan](tenant-api-plan.md)); plans for the remaining phases approved 2026-12-05. **All phases merged**, 40a-1 to 40d-2 (PRs #27 to #49, last on 2026-12-14); the owner's milestone review is open |
| [41](milestone-41.md) Delivery parity in Java | Phases 41a (SMS), 41b (Novu), 41c (SNS) and 41d (channels API) are built and await review. Milestone 41 is complete in code ([plan](milestone-41-plan.md)) |
| [42](milestone-42.md) Metrics | Plan approved 2026-12-05 ([plan](milestone-42-plan.md)). **42a built, awaiting review (PR #61)**: Go counters, gauge, names and dashboard files. 42b (Java `/metrics`) and 42c (Java analytics) are not started |
| [45](milestone-45.md) Security, edge hardening and the critical double send | Plan approved 2026-12-05 ([plan](milestone-45-plan.md)). **45a built, awaiting review (PR #63).** F2 in Go: critical events are reserved before they are sent. A send in flight gives `503`. 45b to 45h not started |
| [46](milestone-46.md) Core resilience and audit | Plan approved 2026-12-05 ([plan](milestone-46-plan.md)). 46d one Kubernetes directory: built, awaiting review (PR #59). 46a to 46c: not started |
| [47](milestone-47.md) Identity and console | Plan approved 2026-12-05 ([plan](milestone-47-plan.md)). **47g component test harness: merged** (PR #58). **47h rule conditions and channels on the Rules screen: built. It waits for review** (branch `feature/m47h-rule-predicates-ui`). 47f waits for Taskify (D6). The other phases are not started |
| [44](milestone-44.md) SDK foundation | Plan approved 2026-12-05 ([plan](milestone-44-plan.md)). **44a built, awaiting review** (branch `feature/m44a-sdk-contract`): the SDK test contract in `sdk/contract/`, Python as its reference runner, a live run against the Go binary in CI, and Python `notify()`. 44b (TypeScript) and 44c (Go) are not started |
| [43](milestone-43.md) Inbox and read path | Plan approved 2026-12-05 ([plan](milestone-43-plan.md)). **43b built, awaiting review**: Go lookups by id and keyset event pages. 43a and 43c to 43h are not recorded here |
| [49](milestone-49.md) Production readiness | Plan approved 2026-12-05 ([plan](milestone-49-plan.md)). **49g backup and restore drills: merged** (PR #72). The drill passed with an RTO of 69 s on a small database. 49h (security scanning) is in progress. The other phases are not started |
| 48 and 50 (old 47 and 49, renumbered) | Plans approved 2026-12-05: [48 queue and scale](milestone-48-plan.md) (48f is in progress), [50 hosted product](milestone-50-plan.md) (not started) |
| [39](milestone-39.md) Observability and MCP | Plan approved 2026-11-21 ([plan](milestone-39-plan.md)). 39a Java agent events and traces and 39b Java MCP: merged (PR #20, PR #21). 39c OpenTelemetry span export: merged (PR #24). 39d real-client verification: done, awaiting the final milestone review |

Each record holds goals, decisions, database and API changes, folders, risks, tests, acceptance and a review checklist. When a milestone is finished and merged, `git mv` its record and plan to `../archived/milestones/`, fix the links, and update [../archived/README.md](../archived/README.md).
