# CLAUDE.md

Claude Code loads this file at the start of every session in this repo. The project rules live in `agents.md` and are imported here, so there is one source of truth for every agent (Claude, Codex, Cursor).

@agents.md

## Repo facts Claude needs every session

- **Services:** Go (`go-server/notification-service`, owns the schema), Java parity service (`java-server/notification-service`, never migrates), React console (`apps/web`), Python SDK (`sdk/python`).
- **Sacred invariant:** `critical` events never touch AI, dedup merging, budgets, preferences, overrides or quiet hours, and are delivered inline. Every change near the pipeline needs a test that proves it.
- **Docs in the same commit:** every change adds a `docs/CHANGELOG.md` entry and updates the milestone record (`docs/milestones/milestone-N.md`) or package README.
- **Commits:** no `Co-Authored-By` trailer. One PR per finished phase, base `master`, never merged by Claude.
- **Stop after each milestone or phase** and wait for review.

## Claude Code setup

Subagents are in `.claude/agents/`, skills in `.claude/skills/`, and the shared settings in `.claude/settings.json`. How to use them, with example requests: [docs/claude-code.md](docs/claude-code.md).
