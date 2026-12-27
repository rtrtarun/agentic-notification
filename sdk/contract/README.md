# SDK test contract

The files in this folder are the shared test contract for the AgentPulse SDKs. Each SDK has a runner that reads these files and replays them. The contract pins two things for every SDK: what it sends, and how it reacts to each answer. It does for the SDKs what [`docs/contract`](../../docs/contract/README.md) does for the services.

The contract is language-neutral data. The Python SDK is the reference runner ([`sdk/python/test_contract.py`](../python/test_contract.py)). The TypeScript SDK (phase 44b) and the Go SDK (phase 44c) add their own runners. The plan is [milestone-44-plan.md](../../docs/milestones/milestone-44-plan.md).

The contract is not in `docs/contract`, because both service runners read every `docs/contract/*.json` file. These files describe a client, not a service.

## Files

| File | What it proves |
|---|---|
| `01-steps-and-chaining.json` | Step ids, `parentEventId` chaining, the identity headers, the `metadata` keys, and that unset keys are left out. `severity` and `payload` go through unchanged. An unknown step kind is refused before anything is sent. The chain continues after a failed step. |
| `02-tool-timing.json` | A timed tool call: `tool.call` or `tool.call.failed`, the duration, the error, and the 300-character cut. |
| `03-refusals.json` | 400, 401, 404, 413, 429, 500, 502 and 503. The texts, `retryAfter`, no retries, and the default mode that does not throw. A redirect (302) is not followed. |
| `04-unreachable-and-timeouts.json` | No service, a slow answer and an answer that is not JSON. |
| `05-reads.json` | `traces`, `trace` and `explain`: paths, escaped ids, no body, and each answer. |
| `06-notify.json` | `notify`: the body that service contract file 07 pins, the recipient lists, no SMS numbers, and each answer. |
| `07-live.json` | Live mode, against the real Go service (see [Live mode](#live-mode)). |
| `live-rules.yaml` | The rules for the live run: the default rules, plus one locked critical rule for `source: agent`, `eventType: agent.incident`. |
| `start-service.sh` | Builds and starts the Go service for the live run, runs one command, then stops the service. |

## File format

```json
{
  "name": "what this file proves",
  "mode": "live",
  "cases": [
    {
      "name": "what this case proves",
      "client": { "agentName": "researcher", "source": "agent", "timeoutMs": 200, "raiseErrors": true, "apiKey": "other-key" },
      "server": [
        { "status": 202, "body": { "status": "accepted" }, "headers": { "Retry-After": "5" }, "delayMs": 2000 },
        { "status": 200, "rawBody": "<html>not json</html>" }
      ],
      "steps": [
        { "call": "run.start", "args": { "traceId": "run-7" } },
        { "call": "run.plan", "args": { "tokensIn": 500 } }
      ],
      "expect": {
        "requests": [
          { "method": "POST", "path": "/api/events", "headers": { "X-API-Key": "sdk-contract-key" }, "json": { "id": "run-7-001" }, "absent": [ "parentEventId", "metadata.tool_name" ] }
        ],
        "result": { "status": "accepted" },
        "error": { "status": 429, "messageContains": "rate limit", "message": "$regex:...", "retryAfter": 7 },
        "refusedLocally": true,
        "maxDurationMs": 1500
      }
    }
  ]
}
```

### The file

- `name`: what the file proves.
- `mode` (optional): `fake` (the default) or `live`. A fake-mode case runs against a fake server in the runner. A live-mode case runs against a real service.
- `cases`: the cases, in order. Each case makes a new client.

### `client`

The options of the client, in neutral camelCase. Each runner maps them to its own idiom, for example `raise_errors` in Python.

| Option | Default | Meaning |
|---|---|---|
| `agentName` | empty | The agent name that the client sends with each step. |
| `source` | the SDK default, `agent` | The source of each step. |
| `timeoutMs` | the SDK default, 10 seconds | The time limit of one request. |
| `raiseErrors` | `false` | `true`: a failed call gives an error to the caller. `false`: a failed call returns nothing and does not throw. |
| `apiKey` | the runner's key | Another key, for example a wrong key in a live case. |

In fake mode the runner's key is `sdk-contract-key`. In live mode it is `SDK_LIVE_KEY` (default `sdk-live-key`).

### `server` (fake mode only)

The answers of the fake server, in order. The last answer repeats. Each answer has:

- `status`: the HTTP status.
- `body`: a JSON body. The fake server adds `Content-Type: application/json`.
- `rawBody`: a body that is sent as it is, instead of `body`.
- `headers`: more response headers, for example `Retry-After`.
- `delayMs`: the time that the fake server waits before it answers.

The word `"closed"` in place of an answer means that nothing listens. It must be the only answer of the case. The runner then gives the client an address with no listener.

### `steps`

The calls, in order, by neutral name. Each step has `call` and `args`. A runner refuses an argument that the table does not name.

| Call | Arguments | Meaning |
|---|---|---|
| `run.start` | `traceId`, `repository` | Start a run. Without `traceId`, the SDK makes `run-` and 12 hexadecimal digits. A `run.*` step without an earlier `run.start` starts a run with a made id. |
| `run.plan`, `run.reflect`, `run.complete` | telemetry | A plan, reflect or complete step. A second `run.complete` sends nothing and returns nothing. |
| `run.retry` | `attempt`, telemetry | A retry step. |
| `run.needsApproval` | `what`, telemetry | A step that waits for a person. `what` goes in `payload.request`. |
| `run.event` | `eventType`, `stepKind`, `severity`, `payload`, telemetry | Any step. |
| `run.tool` | `toolName`, `attempt`, `outcome`, `errorMessage`, telemetry | A timed tool call. `outcome` is `ok` or `error`. With `error`, the agent's code fails with `errorMessage`. The runner catches the agent's own error; the result is the SDK's answer for the step. |
| `publish` | `event` | Send one event as it is. |
| `traces` | `limit` | `GET /api/traces?limit=`. The result is the list of traces. |
| `trace` | `traceId` | `GET /api/traces/{id}`. |
| `explain` | `eventId` | `GET /api/explain/{id}`. |
| `notify` | `agentName`, `title`, `message`, `emailRecipients`, `slackWebhookUrls`, `teamsWebhookUrls` | `POST /notify`. There is no SMS argument. |

Telemetry arguments are `toolName`, `attempt`, `durationMs`, `tokensIn`, `tokensOut`, `costUsd` and `confidence`. The SDK sends them in `metadata` as `tool_name`, `attempt`, `duration_ms`, `tokens_in`, `tokens_out`, `cost_usd` and `confidence`.

### `expect`

The expectations apply to the last step of the case.

- `requests` (fake mode only): every request that the fake server got, in order. The number must be equal. This proves that the SDK does not retry. Each entry can have:
  - `method` and `path` (with the query), compared exactly.
  - `headers`: a subset. Header names can use any letter case.
  - `json`: a subset of the request body. `null` means that the request has no body.
  - `absent`: dotted paths, such as `metadata.tool_name`, that must not be in the body.
- `result`: a subset of what the last call returned. `null` means that the call returned nothing (Python `None`, TypeScript `undefined` or `null`, Go a nil value).
- `error`: the last call failed with an SDK error. The case must set `raiseErrors: true`.
  - `status`: the HTTP status, or `null` when there was no HTTP answer.
  - `retryAfter`: the seconds in `Retry-After`, or `null`.
  - `messageContains`: text that the error message contains.
  - `message`: a matcher for the whole message.
  - A key that is not written is not compared.
- `refusedLocally: true`: the SDK refused the last call before it sent anything, for example an unknown step kind. This is an argument error, not an SDK error.
- `maxDurationMs`: the case takes at most this time. Use it as an upper bound only.

If `error` and `refusedLocally` are both absent, the last call must succeed.

### Matching

- `json` and `result` use a **subset** match, with the rule of the service contract. Each key that is written must be present and equal. Extra keys are fine. Arrays must have the same length, and each element is a subset match of the element at the same position.
- `true` and `false` match only booleans. `0` and `0.0` are equal.
- Values that vary use matchers:
  - `"$any"`: any value, but the key must be present.
  - `"$number"`: any number.
  - `"$regex:<pattern>"`: a string that the pattern finds (a search, not a full match). Write `^` and `$` for a full match. Use only the syntax that Python, JavaScript and Go share.

### The rules every runner applies

- **No retries.** The fake server counts each request.
- **The chain continues.** With `raiseErrors: true`, an SDK error from a step that is not the last is caught, and the case goes on. With `raiseErrors: false`, no step may throw an SDK error.
- **The key stays secret.** The key must not be in the text of an error or in a log record that the SDK writes. Some fake answers contain the key to prove this.

## Live mode

A live file runs against the real Go service. It has no `server` and no `expect.requests`. Its cases run in order against one service, so a later case can read what an earlier case sent.

`start-service.sh` does these steps:

1. It builds `go-server/notification-service/cmd/notification-service`.
2. It starts the service in memory (no `DATABASE_URL`) on a free local port, with `API_KEY=sdk-live-key` and `live-rules.yaml`. The service gets a clean environment.
3. It waits for `GET /health`, for a maximum of `SDK_LIVE_START_SECONDS` (default 60).
4. It runs the command with `SDK_LIVE_URL` and `SDK_LIVE_KEY` set.
5. It stops the service. If a step fails, it prints the service log.

The live cases prove these facts:
- A step with `severity: "critical"` and no matching rule comes back `standard`.
- An `agent.incident` step comes back `critical`, with `decisionState.status: "sent"` in the same call.
- A step sent again with the same id comes back `duplicate`.
- `trace` returns the steps in order, each a child of the one before.
- `notify` answers `accepted`.

The script needs bash, Go and curl. Run it from an SDK folder, for example:

```bash
cd sdk/python
bash ../contract/start-service.sh python -m unittest -v test_contract.LiveContractTests
```

Without `SDK_LIVE_URL`, a runner skips the live file.

## Add a runner

1. Read every `*.json` file in this folder, in name order.
2. Map each `client` option and each `call` to your SDK, as the tables above say.
3. Start a fake server for each fake-mode case. Record each request, and answer as `server` says.
4. Check `expect` and the three rules above.
5. Run the live file when `SDK_LIVE_URL` is set. Skip it otherwise.
6. Add a CI step that runs `start-service.sh` with your live runner.

## Change the contract

- A change to a file changes every SDK. Run every runner before you merge.
- A new file takes the next number. Keep the live file last.
- Do not pin an SDK's own text unless every SDK must use it. The fixed texts today are `the API key was rejected`, `AgentPulse had a problem`, `AgentPulse could not be reached`, `AgentPulse did not answer in time`, `not JSON` and `request refused`.
