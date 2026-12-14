# App integration guide

For developers of an app (such as Taskify) that sends its people's notifications through this service. You decide **what happened and to whom**; this service decides **whether, when, where and how** to interrupt that person. The service sits above delivery: it never replaces your own screens, it only protects people's attention.

This guide covers what is built today: the `/v1` API of milestone 40, slices 40a (contacts, rules, preferences, notify), 40b-1 (feedback), 40b-2 (callback registration), 40b-3 (the click flow) and 40b-4 (action links in email) and 40d-1 (the in-app feed). Everything else is listed under [Coming next](#coming-next) and is **not available yet**. The HTTP behaviour described here is pinned by the contract files `docs/contract/19` to `24` and `27` ([contract/README.md](contract/README.md)); the service is Go only (the Java service does not serve `/v1`).

## Contents
1. [Base URL and authentication](#1-base-url-and-authentication)
2. [Ids](#2-ids)
3. [Quick start](#3-quick-start)
4. [Contacts](#4-contacts)
5. [Rules](#5-rules)
6. [Notify](#6-notify)
7. [Preferences](#7-preferences)
8. [Feedback](#8-feedback)
9. [Callbacks](#9-callbacks)
10. [What is guaranteed for critical events](#10-what-is-guaranteed-for-critical-events)
11. [Errors and retries](#11-errors-and-retries)
12. [Digests](#12-digests)
13. [Learning suggestions](#13-learning-suggestions)
14. [In-app feed](#14-in-app-feed)
15. [Coming next](#coming-next)

## 1. Base URL and authentication

The base URL is wherever the service runs (`http://localhost:8080` with `docker compose up`). Every `/v1/` call is made by your **backend**, never a browser, with the service's API key in either header:

```text
Authorization: Bearer <api key>
X-API-Key: <api key>
```

- The key is the service's `API_KEY` setting (`local-dev-key` in Compose, a secret you are given in production). One key serves every tenant for now; per-tenant keys are planned (milestone 50).
- A missing, wrong or differently-schemed key (for example `Authorization: Basic ...`) is `401 {"error":"missing or invalid api key"}`. A signed-in console session does **not** count: `/v1` is for services only.
- `GET /healthz` needs no key and answers like `/health`; use it for your readiness check.
- Send JSON with `Content-Type: application/json`. A body larger than the service's limit (1 MiB by default) is `413`. Bodies are decoded strictly: an unknown field is `400`, so a misspelt name never silently does nothing.

The examples below use these shell variables:

```bash
BASE=http://localhost:8080
KEY=local-dev-key
AUTH="Authorization: Bearer $KEY"
JSON="Content-Type: application/json"
```

## 2. Ids

You choose the ids; the service never rewrites them. A value is accepted exactly as sent or refused: it is **never trimmed or case-folded**, so `Acme` and `acme` are two tenants.

| Id | Rule |
|---|---|
| `tenantId` | 1 to 64 characters of letters, digits, `.`, `_` or `-`, starting with a letter or digit. **`default` is reserved**: it is refused on every `/v1` endpoint in any letter case (`default`, `Default`, `DEFAULT`, `dEfAuLt`), because it is the service's own console workspace. Use one tenant per customer workspace of your app (for example `taskify-prod` or one per organisation). |
| `userId` | 1 to 128 characters of letters, digits, `.`, `_`, `:`, `@` or `-`, starting with a letter or digit. Use your own stable user id, not an email address. |
| `idempotencyKey` | 1 to 320 printable ASCII characters. See [Notify](#6-notify). |
| Rule `name` | Your label; unique inside a tenant. |

An object that belongs to another tenant answers `404`, the same as one that does not exist, so a tenant cannot learn what another has.

## 3. Quick start

Register a person's contact, a rule that makes blocked tasks critical, and send two notifications.

```bash
# 1. How to reach Asha (the contact is looked up when an email is sent; it is not copied into jobs)
curl -s -X PUT "$BASE/v1/tenants/acme/users/u1/contact" -H "$AUTH" -H "$JSON" \
  -d '{"email":"asha@example.com","slackUserId":"U0123ABCD"}'

# 2. A rule: a P1 task is critical
curl -s -X POST "$BASE/v1/rules" -H "$AUTH" -H "$JSON" -d '{
  "tenantId":"acme","name":"p1-is-critical","attentionClass":"critical",
  "matchAny":[{"payloadMatch":{"priority":"p1_critical"}}]}'

# 3. An ordinary notification
curl -s -i -X POST "$BASE/v1/notify" -H "$AUTH" -H "$JSON" -d '{
  "tenantId":"acme","userId":"u1","idempotencyKey":"assign-task-42-v1",
  "eventType":"task.assigned","title":"Ben assigned you Fix login","body":"Due Friday",
  "payload":{"taskId":"task-42","priority":"p3_medium"}}'
# HTTP/1.1 202 Accepted   {"id":"n-...","duplicate":false,"attentionClass":"standard","decisionStatus":"sent"}

# 4. A critical one (the rule above matches the payload)
curl -s -X POST "$BASE/v1/notify" -H "$AUTH" -H "$JSON" -d '{
  "tenantId":"acme","userId":"u1","idempotencyKey":"blocked-task-43-v1",
  "eventType":"task.escalated","title":"Prod deploy is blocked","body":"Needs a decision now",
  "payload":{"taskId":"task-43","priority":"p1_critical"}}'
# {"id":"n-...","duplicate":false,"attentionClass":"critical","decisionStatus":"sent"}
```

`decisionStatus` is `sent` in these examples because no email provider is configured on a plain local service; the person is told in-app only. With email configured, the standard one would be `queued`.

## 4. Contacts

Where a person can be reached. `PUT /v1/tenants/{tenantId}/users/{userId}/contact` **replaces** the whole contact.

| Field | Rule |
|---|---|
| `email` | A plain address (`asha@example.com`); a display name such as `Asha <asha@example.com>` is refused |
| `slackUserId` | Upper case, as Slack writes it, for example `U0123ABCD` |
| `phone` | International format with `+`, for example `+919876543210` |

| Request | Answer |
|---|---|
| `PUT` with a body | `200` with the stored contact. A field that is `null` or missing is **cleared**; a body with every field empty deletes the contact. An identical repeat is `200`. |
| `GET` | `200` with the contact (`null` for an empty field), or `404 {"error":"contact not found"}` |
| `DELETE` | `204`, also when there was none |
| A bad value, bad id, `default` or invalid JSON | `400`; the error names the field and never repeats the value (a contact is personal data) |

Contact addresses are never logged and are read when a message is sent. A person with no contact still gets in-app delivery.

## 5. Rules

A rule tells the service how to treat a kind of event for your tenant. Rules are optional: with none, every event is `standard`.

```json
{
  "tenantId": "acme",
  "name": "p1-is-critical",
  "attentionClass": "critical",
  "matchAny": [
    { "payloadMatch": { "priority": "p1_critical" } },
    { "eventTypes": ["task.escalated"], "payloadMatch": { "workspaceId": "ws-1" } }
  ],
  "channels": ["slack", "email", "in_app"],
  "bypassDigest": true
}
```

| Field | Meaning |
|---|---|
| `matchAny` | Required. The rule applies when **any** entry matches. An entry matches when the event type is one of `eventTypes` (`*` wildcards allowed) **and** every `payloadMatch` field equals the payload value exactly (text keeps its case, `"3"` is not `3`). An entry may have either part or both. |
| `attentionClass` | Optional: `critical`, `standard` or `background`. Without it the rule only chooses channels and the event stays `standard`. |
| `channels` | Optional: narrows where a matching **non-critical** event may go (`slack`, `email`, `in_app`, `webhook`, `digest`). |
| `bypassDigest` | Optional: keeps a matching event out of the digest. It never makes an event critical. |

How rules are applied:

1. **Order.** The service's own locked critical rules (workspace rules for security alerts and outages) run first, then your tenant's rules **in creation order**. The first rule that matches decides; no other workspace rule applies to your events.
2. **A critical rule needs a real condition.** A `critical` rule whose entry has no `payloadMatch` and no event type (or only wildcard event types such as `*`) is refused with `400`, because it would make everything critical.
3. **Channel narrowing** (`channels`) applies to non-critical events. A critical event ignores it and is always delivered.
4. **`bypassDigest`** lifts a `background` event to `standard`; it never makes an event critical, and a person's mute still wins over it for non-critical events.

| Request | Answer |
|---|---|
| `POST /v1/rules` | `201 {"id":"tr-..."}`. Sending the **same rule again** (same name and content) is `201` with the **same id**, so you can register your defaults on every start. The same name with different content is `409`. |
| `GET /v1/rules?tenantId=acme` | `200 {"rules":[...]}` in evaluation order, `[]` when none |
| `DELETE /v1/rules/{id}?tenantId=acme` | `204`. Another tenant's rule and an unknown id are both `404`. |
| Missing or reserved tenant, missing name or `matchAny`, an unknown key, a critical rule with no condition | `400` naming the field |

Tenant rules never appear in the console and never change how the service's own workspace events are handled.

## 6. Notify

`POST /v1/notify` sends one notification for **one person**.

```json
{
  "tenantId": "acme",
  "userId": "u1",
  "idempotencyKey": "assign-task-42-v1",
  "source": "taskify",
  "eventType": "task.assigned",
  "title": "Ben assigned you Fix login",
  "body": "Due Friday",
  "channels": ["in_app", "email"],
  "priorityHint": "medium",
  "payload": { "taskId": "task-42", "priority": "p3_medium", "bypassDigest": false }
}
```

| Field | Rule |
|---|---|
| `tenantId`, `userId` | Required, as in [Ids](#2-ids) |
| `idempotencyKey` | Required. **Unique per tenant**, not per person: the notification's id is derived from the tenant and the key. Build it from the thing that happened (`assign-task-42-v1`), so a retry sends the same key. |
| `source` | Optional, default `taskify`: lower case letters, digits, `_`, `.`, `-` (1 to 50) |
| `eventType` | Required: letters, digits, `_`, `.`, `-` (1 to 100), starting with a letter or digit. Rules match on it. |
| `title` | Required, at most 500 characters, **one line**: a line break or other control character is refused, not rewritten |
| `body` | Required, at most 20000 characters |
| `channels` | Optional, a non-empty list without repeats of `slack`, `email`, `in_app`, `webhook`, `digest`. It only narrows non-critical delivery; a critical event ignores it. |
| `priorityHint` | Optional: `critical`, `high`, `medium`, `low` (an empty string is accepted). It is an input your rules may match; it **never decides**: a hint of `critical` does not make an event critical. |
| `payload` | Optional JSON object your rules match on. `payload.bypassDigest`, if present, must be a boolean. `payload.actionUrls` and `payload.actionLabels`, if present, are checked as in [Action links](#action-links-in-email). |

### Answers

| Status | Body | Meaning |
|---|---|---|
| `202` | `{"id","duplicate":false,"attentionClass","decisionStatus"}` | Accepted and decided |
| `200` | `{"id","duplicate":true,"attentionClass","decisionStatus"}` | The key was seen before. Nothing was sent again; the answer carries the **first** request's stored class and status, even if this body differs |
| `400` | `{"error":"title: ..."}` | The body is invalid; the error names the field and never repeats its value |
| `401` | | Key missing or wrong |
| `413` | | Body too large |
| `503` | `{"error":"temporarily unavailable, retry"}` with `Retry-After: 5` | Retry with the same key ([Errors and retries](#11-errors-and-retries)) |

`attentionClass` is `critical`, `standard` or `background`. `decisionStatus` says what the service did:

| `decisionStatus` | Meaning today |
|---|---|
| `sent` | Delivered: a critical event is emailed at once to the person's own address (when email is configured and they have one) and is in their in-app feed; a standard event with no email possible is in-app only |
| `queued` | An email job is waiting for the dispatcher |
| `delayed` | The person's quiet hours cover now; the email waits for the window to end |
| `digest` | **Held** for a digest: a background event, a rule or request that allows only `digest`, or an event the person muted. Not interrupted now |
| `budget_exceeded` | The person's hourly budget of interruptions is used; held |
| `merged` | Merged into a similar earlier event |

"Held" means the person is not interrupted by email now. Held items are kept and will be visible in the in-app feed ([Digests](#12-digests)).

Which channels deliver to people today: **email** (needs an email provider on the service and an address from [Contacts](#4-contacts)), **slack** (a direct message from the service's one Slack bot; see [Slack direct messages](#slack-direct-messages)) and the **in-app** flag. `webhook` is accepted so a request naming it is not refused, but it is not delivered to app users. The service never sends an app user's notification to the service's own workspace channels.

### Slack direct messages

A person gets a Slack direct message when all of these hold: the operator set `SLACK_BOT_TOKEN` (a bot token with the `chat:write` scope; without it Slack DMs are off and nothing else changes), the person's [contact](#4-contacts) has a `slackUserId`, and `slack` is allowed for the notification (it is when you name no `channels` and no rule narrows them; `channels: ["email"]` or a rule with `channels: ["in_app","email"]` leaves it out).

- **The user id.** `slackUserId` is the person's Slack member id (`U0123ABCD`, from their profile, "Copy member ID"). It must belong to the one Slack workspace the bot is installed in; an id from another workspace fails with `channel_not_found` and is not retried. The service does not look people up by email (planned in milestone 47). The id is read when the message is sent, never stored in a queued job.
- **What arrives.** The title in bold, then the body, from the service's bot. Each action in `payload.actionUrls` is a button: the same link (and token) as in the email, `view` being your own https URL. A button opens the confirmation page; pressing the button there is the click. Link previews are off.
- **Timing.** A standard notification is queued for email and Slack together (one budget count, the same quiet hours) and retried: a Slack rate limit or outage is retried with backoff, a permanent error (`invalid_auth`, `account_inactive`, `token_revoked`, `user_not_found`, ...) kills only the Slack job. A **critical** notification is emailed at once as before, and the Slack message follows in the background; if Slack is slow or down your request is not delayed or failed and the message is not retried. Held, muted and digest items send no Slack message.
- **Not in the console.** Tenant Slack messages do not appear in `/api/channels` or `/api/deliveries`.
- **Trust model.** All apps (tenants) share the operator's one bot and one Slack workspace, and `slackUserId` is not verified: an app can name any member of that workspace and the bot will message them the text and buttons the app chose. That is fine when you run the service for your own apps; a hosted multi-tenant service needs a bot per tenant (milestone 50).
- **Limits to know.** A revoked or invalid bot token kills every pending Slack job (they are not retried after the operator fixes it). A burst of Slack rate limits uses up attempts like any retry, so some standard messages can die after the attempt limit. `*`, `_` and backticks in a title are not escaped (they format the text); `&`, `<` and `>` are, so `@channel` and links in your text stay plain. For a critical notification the decision reason may say "in-app only" even when a Slack message is also sent.

### Action links in email

Put the actions you offer in `payload.actionUrls`, and an email for that notification carries one link line per action, so the person can act without opening your app. Optional `payload.actionLabels` changes a link's text.

```json
"payload": {
  "taskId": "task-42",
  "actionUrls": { "complete": "https://taskify.example.com/api/tasks/task-42/complete", "snooze_2h": "x", "view": "https://taskify.example.com/t/task-42" },
  "actionLabels": { "complete": "Finish it" }
}
```

The email body then ends with:

```text
Actions
Finish it: https://actions.example.com/v1/actions/v1.eyJ0Ijoi...
Snooze 2h: https://actions.example.com/v1/actions/v1.eyJ0Ijoi...
View: https://taskify.example.com/t/task-42
```

| Key | Default text | Needs in `payload` | What a click does |
|---|---|---|---|
| `complete` | Mark done | `taskId` | callback `complete`, feedback `acted` |
| `snooze_2h` | Snooze 2h | `taskId` | callback `snooze` with `duration: "2h"`, feedback `snoozed` |
| `approve`, `reject` | Approve, Reject | `jobId` | callback `approve` or `reject`, feedback `acted` |
| `unblock` | Unblock and set In Progress | `taskId` | callback `unblock`, feedback `acted` |
| `view` | View | nothing | none: your own https link, shown as written |

How it behaves:

- **The values of `complete`, `snooze_2h`, `approve`, `reject` and `unblock` are ignored.** The service replaces them with its own signed link. Send any string. Only `view` is your URL, and it must be `https`, at most 2048 characters, with no spaces or line breaks.
- **Refused with `400` (the error names the field, never the value), so a typo is found at once:** a key that is not in the table (`actionUrls.acknowledge: is not a known action`; there is no fail-quiet mode, so fix the client), a missing id (`payload.taskId: is required for actionUrls.complete`), an id that is not a string of 1 to 128 characters, a `view` that breaks the rule above, and an `actionLabels` key that is not in the table or a label that is not 1 to 40 printable characters on one line. A line break or other control character in `view` or a label is refused so that no one can split or add a line of the plain-text email. The check runs before any rule, like every other field check, so a refused notification is never stored and the same key can be sent again once fixed.
- **Email is plain text.** The links are lines of the text body; Slack gets buttons ([Slack direct messages](#slack-direct-messages)); feed actions come later (40d-1). Novu gets the same text body and no structured actions. A link whose line would pass 998 characters (a very long `view`) is left out of the email.
- **Delivered notifications only.** A notification held for a digest, muted or merged has no message, so no links.
- **One token per action per notification**, the same in every message, valid for 7 days from the notification's stored time and **single use**: after a click the link answers "already done". The link opens a confirmation page (`GET` changes nothing, so mail scanners cannot act); the person presses a button (`POST`), and then one signed [callback](#9-callbacks) reaches you and one feedback signal is recorded.
- **Needs the operator's settings.** Links appear only when the service has `ACTIONS_PUBLIC_BASE_URL` and `ACTIONS_SIGNING_SECRET`. Without them the email goes out exactly as before, with no links. A click needs `ACTIONS_CALLBACK_SECRET` and your tenant's callback URL; without them the page says the action is not ready and the link still works later.
- **Critical events.** A critical notification is still emailed at once to that person, with its links when they are configured. Making links is pure computation with no lookups and can never delay or fail that email: if a link cannot be made, the email goes out without it.
- The link is a secret: anyone who has the email can act as the person, once. It is never logged by the service.

## 7. Preferences

A person's own quiet hours and mutes: `PUT`, `GET` or `DELETE /v1/tenants/{tenantId}/users/{userId}/preferences`.

```bash
curl -s -X PUT "$BASE/v1/tenants/acme/users/u1/preferences" -H "$AUTH" -H "$JSON" -d '{
  "quietHours":{"start":"22:00","end":"07:00","timezone":"Asia/Kolkata"},
  "mutedEventTypes":["task.commented","digest.*"]}'
```

| Field | Rule |
|---|---|
| `quietHours` | `start` and `end` as `HH:MM` (24 hour, must differ, may cross midnight) and an IANA `timezone` such as `Asia/Kolkata` or `UTC` (`Local` is refused). `null` turns it off. |
| `mutedEventTypes` | Up to 50 patterns, each 1 to 100 characters (`task.commented`, `task.*`, `*`), case-sensitive, no repeats |

`PUT` replaces the whole object (a missing or `null` field is cleared; nothing set deletes it) and answers `200` with the stored value; `GET` answers `200` or `404`; `DELETE` is `204` also when there was none. Invalid values are `400` naming the field.

What they do: a **muted** event type is held (`decisionStatus: digest`, class `background`); a `standard` event during quiet hours is `delayed` until the window ends; a `background` event is never delayed. In-app delivery is not affected by quiet hours. **A critical event is never muted or delayed**, even with `mutedEventTypes: ["*"]`. Feedback with signal `muted` does not write a mute: if you want one, call this endpoint.

## 8. Feedback

`POST /v1/feedback` tells the service what a person did with a notification, so it can learn what is worth an interruption. It only records the signal; it never changes routing, and a critical notification is never touched.

```bash
curl -s -X POST "$BASE/v1/feedback" -H "$AUTH" -H "$JSON" -d '{
  "tenantId":"acme","userId":"u1","notificationId":"n-9f3e...","signal":"opened",
  "idempotencyKey":"opened-n-9f3e-u1"}'
# 202 {"status":"recorded"}
```

| Field | Rule |
|---|---|
| `tenantId`, `userId` | Required |
| `notificationId` | The `id` from `/v1/notify`. Looked up for this tenant **and this person**; another tenant's or another person's id is `404 {"error":"notification not found"}`, like an unknown id |
| `taskId` | Your task id (at most 128 printable characters). Needed when you have no `notificationId`: the person's latest notification whose `payload.taskId` equals it is used; with none, the signal is kept unattributed |
| `signal` | `opened`, `acted`, `dismissed`, `snoozed` or `muted` |
| `snoozeDuration` | Required for `snoozed` and refused for the others: a number and a unit, `30m`, `2h` or `1d` (1 to 4 digits, not starting with 0) |
| `reason` | Optional, at most 1000 characters |
| `idempotencyKey` | Optional but **recommended**: a retry with the same key is `202` and changes nothing; the first body wins |

One of `notificationId` or `taskId` is required. Answers: `202`, `400` (names the field), `401`, `404`, `405`.

### Feedback analytics

`GET /v1/analytics/feedback?tenantId=acme&since=2026-11-01T00:00:00Z` answers how your notifications performed: for one tenant, by event type and label, how many were delivered and how many drew each signal. It only reads; it changes no notification and no decision, and a critical notification is counted like any other.

```bash
curl -s "$BASE/v1/analytics/feedback?tenantId=acme&since=2026-11-01T00:00:00Z" -H "$AUTH"
# 200 {"tenantId":"acme","since":"2026-11-01T00:00:00Z","groups":[
#   {"eventType":"task.assigned","label":"backend","delivered":12,"acted":5,"dismissed":2,"muted":0,"snoozed":1,"users":4}],
#   "truncated":false}
```

| Query parameter | Rule |
|---|---|
| `tenantId` | Required; never `default` in any letter case |
| `since` | Optional RFC 3339 time, default 30 days ago. Not in the future and at most 366 days back |

Definitions (the same on every deployment, memory or PostgreSQL):

- **Population:** your notifications stored at or after `since`. The time is the notification's, not the feedback's: a signal that arrives later still counts for its notification, and a signal about a notification older than `since` does not count.
- **Rows:** one per event type and per string in `payload.labels`. A notification with two labels counts in both rows; a repeated label in one notification counts once. With no `labels`, an empty list, a value that is not a list (a string, a number, an object) or no string items, it counts once under `"label": null`. Non-string items in the list are ignored.
- **`delivered`:** notifications whose decision is `sent` or `queued`. Held for a digest, muted, delayed and merged notifications do not count as delivered (tenant digests do not exist yet, so a held item is not delivered for now).
- **`acted`, `dismissed`, `muted`, `snoozed`:** notifications in the row with at least one such signal, so repeats, and several people signalling the same notification, count once. `opened` is not one of the counts. Feedback that is not tied to a notification (a `taskId` with no match) is not counted.
- **`users`:** distinct recipients of the notifications in the row.
- Rows are sorted by `eventType`, then `label` (`null` first, then bytewise: `Zeta` before `alpha`), at most 1000; beyond that `truncated` is `true`. `groups` is `[]` when there is nothing.

| Status | When |
|---|---|
| 200 | The report |
| 400 | `tenantId` missing, invalid or `default`; `since` malformed (not RFC 3339), in the future or more than 366 days back. The message names the field and never repeats the value |
| 401 | No key, wrong key, or a signed-in session |
| 405 | Not `GET` (with `Allow: GET`) |
| 500 | The query failed |

Another tenant's and the console's notifications are never counted. The tenant and person ids are not logged, and the metric label and span name are the collection `/v1/analytics`.

## 9. Callbacks

You can register one HTTPS URL per tenant that the service calls back (called when a person clicks an [action link](#action-links-in-email)).

```bash
curl -s -X PUT "$BASE/v1/tenants/acme/callback" -H "$AUTH" -H "$JSON" \
  -d '{"url":"https://taskify.example.com/api/v1/webhooks/agentpulse"}'
# 200 {"url":"https://taskify.example.com/api/v1/webhooks/agentpulse","updatedAt":"..."}
```

- The URL must be `https`, at most 2048 characters, have no user info or fragment, and its **host must be on the service's allow-list** (`ACTIONS_CALLBACK_ALLOWED_HOSTS`, set by whoever runs the service; an empty list refuses every URL). Ask the operator to add your host. A refusal is `400` naming the problem and never repeating the URL.
- `GET` answers `200 {"url","updatedAt"}` or `404 {"error":"callback not set"}`; `DELETE` is `204` also when there was none.
- Do not put a credential in the URL path or query; use the signature below.

### Verifying a callback (for when they arrive)

Every callback is a `POST` with a JSON body and these headers: `X-AgentPulse-Timestamp` (Unix seconds) and `X-AgentPulse-Signature: sha256=<hex>`. The signature is HMAC-SHA256, keyed with the shared secret the operator gives you (`ACTIONS_CALLBACK_SECRET`, at least 32 bytes, one per deployment for now), over `<timestamp>.<raw body>`.

1. Read the **raw request body bytes** before parsing JSON.
2. Compute HMAC-SHA256 over `timestamp + "." + body`, hex-encode, prefix `sha256=`, and compare with the header in **constant time**.
3. **Reject old timestamps**: refuse a request whose timestamp differs from your clock by more than **5 minutes**.
4. **Deduplicate on `callbackId`** in the body. Delivery is at-least-once: a failed attempt is retried with the **same body** and a **fresh timestamp and signature**, so a new timestamp does not mean a new callback. Process each `callbackId` once and answer `2xx` for a repeat.
5. Answer `2xx` quickly. `408`, `429`, `5xx` and network errors are retried (12 attempts over about 5 hours); any other status, including a redirect, is permanent and the callback is dropped.

Test vector, to check your code:

```text
secret    = 0123456789abcdef0123456789abcdef
timestamp = 1790000000
body      = {"callbackId":"cb-0123456789abcdef0123456789abcdef","tenantId":"acme"}
signature = sha256=26b1234125cf0eb20d65c6555a5dd1fa3056d4f9b966c3b011c1abb53a973736
```

```bash
printf '%s' '1790000000.{"callbackId":"cb-0123456789abcdef0123456789abcdef","tenantId":"acme"}' \
  | openssl dgst -sha256 -hmac 0123456789abcdef0123456789abcdef
```

## 10. What is guaranteed for critical events

A `critical` event is the one thing the service never holds back. It is critical only because **your rules or the service's locked rules say so**, never because of a `priorityHint`, a channel list or AI.

- It never touches AI, is never merged with a similar event, and is never muted, delayed, held for a digest or counted against the person's budget by preferences, quiet hours, `bypassDigest`, the request's `channels` or a rule's `channels`.
- It is delivered **inline**, during your `POST /v1/notify`, to that person's own address (and marked for their in-app feed). If the inline send fails the service stores nothing and answers `503` with `Retry-After`, so your retry with the same key delivers it. This is why a `503` must always be retried.
- A person with no email address, or a service with no email provider, gets it in-app only; it is never sent to the service's own workspace channels.
- This holds over HTTP and is checked by `docs/contract/21-tenant-notify.json`: a rule-made critical event naming only the `digest` channel is `sent`; `priorityHint: critical` alone stays `standard`; `bypassDigest` never makes anything critical; a person who muted everything still receives the critical event.

## 11. Errors and retries

| Status | Meaning | What your client does |
|---|---|---|
| `200`, `201`, `202`, `204` | Success (`200` on notify is a duplicate of an accepted request) | Done |
| `400` | The request is wrong; the error names the field | **Never retry.** Fix it |
| `401` | Missing or wrong key, or a session instead of the key | Never retry; fix the key |
| `404` | Unknown object, or one that belongs to another tenant; `GET` of an unset contact, preferences or callback | Do not retry |
| `405` | Wrong method for the path | Fix the call |
| `403` | A learning suggestion for a protected event type (section 13) | Do not retry |
| `409` | A rule with that name and different content exists, or a learning suggestion conflicts with the one for that pattern | Do not retry; delete or rename, or retire the old suggestion |
| `413` | Body over the limit (1 MiB by default) | Send less |
| `429` | Not returned by `/v1` today. Inbound rate limits are planned (milestone 45) | Retry after `Retry-After` seconds when present, with back-off |
| `500`, `503` | `/v1/notify` answers `503` with `Retry-After: 5` for **every** failure that is not a bad request (it never answers 500 or 429); the other endpoints answer `500` for a store failure | **Retry** with the same `idempotencyKey` and body, with back-off (start at the `Retry-After`, double, cap at a minute, give up after a few minutes and keep the notification in your own outbox) |

Because `idempotencyKey` makes `/v1/notify` safe to repeat, retry freely: a retry that was in fact accepted comes back `200 duplicate:true`. If the first attempt did not finish storing, a retry may briefly answer `503` until it is visible; keep retrying.

Limits: one JSON object per request; `title` 500 characters; `body` 20000; at most 50 muted patterns; `reason` 1000; callback URL 2048. Two service replicas receiving the same key at the same moment can both process it (known, tracked in [implementation-sync.md](implementation-sync.md)); the stored event is unique per key.

Errors are JSON, `{"error":"..."}`. They name the field and never repeat a title, body, address or URL.

## 12. Digests

A notification that is **held** (`decisionStatus` `digest`, or `budget_exceeded`) is not lost and is not sent as an interruption. Today it is stored and kept out of the service's own workspace digest. **How people see held items:**

- **In-app feed ([section 14](#14-in-app-feed)):** held `digest` items show in the person's in-app feed, newest first, with `decisionStatus: "digest"`, so they are visible without an email.
- **Scheduled email and Slack digests are not built.** They are tracked under milestone 47 (identity and console: personal digests and schedules). Until then do not tell people they will receive an emailed digest.

Your app should keep its own notification list as the source of truth for what a person has seen and send `opened` [feedback](#8-feedback) when they read one.

## 13. Learning suggestions

Your app can suggest that one kind of its events should score a little higher or lower. **Nothing changes until your own admin approves the suggestion through this API.** Once approved, it shifts the score of that tenant's matching non-critical events only: it can move a standard event to background (held for the digest) or keep it standard, and it never makes any event critical. Today the shift is the whole feature: it adjusts the built-in scoring, it is not a rule.

```bash
# 1. Suggest: people dismiss task.assigned notifications quickly, so score them 15 points lower
curl -s -X POST "$BASE/v1/learning/suggestions" -H "$AUTH" -H "$JSON" -d '{
  "tenantId":"acme","eventPattern":{"eventType":"task.assigned"},"delta":-15,
  "signalCount":40,"rationale":"Most people dismiss these within a minute"}'
# 201 {"suggestion":{"id":"ta-5c1e...","status":"PENDING_APPROVAL","delta":-15,"eventPattern":{"source":"taskify","eventType":"task.assigned"},
#   "claimedEvidence":{"signalCount":40,"rationale":"...","note":"claimed by the app"},
#   "countedEvidence":{"positive":3,"negative":21,"snoozed":2,"signals":26,"people":9,"windowDays":30}, ...}}

# 2. Your admin approves (or "reject")
curl -s -X POST "$BASE/v1/learning/suggestions/ta-5c1e.../decision" -H "$AUTH" -H "$JSON" -d '{
  "tenantId":"acme","decision":"approve","decidedBy":"Asha Rao (workspace admin)"}'
# 200 {"suggestion":{"status":"APPROVED","decidedBy":"Asha Rao (workspace admin)", ...}}

# 3. Later, switch it off
#    {"tenantId":"acme","decision":"retire","decidedBy":"Asha Rao (workspace admin)"}
```

| Call | Request | Answers |
|---|---|---|
| `POST /v1/learning/suggestions` | `{tenantId, eventPattern:{source?, eventType}, delta, signalCount?, rationale?}`. Unknown keys are refused | `201 {suggestion}` (also for an identical repeat, which returns the same suggestion); `400` (names the field); `401`; `403` the event type is protected; `409` (also when your tenant already holds 100 pending or approved suggestions, or 500 in all); `413` |
| `GET /v1/learning/suggestions?tenantId=&status=` | none; `status` is optional | `200 {suggestions:[...]}` newest first, at most 500; `400`; `401` |
| `POST /v1/learning/suggestions/{id}/decision` | `{tenantId, decision, decidedBy}`; `decision` is `approve`, `reject` or `retire` | `200 {suggestion}`; `400`; `401`; `403` (approve only, see below); `404`; `409` |

- **Pattern:** `eventPattern.eventType` is required and matched exactly, ignoring case, with no wildcards. `source` defaults to `taskify`, the same default as `/v1/notify`. The pattern covers every event of your tenant with that source and type.
- **`delta`:** a whole number other than 0, at most 20 either way (the service's `LEARNING_MAX_ADJUSTMENT`). `signalCount` (not negative) and `rationale` (at most 1000 characters of plain text) are your own account of why; they are shown back to you labelled "claimed by the app" and **the service never uses them for anything**.
- **Counted evidence** is what the service counted itself from your `/v1/feedback` signals in the last 30 days, about your non-critical notifications of that source and type: `positive` (`opened`, `acted`), `negative` (`dismissed`, `muted`), `snoozed`, `signals`, `people` (distinct people, a number only) and `windowDays`. Show both to your admin.
- **Statuses:** `PENDING_APPROVAL` (changes nothing), `APPROVED` (in force), `REJECTED`, `RETIRED`. `decidedBy` (1 to 128 characters) names your admin; it is recorded in the audit log as detail (`decidedBy=...`); the audit actor is your API key, shown as `app:api-key`, so a name you send can never pass for a console user. A refused decision (`403`, `404`, `409`) is audited too, with the outcome only.
- **Limits:** at most 100 suggestions per tenant may be pending or approved at once, and at most 500 are kept in all (rejected and retired included), so the list is complete. A new suggestion beyond a limit is `409` and the message names the limit; reject or retire some first. An identical repeat of an existing suggestion is still `201` and does not count twice.
- **Submitting again for the same pattern:** nothing there yet gives a new pending suggestion; a pending one with the same `delta`, `signalCount` and `rationale` is `201` with the same id (safe to retry); a pending one that differs is `409`; an approved one is `409` (retire it first); a rejected or retired one becomes pending again with the new values.
- **Decisions:** `approve` and `reject` need a pending suggestion, `retire` an approved one; anything else is `409`. A repeated decision is `409`, not a replay of the first answer; read the suggestion instead. Two decisions racing on one suggestion have one winner and the other gets `409`. Another tenant's id is `404`, exactly like an unknown id.
- **Protected types, `403`:** the service refuses (at submit and again at approve) an event type that a locked or critical workspace rule covers, or that one of your **critical** rules matches in every case (an entry that lists the event type and asks for no `payloadMatch`). A critical entry that depends on a payload value, such as Taskify's `priority: p1_critical` rule, does not block: critical events never reach the scoring, so the shift can only touch the non-critical events of that type. If a rule you add later makes an approved suggestion's type protected, the suggestion stops applying at the next refresh (within 30 seconds).
- **Effect:** after approval, a matching standard event is scored with the shift and its decision shows `heuristic-v1+tuned-N` with a "learned adjustment" reason (your rationale is not in it). A score below 35 makes the event background, held for the digest. It applies only to your tenant: another tenant's events, and the service's own console workspace, are never shifted by it.
- **Critical events:** never touched. A critical event of the same type stays critical, is delivered inline and never reaches AI or this shift; `docs/contract/26-tenant-learning.json` checks this over HTTP.

## 14. In-app feed

`GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed?limit=20&cursor=...` returns one person's in-app items, newest first. Use it to show a notification list inside your app. It needs the API key, like every `/v1` call, and answers `GET` only.

```bash
curl -s "$BASE/v1/tenants/acme/users/asha/in-app-feed?limit=20" -H "Authorization: Bearer $KEY"
```

```json
{
  "items": [
    {
      "id": "n-1f0c...",
      "eventType": "task.assigned",
      "title": "Ravi assigned you Fix the login page",
      "body": "Due Friday",
      "payload": { "taskId": "task-42", "actionUrls": { "view": "https://taskify.example.com/t/task-42" } },
      "attentionClass": "standard",
      "decisionStatus": "sent",
      "createdAt": "2026-12-06T09:30:00.123456Z",
      "actions": [
        { "key": "snooze_2h", "label": "Snooze 2h", "url": "https://actions.example.com/v1/actions/v1.eyJ0Ijoi..." },
        { "key": "view", "label": "View", "url": "https://taskify.example.com/t/task-42" }
      ]
    }
  ],
  "nextCursor": "eyJ0IjoxNzY..."
}
```

- **Paging.** `limit` is 1 to 100 (default 20). When more items exist the answer has `nextCursor`; pass it back as `cursor` for the next page. The cursor is opaque. Pages follow `(createdAt, id)`, so new notifications arriving between your calls never make you skip or repeat an item: they appear at the top of a fresh first page. The last page has no `nextCursor`; a person with nothing gets `{"items":[]}`.
- **What is in it.** The person's notifications that were marked for the in-app feed, including those that were **muted, held for a digest or delayed**: look at `decisionStatus` (`sent`, `queued`, `digest`, `delayed`, `budget_exceeded`) and `attentionClass` to show them quietly. A held `digest` item shows here with `decisionStatus: "digest"`; there is no scheduled digest email or Slack message yet (milestone 47). Duplicates that were merged into an earlier notification are left out. **Critical items are always there**, with `attentionClass: "critical"` and the status they were delivered with. Only that person's items in that tenant are ever returned; another person's or tenant's items never appear.
- **Actions.** `actions` holds the same signed links an email for that notification carries (see [Action links in email](#action-links-in-email)), the same token for the same notification, plus your own `view` link. It is empty when the operator has not set `ACTIONS_PUBLIC_BASE_URL`. The links are secrets for that person: hand them to that person's session only and do not log them.
- **No read state.** The service does not store read or unread. Keep your own and send `opened` [feedback](#8-feedback) when the person opens an item.
- **Reading changes nothing.** The feed never alters a decision. A non-critical item's `decisionStatus` can change after you first read it (a delayed item is decided later); read the feed again to see it.
- **Errors.** `400` for a bad or `default` tenant, a bad user, a `limit` outside 1 to 100 or an invalid cursor; `401` without the key; `405` for any other method; `500` for a store failure (retry with back-off).


## Coming next

Every `/v1` feature planned in milestone 40 is described above ([milestones/milestone-40.md](milestones/milestone-40.md) has the record of each phase). What comes after milestone 40 is in the [roadmap](roadmap.md).

Java does not serve `/v1` and there is no Java parity scheduled.
