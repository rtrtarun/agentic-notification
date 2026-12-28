# Milestones

Records for the **current milestone** only. Finished milestones, 1 to 38, with their plans, are in [../archived/milestones/](../archived/milestones/); what is still to come is in [../roadmap.md](../roadmap.md).

| Milestone | State |
|---|---|
| [40](milestone-40.md) Tenant notification API (Taskify) | Plan approved 2026-11-23 ([plan](tenant-api-plan.md)); plans for the remaining phases approved 2026-12-05. **All phases merged**, 40a-1 to 40d-2 (PRs #27 to #49, last on 2026-12-14); the owner's milestone review is open |
| [41](milestone-41.md) Delivery parity in Java | **All phases merged**: 41a (SMS), 41b (Novu), 41c (SNS) and 41d (channels API) (PR #57, #62, #66, #68). The owner's milestone review is open ([plan](milestone-41-plan.md)) |
| [42](milestone-42.md) Metrics | Plan approved 2026-12-05 ([plan](milestone-42-plan.md)). **42a merged (PR #61)**: Go counters, gauge, names and dashboard files. **42b merged (PR #78)**: Java `/metrics`, `/healthz` and Bearer key. 42c (Java analytics) is not started |
| [45](milestone-45.md) Security, edge hardening and the critical double send | Plan approved 2026-12-05 ([plan](milestone-45-plan.md)). **45a merged (PR #63).** F2 in Go: critical events are reserved before they are sent. A send in flight gives `503`. **45f merged (PR #80)**: Java webhooks connect only to the checked address. **45d built, awaiting review**: Go has inbound rate limits (`429` with `Retry-After`). The other phases are not started |
| [46](milestone-46.md) Core resilience and audit | Plan approved 2026-12-05 ([plan](milestone-46-plan.md)). **46d one Kubernetes directory: merged** (PR #59). **46a audit of L2 to L5: merged (PR #79)** (28 findings, F17 to F21). 46b and 46c are not started |
| [47](milestone-47.md) Identity and console | Plan approved 2026-12-05 ([plan](milestone-47-plan.md)). **47g component test harness: merged** (PR #58). **47h rule conditions and channels on the Rules screen: merged** (PR #71). 47f waits for Taskify (D6). The other phases are not started |
| [44](milestone-44.md) SDK foundation | Plan approved 2026-12-05 ([plan](milestone-44-plan.md)). **44a merged** (PR #74): the SDK test contract in `sdk/contract/`, Python as its reference runner, a live run against the Go binary in CI, and Python `notify()`. **44c built, awaiting review**: the Go SDK in `sdk/go`, held to the contract, with CI job `go-sdk`. 44b (TypeScript) is not recorded here |
| [48](milestone-48.md) Queue and scale | Plan approved 2026-12-05 ([plan](milestone-48-plan.md)). **48f live updates across replicas: merged (PR #77).** The record lists no other phase |
| [49](milestone-49.md) Production readiness | Plan approved 2026-12-05 ([plan](milestone-49-plan.md)). **49g backup and restore drills: merged** (PR #72). The drill passed with an RTO of 69 s on a small database. **49h security review and scanning: merged (PR #81)**: scanners in CI, 12 findings (S1 to S12), `MIGRATE_ON_START` and a runtime database role. The other phases are not started |
| [43](milestone-43.md) Inbox and read path | Plan approved 2026-12-05 ([plan](milestone-43-plan.md)). **43a built, awaiting review**: Java event retention. **43b merged (PR #75)**: Go lookups by id and keyset event pages. 43c to 43h are not recorded here |
| 50 (old 49, renumbered) | Plans approved 2026-12-05: [50 hosted product](milestone-50-plan.md) (not started) |
| [39](milestone-39.md) Observability and MCP | Plan approved 2026-11-21 ([plan](milestone-39-plan.md)). 39a Java agent events and traces and 39b Java MCP: merged (PR #20, PR #21). 39c OpenTelemetry span export: merged (PR #24). 39d real-client verification: done, awaiting the final milestone review |

Each record holds goals, decisions, database and API changes, folders, risks, tests, acceptance and a review checklist. When a milestone is finished and merged, `git mv` its record and plan to `../archived/milestones/`, fix the links, and update [../archived/README.md](../archived/README.md).
