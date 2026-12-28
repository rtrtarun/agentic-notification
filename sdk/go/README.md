# AgentPulse Go SDK

The Go SDK reports the steps of an AI agent's run to AgentPulse, and sends plain notifications. The steps of a run share one trace id. Each step names the step before it as its parent. Thus the Traces screen can show the run as a timeline with durations, tokens and cost.

- Module: `github.com/rtrtarun/agentic-notification/sdk/go`. Package: `agentpulse`.
- Version: `0.1.0` (`agentpulse.Version`). The SDK version is independent of the service version.
- Go 1.21 or later. Standard library only: the module has no requirements.
- The SDK passes every file of the [SDK test contract](../contract/README.md), against a fake server and against the real Go service.

The plan is [milestone-44-plan.md](../../docs/milestones/milestone-44-plan.md) (phase 44c). The record is [milestone-44.md](../../docs/milestones/milestone-44.md).

## Install

The module is not published yet. Until a tag exists, use a `replace` line that points to a copy of this repository:

```bash
go mod edit -require=github.com/rtrtarun/agentic-notification/sdk/go@v0.1.0
go mod edit -replace=github.com/rtrtarun/agentic-notification/sdk/go=../agentic-notification/sdk/go
```

After a release, `go get github.com/rtrtarun/agentic-notification/sdk/go@v0.1.0` works. The tags of this nested module have the form `sdk/go/vX.Y.Z`, for example `sdk/go/v0.1.0`. A tag without the `sdk/go/` prefix does not apply to this module.

## Report a run

```go
c, err := agentpulse.New(agentpulse.Config{
	BaseURL:   "https://agentpulse.example.com",
	APIKey:    os.Getenv("AGENTPULSE_API_KEY"),
	AgentName: "researcher",
	Timeout:   10 * time.Second, // the default
})
if err != nil {
	return err // the configuration is not correct
}
run := c.Run(agentpulse.RunOptions{}) // the trace id is run- and 12 hexadecimal digits

_, _ = run.Plan(ctx, agentpulse.Telemetry{TokensIn: 500, TokensOut: 80, CostUSD: 0.004})
err = run.Tool(ctx, "web_search", 1, func(ctx context.Context) error {
	return search(ctx, query) // timed; an error is reported as tool.call.failed
})
_, _ = run.Complete(ctx, agentpulse.Telemetry{})
```

| Call | Sends |
|---|---|
| `run.Plan(ctx, t)`, `run.Reflect(ctx, t)` | A plan step or a reflect step |
| `run.Tool(ctx, name, attempt, fn)` | `tool.call`, or `tool.call.failed` with the error and the duration. It returns the error of `fn` unchanged |
| `run.TimeTool(ctx, t, fn)` | The same as `Tool`, with more telemetry. It also returns the answer of the service and the error of the publish (`Published`) |
| `run.Retry(ctx, attempt, t)` | A retry step |
| `run.NeedsApproval(ctx, what, t)` | A step that waits for a person. `what` goes in `payload.request` |
| `run.Complete(ctx, t)` | The last step. A second call sends nothing and returns `nil, nil` |
| `run.Fail(ctx, cause)` | `agent.failed` with the text of `cause`. Then `Complete` sends nothing |
| `run.Event(ctx, agentpulse.Step{...})` | Any step: `EventType`, `StepKind`, `Severity`, `Payload` and telemetry |
| `c.Publish(ctx, agentpulse.Event{...})` | One event, as it is |
| `c.Traces(ctx, agentpulse.DefaultTraceLimit)`, `c.Trace(ctx, id)`, `c.Explain(ctx, eventID)` | Read a run, or ask why the service handled an event as it did |
| `c.Notify(ctx, agentpulse.Notification{...})` | One plain notification through `POST /notify` |

**Telemetry.** `agentpulse.Telemetry` has `ToolName`, `Attempt`, `DurationMs`, `TokensIn`, `TokensOut`, `CostUSD`, `Confidence` and `Error`. The SDK sends them in `metadata` as `tool_name`, `attempt`, `duration_ms`, `tokens_in`, `tokens_out`, `cost_usd`, `confidence` and `error`.
- A zero value is not sent.
- `Confidence` is a pointer, because 0 is a real confidence. Use `agentpulse.Float(0.8)`.
- The SDK cuts `Error` to 300 characters.

**The chain.** A `Run` is safe for concurrent use. The SDK gives each step its id (`<traceId>-001`, `-002`, ...) and its parent under a lock. Thus concurrent steps chain in call order. The chain continues after a step that failed: the next step names the failed step as its parent. The SDK does not send a failed step again under a new id.

## Send a notification

```go
ans, err := c.Notify(ctx, agentpulse.Notification{
	AgentName:       "deploy-bot",
	Title:           "Deploy finished",
	Message:         "All checks are green.",
	EmailRecipients: []string{"ops@example.com"}, // optional, as are the Slack and Teams lists
})
```

The answer `Status` is `accepted`. `Notification` has no SMS field: the service takes SMS numbers only from its own settings.

## Errors

Each call returns an `error`. The SDK never panics and never retries.

- When the service answered with a status that is not 2xx, the error is an `*agentpulse.Error` with `Status`, `RetryAfter` and `Message`.
- When no HTTP answer came, the error is an `*agentpulse.Error` with `Status` 0. `errors.Is(err, context.DeadlineExceeded)` and `errors.Is(err, context.Canceled)` work on it.
- An unknown step kind gives `agentpulse.ErrUnknownStepKind` before anything is sent. It is an argument error, not an `*agentpulse.Error`.
- On an error, the result is nil.

```go
_, err := run.Plan(ctx, agentpulse.Telemetry{})
var apiErr *agentpulse.Error
if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
	// 429 or 503: wait, then send the same step again if you want to.
}
```

The texts are the same in every SDK:

| Answer | `Status` | Message |
|---|---|---|
| 401 | 401 | `the API key was rejected` |
| Another 4xx, or a 3xx | The status | The service's `error` text, cut to 300 characters, then `(status N)`. Without a text: `request refused (status N)` |
| 5xx | The status | `AgentPulse had a problem (status N)` |
| No service | 0 | `AgentPulse could not be reached` |
| Too slow | 0 | `AgentPulse did not answer in time` |
| A 2xx that is not JSON | 0 | `AgentPulse answered with something that is not JSON` |
| The caller cancelled the context | 0 | `the call to AgentPulse was cancelled` |

`RetryAfter` is the value of `Retry-After` in whole seconds (sent with 429 and 503). It is 0 when the header is absent, is an HTTP date, or is `0`.

**Reporting never breaks the agent.** Each request has a time limit (`Config.Timeout`, default 10 seconds). The context of the call can make it shorter. Ignore the error to go on: the run continues. This is the Go form of the `raiseErrors: false` mode of the other SDKs.

**Logging.** By default the SDK writes no log. Set `Config.Logger` (a `*slog.Logger`) to get one warning for each failed call, with the keys `call`, `status` and `error`.

## Security

- The SDK sends the key only in the `X-API-Key` header, and only to `Config.BaseURL`.
- The SDK does not follow redirects. A 3xx answer is an error with its status.
- The key is never in an error text or in a log record.
- The SDK never uses `http.DefaultClient`. Without `Config.HTTPClient`, it makes its own client with the time limit. With `Config.HTTPClient`, it uses a copy that does not follow redirects. Your client does not change.
- Each request has `User-Agent: agentpulse-go/0.1.0` (`agentpulse.UserAgent`).

**Severity is data, not a decision.** `Severity: "critical"` does not make an event critical. Only the rules of the service do that. The SDK sends `Severity` unchanged and never sets an attention class.

## Tests

```bash
cd sdk/go
gofmt -l . && go vet ./... && go test -race -cover ./...   # -race needs cgo; without a C compiler, leave it out
bash ../contract/start-service.sh go test -count=1 -v -run TestContractLive ./...
```

- `contract_test.go` is the Go runner of the SDK contract. `TestContract` runs each fake-mode case against an `httptest` server. `TestContractLive` runs the live file when `SDK_LIVE_URL` is set. `start-service.sh` builds and starts the real Go service, and sets `SDK_LIVE_URL`.
- `agentpulse_test.go` holds the unit tests. They use a fake transport (no network) and an injected clock.
- `example_test.go` shows a run and a notification.
- The CI job `go-sdk` runs `gofmt`, `go vet`, `go test -race` with an 80 percent coverage gate, and the live run.
