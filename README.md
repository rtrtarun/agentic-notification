# Attention Orchestration Platform

[![CI](https://github.com/rtrtarun/agentic-notification/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/rtrtarun/agentic-notification/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-18-61DAFB?logo=react&logoColor=black)
![TypeScript](https://img.shields.io/badge/TypeScript-strict-3178C6?logo=typescript&logoColor=white)
![Java](https://img.shields.io/badge/Java-17-ED8B00?logo=openjdk&logoColor=white)
![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white)
![Python SDK](https://img.shields.io/badge/Python%20SDK-stdlib%20only-3776AB?logo=python&logoColor=white)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**Your AI agents and your GitHub repositories send you too many alerts. Attention decides which alerts interrupt you now, which alerts wait for a digest, and why.** Security alerts and outages always get through at once. The other events are held, merged or sent, and each decision has a reason that you can read.

**[Open the live demo](https://rtrtarun.github.io/agentic-notification/console/)**: no sign-in, no install, sample data. On a phone, add it to the home screen and it opens as an app.

[![The Attention inbox: a critical security advisory is delivered at once, and agent and GitHub events are held](docs/assets/screenshots/inbox.png)](https://rtrtarun.github.io/agentic-notification/console/)

Names: this repository is `agentic-notification`, the console is **Attention**, and the agent SDKs and the MCP server are **AgentPulse**.

## Try it in two minutes

**1. Look around (30 seconds, nothing to install).** Open the [live demo](https://rtrtarun.github.io/agentic-notification/console/) and choose **Try the demo**. Look at **Inbox**, then **Traces** (an AI agent run, step by step), then **Rules**.

**2. Run the service on your computer (Docker, no database, no API keys).**

```bash
docker run --rm -p 8080:8080 -e API_KEY=dev-key -e ALLOW_UNSIGNED_WEBHOOKS=true \
  ghcr.io/rtrtarun/agentic-notification/notification-service:0.40.0
```

No Docker? With Go 1.21 or later: `cd go-server/notification-service && API_KEY=dev-key ALLOW_UNSIGNED_WEBHOOKS=true go run ./cmd/notification-service`.

**3. Send a security alert and a star, then ask why.** In a second terminal:

```bash
# A security advisory: critical, sent at once
curl -s -X POST localhost:8080/webhooks/github -H "Content-Type: application/json" \
  -H "X-GitHub-Event: security_advisory" -H "X-GitHub-Delivery: try-1" \
  -d '{"repository":{"full_name":"acme/billing"}}'

# A star: background, held for the digest
curl -s -X POST localhost:8080/webhooks/github -H "Content-Type: application/json" \
  -H "X-GitHub-Event: star" -H "X-GitHub-Delivery: try-2" \
  -d '{"action":"created","repository":{"full_name":"acme/billing"}}'

# Why was the star held?
curl -s -H "X-API-Key: dev-key" localhost:8080/api/explain/github-star-try-2
```

The last command answers in plain words, for example: *"It was held for your digest instead of being sent now. The rule "default-github" applied ..."*

**4. Tell us what stopped you.** [Open a feedback issue](https://github.com/rtrtarun/agentic-notification/issues/new?template=feedback.yml). It takes two minutes, and each answer changes what is built next.

To connect real channels (Slack, email, SMS), a database and your AI agents, continue with [Getting started](#getting-started).

## Use it with your own events (free, about 10 minutes)

The demo uses sample data. To use the console with your own events, run your own copy of the service. It is free, and your events stay in your own database.

[![Deploy to Render](https://render.com/images/deploy-to-render-button.svg)](https://render.com/deploy?repo=https://github.com/rtrtarun/agentic-notification)

1. Make a free PostgreSQL database at [Neon](https://neon.tech). Copy its connection string for the **direct** host (no `-pooler` in the name), and add `&binary_parameters=yes` to the end. It must also have `sslmode=require`.
2. Select **Deploy to Render** above and sign in to Render (free). Fill in three values:
   - `DATABASE_URL`: the Neon connection string from step 1.
   - `AUTH_BOOTSTRAP_EMAIL`: your email. It becomes the first admin account.
   - `AUTH_BOOTSTRAP_PASSWORD`: a password of 12 characters or more.
3. Wait until Render shows the service as live, and copy its address, for example `https://attention-service-xxxx.onrender.com`.
4. Open the [console](https://rtrtarun.github.io/agentic-notification/console/), select **Connect your service**, then **Advanced: change the service or use an API key**, paste your address, and sign in with the email and password from step 2.
5. Send events: point a GitHub webhook at `https://<your address>/webhooks/github` with the `GITHUB_WEBHOOK_SECRET` that Render made (the service's **Environment** tab), or send events from your code (see [Usage examples](#usage-examples)).

A free Render service sleeps after 15 minutes with no requests, so the first request after that takes about a minute. Safari and strict privacy settings can block the sign-in cookie between the two sites. If sign-in returns to the same page, use the `API_KEY` from the Render **Environment** tab in the Advanced settings instead. Each copy has one workspace: give accounts only to people who may see all its events.

> **Documentation site:** <https://rtrtarun.github.io/agentic-notification/>, built from [`docs/`](docs/README.md).

---

## Table of contents

1. [About the project](#about-the-project)
2. [Key features](#key-features)
3. [Tech stack](#tech-stack)
4. [Project structure](#project-structure)
5. [Getting started](#getting-started)
6. [Usage examples](#usage-examples)
7. [Testing](#testing)
8. [Documentation map](#documentation-map)
9. [Roadmap and known issues](#roadmap-and-known-issues)
10. [Contributing](#contributing)
11. [License](#license)
12. [Acknowledgements and support](#acknowledgements-and-support)

---

## About the project

### What it does

Events arrive from GitHub webhooks and from AI agents. The platform classifies each one as **critical**, **standard** or **background**, decides whether anyone should be interrupted, and either delivers it, holds it for a digest, merges it into an earlier one, or records it. Every decision is stored with a reason, so "why didn't I see this?" always has an answer.

```mermaid
flowchart LR
    subgraph In["Sources"]
        GH["GitHub webhooks"]
        AG["AI agents<br/>REST, MCP, Python SDK"]
    end
    subgraph L1["Layer 1: Event and policy (deterministic, no AI)"]
        P["Rules, predicates,<br/>dedup, threading,<br/>preferences, overrides,<br/>attention budget"]
    end
    subgraph L2["Layer 2: Attention intelligence (AI only here)"]
        A["Classify, digest,<br/>explain, suggest<br/>(heuristic, Ollama or Claude)"]
    end
    subgraph L3["Layer 3: Delivery"]
        D["Queue with retries:<br/>email (SMTP or Novu),<br/>Slack, Teams, SMS"]
    end
    subgraph L4["Layer 4: Feedback"]
        F["Opened, dismissed, undo,<br/>always, never, replies"]
    end
    GH --> P
    AG --> P
    P -->|"critical: inline, never touches AI"| D
    P -->|"standard and background"| A
    A --> D
    D --> F
    F -.->|"suggestions an admin reviews"| P
```

**The one rule that never bends:** a *critical* event (security alert, outage, failed payment) never touches AI, is never merged, muted, delayed, budgeted or deferred, is delivered to every configured channel, and cannot be created by an agent describing its own event as severe. Only a rule makes an event critical. Every layer has tests that pin this.

### Why it is useful

Most notification tools are good at *sending*. Few help decide *whether* to send. As teams add automation and AI agents, the volume of "something happened" grows faster than anyone's capacity to read it. This platform is the layer that protects attention: it quiets noise, keeps what matters loud, explains itself in plain words, and learns from what people dismiss or ask to always see, without ever acting silently on that learning.

Typical uses: an on-call engineer who wants security and outage alerts at once but not every star and label change; a team running AI agents who wants to see a run as a timeline and be alerted when one keeps retrying; a platform team that wants a self-hostable alternative to wiring each tool to each channel.

### What it looks like

The console (`apps/web`) has 15 screens, seven colour themes and nine languages. It works on a phone, and you can add it to the home screen as an app ([privacy policy](docs/privacy.md)). A few of the screens:

| Screen | What you see |
|---|---|
| **Inbox** | Notifications with read, archive, snooze and bulk actions; a detail drawer showing the rule, the decision and its timeline |
| **Digests** | What was held back, with the writer labelled "rules" or the model's name |
| **Traces** | An AI agent run as a timeline: duration bars, retries, tokens, cost and the decision for each step |
| **Rules** | Edit rules live, dry-run an example, and review suggestions made from feedback |
| **Channels** | Where messages go, test sends, and the delivery queue with dead letters |

| Agent traces | Rules |
|---|---|
| ![An agent run as a timeline with retries, durations and cost](docs/assets/screenshots/traces.png) | ![The rules list with locked critical rules](docs/assets/screenshots/rules.png) |

---

## Key features

**Decide**
- Rules that match source, type, repository and **payload content** (`metadata.attempt > 3`), edited at run time, with locked critical rules and strict YAML (a misspelt key is an error, not a wider rule)
- Per-rule **channel routing**; quiet hours and mutes; **always** and **never** notify choices that are visible and reversible
- A rolling **attention budget** (default 10 standard interruptions per hour); events over it are held for the digest, never dropped
- Deduplication and threading, in process or shared through Redis

**Understand**
- Plain-language **explanations** of every decision
- **Digests** for the workspace and for each person (stored and readable; not yet delivered to the person)
- A **learning engine** that turns feedback into suggestions (adaptive, demote, promote, override) which an admin applies or dismisses; it never changes anything itself and never touches critical or locked rules
- Optional **Ollama or Claude** behind the same interfaces as the built-in heuristic, with a timeout, a rate cap, a circuit breaker, redaction of what is sent and strict validation of what comes back; any failure falls back to the heuristic

**Deliver**
- A durable queue with retries, back-off and dead letters; email through **SMTP or Novu** (one owner, SMTP as fallback), Slack, Teams, SMS (mock, HTTP or Amazon SNS); optional strict STARTTLS
- An **asynchronous attention worker** (opt in) that takes the model off the ingest path and releases events held for quiet hours

**Agents (AgentPulse)**
- `POST /api/events` for agent steps with `traceId`, `parentEventId` and telemetry; runs shown as traces
- An **MCP server** (stdio and HTTP) with `publish_event`, `get_recent_events`, `notify_user`, `explain_decision`
- A dependency-free **Python SDK**, and a **Go SDK** that uses only the standard library (milestone 44c, not published yet). Both pass one shared SDK test contract (`sdk/contract`)

**Operate**
- **Sign-in first:** email and password (and OpenID Connect in Go), server-side sessions, CSRF, roles; **sign-up with admin approval** (`AUTH_SIGNUP=approval`, off by default): a new account is pending and sees nothing until an admin approves it; the API key is for services and sits under "Advanced" in the console, and signing out really signs out
- Two **versioned images** (Go and Java) published to GitHub Container Registry; `GET /health` returns the running release
- Prometheus metrics, structured logs, request IDs, W3C `traceparent` and span logs, retention, graceful shutdown
- Cursor pagination; Docker Compose and Kubernetes manifests; GitHub Pages and GHCR workflows

---

## Tech stack

| Area | Technology |
|---|---|
| Backend | Go 1.26 (module `go 1.21`, toolchain pinned), `net/http`, Clean Architecture |
| Second backend | Java 17 on the plain JDK `HttpServer`, Jackson, HikariCP and Jedis (no Spring), same layers and database as Go; Maven |
| Frontend | React 18, TypeScript (strict), Vite, hand-written CSS with design tokens, no UI framework |
| Database | PostgreSQL 16 (idempotent migrations), in-memory stores when no database is configured |
| Cache | Redis 7 (optional): shared dedup and attention budget |
| Delivery | SMTP, Novu (optional), Slack and Teams webhooks, SMS (mock, HTTP, Amazon SNS) |
| AI (optional) | Built-in heuristic by default; Ollama or Claude through small interfaces |
| Agents | MCP over JSON-RPC 2.0, REST, Python (standard library only) |
| Tests | `go test`, JUnit (`mvn verify`), Vitest, `unittest`, a shared HTTP contract replayed by Go and Java; golangci-lint and govulncheck in CI |
| Ops | Docker, Docker Compose, Kubernetes manifests, GitHub Actions |

Dependencies are deliberately few: the Go module uses `lib/pq`, `go-redis`, `golang.org/x/crypto` and `yaml.v3`; the console ships React, React Router and one font.

---

## Project structure

```text
.
├── go-server/notification-service/   The Go service
│   ├── cmd/
│   │   ├── notification-service/     The server
│   │   └── mcp-server/               MCP over stdio for Claude Desktop and Cursor
│   ├── pkg/                          One package per concern (see below)
│   ├── config/rules.yaml             Default rules (critical ones are locked)
│   └── Dockerfile
├── apps/web/                         The console (React + TypeScript)
│   └── src/{pages,features,components,lib,design}
├── sdk/python/                       AgentPulse Python helper, example and tests
├── sdk/go/                           AgentPulse Go SDK (its own module), example and tests
├── sdk/contract/                     The SDK test contract that every SDK passes
├── docs/                             Current documentation (start at docs/README.md); history in docs/archived/
│   └── contract/                     HTTP contract both services must pass
├── deploy/  k8s/                     Local and Kubernetes deployment files
├── .github/workflows/                CI, GitHub Pages, GHCR image
├── java-server/notification-service/ The Java service (milestones 34 to 39; see docs/java-service.md)
├── VERSION                           The release number; drives the image tags and /health
├── docker-compose.yml
└── AGENTS.md                         The design brief this project is built from
```

Inside `go-server/notification-service/pkg/`:

| Group | Packages |
|---|---|
| Domain and policy | `event`, `policy`, `rules`, `dedup`, `preferences`, `overrides`, `budget`, `pagination` |
| Pipeline | `pipeline`, `agentevents`, `traces` |
| Attention (Layer 2) | `attention`, `attention/llm`, `claude`, `ollama`, `learning` |
| Delivery (Layer 3) | `delivery`, `notification`, `mail`, `sms`, `channels`, `integrations` |
| Feedback (Layer 4) | `feedback`, `inbox`, `insights` |
| Platform | `auth`, `db`, `config`, `metrics`, `telemetry`, `stream`, `mcp`, `util`, `server` |

Handlers in `server` only decode, call one service and encode; there is no SQL outside repository implementations; dependencies are injected in `server.NewServer`.

---

## Getting started

### Prerequisites

| Need | For | Version |
|---|---|---|
| Go | Running or testing the service without Docker | 1.21+ (the toolchain pinned in `go.mod` downloads itself) |
| Node.js and npm | The console | Node 20+ |
| Docker (Maven image) | Building and testing the Java service without a local JDK | Recent |
| Docker and Docker Compose | The full stack with PostgreSQL and Redis | Recent |
| Python | The SDK and its example | 3.8+ (tested on 3.12 and 3.13) |

No API keys are needed to try it. Claude, Novu, SMTP and SMS settings are optional.

### Install

```bash
git clone https://github.com/rtrtarun/agentic-notification.git
cd agentic-notification
cd apps/web && npm install && cd ../..
```

The Go service has nothing to install; `go run` fetches modules.

### Configure

The service reads **environment variables** (there is no `.env` loader, so export them or pass them inline; Docker Compose sets them for you). The ones you will use first:

| Variable | Purpose |
|---|---|
| `API_KEY` | Key for services and for the console's "connect" box. Without it protected routes answer 503 (the service fails closed) |
| `GITHUB_WEBHOOK_SECRET` | Verifies `X-Hub-Signature-256` on webhooks. `ALLOW_UNSIGNED_WEBHOOKS=true` is for local use only |
| `DATABASE_URL` | PostgreSQL. Without it everything lives in memory and is lost on restart |
| `REDIS_URL` | Optional: shares dedup and the attention budget between replicas |
| `CORS_ALLOWED_ORIGINS` | The console's origin, for example `http://localhost:3000` |
| `AUTH_BOOTSTRAP_EMAIL`, `AUTH_BOOTSTRAP_PASSWORD` | Creates the first admin once, only when no account exists |
| `AUTH_SIGNUP` | `approval` lets people ask for an account (an admin approves each one); unset keeps sign-up off |
| `AUTH_COOKIE_SAMESITE` | `none` when the console and the service are on different sites (it forces `Secure`); the default `lax` only works on one site |
| `NOTIFY_STANDARD_CHANNELS`, `NOTIFY_DIGEST_CHANNELS` | Which channels standard events and digests go to (for example `slack,email`) |
| `SLACK_WEBHOOK_URL`, `SMTP_HOST`/`SMTP_SENDER`, `NOVU_API_KEY`, `SMS_GATEWAY` | Delivery channels |
| `ATTENTION_PROVIDER` | `heuristic` (default), `ollama` or `claude` (with `ANTHROPIC_API_KEY`) |
| `ATTENTION_BUDGET_PER_HOUR` | Default `10`; `0` turns the budget off |

Every variable, with defaults, is in the [configuration reference](docs/configuration.md); production values are in the [deployment guide](docs/deployment.md#production-reference).

### Running the service

**Fastest, no database** (data is in memory):

```bash
cd go-server/notification-service
API_KEY=dev-key ALLOW_UNSIGNED_WEBHOOKS=true CORS_ALLOWED_ORIGINS=http://localhost:3000 \
  go run ./cmd/notification-service
curl http://localhost:8080/health
```

**With PostgreSQL and Redis** (migrations run automatically at start-up, under a lock, and every statement is idempotent):

```bash
docker compose up --build postgres redis go-notification-service
```

The Java service runs on the same database (the Go service creates the schema, so it starts first): `docker compose up --build postgres redis go-notification-service java-notification-service`, then `curl localhost:8081/health`.

The API is then on `http://localhost:8080` with the key `local-dev-key` (set in the Compose file; change it for anything but local use).

### Running the console

```bash
cd apps/web
npm run dev          # http://localhost:3000
```

Choose **Try the demo** for sample data with no backend, or **Connect your service**, which goes to the sign-in page using the address built into the site (`http://localhost:8080` when running locally). Sign in with the account the service created from `AUTH_BOOTSTRAP_EMAIL` and `AUTH_BOOTSTRAP_PASSWORD`; with `AUTH_SIGNUP=approval` other people can ask for access and an admin approves them on the Users screen. An API key is still accepted under **Advanced**, for services.

---

## Usage examples

All examples use the key `dev-key` against `http://localhost:8080`.

**Send a GitHub-style webhook** (a critical event is delivered at once; a star is held for the digest):

```bash
curl -X POST http://localhost:8080/webhooks/github \
  -H "X-GitHub-Event: security_advisory" -H "X-GitHub-Delivery: demo-1" \
  -H "Content-Type: application/json" \
  -d '{"repository":{"full_name":"acme/billing"}}'
```

**Publish one step of an AI agent run:**

```bash
curl -X POST http://localhost:8080/api/events \
  -H "X-API-Key: dev-key" -H "Content-Type: application/json" \
  -d '{"id":"run-1-002","traceId":"run-1","parentEventId":"run-1-001","agentName":"researcher",
       "eventType":"tool.call.failed","metadata":{"step_kind":"tool_call","tool_name":"search","attempt":1,"duration_ms":30000}}'
```

**Read runs and ask why:**

```bash
curl -H "X-API-Key: dev-key" http://localhost:8080/api/traces
curl -H "X-API-Key: dev-key" http://localhost:8080/api/traces/run-1
curl -H "X-API-Key: dev-key" http://localhost:8080/api/explain/run-1-002
```

**Page through events with a cursor** (stable while new events arrive):

```bash
curl -H "X-API-Key: dev-key" "http://localhost:8080/events?limit=20"
curl -H "X-API-Key: dev-key" "http://localhost:8080/events?limit=20&cursor=<nextCursor from the previous page>"
```

**A rule that alerts when an agent keeps retrying** (`config/rules.yaml`, or `POST /api/rules`):

```yaml
- name: agent-retries
  when:
    source: agent
    payloadMatch: [{field: metadata.attempt, op: gt, value: 3}]
  then: {attentionClass: standard, reason: an agent keeps retrying, channels: [slack]}
```

**Python SDK** (no install; see [sdk/python](sdk/python/README.md)):

```python
from agentpulse import AgentPulse

pulse = AgentPulse("http://localhost:8080", api_key="dev-key", agent_name="researcher")
with pulse.run() as run:
    run.plan(tokens_in=500, tokens_out=80, cost_usd=0.004)
    with run.tool("web_search"):          # timed; an exception becomes a failed call
        results = search(query)
```

**Claude Desktop or Cursor** (build once with `go build -o bin/mcp-server ./cmd/mcp-server`):

```json
{ "mcpServers": { "agentpulse": {
    "command": "/path/to/go-server/notification-service/bin/mcp-server",
    "env": { "AGENTPULSE_URL": "http://localhost:8080", "AGENTPULSE_API_KEY": "dev-key" } } } }
```

**Use a language model** for digests and explanations (falls back to the heuristic if it fails):

```bash
ATTENTION_PROVIDER=ollama OLLAMA_URL=http://localhost:11434 OLLAMA_MODEL=llama3.2 go run ./cmd/notification-service
curl -H "X-API-Key: dev-key" http://localhost:8080/api/attention/status
```

---

## Testing

```bash
# Go: format, vet, tests with coverage
cd go-server/notification-service
gofmt -s -l .                 # prints nothing when clean
go vet ./... && go vet -tags integration ./...
go test -cover ./...

# Go: the checks CI also runs (need a C compiler, PostgreSQL and Redis)
TEST_DATABASE_URL=postgres://attention:attention@localhost:5432/attention?sslmode=disable \
TEST_REDIS_URL=redis://localhost:6379/0 \
  go test -race -tags integration ./...

# Console
cd apps/web && npm test -- --run && npm run build

# Python SDK
cd sdk/python && python -m unittest

# Go SDK (its own module; the contract runs in its tests)
cd sdk/go && gofmt -l . && go vet ./... && go test -race ./...

# Java service (no local JDK needed; from the repository root)
docker run --rm -v "$(pwd):/app" -v m2cache:/root/.m2 -w /app/java-server/notification-service \n  maven:3.9-eclipse-temurin-17 mvn clean verify

# Shared HTTP contract, Go side (the Java side runs inside mvn verify)
cd go-server/notification-service && go test ./pkg/server -run TestContract
```

What to expect (counts from the last local runs): about 690 Go test functions across the packages and two commands (milestone 36 count; every package passed at milestone 39b), 238 Vitest tests (milestone 36; the console has not changed since), 21 SDK tests, and 376 Java tests offline (5 PostgreSQL and Redis tests skip) (milestone 39b), or 387 with PostgreSQL and Redis (milestone 39a), and an 18-file shared HTTP contract that both services pass. Integration tests skip themselves when `TEST_DATABASE_URL` or `TEST_REDIS_URL` is unset.

Status: locally (Windows, no C compiler) everything above except `-race` passes, and the Go integration tests and the Java PostgreSQL tests pass against PostgreSQL 16 and Redis 7 in Docker. `-race`, golangci-lint, govulncheck and an 80 percent coverage gate run in [CI](.github/workflows/ci.yml). **On `master` after merging milestone 39b (run 44879871735) the `go-service`, `java-service`, `web` and `python-sdk` jobs all passed**, including the PostgreSQL 16 and Redis 7 integration tests and `-race`. The first CI runs found about 25 lint findings and two real defects that in-memory tests could not see, which is why the integration tests exist. Some packages are below 80 percent when run without integration tests (their PostgreSQL code is covered only in CI); see [implementation-sync.md](docs/implementation-sync.md).

---

## Documentation map

Everything lives in [`docs/`](docs/), grouped by what you want to do, and is published as the **[documentation site](https://rtrtarun.github.io/agentic-notification/)**. **[docs/README.md](docs/README.md) is the full index** (and the site's home page); the short version:

| I want to… | Read |
|---|---|
| Run it for the first time | [Quickstart](docs/getting-started/quickstart.md), [Your first events](docs/getting-started/first-events.md) |
| Look up a setting or an endpoint | [Configuration reference](docs/configuration.md), [API reference](docs/api-reference.md) |
| Understand what this is and how it works | [Architecture](docs/architecture.md), [Roadmap](docs/roadmap.md) |
| Run it, deploy it, or run it in production | [Deployment](docs/deployment.md), [Runbook](docs/runbook.md) |
| Know what is built and what is proven | [Implementation status](docs/implementation-sync.md), [Changelog](docs/CHANGELOG.md) |
| See how a feature was designed and tested | The milestone record: [current](docs/milestones/README.md) (34 to 36) or [archived](docs/archived/milestones/) (1 to 33) |
| See where it is deployed, the secrets and the releases | [Deployment](docs/deployment.md#where-we-have-deployed), [Releases and images](docs/deployment.md#releases-and-images) |
| Work on the console | [Frontend](docs/frontend.md) |
| Work on the Java service | [Java service](docs/java-service.md), [HTTP contract](docs/contract/README.md) |
| Integrate an app (tenant API: contacts, rules, notify, feedback, callbacks) | [App integration guide](docs/app-integration.md), [HTTP contract](docs/contract/README.md) |
| Build an AI agent integration | [Python SDK](sdk/python/README.md), [Go SDK](sdk/go/README.md), [API endpoints](docs/api-reference.md#agents), [MCP client set-up](docs/deployment.md), [Milestone 31](docs/archived/milestones/milestone-31.md) |
| Contribute code | [CONTRIBUTING](CONTRIBUTING.md), [Coding standards](docs/rules/coding-standards.md) |

---

## Roadmap and known issues

### Project status

Status: milestones 1 to 41 are built and merged to `master`. Some phases of milestones 42 to 50 are also merged. [docs/milestones/README.md](docs/milestones/README.md) gives the status of each phase. Milestone 40 added the Go-only `/v1` tenant API for app integrations (see the [app integration guide](docs/app-integration.md)).

The **Java service** has the same behaviour as Go for these parts:

- the deterministic core, `/notify`, rules and Redis dedup;
- delivery (email, Novu, Slack, Teams, SMS and the durable queue) and the channels API;
- accounts, feedback, overrides, heuristic Attention Intelligence and learning;
- agent traces, the MCP server, `/metrics`, analytics and event retention.

Both services replay the [shared HTTP contract](docs/contract/README.md). Java skips the contract files marked `goOnly`. The Java gaps are in [Known issues](#roadmap-and-known-issues) and in [java-service.md](docs/java-service.md). Both services are published as versioned images (see [deployment](docs/deployment.md#releases-and-images)). Where the service runs today is in [deployment](docs/deployment.md#where-we-have-deployed). Some parts have run only against local fakes: [what is proven and what is not](docs/implementation-sync.md).

**Next** (details in [roadmap.md](docs/roadmap.md)):

0. **Milestone 40, the tenant API for app integrations such as Taskify** ([record](docs/milestones/milestone-40.md)): every phase, 40a to 40d, is merged (2026-12-14); the owner's milestone review is open. App developers start at [docs/app-integration.md](docs/app-integration.md).
1. **Milestone 39 review**: all four slices are built (39d checked Claude Code, the MCP Inspector and Jaeger against both services); the milestone awaits its final review.
2. **Finish Java parity** (milestones 42 and 43). Milestone 41 (SMS, Novu and the channels API), `/metrics` (42b), analytics (42c) and event retention (43a) are merged. The inbox and the SQL read paths in Java (F10) are not done yet.
3. **SDKs** (milestone 44): TypeScript and Go first, hand-written, held to a shared test contract. The contract (44a) is merged. The Go SDK (44c) is built and awaits review.
4. **Security and resilience** (milestones 45 and 46): ingestion rate limits, the critical double send (F2), a trusted proxy, sessions on one site, Java SSRF at connect time, secrets; then the audit gaps.
5. **Identity, console and scale** (milestones 47 and 48): email verification, password reset and single sign-on in Java; per-person delivery; console screens for the newer features; NATS if polling stops being enough.
6. **Production readiness** (milestone 49) and the **hosted product** (milestone 50: multi-tenancy, billing, event replay, an agent registry).

**Known issues**

- **Java service gaps.** These features are in the Go service only. [java-service.md](docs/java-service.md) is the full list.
  - The `/v1` tenant API. Java parity for it is not scheduled.
  - The inbox, the interactive API reference (`/docs`), streaming and quiet-hours preferences.
  - Personal digests, digest delivery, and budgets and schedules for each person.
  - Single sign-on, CORS, password reset and email verification.
  - A language model for Attention Intelligence. Java refuses an `ATTENTION_PROVIDER` other than `heuristic` at start.
  - The inbound rate limit (phase 45e).
  - A Redis that does not answer can delay a Java `critical` event by 2 seconds or more. In Go, the limit is 250 ms.
- **Two services on one database** must run one queue dispatcher, one digest schedule and one learning schedule.
- **Sign-up and one workspace:** an approved member sees every event (no tenants); that is why sign-up needs an admin's approval. The Go service has email verification and password reset (phase 47a). The Java service does not have them yet.
- **Sessions across sites:** the console on `github.io` and the service elsewhere need `AUTH_COOKIE_SAMESITE=none` (or one shared site); browsers that block third-party cookies still refuse it. Behind a proxy every person shares one address for the per-address sign-in and sign-up limits.
- The full audit list is in [implementation-sync.md](docs/implementation-sync.md).
- NATS is part of the intended stack but is not used; the worker and delivery poll PostgreSQL.
- Personal digests are stored and readable but not delivered.
- Parts that have run only against fakes: Ollama, Claude, Novu, SNS, OpenID Connect. (The MCP server and span export were checked with Claude Code, the MCP Inspector and Jaeger in slice 39d; to see traces locally, start Compose with `--profile observability`, see [deployment.md](docs/deployment.md#seeing-traces-locally-slice-39d).)
- The default attention budget (10 per hour) quiets busy workspaces; set `ATTENTION_BUDGET_PER_HOUR=0` to turn it off.

---

## Contributing

Contributions are welcome. The short version, with the full rules in [CONTRIBUTING.md](CONTRIBUTING.md):

1. Fork, and branch from `master` (`feature/<topic>` or `fix/<topic>`).
2. Work in **small, vertical milestones**: a change should leave a runnable system.
3. Keep Layer 1 deterministic. No AI call outside Layer 2, and add a test whenever you touch the critical path.
4. Add tests, run the gates under [Testing](#testing), and update `docs/CHANGELOG.md` and the relevant milestone or package doc **in the same commit**.
5. Open a pull request describing what changed, what you ran, and anything you could not verify.

Commit messages are short and imperative, and carry no `Co-Authored-By` trailer.

---

## License

The project uses the MIT License. The full text is in [LICENSE](LICENSE).

You can use, copy, change, merge, publish, distribute, sublicense and sell the code. You must keep the copyright notice and the licence text in all copies. The software has no warranty.

Third-party parts keep their own licences. For example, the embedded Swagger UI uses the Apache License 2.0. Its licence and notice are in `go-server/notification-service/pkg/apidocs/assets/` (`SWAGGER-UI-LICENSE` and `SWAGGER-UI-NOTICE`).

All people who take part in the project must obey the [code of conduct](CODE_OF_CONDUCT.md).

---

## Acknowledgements and support

**Built on** the Go standard library, `lib/pq`, `go-redis`, `golang.org/x/crypto`, `yaml.v3`, React, React Router, Vite and Vitest. **Ideas from** Horvitz et al. on intelligent notification platforms, Apple's notification summaries, the Novu design guide on digests and multi-channel delivery, and MagicBell's notification UI patterns; AgentPulse began from the product notes now archived as [agentpulse-mvp-vision.md](docs/archived/design-notes/agentpulse-mvp-vision.md).

**Help**

- Questions and bugs: [open an issue](https://github.com/rtrtarun/agentic-notification/issues).
- Something unclear in the docs: [docs/README.md](docs/README.md) is the map, and [docs/runbook.md](docs/runbook.md) covers operating the service.
- Security problems: please open a private security advisory on the repository rather than a public issue.
