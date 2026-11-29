# Milestones

Records for the **current milestone** only. Finished milestones, 1 to 38, with their plans, are in [../archived/milestones/](../archived/milestones/); what is still to come is in [../roadmap.md](../roadmap.md).

| Milestone | State |
|---|---|
| [40](milestone-40.md) Tenant notification API (Taskify) | Plan approved 2026-11-23 ([plan](tenant-api-plan.md)). Slice 40a: phases 40a-1 (foundation), 40a-2 (tenant rules) and 40a-3 (isolation) built, awaiting review |
| [39](milestone-39.md) Observability and MCP | Plan approved 2026-11-21 ([plan](milestone-39-plan.md)). 39a Java agent events and traces and 39b Java MCP: merged (PR #20, PR #21). 39c OpenTelemetry span export: merged (PR #24). 39d real-client verification: done, awaiting the final milestone review |

Each record holds goals, decisions, database and API changes, folders, risks, tests, acceptance and a review checklist. When a milestone is finished and merged, `git mv` its record and plan to `../archived/milestones/`, fix the links, and update [../archived/README.md](../archived/README.md).
