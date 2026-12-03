# Working on this repo with Claude Code

This repo ships a Claude Code setup: project rules, subagents, skills and shared permissions. Anyone who clones it gets the same setup, so Claude follows the same milestone workflow, invariants and documentation rules for every contributor.

## Getting Claude Code

1. You need a Claude account on the Pro, Max, Team or Enterprise plan, or an Anthropic Console account with API billing.
2. Install it:
   - **Terminal (macOS, Linux, WSL):** `curl -fsSL https://claude.ai/install.sh | bash`
   - **Windows (PowerShell):** `irm https://claude.ai/install.ps1 | iex`
   - **npm (any OS, Node 18+):** `npm install -g @anthropic-ai/claude-code`
   - **VS Code or JetBrains:** install the "Claude Code" extension from the marketplace.
   - **Desktop app or browser:** the Claude desktop app, or claude.ai/code.
3. Run `claude` in the repo root and sign in when it asks.

Claude Code docs: https://docs.claude.com/en/docs/claude-code/overview

## What's in the repo

```
CLAUDE.md                     loaded every session; imports agents.md (the project rules)
.claude/
  settings.json               shared permissions: test and read commands allowed, secrets and force-push denied
  settings.local.json         your own overrides (git-ignored)
  agents/                     subagents (each runs in its own context with its own tools)
  skills/                     skills (instructions Claude loads when a task matches)
```

`agents.md` stays the single source of rules for every AI tool. `CLAUDE.md` only imports it and adds a few repo facts.

### Subagents (`.claude/agents/`)

| Subagent | Edits files | Use it for |
|---|---|---|
| `milestone-planner` | no | The eight-part plan from `agents.md` before any code |
| `go-service-engineer` | yes | Implementing approved Go work, with tests and the Go gates |
| `web-console-engineer` | yes | Implementing approved `apps/web` work, keeping demo mode working |
| `java-parity-engineer` | yes | Porting Go behaviour to Java, proven by the shared contract suite |
| `critical-invariant-guard` | no | Checking that `critical` events still bypass AI, dedup, budgets and suppression |
| `docs-sync` | yes | CHANGELOG, milestone record and READMEs, written from the real diff |

Claude picks a subagent when a task matches its description, or you can name one. `/agents` lists them and lets you edit them.

### Skills (`.claude/skills/`)

| Skill | Use when |
|---|---|
| `milestone` | Starting or finishing a milestone or phase: plan, approval, build, verify, docs, PR, stop |
| `verify` | Running the same checks as CI before a commit or PR |
| `api-requests` | Getting an API key and calling the service with curl |
| `golang-pro` | Writing Go |
| `tarun-code-review` | Reviewing a diff or PR |
| `tarun-design-eng`, `mobile-native` | UI polish, animation, phone behaviour |
| `pick-ui-library` | Choosing a frontend library (only when invoked by name) |

Claude loads a skill when your request matches it. You can also call one directly: `/milestone 40a-4`, `/verify`, `/api-requests`.

## Example requests

Plan and build:

- `/milestone 40a-4` — plans phase 40a-4, stops for your approval, then builds, verifies, documents and opens the PR.
- "Plan milestone 41 with the milestone-planner agent. Don't write code."
- "The 40a-4 plan is approved. Implement it."
- "Use go-service-engineer for the handler and web-console-engineer for the panel, in parallel."

Check:

- "Run the critical-invariant-guard on this branch."
- "/verify the Go service and the web console."
- "Review this branch with tarun-code-review before I open the PR."

API:

- "How do I get the API key locally and send a test notification?"
- "Give me curl commands to create a tenant rule and list it."
- "Smoke-check the running service on port 8080."

Docs and Java:

- "Use docs-sync to update the CHANGELOG and milestone-40.md from this diff."
- "Port the 40a-2 tenant rules to Java with java-parity-engineer and add contract steps."

## Rules Claude follows here

- Plans before code, and it stops after each milestone or phase for review.
- No `Co-Authored-By` trailer in commits. One PR per phase against `master`; Claude never merges.
- Every change is documented in the same commit (`docs/CHANGELOG.md` plus the milestone record or package README).
- `critical` events never touch AI or any suppression path.

## Adding to the setup

- **A subagent:** add `.claude/agents/<name>.md` with `name`, `description` (when to use it), `tools` and optionally `model` and `skills` frontmatter, then list it above.
- **A skill:** add `.claude/skills/<name>/SKILL.md` with `name` and `description` frontmatter, list it in `.claude/skills/README.md` and above, and note its source.
- **A permission:** add it to `.claude/settings.json` if everyone needs it, or to your own `.claude/settings.local.json`.
