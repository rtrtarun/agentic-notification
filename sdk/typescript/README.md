# AgentPulse TypeScript SDK

The SDK reports the steps of an AI agent's run to AgentPulse, and sends plain notifications. It chains the steps with `traceId` and `parentEventId`. Thus the Traces screen can show the run as a timeline, with durations, tokens and cost. The SDK decides nothing: the service's rules decide.

## Server-side only

**Do not use this SDK in a browser.** The API key must never go into a browser bundle, because each person who opens the page can read it. This is the same rule as for the console build.

- The SDK is for Node.js 18 or later. It needs the global `fetch`, `AbortController` and `performance`, and `node:crypto`.
- There is no browser build. Deno and Bun will possibly work, but they are not tested.
- The package is ESM only (`"type": "module"`), with `.d.ts` types.

## Get the SDK

The SDK is not on a package registry yet (milestone 44 does not publish). The package is `private`, so `npm publish` refuses it. Build it from this folder:

```bash
cd sdk/typescript
npm ci
npm run build          # writes dist/index.js and dist/index.d.ts
```

Then add it to your project as a local dependency, for example `npm install ../path/to/sdk/typescript`. The package name is `@agentpulse/sdk`. The version is `0.1.0`.

The SDK has no runtime dependencies. `npm ls --omit=dev --all` shows `(empty)`.

## Report a run

```ts
import { AgentPulse } from '@agentpulse/sdk'

const pulse = new AgentPulse({
  baseUrl: 'https://agentpulse.example.com',
  apiKey: process.env.AGENTPULSE_API_KEY ?? '',
  agentName: 'researcher',
})

const run = pulse.run()                                   // or pulse.run({ traceId, repository })
await run.plan({ tokensIn: 500, tokensOut: 80, costUsd: 0.004 })
const hits = await run.tool('web_search', async () => search(query))   // timed
await run.reflect()
await run.complete()
```

`withRun` completes the run for you. If your code throws, it publishes `agent.failed` with the error, and throws the same error again:

```ts
const answer = await pulse.withRun(async (run) => {
  await run.plan()
  return run.tool('web_search', () => search(query))
})
```

| Call | Publishes |
|---|---|
| `run.plan(telemetry)`, `run.reflect(telemetry)` | A plan step or a reflect step. |
| `run.tool(name, fn, { attempt, ...telemetry })` | `tool.call`, or `tool.call.failed` with the error and the duration. It resolves to the value of `fn`. An error from `fn` is thrown again, unchanged. |
| `run.retry(attempt, telemetry)` | A retry step. |
| `run.needsApproval(what, telemetry)` | A step that waits for a person. The Traces screen shows the run as waiting. |
| `run.complete(telemetry)` | The last step. A second call sends nothing and resolves to `null`. |
| `run.event(eventType, { stepKind, severity, payload, ...telemetry })` | Any step. An unknown `stepKind` rejects with a `RangeError` and sends nothing. |
| `pulse.publish(event)` | One event, as it is. |
| `pulse.traces(limit)`, `pulse.trace(id)`, `pulse.explain(eventId)` | Read a run back, or ask why the service handled an event as it did. |

**Telemetry.** The fields are `toolName`, `attempt`, `durationMs`, `tokensIn`, `tokensOut`, `costUsd`, `confidence` (0 to 1) and `error`. The SDK sends them in `metadata` with the wire names `tool_name`, `attempt`, `duration_ms`, `tokens_in`, `tokens_out`, `cost_usd`, `confidence` and `error`. It leaves out each field that is not set. The `metadata` field adds more keys, as they are.

**Chaining.** Each step gets the id `<traceId>-NNN` and names the step before it as its parent. The SDK sets the id and the parent when you call the step, before the request goes out. Thus steps that you start together, without `await`, chain in call order. The service answers a step that it already has with `duplicate`.

**Tool timing.** `run.tool` measures the duration with `performance.now()`. The service's answer to the step is in `run.lastAnswer`. A failed publish never hides an error from `fn`: the SDK throws the error of `fn`, and writes the publish failure to the logger.

## Send a notification

```ts
await pulse.notify({
  agentName: 'researcher',
  title: 'Report ready',
  message: 'The weekly report is ready.',
  emailRecipients: ['ops@example.com'],        // optional
  slackWebhookUrls: [],                        // optional
  teamsWebhookUrls: [],                        // optional
})
```

`notify` sends `POST /notify`. The answer is `{ status: "accepted" }`. The service checks the recipient lists. There is no SMS argument, because the service takes SMS numbers only from its own settings.

## Errors

Reporting never breaks your agent. Each request has a time limit: `timeoutMs`, 10 000 by default.

**Default mode (`raiseErrors: false`).** A failed call resolves to `null` and writes one warning to the logger (`console` by default). Nothing rejects. The run continues: the next step names the failed step as its parent.

```ts
const pulse = new AgentPulse({ baseUrl, apiKey, logger: { warn: (text) => myLog.warn(text) } })
const answer = await run.plan()     // null if the service did not accept the step
```

**Raised mode (`raiseErrors: true`).** A failed call rejects with an `AgentPulseError`:

```ts
import { AgentPulse, AgentPulseError } from '@agentpulse/sdk'

const pulse = new AgentPulse({ baseUrl, apiKey, raiseErrors: true })
try {
  await run.plan()
} catch (error) {
  if (error instanceof AgentPulseError && error.retryAfter !== null) {
    // 429 or 503: wait error.retryAfter seconds, then send again if you want to.
  }
}
```

- `status` is the HTTP status, or `null` when no answer came.
- `retryAfter` is the number of seconds in `Retry-After` (sent with 429 and 503), or `null`. The SDK reads only a whole number of seconds.
- The SDK does not retry. You decide.
- The SDK does not follow redirects. A 3xx answer is an error with its status. Thus the key goes only to `baseUrl`.
- The texts are `the API key was rejected` (401), the service's own text for other 4xx answers (cut to 300 characters), `AgentPulse had a problem` (5xx), `AgentPulse could not be reached`, `AgentPulse did not answer in time` and `... not JSON`.

An argument error is not an `AgentPulseError`. For example, the constructor throws a `TypeError` for a bad `baseUrl` or an empty `apiKey`.

## Security

- The SDK sends the API key only in the `X-API-Key` header, and only to `baseUrl`.
- The key is never in a log record or in an error text that the SDK writes. If the service's text contains the key, the SDK writes `[redacted]` in its place.
- Each request has the header `User-Agent: agentpulse-typescript/0.1.0` (`USER_AGENT`).
- `severity` is data, not a decision. `severity: 'critical'` does not make an event critical. Only the service's rules do.

## Options

| Option | Default | Meaning |
|---|---|---|
| `baseUrl` | (required) | The service address. It must start with `http://` or `https://`. |
| `apiKey` | (required) | The API key. |
| `agentName` | empty | Sent with each step. |
| `source` | `agent` | Sent with each step. |
| `timeoutMs` | `10000` | The time limit of one request. |
| `raiseErrors` | `false` | `true`: a failure rejects. `false`: it resolves to `null`. |
| `logger` | `console` | Gets a warning for each failure in the default mode. |
| `fetch` | the global `fetch` | Another `fetch`, for example a fake in tests. |
| `now` | `performance.now()` | Another clock in milliseconds, for tool timing. |

## Try it

```bash
AGENTPULSE_URL=http://localhost:8080 AGENTPULSE_API_KEY=local-dev-key npm run example
```

`example.ts` plans, calls a tool that fails three times, retries, reflects and completes. Then it reads the run back and sends one notification.

## Tests and the SDK contract

```bash
npm run typecheck     # strict TypeScript: the SDK, the tests and the example
npm test              # the unit tests and every fake-mode contract file; no service needed
npm run coverage      # the same, and it fails below 80 percent
```

- `test/unit.test.ts` gives the client a fake `fetch` and a fake clock. It does not use the network.
- `test/contract.test.ts` replays every file in [../contract](../contract/README.md), as the Python runner does. It starts a fake server on `127.0.0.1` for each case.
- The live file runs only when `SDK_LIVE_URL` is set. This command builds and starts the real Go service, runs the live file, and stops the service. It needs Go, bash and curl:

```bash
bash ../contract/start-service.sh npm run test:live
```

The tests need Node 20 or later (Vitest 4). The SDK itself needs Node 18 or later. CI job `typescript-sdk` runs all of it on Node 20.

The plan is [milestone-44-plan.md](../../docs/milestones/milestone-44-plan.md). The record is [milestone-44.md](../../docs/milestones/milestone-44.md).
