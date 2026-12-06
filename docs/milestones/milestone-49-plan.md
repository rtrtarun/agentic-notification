# Milestone 49 plan: Production readiness

Status: **approved by the owner 2026-12-05.** One PR per phase against `master` (branch `feature/m49<x>-<slug>` or `docs/m49<x>-<slug>`), stopping after each. This is roadmap milestone 48 in the old numbering ([tenant API plan](tenant-api-plan.md), decision 1).

Roadmap scope: verify against real PostgreSQL, Redis, Ollama, Claude, Novu, SNS and an OpenID provider, record the results and fix what they find (MCP clients and Jaeger were verified in 39d and are not repeated); then production hardening: AWS deployment, backup and restore drills, an SLO dashboard, a security review and load tests.

Convention: every endpoint can also answer 500 and 405. This milestone adds almost no endpoints.

## Where this starts
- **F9:** Ollama, Claude, Novu, SNS, OpenID Connect and Java's SMTP success path have only run against fakes or recorded shapes.
- **PostgreSQL 16 and Redis 7** run as CI containers. Production is Neon on Render, using the direct host with `binary_parameters=yes` after the pooler broke prepared statements. No Redis is configured in production.
- **Deployment:** the console on GitHub Pages, Go on Render from GHCR, Java not deployed. Kubernetes manifests sit in three `k8s/` directories (reconciled in milestone 46). There is no AWS; SNS is the only AWS code, and it supports static keys only.
- **Not yet in place:** written SLOs; a dashboard beyond metric names (milestone 42 adds an example); a backup and restore procedure of our own; load tests (48a adds the load generator); image, dependency or secret scanning for Java and web (Go has lint and `govulncheck`).
- **Migrations run in one transaction (`MigrateLocked`).** An index added to a large `events` table blocks writes to `events`, critical events included, until it is built.

## Guardrails (every phase)
1. **The sacred invariant.** Every real-provider check includes a critical event and confirms it is delivered inline through that provider. Model checks confirm a critical event produces no model call. Any fix that touches the pipeline carries the invariant test.
2. **Secrets.** Credentials for real services come from the environment of the person running the check. They are never committed, logged or pasted into records, and agents never read `env.txt` or `.env*`. Records name service, version and date only.
3. **Spend.** Every check that costs money has a written cap and is run by the owner, or with the owner's explicit go-ahead in that conversation.
4. **Results.** Each phase records a table (service, version, date, passed, failed, fix PR) in the milestone record, and gives new findings IDs in `implementation-sync.md`. Fixes are small separate `fix/` PRs.
5. **How checks run.** Adapter-level checks are Go tests with the build tag `live` (`//go:build live`), skipped unless their `LIVE_*` variables are set. End-to-end checks are scripts next to `scripts/verify_jaeger.py`. They are not in CI by default; a manual workflow with repository secrets is optional (D8).

## Phases
| Phase | Scope | Services | Depends on | Owner |
|---|---|---|---|---|
| 49a | Managed PostgreSQL and Redis; migration lock time | both | | **[owner-only]** credentials |
| 49b | Language models: Ollama and Claude | Go | | D1, **[owner-only]** Anthropic key and spend |
| 49c | Delivery providers: SMTP, Novu, SNS | both (SMTP); Go and Java per milestone 41 (Novu, SNS) | 41 | **[owner-only]** Novu account, AWS SNS sandbox, verified phone, sender domain |
| 49d | OpenID providers: Keycloak and one hosted provider | both | 47c | D2, **[owner-only]** app registration |
| 49e | SLOs, alert rules and dashboard | both | 42 | D2, D3 |
| 49f | Load tests against the SLOs | both | 48a, 49e | **[owner-only]** any run against a deployed system |
| 49g | Backup and restore drills (self-hosted) | | | D9 |
| 49h | Security review and scanning | both, web | | D4, D5 |
| 49i | AWS deployment templates and guide (no spend in the PR) | Go, Java optional | 45 (F12, L1), 46 | D6, D7 |
| 49j | AWS deployment, drills and smoke checks on AWS | | 49i | **[owner-only]** account, spend, DNS, deploy |

---

## Phase 49a: managed PostgreSQL and Redis

### 1. Goals
- The database and Redis code works on the managed services it will run on.
- Pooler, TLS and failover behaviour are known.
- The migration's lock time on a big `events` table is known and kept acceptable.

### 2. Architecture decisions
- **PostgreSQL:**
  - Run the Go integration suite (`-tags integration`) and Java's PostgreSQL tests against a separate Neon project or branch, never production data, on the direct host with `sslmode=verify-full`.
  - Repeat on Neon's pooler to settle whether pooled connections are supported: Go with `binary_parameters=yes`, Java with `prepareThreshold=0`. The migration's `pg_advisory_xact_lock` is transaction-scoped, so transaction pooling allows it.
- **Lock time:** measure how long adding an index blocks writes on an `events` table of 1, 5 and 10 million generated rows.
  - If it is over 5 s, add a migration step outside the transaction that runs `CREATE INDEX CONCURRENTLY IF NOT EXISTS` statements and rebuilds any index left invalid by a failed build.
  - This covers the indexes planned in 47f and 50b.
- **Redis:**
  - A managed Redis with TLS and a password (`rediss://`; Upstash for now, the AWS one in 49j).
  - Check dedup, the budget script (some managed Redis services restrict `EVAL`) and the 48e keys.
  - Restart Redis mid-run: both services fail open, and critical events are unaffected.
- **Failover:** restart the database during a load run. Requests fail briefly with 500 or 503, the dispatcher and worker resume, and nothing is lost. Critical delivery stays at least once, as documented.

### 3. Database changes
None, unless the concurrent-index step is needed. In that case it changes the migration mechanism in `pkg/db`, not the schema, with its own tests and no Java change.

### 4. APIs
None.

### 5. Folder changes
- `pkg/db` (only if needed); `scripts/verify_managed_db.sh`.
- Docs: `deployment.md` (pooler answer, TLS settings, the lock-time guideline), `runbook.md`, record, CHANGELOG.

### 6. Risks
- **Touching production data.** Mitigation: a separate project or branch; the script refuses a `DATABASE_URL` matching the production host.
- **No `EVAL` on the chosen Redis.** Mitigation: the budget fails open with a warning; the docs recommend a provider that supports scripts.
- **Credentials exposed.** Mitigation: environment only, never echoed.

### 7. Tests
- **Unit:** the concurrent-index step, if built (invalid index detected and rebuilt).
- **Integration:** the existing suites against the managed services (`live`); an opt-in `TestMigrationLockTime`.
- **Contract:** both services' contract suites against the managed database.
- **Critical path:** during the Redis outage and the database restart, a critical event is either delivered inline or answered with a 5xx so the sender retries, never a 2xx without delivery.

### 8. Acceptance criteria
- [ ] A results table for Neon (direct and pooler) and the managed Redis.
- [ ] Lock-time numbers recorded and the guideline written.
- [ ] Every finding has an ID and a fix PR or an accepted note.

---

## Phase 49b: language models (Go)

### 1. Goals
- The Ollama and Claude adapters work against the real services, and fall back, redact and cap spend as designed.

### 2. Architecture decisions
- **Ollama:**
  - `ollama/ollama` in an optional `verification` Compose profile **[D2]**, with a small model pulled once (`llama3.2:1b` unless the owner prefers another).
  - Check classify, summarise and explain end to end.
  - Measure CPU latency against `ATTENTION_TIMEOUT` (5 s).
  - The breaker opens when Ollama stops and closes when it returns, as shown by `/api/attention/status`.
- **Claude:**
  - `ATTENTION_PROVIDER=claude` with the configured `ATTENTION_MODEL`, under a cap **[D1]**: at most 200 calls per run and `ATTENTION_MAX_CALLS_PER_MIN=20`.
  - Check that requests are accepted, JSON answers parse, invalid answers fall back, and timeouts, the rate cap and the breaker work.
- **Redaction on the wire:** a test-only `Completer` wrapper records the outbound prompt before the real client. It asserts that a canary secret, email and token placed in an event title were redacted.
- **Critical path:** the wrapper counts zero model calls for a critical event sent during the run.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
- `live` tests in `pkg/attention/llm`, `pkg/ollama` and `pkg/claude`; `scripts/verify_models.py`; the `verification` profile in `docker-compose.yml`.
- Docs: `deployment.md` (model choice, timeout guidance, spend), record, `implementation-sync.md` (F9 narrowed), CHANGELOG.

### 6. Risks
- **Spend.** Mitigation: the cap, a fixed event count, and the owner runs it.
- **A large model download.** Mitigation: a small model, profile only, never in the default `up`.
- **Model answers drifting.** Mitigation: strict validation already discards invalid answers; the run records the fallback rate.

### 7. Tests
- **Unit:** the recording wrapper.
- **Integration:** the `live` tests above.
- **Contract:** none.
- **Critical path:** no model call for critical events (counted), and no AI on the critical path.

### 8. Acceptance criteria
- [ ] A results table for both providers: latency, fallback rate, breaker and redaction confirmed.
- [ ] Claude spend for the run recorded and under the cap.

---

## Phase 49c: delivery providers

### 1. Goals
- Email (SMTP, both services), Novu and SNS deliver through the real services, including the failure paths.

### 2. Architecture decisions
- **SMTP:** a real mailbox provider, with STARTTLS required. Java's success path (F9) is checked here.
- **Novu:** the cloud free tier **[owner-only: account]**, with the `attention-orchestration` workflow and an email step. Check one subscriber per recipient, and the fallback to SMTP when Novu fails.
- **SNS:**
  - The SMS sandbox with a verified destination number and a chosen region **[owner-only: AWS account, verified number; country rules for origination apply]**.
  - Check SigV4 against the real endpoint, the daily cap, permanent versus retryable errors, and masked numbers in logs.
- **Deliverability:** the sender domain's SPF and DKIM **[owner-only: DNS]**.
- **Critical path:** a critical event with real email and SMS channels is delivered inline. Go counts it sent when one channel succeeds; Java fails it if any channel fails (an existing, documented difference).

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
- `live` tests in `pkg/delivery` and `pkg/sms`; the Java equivalent under a Maven profile; `scripts/verify_delivery.py`.
- Docs: `deployment.md`, `runbook.md`, record, CHANGELOG.

### 6. Risks
- **SMS cost and abuse.** Mitigation: sandbox only, one verified number, `SMS_DAILY_LIMIT=5` for the run.
- **Mail landing in spam.** Mitigation: SPF and DKIM first; the outcome recorded.

### 7. Tests
- **Unit:** error mapping for each real error seen.
- **Integration:** the `live` tests.
- **Contract:** none.
- **Critical path:** the critical event check above, in both services.

### 8. Acceptance criteria
- [ ] A results table for SMTP (both services), Novu and SNS, with the F9 items closed or the remaining ones named.

---

## Phase 49d: OpenID providers (both services)

### 1. Goals
- Single sign-on works against a real provider in Go and Java (47c).

### 2. Architecture decisions
- **Keycloak** in the `verification` profile **[D2]**, with a realm file (test users and a confidential client).
- **`scripts/verify_oidc.py`** drives the code flow headlessly through Keycloak's login form (test realm only) against both services. It checks key rotation (a new `kid` is refetched), clock skew, the domain allow-list, and how the `email_verified` claim is treated (a finding if it is ignored).
- **One hosted provider** (Entra ID through `ENTRA_TENANT_ID`, or Google), checked by hand in a browser and recorded **[owner-only: app registration]**.
- **Critical path:** not involved.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
`deploy/verification/keycloak/realm.json`, the script; docs: `deployment.md` (provider set-up), record, CHANGELOG.

### 6. Risks
- **A fragile headless login.** Mitigation: test realm only, a pinned Keycloak version, a manual fallback checklist.

### 7. Tests
- **Integration:** the script against Go and Java.
- **Contract:** `NN-sso.json` (47c) against both services configured with Keycloak.
- **Critical path:** none (sign-in only); invariant suites unchanged.

### 8. Acceptance criteria
- [ ] Both services sign in through Keycloak and one hosted provider, with results recorded.

---

## Phase 49e: SLOs, alert rules and dashboard

### 1. Goals
- Written SLOs, alerts that fire on burn rate, and one dashboard, all runnable locally.

### 2. Architecture decisions
- **Proposed SLOs [D3]** (30-day window):

  | SLI | Target |
  |---|---|
  | Answers to `/webhooks/github`, `/api/events` and `/v1/notify` that are not 5xx | 99.9 % |
  | Critical events delivered within 10 s of arrival, or refused with a 5xx so the sender retries | 99 % |
  | Queued jobs sent within 60 s of being due | 99 % |
  | p95 latency of `/api/notifications` and `/events` | under 500 ms |
  | Personal digests delivered within 5 minutes of due (47e) | 99 % |

  Any failed critical delivery also pages directly.
- **Metrics:** from milestone 42 and 48a, plus a `critical_delivery_seconds` histogram in both services if 42 didn't add one.
- **Prometheus files:** recording rules and multi-window burn-rate alerts (1 h and 5 min at 14.4×; 6 h and 30 min at 6×).
- **Grafana:** a dashboard JSON.
- **Locally,** the `observability` profile gains Prometheus and Grafana **[D2: new local images]**. 49i decides how this maps to AWS.
- **Critical path:** observation only; metric updates are non-blocking, as today.

### 3. Database changes
None.

### 4. APIs
None new; `/metrics` may gain `critical_delivery_seconds`.

### 5. Folder changes
- `deploy/observability/` (`prometheus.yml`, `rules/slo.yml`, `grafana/dashboards/attention.json`, provisioning); Compose profile; the histogram in both services if needed.
- Docs: new `docs/slo.md`; `runbook.md` (one entry per alert); CHANGELOG.

### 6. Risks
- **Alert noise.** Mitigation: burn-rate alerts only, tested with rule fixtures.
- **Metric drift between services.** Mitigation: the same names in both services, checked by a test.

### 7. Tests
- **Unit:** `promtool check rules` and `promtool test rules` with fixture series (from the `prom/prometheus` image, as a CI step); the dashboard JSON parses.
- **Integration:** a Compose run shows every panel with data.
- **Contract:** none.
- **Critical path:** a fixture with one failed critical delivery fires the page alert.

### 8. Acceptance criteria
- [ ] The SLOs are approved, rules and dashboard are in the repo, and `docker compose --profile observability up` shows them.

---

## Phase 49f: load tests against the SLOs

### 1. Goals
- Know the capacity and where things fail, and check the SLOs hold at the target load.

### 2. Architecture decisions
- **The 48a load generator with these scenarios:**
  - steady (the 48 D1 load, 30 minutes);
  - burst (10× for 60 s);
  - soak (50 % for 4 hours, watching memory, connections and dead rows);
  - spike;
  - failure injection: sink delay of 5 s, Redis stopped, a replica killed, a database restart.
- **Pass:** the SLOs hold in steady and soak. Failure runs degrade as documented, and critical answers stay within their SLO except when the provider itself fails.
- **Output:** a capacity guide in `deployment.md` ("one replica on 1 vCPU handles about N events/s"). Fixes are separate PRs.
- **Critical path:** critical latency is reported for every scenario.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
`cmd/loadgen` (scenarios); docs: `deployment.md`, record, CHANGELOG.

### 6. Risks
- **Load on a shared or deployed system.** Mitigation: local only by default; remote runs are owner-only (`-allow-remote`).

### 7. Tests
- **Unit:** scenario definitions.
- **Integration:** the runs themselves.
- **Contract:** none.
- **Critical path:** critical answer p99 recorded per scenario.

### 8. Acceptance criteria
- [ ] Results for every scenario recorded against the SLOs, and the capacity guide published.

---

## Phase 49g: backup and restore drills (self-hosted)

### 1. Goals
- A tested backup and restore procedure with measured RPO and RTO.

### 2. Architecture decisions
- **`scripts/backup_postgres.sh`:** `pg_dump -Fc` through the `postgres:16` image, with a checksum. It runs under Git Bash with `MSYS_NO_PATHCONV=1`.
- **`scripts/restore_drill.sh`:**
  - Restore into a fresh container, then run `go run ./cmd/migrate`, which must be a no-op.
  - Start the Go service against the restored database and run smoke checks: `/health`, event count, latest event time, a contract subset, and sign-in with a test account.
  - Time each step.
- **Targets [D9]:** RPO of one backup interval for self-hosted (nightly suggested) and 5 minutes with managed point-in-time recovery (Neon, RDS); RTO under 1 hour.
- **Redis** is not backed up by design. Losing it means dedup and the budget fail open for one window; critical events are unaffected. This is documented.
- Backups contain personal data (emails, payloads), so they go on encrypted storage and are never committed.
- **Critical path:** a restored service delivers a critical event inline in the smoke check.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
The two scripts; docs: `runbook.md` ("Restore from backup"), `deployment.md`, record, CHANGELOG.

### 6. Risks
- **Restoring over live data.** Mitigation: the drill only targets a new container it created.
- **Backups leaking.** Mitigation: storage choice owned by the owner (D9), with encryption required.

### 7. Tests
- **Integration:** the drill run in CI weekly (optional) or by hand.
- **Contract:** the subset in the drill.
- **Critical path:** the smoke step.

### 8. Acceptance criteria
- [ ] A drill restores a backup and passes the smoke checks, with RPO and RTO recorded.

---

## Phase 49h: security review and scanning

### 1. Goals
- A written threat model, scanners in CI, and every finding logged and fixed or accepted.

### 2. Architecture decisions
- **Threat model** (`docs/security/threat-model.md`): STRIDE per entry point and trust boundary. That covers GitHub webhooks; the service key; the `/v1` tenant API; action tokens and callbacks (40b, SSRF); console sessions, CSRF and CORS; SSO; MCP; the event stream; account email links (47a); Redis; PostgreSQL; providers; and logs and spans.
- **A selected OWASP ASVS level 2 checklist.**
- **Concrete checks:**
  - security headers on the API, and on 40b's HTML pages (`frame-ancestors`, CSP);
  - a CSP `<meta>` for the console on GitHub Pages;
  - cookie flags;
  - no tokens in logs;
  - least-privilege database roles **[D5]**: a runtime role without DDL, with `cmd/migrate` as a one-off job, behind a new `MIGRATE_ON_START` setting (default `true` to keep today's behaviour).
- **Scanners [D4]:** Trivy (both images, plus Maven and npm dependencies) and gitleaks in CI; `npm audit` in the web job; an OWASP ZAP baseline nightly or manual against the Compose stack.
- **Critical path:** fixes that touch the pipeline carry the invariant test.

### 3. Database changes
None in the review PR. Role separation, if chosen (D5), adds only deployment docs and SQL for the operator to run **[owner-only]**.

### 4. APIs
None new; header changes are listed per fix PR.

### 5. Folder changes
`docs/security/`; `.github/workflows/ci.yml` (scanner steps); `MIGRATE_ON_START` in `pkg/config` if D5; docs: `implementation-sync.md` (findings), `deployment.md`, CHANGELOG.

### 6. Risks
- **Scanner noise blocking CI.** Mitigation: fail only on high and critical issues with a fix available, and keep an allow-list file with reasons.
- **A review that finds too much for one PR.** Mitigation: findings get IDs and each fix is its own small PR.

### 7. Tests
- **Unit:** header and cookie tests for each fix.
- **Integration:** the ZAP baseline report attached to the record.
- **Contract:** unchanged files still pass after the header changes.
- **Critical path:** the invariant suites after each fix.

### 8. Acceptance criteria
- [ ] The threat model is reviewed, the scanners are green or allow-listed with reasons, and every finding has an ID and a state.

---

## Phase 49i: AWS deployment templates and guide (no spend in this PR)

### 1. Goals
- A reviewed, reproducible AWS deployment that the owner can run in 49j.

### 2. Architecture decisions
- **Shape [D7], recommended:**
  - **Network and entry:** a VPC with two availability zones. The ALB uses an ACM certificate.
  - **Compute:** an ECS Fargate service for Go with two tasks, plus a one-off task definition that runs `cmd/migrate` before each rollout (Go first). Java is optional and not deployed by default.
  - **Data:** RDS PostgreSQL 16 (encrypted, automated backups with point-in-time recovery for 7 days, Multi-AZ optional) and ElastiCache Redis or Valkey (TLS and an auth token).
  - **Secrets, logs and alarms:** secret names in Secrets Manager, CloudWatch Logs with 30-day retention, and alarms sent to an SNS email topic.
  - **SMS:** an ECS task role with `sns:Publish`.
  - **NAT cost:** a NAT gateway costs roughly as much as the tasks, so the templates offer public-subnet tasks with strict security groups as the cheaper option, with the trade-off written down.
- **Code change:** `pkg/sms` gains credentials from the ECS container credentials endpoint (`AWS_CONTAINER_CREDENTIALS_RELATIVE_URI`), refreshed before expiry, so no long-lived keys are needed. It sits behind the existing signer and is tested with a fake endpoint.
- **IaC tool [D6]:** CloudFormation is recommended (no extra tool or state backend), checked with `cfn-lint` (a pip tool, optional CI step). Terraform or OpenTofu if the owner prefers.
- **Console:** GitHub Pages on a custom domain on the same site as the API, which needs milestone 45's F12 fix, or S3 with CloudFront.
- **Order-of-magnitude monthly cost** (us-east-1, on demand; to be confirmed in the AWS Pricing Calculator before 49j):

  | Item | Rough monthly |
  |---|---|
  | Fargate, two tasks of 0.5 vCPU and 1 GB | $30 to 40 |
  | ALB | $20 to 25 |
  | RDS `db.t4g.small`, 20 GB, single AZ | $25 to 35 (Multi-AZ about double) |
  | ElastiCache `cache.t4g.micro` | $12 to 15 |
  | NAT gateway, if used | about $35 plus data |
  | Logs, secrets, SNS SMS | a few dollars plus per-message SMS |

- **Critical path:** the AWS shape doesn't change the pipeline. The ALB's idle timeout must exceed `REQUEST_TIMEOUT` so an inline critical delivery is not cut off; there is a template check for this.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
`deploy/aws/` (templates, parameters example without secrets, README); `pkg/sms` (container credentials) with tests; docs: `deployment.md` (an AWS section), CHANGELOG.

### 6. Risks
- **Unexpected spend.** Mitigation: the cost table, a budget alarm in the template, and no deployment in this PR.
- **Secrets in templates.** Mitigation: names only, with values set by the owner in Secrets Manager.
- **Template drift from the service settings.** Mitigation: a test compares the settings named in the template with `pkg/config`.

### 7. Tests
- **Unit:** the credential provider (fetch, refresh, error); the settings comparison test.
- **Integration:** `aws cloudformation validate-template` or `cfn-lint`, which need no account.
- **Contract:** none.
- **Critical path:** the idle-timeout check and the SMS invariant tests with role credentials.

### 8. Acceptance criteria
- [ ] The templates validate, the guide is reviewed, and the cost table is accepted by the owner.

---

## Phase 49j: AWS deployment, drills and smoke checks (owner-run)

### 1. Goals
- The service runs on AWS, proven by smoke checks, a restore drill, a failover check and a short load run.

### 2. Architecture decisions
- **[owner-only]** The owner creates the stack, sets the secrets, runs the migrate task, deploys, points DNS and runs the drills. Claude prepares checklists and analyses the results, and never deploys or spends.
- **Drills:**
  - restore an RDS snapshot to a new instance (measure RTO);
  - Multi-AZ failover, if chosen;
  - stop the Redis node (fail open);
  - a load run at 50 % of target;
  - a 7-day cost check against the 49i estimate.
- **Critical path:** a critical event through the AWS deployment (real SMS and email) is delivered inline, before and during the drills.

### 3. Database changes
None.

### 4. APIs
None.

### 5. Folder changes
Docs only: `deployment.md` ("Where we have deployed", the deployment log), `runbook.md`, record, CHANGELOG, and `agents.md` section 7 if AWS becomes the live host.

### 6. Risks
- **Spend over the estimate.** Mitigation: a budget alarm, and tearing down the stack after the drills if the owner does not keep it (D7).
- **Downtime of the live service.** Mitigation: AWS runs beside Render until the owner switches.

### 7. Tests
- **Integration:** smoke checks and drills as listed.
- **Contract:** the contract suite against the AWS address (read-only subset).
- **Critical path:** the critical event check above.

### 8. Acceptance criteria
- [ ] Smoke checks green, drill times recorded, the cost after 7 days recorded, and the owner's decision on keeping AWS recorded.

---

## Open questions and decisions for the owner
| # | Question | Recommendation |
|---|---|---|
| D1 | Spend cap for the Claude check? | At most 200 calls, `ATTENTION_MAX_CALLS_PER_MIN=20` |
| D2 | New optional local images (Ollama, Keycloak, Mailpit in a `verification` profile; Prometheus and Grafana in `observability`)? **[local infrastructure]** | Yes, optional profiles only |
| D3 | The SLO targets in 49e? | As proposed |
| D4 | Add Trivy and gitleaks to CI, and ZAP nightly or manual? | Yes |
| D5 | Least-privilege database roles with `MIGRATE_ON_START=false` in production? | Yes for AWS; default unchanged |
| D6 | IaC tool: CloudFormation, or Terraform or OpenTofu? | CloudFormation |
| D7 | AWS shape (ECS Fargate, ALB, RDS, ElastiCache), and whether to move off Render and Neon or keep AWS as a documented option? **[owner-only: spend]** | Templates now; decide on moving after 49j |
| D8 | A manual CI workflow with repository secrets for the `live` checks? | Later, after one manual run |
| D9 | Backup schedule, storage location and encryption for self-hosted? | Nightly, encrypted storage, 14 days |
| Q10 | Which hosted OpenID provider (Entra ID or Google) and which SMS destination country? **[owner-only]** | |

---

## Owner decisions (2026-12-05)
All recommendations in the open questions above were accepted, with these explicit choices.

- **Accepted as recommended:** D1 the Claude check is capped at 200 calls and `ATTENTION_MAX_CALLS_PER_MIN=20`; D2 optional `verification` (Ollama, Keycloak, Mailpit) and `observability` (Prometheus, Grafana) Compose profiles; D3 the SLO targets as proposed; D4 Trivy and gitleaks in CI, ZAP nightly or manual; D5 least-privilege database roles with `MIGRATE_ON_START=false` in production; D6 CloudFormation; D7 templates written now, the decision to leave Render and Neon after 49j; D8 a manual live-check workflow later; D9 nightly encrypted backups kept 14 days.
- **Q10 (owner):** Google is the primary hosted sign-in provider (Entra ID documented as generic OpenID Connect); India (`+91`) is the destination for the live SMS checks.
