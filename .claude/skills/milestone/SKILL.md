---
name: milestone
description: The agents.md delivery workflow for one milestone, slice or phase - plan, wait for approval, implement with tests, verify, document, commit, open a PR against master, then stop. Use when asked to start, plan, build or finish a milestone or phase.
argument-hint: "[milestone or phase, e.g. 40a-4]"
---

# Milestone workflow

Work on: $ARGUMENTS

Write every plan, report, commit message, PR description, code comment and document in ASD-STE100 Simplified Technical English (`agents.md` section 8). Tell each subagent to do the same.

## 1. Plan (no code yet)

Use the `milestone-planner` subagent, or write the plan yourself, with the eight sections from `agents.md`: goals, architecture decisions, database changes, APIs, folder changes, risks, tests, acceptance criteria.

**Stop and ask the owner to approve the plan.** Don't write code before that.

## 2. Branch

`git switch -c feature/m<N>-<slug> master` (or `fix/...`, `docs/...`, `chore/...`). One branch and one PR per phase; the base is always `master`.

## 3. Implement

- Go: `go-service-engineer`. Web: `web-console-engineer`. Java: `java-parity-engineer`. Independent parts can run in parallel.
- Every module gets unit tests. Pipeline changes get a test proving `critical` events still bypass AI, dedup merging, budgets and suppression.

## 4. Check

- Run the `verify` skill for every part touched.
- Run `critical-invariant-guard` when anything in the pipeline changed.
- Review the diff with the `tarun-code-review` skill.

## 5. Document

Use `docs-sync`: `docs/CHANGELOG.md`, `docs/milestones/milestone-N.md`, package READMEs, architecture and deployment docs.

## 6. Commit and PR

- Conventional message, for example `feat: per-tenant rules and /v1/rules (milestone 40a-2)`. **No `Co-Authored-By` trailer.**
- Push and open a PR against `master` with `gh pr create`. Never merge it.

## 7. Stop

Report the PR link, test results, coverage, what was not verified, and the review checklist. Don't start the next phase.
