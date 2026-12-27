# Milestone 41: delivery parity in Java

Plan: [milestone-41-plan.md](milestone-41-plan.md) (approved 2026-12-05). Phases 41a to 41d, one PR each.

| Phase | Scope | Status |
|---|---|---|
| 41a | SMS in Java (mock and HTTP gateways, daily cap, routes), concurrent fan-out | built, awaiting review |
| 41b | Novu in Java | not started |
| 41c | Amazon SNS gateway in Java | not started |
| 41d | Channels API in Java | not started |

## Phase 41a: what was built

**Behaviour.** The Java service sends text messages as Go does.
- A critical event is texted inline to every number in `SMS_RECIPIENTS`, next to the other channels. It is never queued and never capped. If the gateway fails, the delivery fails and the sender retries.
- A standard or background event routed to `sms` is queued as an `sms` job. The dispatcher sends it, and dead-letters a bad number at once.
- `SMS_DAILY_LIMIT` (default 50, `0` is off) stops queued texts for the rest of the UTC day. The count covers every tenant. The dead job says `daily limit of N sms messages reached`.
- Numbers come from configuration only. `POST /notify` still refuses `smsRecipients`.
- Providers now send at the same time (`Providers.all`), and failures are joined in provider order.

**Code (Java).** `application/Sms` (number check, mask, text), `Ports.SmsGateway`, `infrastructure/SmsGateways` (`Mock`, `Http`), `Providers.sms`, `Targets.sms`, `DeliveryStore.countSent`, `Dispatcher.withDailyCap`, `Config.Sms`, `Main.channels` (the contract test builds the delivery side through it).

**Code (Go).** Only the additive index and the fixture tests. The Go runner already applied a file's `env`.

**Database changes.** `CREATE INDEX IF NOT EXISTS delivery_jobs_sent_idx ON delivery_jobs (channel, updated_at) WHERE status = 'sent'` in `pkg/db/migrate.go` (owner `pkg/delivery`). Additive and idempotent. Java adds nothing. `countSent` has no tenant filter on purpose (agents.md section 4).

**Shared proof.**
- `docs/contract/28-sms.json`: queued standard text, inline critical text logged as direct, no message or number in the answers, `smsRecipients` still refused. The plan called it 27, but 27 is the tenant feed.
- `docs/contract/providers/sms-http.json`: HTTP body bytes (including Go's `\u003c`, `\u0026` and U+2028 escaping), text folding and the 320-code-point cut, masking. Read by `pkg/sms`, `pkg/delivery` and Java `SmsTest` and `SmsGatewaysTest`.
- Both contract runners apply a file's `env`; Java skips such files under `CONTRACT_BASE_URL`.

**Tests.** Java: `SmsTest`, `SmsGatewaysTest` (gateways against a fake server, provider, fan-out, cap with an injected clock), `SmsConfigTest`, `SmsCriticalPathTest` (critical text inline with the cap reached, a failing gateway, a hanging gateway), a PostgreSQL `countSent` test in `PostgresStoresTest` (skipped without `TEST_DATABASE_URL`). Go: fixture tests, and the migration test lists the new index.

**Not done in this phase.** The PostgreSQL integration tests did not run on the owner's machine (the local Compose database refused the login), so CI is the first run of `countSent` and the new Go migration check. The `critical-invariant-guard` review is not recorded yet. The log-capture test for secrets is covered only by the error-text assertions in `SmsGatewaysTest`.

## Review checklist (41a)
- [ ] Critical text is inline, uncapped, and a failing gateway fails the delivery.
- [ ] `28-sms.json` and `providers/sms-http.json` pass in Go and Java.
- [ ] The index and `countSent` pass in CI against PostgreSQL.
- [ ] Open questions in the plan: default limit 50 (kept), the index (included), concurrent fan-out (included here), mismatched channels across two services (documented only).
