# AgentPulse Python helper

Reports the steps of an AI agent's run to AgentPulse, chained with `trace_id` and `parent_event_id`, so the Traces screen can draw the run as a timeline with durations, tokens and cost. Standard library only: copy `agentpulse.py` next to your agent, or add this folder to `PYTHONPATH`. Written for Python 3.8 or later; tested on 3.13 locally and 3.12 in CI.

```python
from agentpulse import AgentPulse

pulse = AgentPulse("https://agentpulse.example.com", api_key="...", agent_name="researcher")
with pulse.run() as run:
    run.plan(tokens_in=500, tokens_out=80, cost_usd=0.004)
    with run.tool("web_search") as call:      # timed; a raised error is reported as a failed call
        results = search(query)
    run.reflect()
# leaving the block completes the run, or reports agent.failed if it raised
```

| Call | Publishes |
|---|---|
| `run.plan(...)`, `run.reflect(...)` | A plan or reflect step |
| `with run.tool(name, attempt=1)` | `tool.call`, or `tool.call.failed` with the error and the duration |
| `run.retry(attempt, tool_name=...)` | A retry step |
| `run.needs_approval(what)` | A human-approval step; the Traces screen shows the run as waiting |
| `run.complete()` | The final step (once) |
| `run.event(type, step_kind, severity=, payload=, **telemetry)` | Any step |
| `pulse.traces()`, `pulse.trace(id)`, `pulse.explain(event_id)` | Read a run back, or ask why an event was handled as it was |
| `pulse.notify(agent_name, title, message, email_recipients=, slack_webhook_urls=, teams_webhook_urls=)` | One plain notification through `POST /notify` (added in 44a). It has no SMS argument: the service takes SMS numbers only from its own settings |

Telemetry keys the platform reads: `tool_name`, `attempt`, `duration_ms`, `tokens_in`, `tokens_out`, `cost_usd`, `confidence` (0 to 1).

**Reporting never breaks your agent.** By default a failure to reach the service is logged (logger `agentpulse`) and the call returns `None`; pass `raise_errors=True` to get an `AgentPulseError` with the HTTP status. The chain continues after a step that could not be sent. The API key is sent only as the `X-API-Key` header and is never logged or included in an error.

**Errors (since 44a).**
- `AgentPulseError.status` is the HTTP status, or `None` when no answer came.
- `AgentPulseError.retry_after` is the number of seconds in `Retry-After` (sent with 429 and 503), or `None`.
- The SDK does not retry. Wait `retry_after` seconds, then call again with the same step if you want to.
- The SDK does not follow redirects. A 3xx answer is an error with its status. Thus the key goes only to `base_url`.
- The texts: `the API key was rejected` (401), the service's own text for other 4xx answers (cut to 300 characters), `AgentPulse had a problem` (5xx), `AgentPulse could not be reached`, `AgentPulse did not answer in time` and `... not JSON`.

**Identity.** Each request has the header `User-Agent: agentpulse-python/<version>` (`agentpulse.USER_AGENT`). The version is `1.1.0`.

**Severity is data, not a verdict.** `severity="critical"` does not make an event critical; only the platform's rules do.

Try it against a local service:

```bash
AGENTPULSE_URL=http://localhost:8080 AGENTPULSE_API_KEY=dev-key python example.py
python -m unittest        # the tests and the SDK contract; no service needed
```

**The SDK contract.** `test_contract.py` replays every file in [../contract](../contract/README.md). It is the reference runner for the other SDKs. The live file runs only when `SDK_LIVE_URL` is set. This command builds and starts the real Go service, runs the live file and stops the service (it needs Go, bash and curl):

```bash
bash ../contract/start-service.sh python -m unittest -v test_contract.LiveContractTests
```

See [docs/milestones/milestone-31.md](../../docs/archived/milestones/milestone-31.md) for the API this uses and [docs/milestones/milestone-33.md](../../docs/archived/milestones/milestone-33.md) for what was verified.
