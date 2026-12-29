# Features

This page describes each feature of the platform. For each feature, it gives what the feature does, how to use it, its limits and its safety rules. The [flows](flows.md) give the steps. The [API reference](../api-reference.md) gives the routes.

"Go only" means that the Java service does not have the feature. [java-service.md](../java-service.md) lists the differences.

## Contents

1. [Event ingestion](#1-event-ingestion)
2. [Rules and policy](#2-rules-and-policy)
3. [Deduplication and threads](#3-deduplication-and-threads)
4. [Preferences and quiet hours](#4-preferences-and-quiet-hours)
5. [Overrides](#5-overrides)
6. [Attention budget](#6-attention-budget)
7. [Classification and explanations](#7-classification-and-explanations)
8. [Digests](#8-digests)
9. [Learning](#9-learning)
10. [Delivery and channels](#10-delivery-and-channels)
11. [Feedback](#11-feedback)
12. [Inbox, analytics and activity](#12-inbox-analytics-and-activity)
13. [Accounts and access](#13-accounts-and-access)
14. [Web console](#14-web-console)
15. [Agents](#15-agents)
16. [App integrations (`/v1/`)](#16-app-integrations-v1)
17. [Operation](#17-operation)
18. [API reference](#18-api-reference)

---

## 1. Event ingestion

**What it does.** The service accepts events from three sources. It makes each event into one model (`event.Event`), with an id, a source, an event type, a repository and a payload.

| Source | Route | Authentication |
|---|---|---|
| GitHub | `POST /webhooks/github` | HMAC signature |
| AI agents | `POST /api/events` | API key or session |
| App backends | `POST /v1/notify` | API key only |

**How to use it.** In GitHub, add a webhook to `https://<host>/webhooks/github`. Use the content type `application/json`. Set the secret to the value of `GITHUB_WEBHOOK_SECRET`.

**Limits.** The body has a maximum of `MAX_BODY_BYTES`. The service accepts each GitHub event type.

**Safety.** A redelivered event has the same id. The service does not notify two times. Two copies of a critical event that arrive at the same time send it once. The service answers the other copy with `503`, and the sender must retry. GitHub does not retry a failed webhook automatically. An agent cannot make its own event critical.

## 2. Rules and policy

**What it does.** Rules set the attention class of each event (layer 1, no AI). The engine uses the first rule that matches. If no rule matches, the class is `standard`.

A rule has these parts:

| Part | Effect |
|---|---|
| `when.source`, `when.eventType`, `when.repository` | Match fields. `*` is a wildcard. `acme/*` matches each repository of `acme`. `*` does not cross `/`. |
| `when.payloadMatch` | Match values in the payload, with `eq`, `ne`, `gt`, `gte`, `lt`, `lte` or `exists`. |
| `then.attentionClass` | `critical`, `standard` or `background`. |
| `then.reason` | The plain reason that people see. |
| `then.adaptive` | Layer 2 can move a standard event to background. |
| `then.channels` | Channels for this rule. They replace the class route. A critical rule cannot have channels. |
| `disabled` | The engine skips the rule. |
| `locked` | Nobody can change, disable or delete the rule through the API. It always runs first. |

The built-in rules are:

| Rule | Match | Class |
|---|---|---|
| `github-security-advisory` (locked) | source `github`, type `security_advisory` | `critical` |
| `default-github` | source `github` | `standard`, adaptive |

**How to use it.** Use the Rules screen, or `/api/rules`. Use **Test** (`POST /api/rules/test`) to see which rule decides a sample event. Or start with a YAML file in `RULES_PATH`.

**Limits.** Only admins change rules. Both services accept `payloadMatch` and per-rule `channels`.

**Safety.** A change takes effect at the next event. A typo in an attention class stops the load, so a critical rule cannot become standard by error.

## 3. Deduplication and threads

**What it does.** The service gives each event a dedup key and a thread id. Events with the same key in `DEDUP_WINDOW` are duplicates. A duplicate that is not critical gets the status `merged`.

The key contains the source, the repository, the pull request or issue number, the event type, the action and, for a push, the head commit. Two different pushes never merge.

Tenant keys start with `t|`. They contain the tenant, the person, the task id (or job id) and a hash of the title and body. The same text about the same task for the same person merges.

**How to use it.** Set `REDIS_URL` when you run two or more replicas. Without Redis, each replica deduplicates alone.

**Limits.** The memory deduper keeps a maximum of 100,000 keys. When it is full, it stops recording. It never suppresses.

**Safety.** The service tags a critical event with a thread, but never merges it. A Redis error makes the event unique ("fail open").

## 4. Preferences and quiet hours

**What it does.** Preferences hold events that are not urgent.

| Kind | Who sets it | Route |
|---|---|---|
| Workspace preferences | An admin | `GET`, `PUT /api/preferences` |
| Personal preferences | Each signed-in person | `GET`, `PUT /api/me/preferences` |
| Tenant person preferences | The app | `PUT /v1/tenants/{t}/users/{u}/preferences` |

- A **muted** source, repository or event type makes the event `background` with the status `digest`.
- **Quiet hours** make a standard event `delayed`. The worker releases it when the window ends.
- A window can cross midnight. Each IANA time zone works, also in a small container.

**Limits.** A maximum of 50 entries, each with a maximum of 100 characters. Tenant times use the form `HH:MM`.

**Safety.** Preferences never change a critical event. A test proves this with mute `*` and quiet hours that cover the current time.

## 5. Overrides

**What it does.** An override is a person's explicit choice: "always notify" or "never notify" for a scope.

- "Never" makes the event `background` with the status `digest`.
- "Always" keeps the event deliverable. The service then skips quiet hours, mutes, the classifier and the budget.
- The most specific override wins. If two are equally specific, "always" wins.

**How to use it.** Select **Always notify me** or **Never notify me** on a notification. Or use `/api/overrides`. Set `OVERRIDES_ADMIN_ONLY=true` to let only admins make them.

**Safety.** An override never applies to a critical event. The service refuses "never" on a critical event.

## 6. Attention budget

**What it does.** The budget limits how many standard events can interrupt in one rolling hour. The default is 10 (`ATTENTION_BUDGET_PER_HOUR`).

- An event over the limit gets `budget_exceeded`. The next digest contains it.
- Background events and "always" overrides do not use the budget.
- Each tenant person has a separate budget.
- In-app delivery does not use the budget.

**Limits.** Without Redis, each replica counts alone.

**Safety.** The budget never applies to a critical event. A store error lets the event through.

## 7. Classification and explanations

**What it does.** Layer 2 scores each adaptive standard event from 0 to 100. A score below 35 moves the event to `background`. Each point has a reason.

| Engine | Setting | Notes |
|---|---|---|
| Heuristic | `ATTENTION_PROVIDER=heuristic` (default) | Deterministic. No network. It records `heuristic-v1`. |
| Ollama | `ollama`, `OLLAMA_URL`, `OLLAMA_MODEL` | A local model. |
| Claude | `claude`, `ANTHROPIC_API_KEY`, `ATTENTION_MODEL` | The Anthropic Messages API. |

A model call has a timeout (`ATTENTION_TIMEOUT`) and a rate limit (`ATTENTION_MAX_CALLS_PER_MIN`). A circuit breaker stops calls after failures. In each case, the heuristic decides.

**How to use it.** `GET /api/explain/{eventId}` gives the plain reason for each decision. The answer tells if the heuristic or a model wrote it. Admins see the engine, the breaker and the fallbacks at `GET /api/attention/status`.

**Safety.** The guard (`attention.Guarded`) refuses critical events before the model. A model can only move an event between `standard` and `background`. A tenant event never goes to a model.

## 8. Digests

**What it does.** A digest collects the held events (`digest`, `delayed`, `budget_exceeded`) since the last digest. It groups them by repository and source, and it shows a maximum of three highlights.

**How to use it.** Set `ATTENTION_DIGEST_EVERY` (for example `24h`). Or select **Generate** on the Digests screen. Set `NOTIFY_DIGEST_CHANNELS` to send each digest.

**Safety.** A digest never contains a critical event. A critical event is never held for a digest.

## 9. Learning

**What it does.** Learning turns feedback into proposals. It never changes anything without the approval of an admin.

| Kind | Source | Result after approval |
|---|---|---|
| Rule suggestion | Feedback in the lookback | A rule becomes adaptive, demoted or promoted, or an override is made. |
| Score adjustment | A learning run | The heuristic adds a bounded offset for one source and event type. |
| App suggestion | `POST /v1/learning/suggestions` | The heuristic adds an offset for one tenant's events. |

The offset formula is `round(max x (P - N) / (P + N + 2))`. `P` and `N` are the weighted positive and negative signals. The result is clamped to `LEARNING_MAX_ADJUSTMENT`.

**How to use it.** Open the Learning screen. Start a run. Read the evidence and the impact estimate. Approve, reject or retire each proposal.

**Safety.** Learning ignores feedback about critical events. It never proposes a change for a scope that a critical or locked rule covers. It checks this again at approval and at each snapshot refresh. An adjustment cannot make an event critical.

## 10. Delivery and channels

**What it does.** Layer 3 sends messages through providers. A critical event goes inline to all channels at the same time. Other events go through the queue ([flow 6](flows.md#6-queued-delivery-and-retries)).

| Channel | Provider | Settings |
|---|---|---|
| Email | SMTP | `SMTP_*` |
| Email | Novu (SMTP as fallback) | `NOVU_*` |
| Slack | Incoming webhook | `SLACK_WEBHOOK_URL` |
| Teams | Incoming webhook | `TEAMS_WEBHOOK_URL` |
| SMS | Mock, HTTP or Amazon SNS | `SMS_*`, `AWS_*` |
| Slack direct message (tenants) | Slack bot | `SLACK_BOT_TOKEN` |
| App callback (tenants) | Signed HTTPS POST | `ACTIONS_CALLBACK_*` |

**How to use it.** The Channels screen shows each channel with a masked target. An admin can send one `[TEST]` message through a channel. The Deliveries screen shows the queue and the log. An admin can retry a dead job.

**Limits.** 5 attempts (callbacks: 12). The wait starts at 30 seconds and doubles to 1 hour. SMS has a daily limit. A channel test can run one time in 10 seconds.

**Safety.** Jobs hold text, not targets. The service reads addresses and URLs at send time. Webhook clients refuse private addresses and do not follow redirects. Errors are redacted: URLs become hosts and email addresses become `<email>`.

## 11. Feedback

**What it does.** Layer 4 records what people do. Each signal is stored with the person, the event and the event's source, type and repository.

| Signal | Effect |
|---|---|
| `opened` | Recorded one time for each person and event. Positive evidence. |
| `dismissed` | Negative evidence. |
| `always`, `never` | Makes an override, and is evidence. |
| `undo` | Removes the override of the person's last `always` or `never`. |
| `reply` | Positive evidence. |

App signals (`/v1/feedback`) are `opened`, `acted`, `dismissed`, `snoozed` and `muted`.

**Safety.** Feedback never changes a critical event. App feedback never changes routing.

## 12. Inbox, analytics and activity

**What it does.** The inbox shows each notification with a display level, an outcome and a timeline.

- **Levels:** critical, high (standard and sent), normal (standard), low (background). A person can change the level below critical only.
- **Outcomes:** delivered, held, suppressed, merged, recorded.
- **Actions:** read, archive, snooze (minutes or a time), acknowledge, resolve, delete, change the priority, and the same actions in bulk.
- **Analytics** (`/api/analytics?range=24h|7d|30d`): totals by level and outcome, a time series, top sources, top repositories, interruptions, held events, median time to read.
- **Activity** (`/api/activity`): arrivals and people's actions, newest first.

**Limits.** Analytics, activity and traces use the newest 1,000 events. In the Go service, the inbox and `GET /events` reach all stored events.

**Safety.** These actions never change an event or its decision. Delete hides a notification. The event stays for audit and retention.

## 13. Accounts and access

**What it does.** People sign in to the console. Services use the API key.

| Role | Can do |
|---|---|
| `admin` | All actions: rules, preferences, channels, users, learning, retries, audit. |
| `member` | Read, act on notifications, give feedback, set personal preferences, test rules. |

- Passwords use argon2id, with 12 to 256 characters.
- The service locks an account after 5 failures in 15 minutes.
- The first admin comes from `AUTH_BOOTSTRAP_EMAIL` and `AUTH_BOOTSTRAP_PASSWORD`.
- Sign-up with approval: `AUTH_SIGNUP=approval`.
- Single sign-on (Go only): Microsoft Entra ID or any OpenID Connect provider.
- The audit log records sign-ins, failures, account changes and security changes.

**Safety.** The service cannot remove or disable the last enabled admin. A disabled account or a new password ends all sessions.

## 14. Web console

**What it does.** The console is a React and TypeScript application. It has these screens:

| Group | Screens |
|---|---|
| Daily work | Overview, Inbox, All notifications, Activity, Digests, Traces |
| Analysis | Analytics |
| Management | Rules, Policies, Channels, Integrations, Preferences, Users, Settings |
| Help | Help |

The console has a command palette (Ctrl+K or Cmd+K), themes, languages and live updates.

**How to use it.** Run `npm run dev` in `apps/web`, or open the demo at `/console/` on the documentation site. The demo uses sample data and needs no service.

**Safety.** The API key stays in `sessionStorage`. It is not kept after the tab closes.

## 15. Agents

**What it does.** The platform watches AI agents.

- **Agent steps:** `POST /api/events` with `traceId`, `parentEventId`, `agentName`, `severity` and telemetry in `metadata`.
- **Traces:** `/api/traces` groups the steps into runs, with the depth, the totals and the worst class.
- **Agent registry (Go only):** `/api/agents` lists the agents, with the owner, the team, the last time and the counts of the last 24 hours. It is only descriptive. It does not control access or ingestion.
- **MCP:** four tools: `publish_event`, `get_recent_events`, `notify_user` and `explain_decision`.
- **Python SDK:** `sdk/python/agentpulse.py` sends steps with the trace ids.

**Safety.** `severity` is data. Only the rules set the class.

## 16. App integrations (`/v1/`)

**What it does.** An app sends notifications to its own users through the platform. The platform decides, sends and records feedback. All routes are Go only and need the API key. A session gets `401`.

| Feature | Routes | Notes |
|---|---|---|
| Contacts | `/v1/tenants/{t}/users/{u}/contact` | Email, Slack user id, phone. Read at send time. |
| Preferences | `.../preferences` | Quiet hours and muted event types. |
| Rules | `/v1/rules` | `matchAny` entries with event types and exact payload values. A maximum of 1,000 rules for each tenant. |
| Notify | `/v1/notify` | One notification for one person. Idempotent on the key. |
| Callback | `/v1/tenants/{t}/callback` | One signed HTTPS callback URL for each tenant. |
| Action links | `/v1/actions/{token}` | Mark done, snooze 2h, approve, reject, unblock, view. |
| In-app feed | `.../in-app-feed` | The person's in-app items, newest first. |
| Slack direct messages | (channel `slack`) | With `SLACK_BOT_TOKEN`. |
| Feedback | `/v1/feedback` | App signals. |
| Report | `/v1/analytics/feedback` | Counts for each event type and label. |
| Learning | `/v1/learning/suggestions` | Bounded score shifts, approved by the app's admin. |

The guide for app developers is [app-integration.md](../app-integration.md).

**Safety.**

- The tenant `default` is refused in every letter case.
- An object of a different tenant answers `404`.
- Only the workspace's locked critical rules apply to tenant events, then the tenant's own rules.
- A critical tenant event goes by email to that one person, inline. It never uses the workspace channels.
- An action token is a secret. Logs, metrics and spans show only `/v1/actions/{token}`.

## 17. Operation

| Feature | Detail |
|---|---|
| Health | `GET /health` and `GET /healthz` give `{status, version}`. No key. |
| Metrics | `GET /metrics`: request counts, latency histograms, `callbacks_dead_total`. |
| Logs | JSON on stdout. Stable keys. No secrets, tokens, bodies or addresses. |
| Tracing | W3C `traceparent`. Spans go to an OTLP collector if `OTEL_EXPORTER_OTLP_ENDPOINT` is set. |
| Retention | Each hour, the service deletes events older than `EVENT_RETENTION`. |
| Migration | At start, under an advisory lock. Or run `go run ./cmd/migrate`. |
| Stop | A 10-second grace. Streams end. Background sends drain. |

The [runbook](../runbook.md) gives the procedures for incidents.

## 18. API reference

**What it does.** The Go service serves an interactive reference (Swagger UI) at `/docs` and the OpenAPI 3.1 description at `/openapi.json`. All files are in the binary. The page works with no internet connection.

**How to use it.**

1. Set `API_DOCS_ENABLED=true`. Docker Compose sets it for you.
2. Open `http://localhost:8080/docs`.
3. Select **Authorize**. Enter the API key.
4. Open a route. Select **Try it out**.

**Limits.** The Java service does not serve the reference.

**Safety.** The setting is off by default. The page has a strict content security policy and no inline script. It does not keep the key after the page closes. Two tests make sure that the description and the routes agree.
