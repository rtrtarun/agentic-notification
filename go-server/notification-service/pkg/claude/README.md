# claude

A minimal client for the Anthropic Messages API (`POST /v1/messages`), built on `net/http` with no SDK. `Client.Complete(ctx, system, user, wantJSON)` returns the reply text and implements `llm.Completer` for Attention Intelligence.

- Requires `ANTHROPIC_API_KEY`; the key is sent only as the `x-api-key` header.
- Defaults to `claude-haiku-5-5` (override with `ATTENTION_MODEL`).
- Errors carry the HTTP status only, never the response body.
- Each request has one shape: `max_tokens` is 600 and `thinking` is `{"type": "disabled"}`. It sends no `temperature`, `top_p`, `top_k` or `output_config`.
- The disabled-thinking setting is for Haiku 5.5. Some other models reject it with HTTP 400, for example `claude-opus-5-6` and `claude-sonnet-5-6`. With such a model, the heuristic answers each event.
- The client reads `text` blocks only. It ignores other blocks, for example `thinking`.
- The stop reasons `max_tokens` and `refusal` are errors, so the heuristic answers.
- The caller's context sets the deadline.

Tested against a fake server. It is not run against the live API yet. `live_test.go` (build tag `live`, `LIVE_ANTHROPIC_API_KEY`) is the check that the owner runs.
