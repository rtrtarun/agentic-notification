# Milestone 44: SDK foundation

Plan: [milestone-44-plan.md](milestone-44-plan.md) (approved 2026-12-05). Phases 44a to 44c, one PR each.

| Phase | Scope | Status |
|---|---|---|
| 44a | SDK test contract (`sdk/contract/`), Python as its reference runner, a live run against the real Go binary in CI, Python `notify()` | built, awaiting review |
| 44b | TypeScript SDK held to the contract | not started |
| 44c | Go SDK held to the contract | not started |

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
