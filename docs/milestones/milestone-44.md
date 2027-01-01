# Milestone 44: SDK foundation

Plan: [milestone-44-plan.md](milestone-44-plan.md) (approved 2026-12-05). Phases 44a to 44c, one PR each.

| Phase | Scope | Status |
|---|---|---|
| 44a | SDK test contract (`sdk/contract/`), Python as its reference runner, a live run against the real Go binary in CI, Python `notify()` | merged (PR #74) |
| 44b | TypeScript SDK held to the contract | merged (PR #86) |
| 44c | Go SDK held to the contract | merged (PR #85) |

The owner decisions of 2026-12-05 apply: hand-written SDKs held to one JSON contract, Python as the reference runner, no automatic retries, and a live run against the Go service only. `POST /v1/notify` follows in a later phase 44d.

## Phase 44a: what was built

**The contract.** `sdk/contract/` holds seven language-neutral JSON files. [`sdk/contract/README.md`](../../sdk/contract/README.md) describes the format, the matchers and how to add a runner.
- Each file has a `name` and a list of `cases`. Each case has `client` options, `server` answers, `steps` and `expect`.
- The option and step names are neutral camelCase (`raiseErrors`, `run.needsApproval`, `tokensIn`). Each runner maps them to its own idiom.
- `expect.requests` lists every request that the fake server got. The number must be equal, so the files prove that the SDK does not retry.
- The matchers are `$any`, `$number` and `$regex:`. `$regex:` is a search, so Python, JavaScript and Go read it the same way.
- Files 01 to 06 run against a fake server: 53 cases. File 07 runs against the real Go service: 10 cases.

**The live run.** `sdk/contract/start-service.sh` builds `cmd/notification-service` and starts it in memory on a free local port. It uses `API_KEY=sdk-live-key` and `sdk/contract/live-rules.yaml`.
- The rules file holds the default rules and one locked critical rule, `sdk-live-agent-incident` (`source: agent`, `eventType: agent.incident`).
- The script gives the service a clean environment. Thus a `DATABASE_URL` in the caller's shell has no effect.
- It waits for `GET /health` (60 seconds at most), runs one command, and stops the service. If a step fails, it prints the service log.

**The critical path, over HTTP.**
- An `agent.incident` step comes back `critical`, with `decisionState.status: "sent"` and `matchedRule: "sdk-live-agent-incident"`, in the same call.
- A step with `severity: "critical"` and no matching rule comes back `standard` and `queued`.
- The SDK sends `severity` unchanged. It never sets an attention class.

**Python changes.** All changes are additions, except one fix.
- `AgentPulse.notify(agent_name, title, message, email_recipients=None, slack_webhook_urls=None, teams_webhook_urls=None)` sends `POST /notify` with the body that service contract file 07 pins. It has no SMS argument.
- Each request has `User-Agent: agentpulse-python/1.1.0` (`agentpulse.USER_AGENT`). The version changes from 1.0.0 to 1.1.0, because `notify()` is new.
- `AgentPulseError.retry_after` gives the seconds of `Retry-After`. Only a whole number of seconds is read; an HTTP date gives `None`.
- A slow answer now gives `AgentPulse did not answer in time`. A connection that times out still gives `AgentPulse could not be reached`.
- The SDK does not follow redirects. Before, `urllib` followed a redirect of a `GET` and sent `X-API-Key` to the new address. That broke guardrail 4 of the plan. Now a 3xx answer is an error with its status.
- **Fix.** With `raise_errors=True`, a failed step did not update `last_event_id`. Thus the next step lost its parent. The contract found this fault. Now the chain continues in both modes. A regression test proves it.

**CI.** The `python-sdk` job keeps its `Test` step. It gains `actions/setup-go` and the step `Live run against the Go service`. That step runs `start-service.sh` with `test_contract.LiveContractTests`. No other job changes.

**Database changes.** None. Java service: nothing.

**APIs.** No service API changes. New in Python: `AgentPulse.notify(...)`, `AgentPulseError.retry_after` and `USER_AGENT`.

**Folders.**
- New: `sdk/README.md` (the SDK index and the shared rules), `sdk/contract/` (seven files, `README.md`, `live-rules.yaml`, `start-service.sh`), `sdk/python/test_contract.py`.
- Changed: `sdk/python/agentpulse.py`, `sdk/python/test_agentpulse.py`, `sdk/python/README.md`, `.github/workflows/ci.yml`.

**Tests.**
- `python -m unittest -v` in `sdk/python`: 93 tests. 83 pass and 10 are skipped (the live file, without `SDK_LIVE_URL`).
  - `test_agentpulse.py`: 29 tests. The 21 old tests are unchanged. New: `notify` (body, recipient lists, no SMS argument), the `User-Agent`, `retry_after` with no retry, a slow answer, the chain with raised errors, and no key in an error text or a log record.
  - `test_contract.py`: one test for each case (53 fake, 10 live), and one check that the folder has files.
  - The runner checks each error text and each log record of each case for the key.
- Live run on the owner's machine (Windows 11, Go 1.26): `start-service.sh` with `test_contract.LiveContractTests` gives 10 tests, all pass. The service process stopped after the run.
- `docs/contract` and the services are not changed.

**Decisions made in this phase (within the plan).**
- `start-service.sh` starts the service, runs one command and stops the service. Thus no process stays after a run, and the log is printed on failure.
- `"closed"` must be the only answer of a case. The runner then gives an address with no listener.
- In a case with `raiseErrors: true`, an SDK error from a step that is not the last is caught, and the case goes on. With `raiseErrors: false`, no step may throw.
- A case can set `client.apiKey`. The live file uses it for a 401 with a wrong key.
- `expect.maxDurationMs` gives the upper time bound of a timeout case.

**Not done in this phase.**
- The new CI step did not run yet. It runs first on the PR.
- The `critical-invariant-guard` review is not recorded. This phase changes no pipeline code.

## Review checklist (44a)
- [ ] The contract format in `sdk/contract/README.md` is neutral enough for the TypeScript and Go runners.
- [ ] `python -m unittest -v` passes, with every fake-mode case.
- [ ] The CI step `Live run against the Go service` is green.
- [ ] `notify()` sends the body of service contract file 07 and cannot send SMS numbers.
- [ ] No error text or log record contains the API key (`test_no_error_text_or_log_record_contains_the_key`, and the runner's check).
- [ ] The Python version 1.1.0 and the new timeout text are acceptable.

## Phase 44b: what was built

**The SDK.** `sdk/typescript` is a TypeScript SDK with the behaviour of the Python SDK. [`sdk/typescript/README.md`](../../sdk/typescript/README.md) describes it.
- It is for Node.js 18 or later, and it is server-side only. There is no browser build. The README gives this warning in its first section, because the API key must never go into a browser bundle.
- It is ESM only, with `.d.ts` types. The build (`npm run build`) writes `dist/`.
- It has no runtime dependencies. It uses the global `fetch`, `AbortController`, `performance` and `node:crypto`.
- The package is `@agentpulse/sdk`, version `0.1.0` (owner decision: each SDK starts at `0.1.0`). It is `private`, so `npm publish` refuses it.
- Each request has `User-Agent: agentpulse-typescript/0.1.0`.

**The API.** The API is the sketch in the plan.
- `new AgentPulse({ baseUrl, apiKey, agentName, source, timeoutMs, raiseErrors, logger, fetch, now })`. The `fetch` and `now` options let tests give a fake `fetch` and a fake clock.
- `pulse.run({ traceId, repository })` gives a `Run` with `plan`, `tool`, `retry`, `reflect`, `needsApproval`, `complete` and `event`.
- `run.tool(name, fn, options)` times `fn` with `performance.now()`. It publishes `tool.call` or `tool.call.failed`, then resolves to the value of `fn` or throws the error of `fn` again. The answer of the service is in `run.lastAnswer`.
- `pulse.withRun(fn)` completes the run. If `fn` throws, it publishes `agent.failed` and throws the error again.
- `pulse.notify(...)`, `pulse.publish(event)`, `pulse.traces(limit)`, `pulse.trace(id)` and `pulse.explain(eventId)`.
- Telemetry fields are camelCase. The SDK sends them with the wire names of the contract, for example `tokensIn` as `tokens_in`.

**Errors.** By default a failure resolves to `null` and writes one warning to the logger (`console` by default). With `raiseErrors: true`, the call rejects with `AgentPulseError { status, retryAfter }`. The texts are the fixed texts of the contract.

**Decisions made in this phase (within the plan).**
- The id and the parent of a step are set when the step is called, before the request goes out. Thus steps that start together, without `await`, chain in call order. A unit test proves it.
- A failed publish never hides an error of the agent. In `run.tool` and `withRun`, the error of the agent is thrown, and the publish failure goes only to the logger. This is also the decision for the Go SDK (44c plan).
- If the service text of a 4xx answer contains the API key, the SDK writes `[redacted]` in its place. The Python SDK does not do this.
- The time limit uses an `AbortController` with one timer for the request and the body. A slow answer gives `AgentPulse did not answer in time`.
- An id in a read path is escaped like Python's `quote(id, safe="")`. Thus `!'()*` are escaped too.
- Development dependencies: `typescript` 5.9.3, `vitest` 4.1.12, `@vitest/coverage-v8` 4.1.12 and `@types/node` 20.19.43. All versions are exact. The plan names the first three. `@types/node` gives the types of `node:http` for the fake server and of the Node globals. Vitest 3 had two critical advisories (`tinypool`), and Vitest 5 needs Node 22. Vitest 4 needs Node 20, and `npm audit` shows 0 advisories. Thus the tests need Node 20 or later, and the SDK itself needs Node 18 or later.

**CI.** New job `typescript-sdk` on Node 20, in `sdk/typescript`:
1. `npm ci`.
2. A check that `npm ls --omit=dev --all` shows no runtime dependency.
3. `npx tsc --noEmit` (strict).
4. `npm run coverage`: the unit tests and every fake-mode contract file, with thresholds of 80 percent for lines, statements, functions and branches.
5. `npm run build`.
6. `actions/setup-go`, then `bash ../contract/start-service.sh npm run test:live`.

No other job changes.

**Database changes.** None. Java service: nothing.

**APIs.** No service API changes. The public TypeScript API is above.

**Folders.**
- New: `sdk/typescript/` with `package.json`, `package-lock.json`, `tsconfig.json`, `tsconfig.build.json`, `tsconfig.example.json`, `vitest.config.ts`, `src/index.ts`, `src/run.ts`, `test/contract.test.ts`, `test/unit.test.ts`, `example.ts` and `README.md`.
- Changed: `.github/workflows/ci.yml`, `sdk/README.md`, `agents.md` (CI jobs, commands, folder table), `.claude/skills/verify/SKILL.md`, `docs/architecture.md`, `docs/implementation-sync.md`.
- `.gitleaksignore` gets one entry. The first commit of this phase had the documented local key `local-dev-key` in a `curl` comment of `example.ts`. The comment now uses `$AGENTPULSE_API_KEY`, but the history scan still reads the first commit.
- `sdk/contract/` and `sdk/python/` are not changed.

**Tests.** Local run on Windows 11, Node 24.18, Go 1.26.
- `npx tsc --noEmit`: no errors.
- `npm run coverage`: 96 tests. 86 pass and 10 are skipped (the live file, without `SDK_LIVE_URL`). Coverage: 100 percent of lines, statements and functions, 97.6 percent of branches.
  - `test/unit.test.ts`: 32 tests. They cover the option and telemetry mapping, chaining, the tool timing with a fake clock, both error modes, `Retry-After`, the texts, no retries, `withRun`, `notify` without SMS numbers, escaped read paths, and the key never in an error or a log record.
  - The unit test "no call rejects, and no rejection is left unhandled, when nothing listens" runs each call against a `fetch` that cannot connect. It checks that each call resolves and that the process gets no `unhandledRejection`.
  - `test/contract.test.ts`: one test for each case (53 fake, 10 live), and one check that the folder has files and the live file is last. The runner checks each error text and each log record for the key.
- `bash ../contract/start-service.sh npm run test:live`: 10 live tests, all pass against the real Go service. This includes the critical path: an `agent.incident` step comes back `critical` and `sent` in the same call, and a step with `severity: "critical"` and no matching rule comes back `standard`.
- `npm run example` against the real Go service (started by `start-service.sh`): the run has 10 steps and 3 retries, its status is `complete`, and `notify` gives `accepted`.
- `npm run build`, and `npm ls --omit=dev --all` shows `(empty)`. `npm audit`: 0 advisories.

**Not done in this phase.**
- The new CI job did not run yet. It runs first on the PR.
- The tests did not run on Node 18 or Node 20 locally. CI runs them on Node 20.
- No publish to npm (out of scope for milestone 44). The package is not published.
- The `critical-invariant-guard` review is not recorded. This phase changes no pipeline code.

## Review checklist (44b)
- [ ] Every contract file passes in TypeScript, fake and live.
- [ ] The `typescript-sdk` job is green, with coverage at or above 80 percent.
- [ ] `npm ls --omit=dev` shows no runtime dependencies.
- [ ] The README shows the run example, `notify`, both error modes and the server-side-only warning.
- [x] The extra development dependency `@types/node` and the move to Vitest 4 (tests need Node 20) are acceptable. Owner decision, 2026-12-28: accepted.
- [x] The package name `@agentpulse/sdk` is acceptable as a working name. Owner decision, 2026-12-28: accepted. It is not published.

## Phase 44c: what was built

**The Go SDK.** `sdk/go` is a new Go module, `github.com/rtrtarun/agentic-notification/sdk/go`, package `agentpulse`, version `0.1.0`. It has `go 1.21` and no requirements: it uses the standard library only. The service module does not import it and does not change. [`sdk/go/README.md`](../../sdk/go/README.md) shows the use.
- `agentpulse.New(Config{BaseURL, APIKey, AgentName, Source, Timeout, HTTPClient, Logger})` checks the configuration and returns a `*Client`.
- `c.Run(RunOptions{TraceID, Repository})` starts a run. The methods of `*Run` are `Plan`, `Retry`, `Reflect`, `NeedsApproval`, `Complete`, `Fail`, `Event`, `Tool` and `TimeTool`.
- The client also has `Publish`, `Notify`, `Traces`, `Trace` and `Explain`.
- Each call takes a `context.Context` first and returns an `error`. When the service answered, the error is an `*agentpulse.Error` with `Status`, `RetryAfter` and `Message`. An unknown step kind gives `ErrUnknownStepKind` before anything is sent.
- The texts, the ids (`run-` and 12 hexadecimal digits, then `<traceId>-NNN`), the `metadata` keys and the `User-Agent` (`agentpulse-go/0.1.0`) are the same as in the Python SDK.

**The guardrails, in Go.**
- The SDK decides nothing. It sends `Severity` unchanged and never sets an attention class.
- The SDK never panics and never retries. Each request has a time limit (default 10 seconds). The chain continues after a failed step.
- The SDK never uses `http.DefaultClient`. It does not follow redirects, also with a client that the caller gives. The key is never in an error text or a log record.
- By default the SDK writes no log. With `Config.Logger` set, each failed call gives one warning with the keys `call`, `status` and `error`.
- A `Run` is safe for concurrent use. It gives each step its id and its parent under a lock, so concurrent steps chain in call order.
- `Tool` returns the error of the tool unchanged. A failed publish never hides it. `TimeTool` also returns the answer and the error of the publish.

**The contract runner.** `sdk/go/contract_test.go` reads every `sdk/contract/*.json` file.
- `TestContract` runs each fake-mode case against an `httptest` server: 53 cases. No network leaves the machine.
- `TestContractLive` runs the live file when `SDK_LIVE_URL` is set: 10 cases.
- A case with `raiseErrors: false` means that the caller ignores the error. A failed call must then return a nil result, and the chain continues. This is owner decision 7 (the Go SDK always returns errors).
- The runner checks each error text and each log record of each case for the key.
- `TestMatch` proves the matcher itself.

**CI.** New job `go-sdk` in `.github/workflows/ci.yml`: `gofmt`, `go vet`, `go test -race` with an 80 percent coverage gate, and the live run (`start-service.sh` with `TestContractLive`). No other job changes.

**Database changes.** None. Java service: nothing.

**APIs.** No service API changes. The public Go API is above.

**Folders.**
- New: `sdk/go/` (`go.mod`, `agentpulse.go`, `run.go`, `errors.go`, `contract_test.go`, `agentpulse_test.go`, `example_test.go`, `README.md`).
- Changed: `.github/workflows/ci.yml`, `sdk/README.md`, `README.md`, `agents.md` (the CI jobs), `docs/architecture.md`, `docs/implementation-sync.md`, `docs/milestones/README.md`, `docs/CHANGELOG.md`.
- `sdk/contract/` and `sdk/python/` do not change.

**Tests.**
- `go test ./...` in `sdk/go` (Windows 11, Go 1.24.4, no C compiler, so without `-race`): 17 test functions. 16 pass and `TestContractLive` is skipped without `SDK_LIVE_URL`. `TestContract` has 53 cases, all pass. The coverage is 99.0 percent.
- 14 unit tests in `agentpulse_test.go` use a fake transport and an injected clock. They prove: the configuration checks and defaults, the caller's client (with a custom transport) without a redirect, the measured tool duration, the error of the tool given back when the publish fails, 40 concurrent steps chained in call order, no key in an error or a log record, `Retry-After`, the 300-character cut, `Fail`, an unknown step kind, a cancelled call and a timeout, empty and broken answers, and the ids.
- Live run on the owner's machine: `bash ../contract/start-service.sh go test -count=1 -v -run TestContractLive ./...` gives 10 cases, all pass.
- `gofmt -l .` gives no file and `go vet ./...` passes.
- A check by hand: with a fault put in the SDK (no parent id, or a wrong timeout text), `TestContract` fails (8 cases and 3 cases). Then the fault was removed.

**Decisions made in this phase (within the plan).**
- `Traces(ctx, limit)` sends the limit as given. `DefaultTraceLimit` (30) is the usual value. Thus the contract case with `limit: 0` sends 0.
- `RetryAfter` is a `time.Duration`. It is 0 when the header is absent or is not a whole number of seconds.
- `Telemetry.Confidence` is a pointer, because 0 is a real confidence (contract file 01 sends it). The other zero values are not sent.
- A tool call always sends `duration_ms`, also when it is 0.
- `TimeTool` and `Fail` are additions to the sketch of the plan. `TimeTool` gives the answer of a timed tool call to the contract. `Fail` is the Go form of the Python run that fails.
- A cancelled context gives the text `the call to AgentPulse was cancelled`. The contract does not pin this text.

**Not done in this phase.**
- `-race` did not run locally (no C compiler on the owner's machine). The CI job `go-sdk` runs it.
- The module is not published and has no tag. The tag format is `sdk/go/vX.Y.Z`.
- The `critical-invariant-guard` review is not recorded. This phase changes no pipeline code.

## Review checklist (44c)
- [ ] Every contract file passes in Go: 53 fake cases in `TestContract`, 10 live cases in `TestContractLive`.
- [ ] The `go-sdk` job is green, with coverage at or above 80 percent and `-race`.
- [ ] The service module is unchanged.
- [ ] `example_test.go` shows a run and a notification.
- [ ] The public API (`TimeTool`, `Fail`, `Traces` with an explicit limit, `RetryAfter` as a duration) is acceptable before a first tag.
