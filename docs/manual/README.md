# Technical manual

This manual describes the Attention Orchestration Platform completely. It tells you what each part does, how the parts work together, and why the design is as it is.

The manual uses ASD-STE100 Simplified Technical English. The section [Writing rules](#writing-rules) gives the rules.

## Parts of the manual

| Part | Read it to learn |
|---|---|
| [High-level design (HLD)](hld.md) | The purpose, the context, the four layers, the deployable units, the data stores and the quality goals. |
| [Low-level design (LLD)](lld.md) | The packages, the interfaces, the pipeline stages in order, the tables, the state machines, the concurrency and the error rules. |
| [Flows](flows.md) | Each flow, step by step, from the request to the result. |
| [Features](features.md) | Each feature: what it does, how to use it, its limits and its safety rules. |
| [Environment variables](environment.md) | Each setting: its default, its effect, when to set it and its risk. |
| [Technical decisions (ADR)](../adr/README.md) | The important decisions, with the context, the decision and the consequences. |
| [Threat model](../THREAT_MODEL.md) | The threats, the mitigations, the evidence and the residual risk. |
| [Edge cases](../EDGE_CASES.md) | The difficult cases, the expected behaviour and the test that proves it. |
| [API reference (interactive)](../api-reference.md#interactive-reference) | Every route. The Go service also serves it at `/docs` when `API_DOCS_ENABLED=true`. |

## Order of reading

1. Read the [HLD](hld.md) first. It gives the full picture in a short time.
2. Read the [flows](flows.md) for the work that you must do.
3. Read the [LLD](lld.md) before you change code.
4. Read the [ADRs](../adr/README.md) before you change a decision.
5. Use the [environment variables](environment.md) and the [features](features.md) as a reference.

## The one rule that you must not break

A **critical** event is a security alert, a P1 incident, a payment failure or an outage. The service obeys these rules for each critical event:

- The service does not give it to AI.
- The service does not merge it with a different event.
- The service does not suppress, delay, mute or hold it.
- Preferences, overrides, quiet hours, budgets, digests and the async worker do not change it.
- The service sends it immediately, in the request that brought it.

Every part of this manual obeys this rule. [ADR 0001](../adr/0001-critical-events-bypass-everything.md) gives the reasons.

## Writing rules

All text in this repository obeys these ASD-STE100 rules (owner decisions, 2026-12-27 and 2026-12-28; `agents.md` section 8). This includes the documentation, the changelog, the milestone records, the package READMEs, commit messages, pull request descriptions and code comments. The responses of agents to the owner and the reports of subagents also obey the rules. Existing text that does not obey the rules yet is converted when it is next changed.

- A procedural sentence has a maximum of 20 words. A descriptive sentence has a maximum of 25 words.
- An instruction contains one action. It starts with a verb, for example "Set `API_KEY`".
- The text uses the active voice and simple tenses.
- A paragraph has a maximum of six sentences, and it has one topic.
- The text uses one word for one meaning. For example, "send" always means delivery to a person or a system.
- Technical names (the names of routes, settings, tables and packages) are written in `code` text. They are not translated.

## Words used in this manual

| Word | Meaning |
|---|---|
| Event | One fact that came in: a GitHub webhook, an agent step, or an app notification. |
| Attention class | `critical`, `standard` or `background`. The rules set it. |
| Decision status | What the service did with the event: `sent`, `queued`, `merged`, `digest`, `delayed` or `budget_exceeded`. |
| Workspace | The console's own data. Its tenant id is `default`. |
| Tenant | An app that uses the `/v1/` API, for example Taskify. Each tenant has its own id. |
| Person | A user of the console, or a user of a tenant app. |
| Channel | A path to a person: email, Slack, Teams, SMS, in-app, webhook or digest. |
| Provider | The code that sends to one channel, for example SMTP or Novu. |
| Layer 1 to layer 4 | Rules, attention intelligence, delivery and feedback. The [HLD](hld.md#3-the-four-layers) describes them. |
