# Your first events

These examples run against the in-memory service from the [quickstart](quickstart.md), on `http://localhost:8080` with the key `dev-key`. With Docker Compose, use `local-dev-key`. Every route is listed in the [API reference](../api-reference.md).

## A GitHub webhook

A critical event is delivered at once; a star is held for the digest.

```bash
curl -X POST http://localhost:8080/webhooks/github \
  -H "X-GitHub-Event: security_advisory" -H "X-GitHub-Delivery: demo-1" \
  -H "Content-Type: application/json" \
  -d '{"repository":{"full_name":"acme/billing"}}'
```

Send it again with the same `X-GitHub-Delivery` and the answer is `200 {"status":"duplicate"}`: nothing is notified twice.

!!! note "Critical events never bend"
    A critical event (security alert, outage, failed payment) never touches AI, and is never merged, muted, delayed, budgeted or deferred. It is delivered to every configured channel. Only a rule makes an event critical: an agent cannot make its own event critical by calling it severe.

## One step of an AI agent run

```bash
curl -X POST http://localhost:8080/api/events \
  -H "X-API-Key: dev-key" -H "Content-Type: application/json" \
  -d '{"id":"run-1-002","traceId":"run-1","parentEventId":"run-1-001","agentName":"researcher",
       "eventType":"tool.call.failed","metadata":{"step_kind":"tool_call","tool_name":"search","attempt":1,"duration_ms":30000}}'
```

## Read runs and ask why

```bash
curl -H "X-API-Key: dev-key" http://localhost:8080/api/traces
curl -H "X-API-Key: dev-key" http://localhost:8080/api/traces/run-1
curl -H "X-API-Key: dev-key" http://localhost:8080/api/explain/run-1-002
```

## Page through events

The cursor stays stable while new events arrive.

```bash
curl -H "X-API-Key: dev-key" "http://localhost:8080/events?limit=20"
curl -H "X-API-Key: dev-key" "http://localhost:8080/events?limit=20&cursor=<nextCursor from the previous page>"
```

## A rule that alerts when an agent keeps retrying

Put it in `config/rules.yaml`, or send it to `POST /api/rules`:

```yaml
- name: agent-retries
  when:
    source: agent
    payloadMatch: [{field: metadata.attempt, op: gt, value: 3}]
  then: {attentionClass: standard, reason: an agent keeps retrying, channels: [slack]}
```

## The Python SDK

No install needed; see [sdk/python](../../sdk/python/README.md).

```python
from agentpulse import AgentPulse

pulse = AgentPulse("http://localhost:8080", api_key="dev-key", agent_name="researcher")
with pulse.run() as run:
    run.plan(tokens_in=500, tokens_out=80, cost_usd=0.004)
    with run.tool("web_search"):          # timed; an exception becomes a failed call
        results = search(query)
```

## Claude Desktop or Cursor (MCP)

Build the MCP server once with `go build -o bin/mcp-server ./cmd/mcp-server`, then add it to the client:

```json
{ "mcpServers": { "agentpulse": {
    "command": "/path/to/go-server/notification-service/bin/mcp-server",
    "env": { "AGENTPULSE_URL": "http://localhost:8080", "AGENTPULSE_API_KEY": "dev-key" } } } }
```

Claude Code and the MCP Inspector are covered in [deployment](../deployment.md#mcp-clients-built-in-milestone-31-checked-with-real-clients-in-slice-39d).

## A language model for digests and explanations

If the model fails, the service falls back to the built-in heuristic.

```bash
ATTENTION_PROVIDER=ollama OLLAMA_URL=http://localhost:11434 OLLAMA_MODEL=llama3.2 go run ./cmd/notification-service
curl -H "X-API-Key: dev-key" http://localhost:8080/api/attention/status
```
