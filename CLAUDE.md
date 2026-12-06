# CLAUDE.md

Claude Code loads this file at the start of every session in this repo. The project rules live in `agents.md` and are imported here, so there is one source of truth for every agent (Claude, Codex, Cursor).

@agents.md

All rules, landmines, the persistence pattern, commands and live facts are in `agents.md` above. Keep them there, not here, so they can't drift.

## Claude Code setup

Subagents are in `.claude/agents/`, skills in `.claude/skills/`, and the shared settings in `.claude/settings.json`. How to use them, with example requests: [docs/claude-code.md](docs/claude-code.md).

## Reading large plans

Never read `docs/milestones/tenant-api-plan.md` whole. Search it (Grep) or read only the lines you need (Read with offset and limit).
