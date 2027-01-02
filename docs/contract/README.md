# HTTP contract

The files in this folder are the shared contract for the Go service and the Java service. Each service has a test that reads these files, starts itself, replays the requests and checks the answers. If a service disagrees with a file, that service's build fails, so "the two services behave the same" is checked by tests rather than by reading code.

The contract has 40 files. Each file has a number.
- Files 1 to 18 cover milestones 34 to 39. Both services pass them.
- Files 28 to 31 cover milestones 41 and 42. Both services pass them.
- Files 19 to 27 cover milestone 40. Only the Go service passes them.

The files cover these routes: `/health`, `/webhooks/github`, `/events`, `/notify`, `/api/rules`, `/api/policies`, `/api/deliveries` and the account routes (`/api/auth/status`, `/api/auth/signup`, `/api/auth/login`, `/api/users`). More files cover these topics:
- `11-rule-predicates.json`: the rule `payloadMatch` and `channels`.
- `12-feedback.json`: feedback and overrides.
- `13-attention.json`: digests, the highlights of the heuristic and explanations.
- `14-learning-suggestions.json`: learning suggestions.
- `15-learning-adjustments.json`: offline score tuning (runs, proposals, approval and the learned score of the heuristic).
- `16-agent-events.json`: agent steps and traces (`/api/events`, `/api/traces`).
- `17-mcp.json`: the MCP server (`/api/mcp`).
- `18-traceparent.json`: the W3C `traceparent` on every response. A continued header and the sampled flag are kept. A malformed header is refused. `/health` has no header.

The contract grows with each parity milestone.

Files 38 and 39 (milestone 47c) run on both services:
- `38-sso.json`: single sign-on with `AUTH_SECRET` and a fake identity provider. It checks the status, the parameters of the redirect to the provider, and each refused callback. It uses sealed transaction cookies that are written in the file.
- `39-sso-off.json`: single sign-on that is not configured. The status says so, and the two routes answer 404.

Files 19 to 27 (milestone 40, the `/v1` tenant API for app integrations) are **Go only**: they carry `"goOnly": true`, Go replays them and Java's `ContractTest` reports them as skipped (see [Go-only files](#go-only-files)). Their content:
- `19-tenant-basics.json`: `/healthz` without a key. `X-API-Key` and `Authorization: Bearer`. Per-person contacts. Tenant `default` is refused in four letter cases on every verb.
- `20-tenant-rules.json`: `/v1/rules`. Taskify's three default rules. Repeat and conflict. Refusals. A rule of another tenant answers 404.
- `21-tenant-notify.json`: `POST /v1/notify` (202, 200 for a duplicate, every 400). Per-person preferences. The critical invariant over HTTP: a critical event made by a rule is `sent`, whatever the request channels, hint, mute or digest rule say.
- `22-tenant-feedback.json`: `POST /v1/feedback`.
- `23-tenant-actions.json`: the callback API, `/v1/tenants/{tenantId}/callback`.
- `24-tenant-action-links.json`: the checks of `payload.actionUrls` and `payload.actionLabels` in `/v1/notify`. Unknown keys, missing ids, bad view links and line breaks are refused. A critical notification with actions is still `sent`.
- `25-tenant-analytics.json`: `GET /v1/analytics/feedback`. Counts by event type and label, with several labels, none and a malformed `labels`. Repeats count once. Unattributed feedback is ignored. A critical notification is counted and still `sent`. Another tenant is not mixed in. Every 400 and the 405 are checked.
- `26-tenant-learning.json`: `/v1/learning/suggestions`. Propose, list, approve, reject and retire. Nothing changes until approval. A critical event of an approved type stays critical and `sent`. Another tenant's event is not shifted. Protected types answer 403. The console never sees app suggestions.
- `27-tenant-feed.json`: `GET .../in-app-feed`. Auth, statuses, newest-first paging by 2. A muted item is kept with its status. Action links. A feed item's action link opens without a key. Other people and tenants are never visible. A critical item comes first, as critical and `sent`.
Files 28 to 31 (milestones 41 and 42) run on both services:
- `28-sms.json` (milestone 41a): text messages.
- `29-channels.json` (milestone 41d): `GET /api/channels` and `POST /api/channels/{id}/test`. It examines the masked targets, `receives`, the SMS mock and each status, but not 403 and 503. Each service tests those two statuses itself. The file uses loopback targets only.
- `30-metrics.json` (milestones 42a and 42b): `GET /metrics` needs the key and answers only GET (405 with `Allow: GET`).
  - It checks `GET /healthz`, and the exact text lines after a critical, a standard and a redelivered webhook. No line has a tenant label.
  - It checks the key as `Authorization: Bearer`, the wrong forms, and which header wins.
- `31-analytics.json` (milestone 42c): `GET /api/analytics` and `GET /api/activity`.
  - It checks the key, 405 with `Allow: GET`, and each query error text.
  - It checks the totals, the attention summary, the top lists and the timeline after a standard, a repeated, a critical and a background webhook. It does not compare times.

`37-agents.json` (milestone 50b) is **Go only**. It checks the agent registry: discovery without registration, registration, the statuses and the errors.

`33-rate-limits.json` (milestone 45d) is **Go only** until milestone 45e. It sets `RATE_LIMIT_PER_MINUTE=2`. It checks `429` with `Retry-After` on each limited route group, `401` before `429`, no limit on `/health`, and a critical webhook that is `sent` while `/api/events` is over its limit.

Milestone 40 is complete. The plans of milestones 42 and 43 keep the numbers 31 and 32. Files `34-password-reset.json` and `35-password-reset-off.json` (milestone 47a) are **Go only** until phase 47b. They check the refusals, the same `202` answer for each email, the `503` answers and the new `status` fields. Each service tests the successful path with a false mailer.

`36-sso-email-verified.json` (security fix S1) runs on both services (Java since milestone 47c). It checks that a link to an account and a new account need the boolean `email_verified`. It uses the fake identity provider of the runner (see [Fake identity provider](#fake-identity-provider)).

`40-sso-link-removes-password.json` (security fix S2) runs on both services. It signs up and approves an account with a password, links a verified single sign-on identity by email, and checks that the password no longer signs in. The last step checks that the audit trail has `sso.linked`. It is Go only, because Java has no `GET /api/audit`. Java proves the audit line in `FederatedLoginTest`.

`41-sso-link-active-check.json` (security fix S-1) runs on both services. It disables an account with a password, sends a verified single sign-on identity for it, and checks the refusal. It then enables the account and checks that the password still signs in.

A new contract file takes the next number, 42.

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
        "redirect": { "to": "https://host/path", "query": { "state": "*" } },
        "textJson": { "subset": "of the JSON in result.content[0].text" },
        "traceparent": { "present": true, "traceId": "…", "notTraceId": "…", "notSpanId": "…", "sampled": true },
        "headers": { "Allow": "GET" },
        "textContains": ["whole lines of a body that is not JSON"],
        "textAbsent": ["text that appears nowhere in the body"]
      },
      "save": { "variable": "topLevelKeyOfTheAnswer" }
    }
  ]
}
```

- `goOnly: true` (top level, optional) marks a file that only the Go service passes yet. See [Go-only files](#go-only-files).
- `goOnly: true` (in a step, optional) marks one step that needs a feature the Java service does not have. Go replays it. Java does not send it, and reports one skipped test with the step name. Put such a step at the end of its file, because a later step must not depend on it. Today: the console preferences step in `13-attention.json`.
- `env` (top level, optional) is a map of settings applied to that file's fresh service on top of the table above. Go's runner applies it today (`23-tenant-actions.json` sets `ACTIONS_CALLBACK_ALLOWED_HOSTS=callbacks.contract.test` and an `ACTIONS_CALLBACK_SECRET` of at least 32 bytes). Java's runner applies it too (since milestone 41a): a file with `env` builds the same delivery side the service builds, and is skipped under `CONTRACT_BASE_URL`, because a running service cannot be given settings. `providers/` holds fixtures that unit tests in both services read: `providers/sms-http.json` (HTTP body bytes, text folding, masking) and `providers/novu-trigger.json` (since milestone 41b: the Novu trigger request, one per recipient, the reply status to outcome table, multi-recipient and fallback rules). Go and Java both read `providers/sns-publish.json`, which holds the SNS request, the SigV4 signing, the status table, the settings and the `get-vanilla` vector. `providers/oidc-transaction.json` (milestone 47c) holds the single sign-on transaction cookie that both services make and open. The HTTP runners ignore that folder.
- `sign: true` adds `X-Hub-Signature-256`, the HMAC-SHA256 of the exact body bytes with `contract-secret`.
- `json` is a **subset** match: every key written must be present and equal; extra keys in the answer are fine. Arrays must have the same length, and each element is a subset match of the same position.
- `bodyEmpty: true` requires an answer with no body at all (a JSON-RPC notification's 202).
- `redirect` checks the `Location` header. `to` is the address without its query, and it must match exactly. Each entry of `query` is one parameter. The value `"*"` means that the parameter is present and not empty.
- `{{fakeIssuer}}` in a file is the address of a fake identity provider that the runner starts. See [Fake identity provider](#fake-identity-provider).
- `textJson` parses the MCP tool result text, `result.content[0].text`, as JSON and subset-matches it like `json` (the text holds timestamps, and Go escapes `< > &` in it, so it is not compared as a string).
- `traceparent` checks the response's W3C header: `present` (false means no header at all), and when present a valid header with `traceId`, not `notTraceId`, a span other than `notSpanId`, and `sampled`.
- `headers` checks response headers. Each value must match exactly. The value `"*"` means that the header is present with any value (Go runner only until milestone 45e). Header names can use any letter case.
- `textContains` lists lines that the body must hold exactly. Each entry is one whole line. `textAbsent` lists text that must appear nowhere in the body. Use both for bodies that are not JSON, such as `/metrics`. Both runners apply `headers`, `textContains` and `textAbsent`.
- A `path` may be an absolute URL (for example an action link saved from an earlier answer); Go's runner sends its path and query, since the in-process service has no host.
- `save` keeps a value of the answer by dotted path (`"rules.0.id"`; a number selects an array element); later `path` values and request bodies may use `{{variable}}`.
- Fields that vary between runs (`createdAt`, generated ids) are never compared.

## Go-only files

Milestone 40 is Go only by the owner's decision, so its contract files cannot pass Java's build. A file with `"goOnly": true` is read by both runners, but:

- Go's `TestContract` ignores the key and replays the file.
- Java's `ContractTest` aborts the file's test with `Assumptions.abort("Go only until a Java parity milestone")`, so it shows as **skipped** in the Maven report (the report of `ContractTest` gives the number), never as passed and never silently absent.

Go-only files today: `19-tenant-basics.json`, `20-tenant-rules.json`, `21-tenant-notify.json`, `22-tenant-feedback.json`, `23-tenant-actions.json`, `24-tenant-action-links.json`, `25-tenant-analytics.json`, `26-tenant-learning.json`, `27-tenant-feed.json`. `33-rate-limits.json` is also Go only, until milestone 45e. `34-password-reset.json` and `35-password-reset-off.json` are Go only until phase 47b. `37-agents.json` is also Go only. The milestone 40 files are the target for Java parity for `/v1`, if that parity is ever scheduled (a post-40 backlog item in [../roadmap.md](../roadmap.md)). Remove `goOnly` from a file when Java passes it.

## Fake identity provider

`{{fakeIssuer}}` in a file is the address of a fake OpenID Connect provider that the runner starts. The Go runner uses `https` and trusts its certificate. The Java runner uses `http` on the loopback address, which only tests can turn on. The provider serves discovery and the signing keys.

The token endpoint reads the authorization code `<subject>~<email>~<claim>`. It answers with a signed ID token for the client `contract-client` and the nonce `contract-nonce`. It refuses each other code.

| `<claim>` | `email_verified` in the token |
|---|---|
| `true` | the boolean `true` |
| `false` | the boolean `false` |
| `string` | the text `"true"` |
| `none` | no claim |

A file sends the callback with a sealed transaction cookie that is written in the file. The cookie has the state `contract-state` and the nonce `contract-nonce`. Its secret is `AUTH_SECRET=contract-auth-secret`.

## Shared fixtures

`fixtures/client-address.json` holds the client-address cases for `TRUSTED_PROXY` (milestone 45c): the peer, the header lines, the trusted list and the expected address. It also holds setting values that must stop the start. A contract file cannot hold these cases, because the two runners have different peer addresses. The HTTP runners do not read subfolders.

`providers/` holds files that the unit tests of both services read. The HTTP runners do not replay these files. `providers/metrics-render.txt` holds the `/metrics` text of a fixed set of counts (milestone 42a). Each service renders the same counts and compares the bytes.

## Running

- Go: `go test ./pkg/server -run TestContract` in `go-server/notification-service`.
- Java: `mvn verify` in `java-server/notification-service` (the contract test is part of the suite). Set `CONTRACT_BASE_URL` to replay the same files against an already running service instead.
