---
name: api-requests
description: How to get an API key and call the running notification service with curl - health, /notify, events, rules, signed GitHub webhooks, and the tenant /v1 API. Use when asked how to call, test, smoke-check or demo the API, or for example requests and responses.
---

# Calling the service

## 1. Start it and get a key

```bash
docker compose up --build postgres redis go-notification-service   # Go on :8080; add java-notification-service for Java on :8081
```

There is no key server. The key is whatever the service's `API_KEY` setting is:

| Where | Key |
|---|---|
| Docker Compose (local) | `local-dev-key` (set in `docker-compose.yml`) |
| `go run ./cmd/notification-service` | export `API_KEY=<any long random string>` first, for example `openssl rand -hex 32` |
| A deployment | the `API_KEY` secret on the host; ask the operator |

Send it as `X-API-Key: <key>` or `Authorization: Bearer <key>` (Bearer since milestone 40a-1). The GitHub webhook uses `GITHUB_WEBHOOK_SECRET` (`local-dev-webhook-secret` in Compose) instead.

```bash
export BASE=http://localhost:8080 KEY=local-dev-key
```

## 2. Requests

Health, no key:

```bash
curl -s $BASE/health
# 200 {"status":"ok","service":"attention-orchestration","version":"..."}
```

Send a notification from an agent:

```bash
curl -s -X POST $BASE/notify -H "X-API-Key: $KEY" -H "Content-Type: application/json" \
  -d '{"agent":{"name":"bot","group":"ops"},"title":"Deploy finished","message":"all green"}'
# 202 {"status":"accepted"}   400 if agent.name is missing   401 without the key
```

Recent events and the rules in force:

```bash
curl -s "$BASE/events?limit=5" -H "X-API-Key: $KEY"
curl -s $BASE/api/rules -H "X-API-Key: $KEY"
```

A signed GitHub webhook (critical: a security advisory bypasses AI and is delivered inline):

```bash
BODY='{"action":"published","repository":{"full_name":"acme/api"}}'
SIG="sha256=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac local-dev-webhook-secret | sed 's/^.* //')"
curl -s -X POST $BASE/webhooks/github -H "Content-Type: application/json" \
  -H "X-GitHub-Event: security_advisory" -H "X-GitHub-Delivery: demo-1" \
  -H "X-Hub-Signature-256: $SIG" -d "$BODY"
```

## 3. Tenant API (`/v1`, milestone 40a)

Key only; a signed-in session is refused. Tenant `default` is refused in any letter case.

```bash
# Contact for one user (PUT replaces the whole contact; null or missing clears a field)
curl -s -X PUT $BASE/v1/tenants/tenant_dev/users/u-1/contact -H "Authorization: Bearer $KEY" \
  -H "Content-Type: application/json" -d '{"email":"ana@example.com","slackUserId":null,"phone":null}'
curl -s $BASE/v1/tenants/tenant_dev/users/u-1/contact -H "Authorization: Bearer $KEY"      # 200 or 404
curl -s -X DELETE $BASE/v1/tenants/tenant_dev/users/u-1/contact -H "Authorization: Bearer $KEY"  # 204

# Rules, evaluated oldest first
curl -s -X POST $BASE/v1/rules -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"tenantId":"tenant_dev","name":"taskify:ws-1:assignments","matchAny":[{"eventTypes":["task.assigned"],"payloadMatch":{"workspaceId":"ws-1"}}],"channels":["in_app","email"]}'
# 201 {"id":"..."}   409 if the name is taken by a different rule
curl -s "$BASE/v1/rules?tenantId=tenant_dev" -H "Authorization: Bearer $KEY"
curl -s -X DELETE "$BASE/v1/rules/<id>?tenantId=tenant_dev" -H "Authorization: Bearer $KEY"  # 204; 404 for another tenant's rule
```

`POST /v1/notify` sends one notification to one person of a tenant (202, or 200 for a duplicate). The exact requests and answers are in `docs/contract/21-tenant-notify.json`.

## Where the truth is

The shared contract files in `docs/contract/*.json` hold the exact requests and expected responses that both services are tested against. Check them when this page and the code disagree, and update this page.
