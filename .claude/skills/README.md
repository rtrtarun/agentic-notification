# Skills

Reusable reference guides for contributors and AI agents working in this repo. Each skill is a folder containing a `SKILL.md` with `name` and `description` frontmatter. They live under `.claude/skills/` so Claude Code finds them; how to use them, and the subagents in `.claude/agents/`, is in [docs/claude-code.md](../../docs/claude-code.md).

| Skill | Use when |
|---|---|
| [golang-pro](golang-pro/SKILL.md) | Writing Go: concurrency, interfaces, generics, testing, project structure, gRPC, performance |
| [tarun-code-review](tarun-code-review/SKILL.md) | Reviewing a diff or PR: design, auth, security, edge cases, database, observability, cost, CI/CD, tests |
| [tarun-design-eng](tarun-design-eng/SKILL.md) | Building or reviewing UI polish and animation: easing, timing, springs, gestures, accessibility |
| [mobile-native](mobile-native/SKILL.md) | Making the web app feel native on a phone: hover, tap, viewport units, safe areas, input zoom |
| [pick-ui-library](pick-ui-library/SKILL.md) | Choosing a frontend library for toasts, menus, charts, drag and drop, state, styling |
| [milestone](milestone/SKILL.md) | Planning, building and finishing a milestone or phase the agents.md way |
| [verify](verify/SKILL.md) | Running the same checks as CI locally |
| [api-requests](api-requests/SKILL.md) | Getting an API key and calling the service with curl |

`golang-pro` references (loaded on demand): [concurrency](golang-pro/references/concurrency.md), [interfaces](golang-pro/references/interfaces.md), [generics](golang-pro/references/generics.md), [testing](golang-pro/references/testing.md), [project-structure](golang-pro/references/project-structure.md).

## Sources

- `tarun-code-review`: written by the repo owner. Its checklist is Python-flavoured; apply the Go equivalents and mark Python-only items N/A.
- `golang-pro`: [Jeffallan/claude-skills](https://github.com/jeffallan/claude-skills/tree/main/skills/golang-pro), MIT license, v1.1.1. Changed here: step 5 of its workflow optimizes only where a measurement shows a need (`agents.md`: no premature optimisation).
- `tarun-design-eng`, `mobile-native`, `pick-ui-library`: Tarun's design engineering skills, supplied by the repo owner. `pick-ui-library` only runs when explicitly invoked.
- `milestone`, `verify`, `api-requests`: written for this repo from `agents.md`, the CI workflow and the shared contract in `docs/contract/`.

To add a skill: create `.claude/skills/<name>/SKILL.md`, list it above and note its source. `agents.md` takes precedence over any skill.
