# AgentPulse SDKs

The SDKs report the steps of an AI agent's run to AgentPulse, and send plain notifications. They call the service's HTTP API. They decide nothing: the service's rules decide.

| Folder | What it is | State |
|---|---|---|
| [python](python/README.md) | The Python SDK, standard library only. It is the reference runner of the contract. | Built (milestone 33). `notify()` added in phase 44a |
| [contract](contract/README.md) | The language-neutral test contract that every SDK passes, and the live run against the real Go service. | Built in phase 44a |
| [typescript](typescript/README.md) | The TypeScript SDK for Node.js 18 or later. Server-side only, ESM, no runtime dependencies. | Built in phase 44b |
| [go](go/README.md) | The Go SDK, standard library only. Module `github.com/rtrtarun/agentic-notification/sdk/go` | Built in phase 44c (version 0.1.0, not published) |

The plan is [milestone-44-plan.md](../docs/milestones/milestone-44-plan.md). The record is [milestone-44.md](../docs/milestones/milestone-44.md).

## Rules that every SDK obeys

1. **The SDK decides nothing.** It sends `severity` unchanged. It never sets an attention class. It never sends a refused step again under a new id. A critical event from an SDK goes through the service's rules, as from any other caller.
2. **Reporting never breaks the agent.** Each call has a time limit (default 10 seconds). By default a failure does not throw (Python, TypeScript) and does not panic (Go). The chain continues after a failed step.
3. **No automatic retries.** For a 429 or a 503, the error gives `retryAfter` from `Retry-After`. The caller decides.
4. **No runtime dependencies.** Each SDK uses its standard library or the built-in `fetch`.
5. **The API key stays secret.** The SDK sends it only in `X-API-Key`, and only to the configured base URL. It does not follow redirects. It never writes the key in a log or in an error.
6. **Each request names the SDK.** The `User-Agent` header is `agentpulse-<language>/<version>`.
7. **Each SDK passes the contract.** Its CI job runs the fake-mode files, and runs the live file against the real Go service.

## Endpoints

| SDK call | Method and path |
|---|---|
| A step (`run.*`, `publish`) | `POST /api/events` |
| `notify` | `POST /notify` |
| `traces` | `GET /api/traces?limit=` |
| `trace` | `GET /api/traces/{id}` |
| `explain` | `GET /api/explain/{id}` |
