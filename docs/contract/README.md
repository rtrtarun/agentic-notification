# HTTP contract

The files in this folder are the shared contract for the Go service and the Java service. Each service has a test that reads these files, starts itself, replays the requests and checks the answers. If a service disagrees with a file, that service's build fails, so "the two services behave the same" is checked by tests rather than by reading code.

The contract covers milestones 34 to 39 (18 files that both services pass), milestone 41 (files 28 and 29, which both services pass) and milestone 40 (files 19 to 27, Go only): `/health`, `/webhooks/github`, `/events`, `/notify`, `/api/rules`, `/api/policies`, `/api/deliveries`, and accounts (`/api/auth/status`, `/api/auth/signup`, `/api/auth/login`, `/api/users`). Rule `payloadMatch` and `channels` are in `11-rule-predicates.json`; feedback and overrides in `12-feedback.json`; digests, the heuristic's highlights and explanations in `13-attention.json`; learning suggestions in `14-learning-suggestions.json`; offline score tuning (runs, proposals, approval, the heuristic's learned score) in `15-learning-adjustments.json`; agent steps and traces (`/api/events`, `/api/traces`) in `16-agent-events.json`; the MCP server (`/api/mcp`) in `17-mcp.json`; the W3C `traceparent` on every response (continued, sampled flag kept, malformed refused, none on `/health`) in `18-traceparent.json`. It grows with each parity milestone.

Files 19 to 27 (milestone 40, the `/v1` tenant API for app integrations) are **Go only**: they carry `"goOnly": true`, Go replays them and Java's `ContractTest` reports them as skipped (see [Go-only files](#go-only-files)). `19-tenant-basics.json`: `/healthz` without a key, `X-API-Key` and `Authorization: Bearer`, per-person contacts, tenant `default` refused in four letter cases on every verb. `20-tenant-rules.json`: `/v1/rules` (Taskify's three default rules, repeat, conflict, refusals, another tenant's rule is 404). `21-tenant-notify.json`: `POST /v1/notify` (202, 200 duplicate, every 400), per-person preferences, and the critical invariant over HTTP (a rule-made critical event is `sent` whatever the request channels, hint, mute or digest rule say). `22-tenant-feedback.json`: `POST /v1/feedback`. `23-tenant-actions.json`: the callback API `/v1/tenants/{tenantId}/callback`. `24-tenant-action-links.json`: the `payload.actionUrls` and `payload.actionLabels` checks of `/v1/notify` (unknown keys, missing ids, bad view links, line breaks) and a critical notification with actions still sent. `25-tenant-analytics.json`: `GET /v1/analytics/feedback` (counts by event type and label with several labels, none and a malformed `labels`, repeats counted once, unattributed feedback ignored, a critical notification counted and still sent, another tenant not mixed in, every 400 and the 405). `26-tenant-learning.json`: `/v1/learning/suggestions` (propose, list, approve, reject and retire; nothing changes until approval; a critical event of an approved type stays critical and sent; another tenant's event is not shifted; protected types are 403; the console never sees app suggestions). `27-tenant-feed.json`: `GET .../in-app-feed` (auth, statuses, newest-first paging by 2, a muted item kept with its status, action links, a feed item\'s action link opening without a key, other people and tenants never visible, a critical item first as critical and sent). Milestone 40 is complete; `28-sms.json` is milestone 41a. `29-channels.json` (milestone 41d): `GET /api/channels` and `POST /api/channels/{id}/test`. It examines the masked targets, `receives`, the SMS mock and each status, but not 403 and 503. Each service tests those two statuses itself. The file uses loopback targets only. A new contract file takes the next number, 30.

## Environment both services run with

| Setting | Value |
| --- | --- |
| `API_KEY` | `contract-key` |
| `GITHUB_WEBHOOK_SECRET` | `contract-secret` |
| `RULES_PATH` | `go-server/notification-service/config/rules.yaml` (shared, one copy) |
| `ATTENTION_CLASSIFY` | `false` (no model; the contract is the deterministic layer) |
| `ATTENTION_BUDGET_PER_HOUR` | `0` |
| `LEARNING_MIN_PEOPLE` | `1` (the contract has one caller, the API key; the distinct-people rule is tested in each service) |
| `AUTH_BOOTSTRAP_EMAIL` / `AUTH_BOOTSTRAP_PASSWORD` | `admin@contract.test` / `a long contract admin password` |
| `AUTH_SIGNUP` | `approval` (people may ask for an account; an admin approves) |
| Database | none: events are kept in memory |
| Channels | none: critical events are delivered to a logging provider |

A file may add settings of its own with a top-level `env` object (see below). Every file starts a fresh service, so files do not depend on each other. Steps inside a file run in order and share state (dedup, stored events).

## File format

```json
{
  "name": "what this file proves",
  "goOnly": true,
  "env": { "SETTING": "value" },
  "steps": [
    {
      "name": "what this step proves",
      "request": {
        "method": "POST",
        "path": "/webhooks/github",
        "headers": { "X-GitHub-Event": "push" },
        "body": { "any": "json" },
        "rawBody": "text sent as is (instead of body)",
        "sign": true
      },
      "expect": {
        "status": 202,
        "json": { "subset": "of the answer" },
        "absent": ["top-level keys that must not exist"],
        "present": ["top-level keys that must exist"],
        "absentInEach": { "events": ["keys no element of the array may have"] },
        "bodyEmpty": true,
        "textJson": { "subset": "of the JSON in result.content[0].text" },
        "traceparent": { "present": true, "traceId": "…", "notTraceId": "…", "notSpanId": "…", "sampled": true },
        "headers": { "Allow": "GET" }
      },
      "save": { "variable": "topLevelKeyOfTheAnswer" }
    }
  ]
}
```

- `goOnly: true` (top level, optional) marks a file that only the Go service passes yet. See [Go-only files](#go-only-files).
- `env` (top level, optional) is a map of settings applied to that file's fresh service on top of the table above. Go's runner applies it today (`23-tenant-actions.json` sets `ACTIONS_CALLBACK_ALLOWED_HOSTS=callbacks.contract.test` and an `ACTIONS_CALLBACK_SECRET` of at least 32 bytes). Java's runner applies it too (since milestone 41a): a file with `env` builds the same delivery side the service builds, and is skipped under `CONTRACT_BASE_URL`, because a running service cannot be given settings. `providers/` holds fixtures that unit tests in both services read: `providers/sms-http.json` (HTTP body bytes, text folding, masking) and `providers/novu-trigger.json` (since milestone 41b: the Novu trigger request, one per recipient, the reply status to outcome table, multi-recipient and fallback rules). Go and Java both read `providers/sns-publish.json`, which holds the SNS request, the SigV4 signing, the status table, the settings and the `get-vanilla` vector. The HTTP runners ignore that folder.
- `sign: true` adds `X-Hub-Signature-256`, the HMAC-SHA256 of the exact body bytes with `contract-secret`.
- `json` is a **subset** match: every key written must be present and equal; extra keys in the answer are fine. Arrays must have the same length, and each element is a subset match of the same position.
- `bodyEmpty: true` requires an answer with no body at all (a JSON-RPC notification's 202).
- `textJson` parses the MCP tool result text, `result.content[0].text`, as JSON and subset-matches it like `json` (the text holds timestamps, and Go escapes `< > &` in it, so it is not compared as a string).
- `traceparent` checks the response's W3C header: `present` (false means no header at all), and when present a valid header with `traceId`, not `notTraceId`, a span other than `notSpanId`, and `sampled`.
- `headers` are response headers with exact values (names in any letter case).
- A `path` may be an absolute URL (for example an action link saved from an earlier answer); Go's runner sends its path and query, since the in-process service has no host.
- `save` keeps a value of the answer by dotted path (`"rules.0.id"`; a number selects an array element); later `path` values and request bodies may use `{{variable}}`.
- Fields that vary between runs (`createdAt`, generated ids) are never compared.

## Go-only files

Milestone 40 is Go only by the owner's decision, so its contract files cannot pass Java's build. A file with `"goOnly": true` is read by both runners, but:

- Go's `TestContract` ignores the key and replays the file.
- Java's `ContractTest` aborts the file's test with `Assumptions.abort("Go only until a Java parity milestone")`, so it shows as **skipped** in the Maven report (`ContractTest`: 23 tests run, 5 skipped), never as passed and never silently absent.

Go-only files today: `19-tenant-basics.json`, `20-tenant-rules.json`, `21-tenant-notify.json`, `22-tenant-feedback.json`, `23-tenant-actions.json`, `24-tenant-action-links.json`, `25-tenant-analytics.json`, `26-tenant-learning.json`, `27-tenant-feed.json`. They are the ready-made target if Java parity for `/v1` is ever scheduled (a post-40 backlog item in [../roadmap.md](../roadmap.md)). Remove the key from a file when Java passes it.

## Running

- Go: `go test ./pkg/server -run TestContract` in `go-server/notification-service`.
- Java: `mvn verify` in `java-server/notification-service` (the contract test is part of the suite). Set `CONTRACT_BASE_URL` to replay the same files against an already running service instead.
