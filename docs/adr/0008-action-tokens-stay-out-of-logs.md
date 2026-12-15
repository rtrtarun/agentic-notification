# 0008. Action link tokens stay out of logs, metrics, spans and the database

Status: accepted (milestone 40b-3).

## Context

An action link lets a person act on a notification with one selection, with no sign-in. The token in the link is the authority, so it is a secret. URLs often go to access logs, metrics labels, traces and error messages.

## Decision

- The token is `v1.<claims>.<mac>`: HMAC SHA-256 with `ACTIONS_SIGNING_SECRET`. The service checks the signature in constant time before it reads the claims.
- The route label, the span name and the access-log path are always `/v1/actions/{token}`.
- The database stores only SHA-256 of a used token (`action_tokens_used`).
- `GET` changes nothing. `POST` needs a CSRF value made from the token.
- One transaction marks the token used, queues the callback and records the feedback signal.
- Jobs never hold a link. The dispatcher adds links at send time.

## Consequences

- A link scanner or a preview cannot act.
- A replay shows "already done" and writes nothing.
- A change of `ACTIONS_SIGNING_SECRET` makes all open links invalid.
- The claims are signed, not encrypted. A person with the link can read the tenant and user ids.
- Evidence: `TestActionsNeverLeakTheTokenInLogsMetricsOrSpans`, `TestRouteLabelAndLogPathForActions`, `TestCSRFIsBoundToTheToken`, `TestActIsNotReadyWithoutCallbacksAndLeavesTheTokenUsable`.
