# Attention Orchestration Platform

**Notifications are cheap. Human attention is expensive.** This platform decides *when, where, whether and how* someone should be interrupted. It sits above delivery providers such as email, Slack, SMS and Novu: they deliver, it decides.

Events arrive from GitHub webhooks, from AI agents and from apps. The platform classifies each one as **critical**, **standard** or **background**, then decides whether anyone should be interrupted. It delivers the event, holds it for a digest, merges it into an earlier one, or only records it. Every decision is stored with a reason, so "why didn't I see this?" always has an answer.

```mermaid
flowchart LR
    S["GitHub, AI agents, apps"] --> L1["1. Event and policy<br/>deterministic, no AI"]
    L1 -->|"critical: inline, never touches AI"| L3["3. Delivery<br/>email, Slack, Teams, SMS"]
    L1 -->|"standard and background"| L2["2. Attention intelligence<br/>the only layer with AI"]
    L2 --> L3
    L3 --> L4["4. Feedback<br/>opened, dismissed, always, never"]
    L4 -.->|"suggestions an admin reviews"| L1
```

## Try it or run it

- **Look around:** open the [console](https://rtrtarun.github.io/agentic-notification/console/) and choose **Try the demo**. It has sample data and sends nothing.
- **Run it locally:** the [quickstart](getting-started/quickstart.md) gets the service and console running in a few minutes, with no API keys.
- **Send events:** [your first events](getting-started/first-events.md) covers a webhook, an agent run, a rule, the Python SDK and MCP.
- **Connect an app:** the [app integration guide](app-integration.md) covers the `/v1/` tenant API.

## You want to

| You want to | Start here |
|---|---|
| Run it and send a first event | [Quickstart](getting-started/quickstart.md), [your first events](getting-started/first-events.md) |
| Set an environment variable | [Configuration reference](configuration.md) |
| Find an endpoint | [API reference](api-reference.md) |
| Integrate an app with the `/v1` API | [App integration](app-integration.md) |
| Understand the design | [Technical manual](manual/README.md): [HLD](manual/hld.md), [LLD](manual/lld.md), [flows](manual/flows.md), [features](manual/features.md); [Architecture](architecture.md) |
| Know why it is built this way | [Architecture decision records](adr/README.md) |
| Review security and difficult cases | [Threat model](THREAT_MODEL.md), [edge cases](EDGE_CASES.md) |
| Try the API in a browser | `/docs` on the Go service, with `API_DOCS_ENABLED=true` ([API reference](api-reference.md#interactive-reference)) |
| Report an agent run | [Python SDK](../sdk/python/README.md), [API reference: agents](api-reference.md#agents), [MCP client set-up](deployment.md#mcp-clients-built-in-milestone-31-checked-with-real-clients-in-slice-39d) |
| Go live, and see what is deployed, where, with which secrets and release | [Deployment](deployment.md), [deploy/](../deploy/README.md) |
| Fix a problem | [Runbook](runbook.md) |
| Know what is built and what was proven | [Status](implementation-sync.md) |
| Know what comes next | [Roadmap](roadmap.md) |
| Work on the Java service | [Java service](java-service.md), [shared HTTP contract](contract/README.md), [milestones](milestones/README.md) |
| Work on the console | [Web console](frontend.md), [apps/web](../apps/web/README.md) |
| Change code | [Coding standards](rules/coding-standards.md), [CONTRIBUTING.md](../CONTRIBUTING.md), [agents.md](../agents.md) |
| See the history, and the finished milestones | [Changelog](CHANGELOG.md), [archive](archived/README.md) |

## About these docs

The pages are Markdown in `docs/`. They read the same on GitHub and on the [documentation site](https://rtrtarun.github.io/agentic-notification/), which [Material for MkDocs](https://squidfunk.github.io/mkdocs-material/) builds from them. To preview the site locally:

```bash
pip install -r docs/requirements.txt
mkdocs serve            # http://127.0.0.1:8000
mkdocs build --strict   # what CI runs: a broken link or anchor fails it
```

The side navigation is set in `mkdocs.yml` at the repository root: add a new page there. Links to files outside `docs/` (code, READMEs) become GitHub links when the site is built (`docs/hooks/links.py`). The root `README.md`, `agents.md` and `CONTRIBUTING.md` stay at the repository root because tools and GitHub look for them there.

```text
docs/
├── README.md                this page: the home page of the site
├── getting-started/         quickstart and first events
├── manual/                  technical manual in ASD-STE100: HLD, LLD, flows, features, settings
├── adr/                     architecture decision records
├── THREAT_MODEL.md          threats, mitigations, evidence and residual risk
├── EDGE_CASES.md            difficult cases and the tests that prove them
├── configuration.md         every environment variable of the Go service
├── api-reference.md         every HTTP route, grouped by caller
├── app-integration.md       guide for app developers: the /v1 tenant API
├── architecture.md          the checked reference: layers, flows, contracts, status
├── java-service.md          the Java service: scope, layout, config, tests
├── frontend.md              the web console
├── deployment.md            going live
├── runbook.md               diagnosing problems
├── CHANGELOG.md             every change, newest first
├── implementation-sync.md   what is built, proven, open and decided
├── roadmap.md               what is not built yet
├── contract/                the shared HTTP contract both services replay
├── milestones/              records for the current milestones
├── releases/                one note per release
├── rules/                   coding standards every change follows
├── archived/                finished milestones (1 to 38), superseded design notes and audits
├── hooks/, javascripts/     site build helpers (not pages)
└── requirements.txt         what the site build installs
```

## Documentation rules

1. **Every change is documented in the same commit**: a [CHANGELOG.md](CHANGELOG.md) entry plus the affected current document (and the package or service README if its behaviour changed).
2. **Few files, much detail.** New material goes into the existing current document it belongs to; add a file only when no current one fits, and add it to the `nav` in `mkdocs.yml`.
3. **A current document describes the present.** When it stops being true or useful, move it to `archived/` (use `git mv`, never delete) and fix the index here.
4. **Milestone records** go in `milestones/` while the work is current; the milestone that is superseded moves to `archived/milestones/`.
5. **Claims of "verified" name the command or CI run.** Unrun checks are written as not verified.
6. Every package has a `README.md`; every HTTP route is in the [API reference](api-reference.md) and every environment variable in the [configuration reference](configuration.md).
