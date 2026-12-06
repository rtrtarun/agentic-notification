# appnotify

The application service behind `POST /v1/notify` (milestone 40a-4c): an app backend such as Taskify sends one notification for one person and it goes through the attention pipeline. `Service.Submit` validates the request, builds the event, serialises requests for the same idempotency key inside the process and calls `Pipeline.Handle`. It decides nothing itself: rules, preferences, the budget and delivery are the pipeline's (`pkg/pipeline/tenant.go`).

| Piece | What it does |
|---|---|
| `Request` | The wire body: `tenantId`, `userId`, `idempotencyKey`, `source`, `eventType`, `title`, `body`, `channels`, `priorityHint`, `payload` |
| `Submit` | Validate, build, lock the key, `Handle`; a repeat is a duplicate that carries the first request's stored class and status |
| `ValidationError` | Names the field, never repeats the value (a title, body or id may be personal). `IsInvalid` is what the handler turns into 400 |
| `keylock.go` | One lock per event id; a waiter gives up when its context ends; entries are removed when unused |

## Field rules

Nothing is trimmed or rewritten: a value is accepted as sent or refused, and the first bad field is named.

| Field | Rule |
|---|---|
| `tenantId` | required; `tenant.ValidateExternal` (never `default`, any letter case) |
| `userId` | required; `tenant.ValidateUserID` |
| `idempotencyKey` | required; 1 to 320 printable ASCII characters |
| `source` | optional, default `taskify`; `^[a-z0-9][a-z0-9_.-]{0,49}$` |
| `eventType` | required; `^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$` |
| `title` | required, at most 500 characters, **one line**: a control character, line break or U+2028/2029 is refused, not rewritten |
| `body` | required, at most 20000 characters |
| `channels` | optional; if present a non-empty set of `slack`, `email`, `in_app`, `webhook`, `digest`, no repeats. Only narrows non-critical delivery; a critical event ignores it |
| `priorityHint` | optional (an empty string is accepted, as Taskify always sends the field): `critical`, `high`, `medium`, `low`. Copied into the payload as an input rules may match, **never a verdict** |
| `payload` | optional object (or `null`); `bypassDigest`, if present, must be a boolean; `actionUrls` and `actionLabels` are checked by `actions.ValidatePayload` (milestone 40b-4): known action keys only, the id each action needs, an https `view` and one-line labels, with no `` or `
` in `view` or a label |

## Idempotency

`id = tenant.EventID(tenantId, idempotencyKey)`, backed by the unique id of `events`. The first request wins: a repeat, even with a different body, delivers nothing and answers with the stored `attentionClass` and `decisionStatus` (read through `event.TenantDecisionReader`, which filters by tenant). Concurrent repeats in one process queue behind the key lock. Two replicas can still overlap on one key (open question 7 in `implementation-sync.md`); a repeat whose first event is not yet visible is `ErrNotVisibleYet`, answered 503.

## Errors

A validation problem is a `*ValidationError` (or wraps `tenant.ErrInvalid`): 400. Everything else (a store failure, a failed inline email of a critical event, a waiter whose context ended) is a plain error: 503 with `Retry-After: 5`. Nothing here returns 500 or 429.
