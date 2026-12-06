# Milestone 44 plan: SDK foundation (TypeScript and Go)

Status: **approved by the owner 2026-12-05.** Build order: 44a, 44b, 44c, one pull request per phase against `master`, stopping after each.

Numbering: the approved [tenant API plan](tenant-api-plan.md) renumbers roadmap milestones 40 to 49 as 41 to 50. This is the roadmap's milestone 43 ("SDK foundation"), which [roadmap.md](../roadmap.md) shows under its old number until phase 40a-5 renumbers it.

## What exists today
- **Python SDK** (`sdk/python/agentpulse.py`, milestone 33, standard library only):
  - The client is `AgentPulse(base_url, api_key, agent_name, source="agent", timeout=10, raise_errors=False)`.
  - `run()` offers `plan`, a timed `tool`, `retry`, `reflect`, `needs_approval`, `complete` and `event`. The client also has `publish`, `traces`, `trace` and `explain`.
  - Trace ids are `run-<12 hex>` and step ids `<traceId>-NNN`, so a re-sent step is answered `duplicate`.
  - A failure is logged and returns `None` unless `raise_errors` is set. The key goes only in `X-API-Key`.
  - It has no `/notify`, no `User-Agent` and no retries.
  - 21 tests run against an in-process fake server in CI job `python-sdk` (Python 3.12). It was run by hand against Go (milestone 33) and Java (39d), never against a real service in CI.
- **Service side, both services:**
  - `POST /api/events`, `GET /api/traces`, `GET /api/traces/{id}`, `GET /api/explain/{id}` and `POST /notify`, pinned by contract files 07 and 16.
  - `POST /v1/notify` (40a-4) is Go only.
  - Java accepts only `X-API-Key`; `Authorization: Bearer` was added to Go only (40a-1).
- **Owner leanings (2026-11-21), to be confirmed here:**
  - Hand-written thin SDKs, held to a shared JSON test contract (no OpenAPI generation).
  - TypeScript and Go first.
  - Cover `/notify` as well as `/api/events`.

## Guardrails
1. **The sacred invariant holds.** An SDK decides nothing:
   - `severity` is passed through untouched.
   - The SDK never sets an attention class and never re-sends a refused step under a new id.
   - A critical event published through any SDK is decided by the service's rules and delivered inline, as for any other caller.
2. **Reporting never breaks the agent.** Each call has a time limit (default 10 seconds). By default nothing is thrown (Python, TypeScript) and nothing panics (Go). The chain continues after a failed step.
3. **No runtime dependencies.** Each SDK uses its standard library or built-in `fetch`.
4. **The API key is protected.** It is never logged, never in an error the SDK writes, and never sent anywhere but the configured base URL.
5. **Existing Python callers keep working unchanged.**

## Phases
| Phase | Scope | Branch |
|---|---|---|
| 44a | SDK test contract (`sdk/contract/`), Python as its reference runner, a live run against the real Go binary in CI, Python `notify()` | `feature/m44a-sdk-contract` |
| 44b | TypeScript SDK held to the contract | `feature/m44b-typescript-sdk` |
| 44c | Go SDK held to the contract | `feature/m44c-go-sdk` |

---

## Phase 44a: the SDK test contract, with Python as the reference

### 1. Goals
- Write a language-neutral JSON test contract that pins two things for every SDK: what it sends, and how it reacts to each answer. It plays the role `docs/contract` plays for the services.
- Make Python pass it first. Python exists and has been checked against both services, so the contract is proven before it judges new SDKs. This mirrors the rule that a service contract is written and run against Go first.
- Have every SDK's CI job also run a short live scenario against the real Go service binary.
- Give Python `notify()` for `POST /notify`, per the owner's leaning.

### 2. Architecture decisions
- **Location: `sdk/contract/`, not `docs/contract/`.** Both service runners glob `docs/contract/*.json`, and these files describe a client, not a service.
- **File format.** Each file has a `name` and a list of `cases`. Each case has:
  - **`client`:** constructor options in neutral camelCase (`agentName`, `source`, `timeoutMs`, `raiseErrors`). Each runner maps them to its own idiom, for example `raise_errors` in Python.
  - **`server`:** the fake server's answers in order. Each is `status`, `body`, `rawBody`, `headers` and `delayMs`, or `"closed"` for nothing listening. The last answer repeats.
  - **`steps`:** calls by neutral name, each with `args`:
    - `run.start`, `run.plan`, `run.tool` (with `outcome: "ok" | "error"`), `run.retry`, `run.reflect`, `run.needsApproval`, `run.complete`, `run.event`
    - `publish`, `traces`, `trace`, `explain`, `notify`
  - **`expect.requests`:** what the fake server saw, in order: `method`, `path`, `headers` (a subset), `json` (a subset, with the same rule as the service contract) and `absent` keys. Values that vary use matchers: `"$any"`, `"$number"`, `"$regex:<pattern>"`.
  - **`expect.result`, `expect.error` or `expect.refusedLocally`:**
    - `expect.result` is a subset of the last call's return.
    - `expect.error` has `status`, `messageContains` and `retryAfter`.
    - `expect.refusedLocally` means the SDK refused before sending, for example an unknown step kind.
  - **`mode: "live"`** runs the file against a real service instead of the fake (see "Live mode" below).
- **What the contract pins:**
  - **Step body:** ids, `parentEventId` chaining, and the `metadata` keys `step_kind`, `tool_name`, `attempt`, `duration_ms`, `tokens_in`, `tokens_out`, `cost_usd`, `confidence` and `error`, each left out when unset. `severity` is passed through untouched.
  - **Headers:** `X-API-Key`, `Content-Type`, and a new `User-Agent: agentpulse-<language>/<version>`, which helps operators and the milestone 45 rate limits.
  - **Refusals:**
    - 401 gets a fixed text.
    - Other 4xx answers give the service's `error` text, cut to 300 characters.
    - 5xx gets a fixed text.
    - 429 and 503 expose `retryAfter`, read from `Retry-After`.
    - Unreachable, timeout and a non-JSON answer are each handled.
  - **No retries** (question 4).
  - **The chain continues** after a failed step.
  - **The key** never appears in an error.
- **Live mode:**
  - A fixture rules file `sdk/contract/live-rules.yaml` holds the default rules plus one locked critical rule for `source: agent`, `eventType: agent.incident`.
  - `sdk/contract/start-service.sh` builds `cmd/notification-service`, starts it in memory with `API_KEY=sdk-live-key` and that rules file on a free port, and waits for `/health` with a deadline.
  - The live cases expect:
    - A step with `severity: "critical"` and no rule comes back `standard`.
    - An `agent.incident` step comes back `critical` with `decisionState.status: "sent"` in the same call, meaning delivered inline to the logging provider.
    - A repeated step comes back `duplicate`.
    - `trace` returns the chain in order.
    - `notify` answers `accepted`.
- **Python changes, all additions:**
  - `notify(agent_name, title, message, email_recipients=None, slack_webhook_urls=None, teams_webhook_urls=None)`. It takes no SMS numbers, because the service refuses numbers chosen by the caller.
  - The `User-Agent` header.
  - `AgentPulseError.retry_after`.
  - `test_contract.py`, which runs every contract file.
- **Not in this phase:** `/v1/notify` (question 2), publishing to package registries, and SDKs for Java, .NET or Ruby.

### 3. Database changes
None. Java service: nothing.

### 4. APIs
No service API changes. The SDKs call these endpoints, and the contract pins how each answer is handled:

| SDK call | Method and path | Answers handled |
|---|---|---|
| step (`run.*`, `publish`) | `POST /api/events` | 202 accepted; 200 `duplicate`; 400 (service text); 401; 413; 429 and 503 (with `retryAfter`); other 5xx; unreachable; timeout; a non-JSON answer |
| `notify` | `POST /notify` | 202 `{status:"accepted"}`; 400; 401; 413; 429; 5xx; unreachable; timeout |
| `traces` | `GET /api/traces?limit=` | 200 `{traces}`; 400; 401 |
| `trace` | `GET /api/traces/{id}` | 200; 404 `trace not found`; 401 |
| `explain` | `GET /api/explain/{id}` | 200; 404; 401 |

New in Python: `AgentPulse.notify(...)` and `AgentPulseError.retry_after`.

### 5. Folder changes
- **New `sdk/contract/`:**
  - `README.md` (the format, the matchers, how to add a runner)
  - `01-steps-and-chaining.json`, `02-tool-timing.json`, `03-refusals.json`, `04-unreachable-and-timeouts.json`, `05-reads.json`, `06-notify.json`, `07-live.json`
  - `live-rules.yaml`, `start-service.sh`
- **`sdk/python/`:** `agentpulse.py` (notify, `User-Agent`, `retry_after`), new `test_contract.py`, README.
- **New `sdk/README.md`:** the index of SDKs and the rules they share.
- **`.github/workflows/ci.yml`:** the `python-sdk` job gains `setup-go` and the live run.
- **Docs, in the same commit:** `docs/milestones/milestone-44.md`, `CHANGELOG.md`, `roadmap.md`, `implementation-sync.md` (the Python SDK row), `architecture.md` (component inventory).

### 6. Risks
- **The contract ends up shaped by Python.** Mitigation: neutral names, subset matching, and runners that map to their own idiom. The format is reviewed in this phase, before two more SDKs depend on it.
- **The live run is flaky.** Mitigation: a free port, waiting on `/health` with a deadline, and the service log printed on failure.
- **Timing cases are flaky.** Mitigation: a 2-second server delay against a 200-millisecond client timeout, and assertions on an upper bound only.
- **The SDK contract drifts from the service contract.** Mitigation: the live file hits the real binary on every CI run, and step bodies match contract file 16.
- **A Python change breaks a caller.** Mitigation: only additions; the existing 21 tests are unchanged.

### 7. Tests
- **Unit:**
  - The Python contract runner over every fake-mode file.
  - The existing 21 tests.
  - New tests for `notify`, `retry_after` and the `User-Agent`.
  - A test that no error text or log record contains the key.
- **Integration:** the live file against the Go binary in CI. No `-tags integration` change in Go.
- **Contract:** `docs/contract` is untouched and must still pass in both services.
- **Critical path (live):**
  - An `agent.incident` step published through the SDK comes back `critical` and `sent` in the same call.
  - A step with `severity: "critical"` and no matching rule comes back `standard`.

### 8. Acceptance criteria
- [ ] `sdk/contract/README.md` documents the format, and every file in it runs.
- [ ] `python -m unittest -v` passes, including every contract file.
- [ ] The CI `python-sdk` job runs the live file against the Go binary and is green.
- [ ] Python `notify()` sends exactly the body contract file 07 pins and can't send SMS numbers.
- [ ] No test output or log record contains the API key (checked by a test).
- [ ] `CHANGELOG.md` and the milestone record are updated in the same commit.

---

## Phase 44b: TypeScript SDK

### 1. Goals
- `sdk/typescript`: a TypeScript SDK with the Python SDK's behaviour, proven by every contract file, fake and live.
- Server-side use (Node 18 or later) with no runtime dependencies.
- A CI job `typescript-sdk` with an 80 percent coverage gate and the live run.

### 2. Architecture decisions
- **Runtime:**
  - TypeScript compiled to ESM JavaScript with `.d.ts` types.
  - Node 18 or later, for the global `fetch`, `AbortSignal.timeout` and `crypto.randomUUID`. Deno and Bun will likely work but are not tested.
  - **Server-side only.** The API key must never ship in a browser bundle (the same rule as the console build), so there is no browser build, and the README says so.
- **Dependencies:** development only: `typescript`, `vitest` and `@vitest/coverage-v8`. Vitest is already the console's test runner, which keeps one tool across the repository. No runtime dependencies.
- **API:**
  ```ts
  const pulse = new AgentPulse({ baseUrl, apiKey, agentName, source: 'agent', timeoutMs: 10_000, raiseErrors: false, logger })
  const run = pulse.run({ traceId?, repository? })
  await run.plan({ tokensIn: 500, tokensOut: 80, costUsd: 0.004 })
  const hits = await run.tool('web_search', async () => search(q)) // timed; publishes tool.call or tool.call.failed, then rethrows
  await run.complete()
  await pulse.withRun(async (run) => { /* ... */ })              // completes, or publishes agent.failed and rethrows
  await pulse.notify({ agentName, title, message, emailRecipients?, slackWebhookUrls?, teamsWebhookUrls? })
  await pulse.traces(30); await pulse.trace(id); await pulse.explain(eventId)
  ```
  Options and telemetry fields are camelCase in TypeScript and are mapped to the wire's snake_case (`tokensIn` becomes `tokens_in`), as the contract pins.
- **Errors:** by default a failure resolves to `null` and calls `logger.warn` (default `console.warn`). With `raiseErrors: true` the call rejects with `AgentPulseError { status?, retryAfter? }`. There is never an unhandled rejection by default.
- **Ids and timing:** trace ids are `run-` plus 12 hex characters from `crypto.randomUUID()`, steps are `<traceId>-NNN`, and tool durations come from `performance.now()`. All of it matches Python.

### 3. Database changes
None. Java service: nothing.

### 4. APIs
No service API changes. The endpoints and the answers handled are the table in 44a. The public TypeScript API is the sketch above.

### 5. Folder changes
- **New `sdk/typescript/`:** `package.json` (`engines.node >= 18`, `"type": "module"`), `package-lock.json`, `tsconfig.json` (strict), `src/index.ts`, `src/run.ts`, `test/contract.test.ts` (reads `../contract/*.json`), `test/unit.test.ts`, `example.ts`, `README.md`.
- **`ci.yml`:** a new job `typescript-sdk` on Node 20 that runs `npm ci`, `tsc --noEmit`, `vitest run --coverage` (thresholds at 80) and the build, then sets up Go and runs the live file.
- **Docs:** `sdk/README.md`, the milestone record, `CHANGELOG.md`, `implementation-sync.md`, `architecture.md`.

### 6. Risks
- **A key ends up in a browser bundle.** Mitigation: no browser build, and the README warns in its first section.
- **A rejection is left unhandled.** Mitigation: a test runs each call against an unreachable server and asserts no unhandled rejection.
- **Node versions drift.** Mitigation: the `engines` field, and CI on Node 20, the repository's version.
- **The package name or registry needs deciding.** Mitigation: deferred; publishing is out of scope.

### 7. Tests
- **Unit (Vitest):** option and telemetry mapping, the timing of tool calls, both error modes, and the key never in an error or log.
- **Contract:** every fake-mode file through a Vitest runner, plus the live file against the Go binary.
- **Coverage:** at least 80 percent of lines, enforced.
- **Critical path:** the same live cases as 44a (`agent.incident` comes back critical and `sent` inline; a step with `severity: "critical"` comes back standard).

### 8. Acceptance criteria
- [ ] Every contract file passes in TypeScript, fake and live.
- [ ] The `typescript-sdk` job is green, with coverage at or above 80 percent.
- [ ] `npm ls --omit=dev` shows no runtime dependencies.
- [ ] The README shows the run example, `notify`, both error modes and the server-side-only warning.
- [ ] Docs and `CHANGELOG.md` are updated in the same commit.

---

## Phase 44c: Go SDK

### 1. Goals
- `sdk/go`: a Go SDK the owner's Go apps can use at once, proven by every contract file.
- Standard library only, `context.Context` first, and a CI job `go-sdk`.

### 2. Architecture decisions
- **A module of its own.**
  - `sdk/go/go.mod` with `go 1.21` and no requirements.
  - Proposed path `github.com/rtrtarun/agentic-notification/sdk/go`, package `agentpulse` (question 5). The service's module path, `github.com/agentpulse/notification-service`, can't be fetched with `go get`, so the SDK can't live under it.
  - The service doesn't import the SDK.
- **API:**
  ```go
  c, err := agentpulse.New(agentpulse.Config{BaseURL: u, APIKey: k, AgentName: "researcher", Timeout: 10 * time.Second})
  run := c.Run(agentpulse.RunOptions{})
  ans, err := run.Plan(ctx, agentpulse.Telemetry{TokensIn: 500, TokensOut: 80, CostUSD: 0.004})
  err = run.Tool(ctx, "web_search", 1, func(ctx context.Context) error { return search(ctx, q) })
  ans, err = run.Complete(ctx, agentpulse.Telemetry{})
  ans, err = c.Notify(ctx, agentpulse.Notification{AgentName: "bot", Title: "...", Message: "..."})
  traces, err := c.Traces(ctx, 30); tr, err := c.Trace(ctx, id); ex, err := c.Explain(ctx, id)
  ```
- **Errors, the Go way:**
  - Every call returns an `error`, as `*agentpulse.Error{Status, RetryAfter, Message}` when the service answered.
  - The SDK never panics and logs nothing by default (an optional `Logger *slog.Logger` can be set).
  - In Go, "never breaks the agent" means bounded time, no panic and a chain that continues; ignoring the error is the caller's choice (question 7).
  - The contract's `raiseErrors: false` cases map to "returns an error value, and the chain continues".
- **HTTP client:** its own `*http.Client` with the configured timeout, or one the caller supplies. Never `http.DefaultClient`.
- **Concurrency:** `Run` holds a mutex so concurrent steps chain in call order.
- **`Tool`:** returns the function's error unchanged; a failed publish never hides it.

### 3. Database changes
None. Java service: nothing.

### 4. APIs
No service API changes. The endpoints and the answers handled are the table in 44a. The public Go API is the sketch above.

### 5. Folder changes
- **New `sdk/go/`:** `go.mod`, `agentpulse.go`, `run.go`, `errors.go`, `contract_test.go` (reads `../contract/*.json` and uses an `httptest` fake), `agentpulse_test.go`, `example_test.go`, `README.md`.
- **`ci.yml`:** a new job `go-sdk` that runs `gofmt`, `go vet`, `go test -race -cover` with an 80 percent gate, and the live run.
- **Docs:** `sdk/README.md`, the milestone record, `CHANGELOG.md`, `implementation-sync.md`, `architecture.md`, the root `README.md`.

### 6. Risks
- **The module path changes after people import it.** Mitigation: the owner decides it now (question 5).
- **Tagging a nested module is easy to get wrong.** Mitigation: the README documents the `sdk/go/vX.Y.Z` tag format. Publishing itself is later.
- **`-race` needs cgo on Windows.** Mitigation: CI runs it; locally run without `-race` and say so (agents.md landmine).

### 7. Tests
- **Unit:** mapping, timing, errors, concurrent steps chaining in order (`-race`), no `http.DefaultClient` (a test with a custom transport), and the key never in an error.
- **Contract:** every fake-mode file, plus the live file against the Go binary.
- **Coverage:** at least 80 percent.
- **Critical path:** the same live cases as 44a.

### 8. Acceptance criteria
- [ ] Every contract file passes in Go, fake and live.
- [ ] The `go-sdk` job is green, with coverage at or above 80 percent.
- [ ] The service module is unchanged.
- [ ] `example_test.go` shows a run and a notify.
- [ ] Docs and `CHANGELOG.md` are updated in the same commit.

---

## Not in this milestone
- Publishing to npm, pkg.go.dev or Maven Central.
- SDKs for Java, .NET or Ruby.
- OpenAPI generation.
- Automatic retries (question 4).
- `/v1/notify` (question 2).

## Open questions for the owner
**Milestone-wide**
1. Confirm the 2026-11-21 leanings: hand-written SDKs held to the shared JSON contract, TypeScript and Go first, and `/notify` covered as well as `/api/events`.
2. Which notify should the SDKs cover?
   - The plain `POST /notify`, as the roadmap says (the proposal for this milestone).
   - The tenant `POST /v1/notify` (Go only, per recipient, through the pipeline, built in 40a-4). It could follow as a small phase 44d once contract file 19 is final, starting with the Go SDK.

**44a**

3. Is Python the contract's reference runner (proposed), or should TypeScript be the first?
4. Retries: none in this milestone (proposed, matching Python; the caller sees `retryAfter`), or one retry on 429 and 503 that honours `Retry-After` up to a cap? This matters once milestone 45 adds 429 (F1) and the 503 for "event is being delivered" (F2).
8. Should the live run also target the Java service? Proposed no: it would need Maven in every SDK job, the service contract already holds the two services to one behaviour, and 39d ran Python against Java by hand.

**44b**

6. ESM only, Node 18 or later, server-side only with no browser build: acceptable?

**44c**

5. Is the module path `github.com/rtrtarun/agentic-notification/sdk/go` right, with tags such as `sdk/go/v0.1.0`? Should every SDK start at `0.1.0`, independent of the service's `VERSION`?
7. Go error model: always return errors (proposed), instead of Python's default of logging and returning `None`?

---

## Owner decisions (2026-12-05)
All recommendations in the open questions above were accepted, with these explicit choices.

- **Accepted as recommended:** hand-written SDKs held to the shared JSON contract, TypeScript and Go first; 44a to 44c cover the plain `POST /notify` and `/api/events`; `POST /v1/notify` follows as a small phase **44d** (Go SDK first) once milestone 40 is complete; Python is the contract's reference runner; **no automatic retries** (the caller sees `retryAfter`); Go module path `github.com/rtrtarun/agentic-notification/sdk/go` (tags `sdk/go/v0.1.0`)`; every SDK starts at `0.1.0`, independent of the service `VERSION`; TypeScript is ESM only, Node 18 or later, server-side only; the Go SDK always returns errors; live CI runs the SDKs against the Go service only.
- **Order:** after milestone 45's F2 (see the order decision in the milestone 45 plan).
