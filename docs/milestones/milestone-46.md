# Milestone 46: core resilience and audit

Plan: [milestone-46-plan.md](milestone-46-plan.md) (approved 2026-12-05, with the owner's decisions of the same date). There are four phases, 46a to 46d. Each phase has one pull request against `master`. The work stops after each phase.

**State (2026-12-28): phases 46a, 46c and 46d are built.** Phase 46b is not started.

| Phase | Scope | Branch | Status |
|---|---|---|---|
| 46a | Audit of L2 to L5 in Go and Java: a results table, no product code change | `chore/m46a-audit` | built, awaiting review |
| 46b | Fixes that the owner approves from the 46a table. Provisional: may split into 46b-1 and 46b-2 | `fix/m46b-audit-fixes` | not started |
| 46c | Coverage: per-package numbers in CI. Every Go package at 80 percent or more | `chore/m46c-coverage` | built, awaiting review |
| 46d | One Kubernetes directory that deploys what is published | `chore/m46d-k8s` | built, awaiting review |

## Phase 46d: what was built

### What was built
- **One `k8s/` directory** at the repository root. It has the layout that the plan defines:
  - `k8s/README.md`: the first steps, the deploy order, the rule for two services on one database, the image tags and the validation command.
  - `k8s/secret.example.yaml`: the keys of the one Secret, `notification-service-secrets`, with a `kubectl create secret` command. This file is a template only.
  - `k8s/go/` (`deployment.yaml`, `service.yaml`, `configmap.yaml`): the Go service. It has two replicas, probes on `/health`, resource requests and limits, and the security context below. The Secret supplies `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL` (required), `REDIS_URL` and `SMTP_PASSWORD` (optional).
  - `k8s/java/` (`deployment.yaml`, `service.yaml`, `configmap.yaml`): the optional Java service. It has the same structure. A startup probe of 150 seconds covers the wait for the Go service's migration.
- **Images** are the published GHCR names, pinned to the release: `ghcr.io/rtrtarun/agentic-notification/notification-service:0.40.0` and `ghcr.io/rtrtarun/agentic-notification/notification-service-java:0.40.0`. The README says to bump both tags with each release.
- **Deleted:**
  - `go-server/notification-service/k8s/` and `java-server/notification-service/k8s/`. The files were moved with `git mv`. Then the directories were deleted.
  - The root `k8s/deployment.yaml`, `k8s/service.yaml` and `k8s/configmap.yaml`. The old root pod ran both containers on container port 8080, so one of them could not bind. Its image names were not the published names. No `DATABASE_URL` or `REDIS_URL` reached the pod.
  - The duplicate `go-server/notification-service/k8s/secret.example.yaml`.
- **Java ConfigMap:** `DISPATCHER_ENABLED=false`, `ATTENTION_DIGEST_EVERY=0s` and `LEARNING_TRAIN_EVERY=0s`. The ConfigMap no longer holds `SMTP_PASSWORD` in plain text. It uses a `secretKeyRef` now.
- **Security context (both Deployments):**
  - The containers run as non-root user 10001.
  - The root file system is read-only. An `emptyDir` volume is mounted at `/tmp`.
  - Privilege escalation is not allowed. All capabilities are dropped.
  - The seccomp profile is `RuntimeDefault`.
  - No service account token is mounted.
- **CI:** the new job `k8s` is in `.github/workflows/ci.yml`. It runs kubeconform v0.8.0 in strict mode. It checks `k8s/` against Kubernetes 1.35.0. The workflow pins both versions. The job uses `go run` with the Go toolchain from the Go module. So it adds no separate binary to the runner.
- **Docs:** these files changed: `docs/deployment.md` (Kubernetes section and releases), `docs/runbook.md` (release and first-deploy steps), `docs/manual/hld.md`, `docs/architecture.md`, `docs/java-service.md`, the service READMEs and `agents.md` section 7 (the CI job list).

### Decisions made while building
- **Layout:** one root `k8s/` with `k8s/go/` and `k8s/java/`, as the owner decided on 2026-12-05. Both service-level `k8s/` directories are deleted.
- **Java stays as optional manifests** with the three settings above, because the owner chose to keep them.
- **Validation is kubeconform in CI.** kubeconform is a pinned CI tool, not infrastructure. The other option, a manual run on Docker Desktop's Kubernetes, is not done. See below.
- **Java needs `0s`, not `0`.** This was found while writing the ConfigMap. The Go service accepts a bare `0` for these durations. The Java service refuses it at start-up. The Java ConfigMap and `docs/java-service.md` use `0s`. This phase does not change Java behaviour.

### Database changes
None. Java has no code change. Only its manifests change.

### Tests
- **Manifest validation:** kubeconform in strict mode. Run locally against Kubernetes 1.33, 1.34 and 1.35, all 7 files are valid on each version. The CI job `k8s` runs the same command. No CI run for this branch shows it yet.
- **Docs:** the strict MkDocs build (`NO_MKDOCS_2_WARNING=1 mkdocs build --strict`), as CI runs it. See the result in the phase report.
- **Go and Java:** no Go or Java code changed in this phase. Their test suites were not run for 46d.
- **Not tested:** the Deployments were not applied to a cluster. No probe, restart or migration order was seen at run time.

### Not done in this phase
- **The manual run on Docker Desktop Kubernetes.** The plan's acceptance criteria need it. It checks `/health` on both services. It also checks that a signed `security_advisory` webhook returns 202 and sends the critical event. This run needs the owner's Docker Desktop with Kubernetes turned on. Until the run is done, the manifests are valid against the schema only. They are not proven to run.
- **Image re-publish on merge.** The service directories changed. So `publish-image.yml` runs on merge and publishes the `0.40.0` tags again. The workflow warns "already published" and does not fail. This phase does not change the images.
- **The Java duration fix.** Java should accept a bare `0`, as the Go service does. This is a candidate for the 46b audit fixes. The manifests use `0s` as a workaround.
- **Ingress, TLS and autoscaling.** The manifests do not include them. Production hardening is milestone 49.
- **Coverage gate.** This phase does not include it. Phase 46c adds it.

### Review checklist
- [ ] `git status` on the branch shows the moves to `k8s/go/` and `k8s/java/`. The two service-level `k8s/` directories are gone.
- [ ] No secret value appears in any file under `k8s/`. `secret.example.yaml` holds placeholders only.
- [ ] `k8s/java/configmap.yaml` has `DISPATCHER_ENABLED: "false"` and the two `0s` settings, and no `SMTP_PASSWORD`.
- [ ] The CI job `k8s` passes on the pull request.
- [ ] The Docker Desktop Kubernetes run (above) is done. Or the owner accepts that it is not done.
- [ ] The owner has read the "already published" note on merge.

## Phase 46a: what was built

An audit of findings L2 to L5 in the Go and Java services. **No product code changed.** The owner selects the 46b fixes from the findings table.

- A query plan harness: `go-server/notification-service/pkg/db/audit_integration_test.go`, behind the build tags `integration` and `audit`.
  - It calls the real repository methods and logs the plan of the SQL that each method sends. A copy of the SQL cannot drift.
  - It runs `EXPLAIN` in a transaction that it rolls back. It asserts nothing about the plans.
- Seed data: `pkg/db/testdata/audit_seed.sql`. The Java statements: `pkg/db/testdata/audit_java_explain.sql`.
- CI: `go vet` now has the tags `integration audit`, so the harness continues to compile. CI does not run the harness.

### Findings

Paths: Go paths start at `go-server/notification-service/`. Java file names are in `java-server/notification-service/src/main/java/com/agentpulse/notification/`.

Severity:

- **High:** a normal action can fail, or each call of a common endpoint does work that grows without a limit.
- **Medium:** cost grows with the data, or the service can lose work or a record and only a log shows it (or nothing).
- **Low:** small or bounded.

The action is **fix** (a candidate for 46b), **track** (a different milestone) or **accept** (with the reason).

| ID | Area | Service | Location (file:line) | Finding | Severity | Proposed action |
|---|---|---|---|---|---|---|
| A01 | L2, L4 | Go | `pkg/inbox/postgres.go:44`, `pkg/inbox/service.go:49` | `All` reads each state row of the workspace. The seed gave 46,666 rows, about 300 ms, with a sequential scan of all 140,000 console events. The inbox list, one item, each action, analytics and activity call it. The rows grow with the events that people touch. Only event retention limits them. | High | **Fix:** read the states of the listed ids only (`WHERE event_id = ANY($1)`), in both stores, with the contract test. No index on `events` is necessary. |
| A02 | L3 | Go | `pkg/inbox/service.go:467` (`MarkAllRead`) | One upsert for each unread notification, with no transaction. Measured: 666 and 1,014 statements. One run returned `500` after 25.4 s (`REQUEST_TIMEOUT` is 25 s) with 797 rows written. The measurement used Docker Desktop and `log_statement=all`, and the computer also ran a Java build. These make each statement slower. | High | **Fix:** one upsert statement for all ids, with a repository method and the contract test. |
| A03 | L2, L4 | Go | `pkg/inbox/postgres.go:119` (`RecentTrail`) | `LIMIT` bounds the output only. The query joins all console events and sorts all console trail rows: 270 to 300 ms at 46,666 trail rows. `GET /api/activity` calls it. | Medium | **Fix:** add the index `event_trail (at DESC, id DESC)` (additive, not on `events`). Then run the harness again. |
| A04 | L3 | Go | `pkg/inbox/service.go:380`, `pkg/server/inbox_handlers.go:161` | Each single action loads the 1,000 events and all states to find one id. A `PATCH` with three fields does this four times. | Medium | **Fix** the state read with A01. **Track** the event read to F10 (milestone 43). |
| A05 | L3 | Go | `pkg/inbox/service.go:486` (`Bulk`) | Two statements for each id (22 for 10 ids). The request has a maximum of 100 ids. | Low | **Fix** with A02 if it is easy. If not, accept. |
| A06 | L2 | Go, Java | `delivery/pgqueue.go:172` and `:182`; `PostgresDeliveryStore.java:196`; schema `pkg/db/migrate.go` | The status count reads each console job (80,000 rows: 48 to 170 ms). Nothing deletes jobs. `GET /api/deliveries` calls it. The queue depth count for `/metrics` (Go) reads each dead job, and dead jobs stay. | Medium | **Track** with A07. An index does not help when most rows are of tenant `default`. |
| A07 | L2 | Go, Java | `pkg/server/retention.go:17`; `pkg/db/migrate.go` | Only `events` have retention, and only Go deletes them. `delivery_jobs`, `feedback`, `digests`, `audit_log`, `learning_runs`, `learning_suggestions` and `action_tokens_used` grow without a limit. `delivery_jobs` and `feedback` keep rows of deleted events. | Medium | **Track:** the owner must set the retention periods first. Milestone 49 is the candidate. Its plan does not include this work now. |
| A08 | L2 | Go | `pkg/insights/tenant_feedback_postgres.go:60` | The tenant feedback report reads all events of the tenant in the time window. `LIMIT` bounds the groups only. At 60,000 events: 1.1 to 1.8 s, and the sort uses the disk. One HTTP request returned `500` after 31.6 s, while the computer also ran a Java build and `log_statement=all` was on. Three later requests took 0.9 to 3.3 s. `since` has a maximum of 366 days. The default is 30 days. | Medium | **Track** to milestone 48 (scale). An index does not help, because the query needs a third of the table. |
| A09 | L2 | Go | `pkg/feedback/tenant_signals.go:100` | The signal count scans the events of the tenant in parallel: 145 to 460 ms. The list, send and decide calls of app suggestions use it. | Low | **Accept** at this size. Measure again with A08. |
| A10 | L2 | Go, Java | `pkg/auth/pgstore.go:85`, `:117`, `:124`; `PostgresAccountStore.java:86`, `:129`, `:134` | The user list and the user counts have no limit. Sign-up (with a rate limit) makes the table grow. 1,000 users: 5 ms. | Low | **Accept:** only admins list users. |
| A11 | L2 | Go, Java | `pkg/overrides/postgres.go:23`; `FeedbackStores.java:76` | The override list has no limit, and no maximum count exists. Both services keep it in memory. | Low | **Accept:** a person makes each entry. |
| A12 | L2 | Go | `pkg/learning/tuning_postgres.go:214` | `ListActiveApp` reads all active app adjustments of all tenants, each 30 s. Each tenant has a maximum of 500. | Low | **Accept:** it is a deliberate read across tenants. |
| A13 | L2 | Go | `pkg/event/postgres_repository.go:293` | The retention purge deletes all expired events in one statement, with cascades. 282 events: 7 to 20 ms. The first purge after a long stop can hold locks for a long time. | Low | **Track** to milestone 48 (schedules): delete in batches. |
| A14 | L2 | Go, Java | `pkg/auth/pgstore.go:160`; `PostgresAccountStore.java:174` | Each sign-in deletes expired sessions with a sequential scan. 5,000 sessions: 1 ms. | Low | **Accept.** |
| A15 | L2 | Go, Java | `pkg/event/postgres_repository.go:132` and `pkg/server/feedback_handlers.go:55`; `McpApi.java:167`, `Main.java:169` | The 1,000 event window. Lookups of one event by id also read 1,000 events. | Medium | **Track:** this is F10, milestone 43. |
| A16 | L3 | Go | `pkg/learning/tuning.go:605`; `pkg/delivery/dispatcher.go`; `pkg/event/recipient_lookup.go:62` | Small per-item reads: one rule read for each tenant with app adjustments (each 30 s), contact and event reads for each queued tenant job, and two statements for one recipient lookup. | Low | **Accept:** the batches are small or the queue needs them. |
| A17 | L5 | Go, Java | `pkg/auth/service.go:471`; `application/Accounts.java:465` | A failed write to the security audit trail is discarded. Nothing logs it. The Java comment says that the store logs the problem, but it does not. | Medium | **Fix: should log.** Log the action name and the error. Do not log the actor, the target or the address. |
| A18 | L5 | Go, Java | `pkg/pipeline/pipeline.go:448`; `application/Pipeline.java:222` | A failed enqueue is logged and then ignored. The event stays `queued` and no job sends it. No metric counts it. Critical events do not use the queue. | Medium | **Fix:** add a counter metric (Go) and keep the behaviour. A retry needs a design, so **track** it to milestone 48. |
| A19 | L5 | Go, Java | `pkg/server/mcp_handlers.go:94-106`; `interfaces/McpApi.java:166-170` | The MCP explain tool answers `event not found` when the database read fails. Nothing logs the error. | Low | **Fix: should log.** |
| A20 | L5 | Go | `pkg/auth/service.go:233` | A failed delete of expired sessions is discarded. (Java does not discard it: the sign-in fails.) | Low | **Fix: should log.** |
| A21 | L5 | Go | `pkg/server/server.go:346` | If the Novu provider cannot start, the service uses SMTP and says nothing. The configuration check makes this unlikely. | Low | **Fix: should log.** |
| A22 | L5 | Go | `pkg/auth/oidc.go:170`, `:352` | A failed request to the identity provider gets a fixed text. The cause is lost, so a sign-in problem is hard to find. | Low | **Fix: should log** the cause. Do not log the form or the client secret. |
| A23 | L5 | Java | `infrastructure/Config.java:213` | An operator webhook URL that cannot be read adds no allowed host, with no message. | Low | **Fix: should log** the setting name only, not the URL. |
| A24 | L5 | Java | `infrastructure/PostgresEventRepository.java:72` | `ON CONFLICT DO NOTHING` and the row count is ignored. A second delivery at the same time is not seen. | Medium | **Track:** this is F2, milestone 45b (Java reservation). |
| A25 | L5 | Go | Each `Close` and `Rollback`: see [discarded errors](#discarded-errors) | The `std-error-handling` preset hides these. Each query loop also checks `rows.Err()`. | Low | **Accept:** nothing can act on the error, and no data is lost. |
| A26 | L5 | Go | See [discarded errors](#discarded-errors) | Row counts after a successful statement, response writes, encodes of fixed types, patterns that were checked before, and reads of error bodies. | Low | **Accept:** the call cannot fail here, or the next line handles the result. |
| A27 | L5 | Go, Java | See [discarded errors](#discarded-errors) | Errors that the service logs and then continues: fail-open checks (F7), worker retries, the delivery record, log rows, scheduled work. | Low | **Accept:** each one has a retry, a lease or a documented fail-open rule. A18 is the exception. |
| A28 | L5 | Java | See [discarded errors](#discarded-errors) | Empty or comment-only `catch` blocks, ignored `executeUpdate` counts and ignored task futures. | Low | **Accept:** see the reasons in that section. |

No index on `events` is proposed. The one proposed index (A03) is on `event_trail`.

### Discarded errors

**Go.** `errcheck` with `check-blank: true` and no exclusion preset gives the full list. The command is in [how to run the audit again](#how-to-run-the-audit-again). It also skips the two `//nolint:errcheck` lines, which are in this table.

| Locations | Class |
|---|---|
| `rows.Close`: `attention/postgres.go:58`; `auth/pgstore.go:89`, `:177`; `delivery/pgqueue.go:186`, `:209`; `event/postgres_repository.go:157`, `:270`, `:283`, `:314`; `event/postgres_reservation.go:17`, `:78`; `event/recipient_lookup.go:82`; `feedback/postgres.go:44`, `:103`; `feedback/tenant_signals.go:114`; `inbox/postgres.go:48`, `:68`, `:106`, `:124`; `insights/tenant_feedback_postgres.go:64`; `learning/postgres.go:57`; `learning/tuning_postgres.go:65`, `:223`, `:313`; `overrides/postgres.go:27`; `rules/store.go:56`; `rules/tenant_store.go:87` | Fine (A25) |
| `resp.Body.Close`: `auth/oidc.go:173`, `:355`; `callbacks/sender.go:86`; `claude/client.go:89`; `delivery/novu.go:101`; `delivery/slack_bot_provider.go:127`; `delivery/webhook_provider.go:97`; `mcp/httpbackend.go:95`; `ollama/service.go:65`, `:143`; `sms/http.go:75`; `sms/sns.go:84`; `telemetry/otlp.go:233` | Fine (A25) |
| Other `Close` and `Rollback`: `cmd/migrate/main.go:37`; `actions/postgres.go:35`; `db/migrate.go:35`, `:57`; `rules/store.go:82`; `mail/mail.go:46`, `:53`; `db/dbtest/dbtest.go:37`, `db/dbtest/isolated.go:57` (test helper) | Fine (A25) |
| `RowsAffected` after a successful statement: `auth/pgstore.go:108`; `delivery/pgqueue.go:131`, `:150`; `overrides/postgres.go:56`. The `pq` driver does not fail here | Fine (A26) |
| Response writes: `apidocs/apidocs.go:140`, `:167`; `server/action_handlers.go:119`; `server/mcp_handlers.go:130`; `metrics/instruments.go:83`, `:88`, `:220`-`:222`, `:230`; `metrics/metrics.go:142`-`:168`. The client is gone when they fail | Fine (A26) |
| Fixed types that always encode: `attention/llm/prompts.go:114`; `auth/oidc.go:364`; `pagination/pagination.go:33`; `sms/http.go:84` | Fine (A26) |
| Patterns that the API checked before: `preferences/preferences.go:199`; `preferences/tenant.go:175` | Fine (A26) |
| Reads of a reply that the next line checks, or that is thrown away: `auth/oidc.go:174`; `delivery/slack_bot_provider.go:128`; `mcp/httpbackend.go:119`; `callbacks/sender.go:87`; `delivery/novu.go:102`; `telemetry/otlp.go:234`; `traces/traces.go:236` (cost 0) | Fine (A26) |
| `auth/service.go:233` | Should log (A20) |
| `auth/service.go:471` | Should log (A17) |
| `server/server.go:346` (an `err` branch that does not use the error) | Should log (A21) |
| `crypto/rand.Read` with `_, _ =` (the call never returns an error): `attention/digest.go:310`; `auth/service.go:476`; `delivery/queue.go:108`; `feedback/service.go:196`; `learning/tuning.go:680`; `overrides/overrides.go:248`; `server/auth_handlers.go:469`; `telemetry/telemetry.go:353`, `:361` | Fine |
| Logged and then ignored: `pipeline/pipeline.go:436`, `:449` (A18), `:467`, `:525`, `:546`, `:576`, `:678`; `pipeline/tenant.go:415`, `:456`; `pipeline/tenant_slack.go:65`, `:76`, `:129`; `attention/worker.go:74`, `:101`, `:106`, `:124`, `:132`; `attention/digest.go:215`, `:300`; `delivery/dispatcher.go:221`, `:261`, `:286`; `learning/app_suggestions.go:365`, `:456`; `learning/tuning.go:182`, `:187`, `:227`, `:528`, `:539`, `:588`; `server/retention.go:20`; `server/tuning_handlers.go:46`; `server/attention_handlers.go:68`; `server/feedback_handlers.go:152`; `server/handlers.go:237`; `util/util.go:18` | Fine (A27), except A18 |
| `learning/tuning.go:448` (the heuristic does not fail); `attention/digest.go:230` (no highlight for that event) | Fine |
| Error branches that answer with a fixed text or a default: the input checks (parse, URL, time and limit checks) in `actions`, `auth`, `callbacks`, `config`, `contacts`, `feed`, `inbox`, `mcp`, `pagination`, `policy`, `preferences`, `rules`, `server`, `sms` and `telemetry` | Fine: the caller gets the refusal |
| `server/mcp_handlers.go:96` | Should log (A19) |
| `auth/oidc.go:170`, `:352` | Should log (A22) |

The `_` values from type assertions (`x, _ := m["k"].(string)`) and from `strings.Cut` are not errors.

**Java.**

| Locations | Class |
|---|---|
| `application/Accounts.java:465` | Should log (A17) |
| `interfaces/McpApi.java:168` | Should log (A19) |
| `infrastructure/Config.java:213` | Should log (A23) |
| `infrastructure/PostgresEventRepository.java:72` | Track (A24) |
| Ignored `executeUpdate` counts: `DigestStores.java:77`; `FeedbackStores.java:183`; `LearningStores.java:86`; `PostgresAccountStore.java:52`, `:214`; `PostgresDeliveryStore.java:81`; `PostgresRuleStore.java:56`, `:63`; `TuningStores.java:150`, `:253`, `:279` | Fine: inserts, upserts and updates where no caller needs the count |
| `Feedback.java:156` (already removed), `Learning.java:337` (a new suggestion) | Fine |
| `Config.java:368`, `OtlpExporter.java:93` | Fine: a later line reports the value |
| `Digests.java:141` (no highlight); `Providers.java:188` (the status decides the result); `RawJson.java:36`, `:61`, `Cursor.java:43`, `Notify.java:137`, `Predicates.java:148`, `PasswordHasher.java:78`, `Signature.java:23` and the `NumberFormatException` blocks in `interfaces/` (the caller refuses the value) | Fine |
| Logged and then ignored: `Main.java:193`; `Digests.java:191`; `Dispatcher.java:78`, `:144`; `Pipeline.java:222` (A18), `:254`, `:277`, `:296`, `:358`, `:387`; `Tuning.java:380`, `:388`, `:567`, `:583`, `:818`, `:829`; `Providers.java:257` | Fine (A27), except A18 |
| Futures of scheduled tasks: `Dispatcher.java:75`, `Digests.java:181`, `Tuning.java:809`, `:811`. Each task catches `RuntimeException`. An `Error` stops that schedule with no message | Fine (A28) |

### Noticed outside L2 to L5

These are not fixed and are not in the table. The owner can add them to 46b.

- The Go count of active admins does not check `status` (`pkg/auth/pgstore.go:124`). The Java count does (`PostgresAccountStore.java:134`).
- Some Java log lines write the error text of a send with no redaction (`interfaces/HttpApi.java:246`, `AgentApi.java:97`). The Go service uses `delivery.RedactError`. Mail errors are masked at their source in Java.

### Request statement counts (L3)

PostgreSQL logged each statement (`log_statement=all`). The service had the seed data. Each count is the smallest of the runs. Higher counts came from the background work of the service.

| Request | Go | Java | Grows with rows? |
|---|---|---|---|
| Inbox list | 2 | no route | No. But one statement reads all state rows (A01) |
| Inbox item | 3 | no route | No |
| Analytics / activity | 2 / 3 | no route | No |
| `GET /events`, traces, explain | 1 each | 1 each | No |
| Digests | 1 | 1 | No |
| Learning suggestions / adjustments / runs | 5 / 1 / 1 | 5 / 1 / 1 | No |
| Deliveries | 2 | 2 | No |
| Rules / overrides | 1 / 0 | 1 / 0 | No (overrides are in memory) |
| MCP recent events, MCP explain | 1 each | 1 each | No |
| Integrations | 1 | not measured | No |
| `/v1` feed, analytics, rules | 1 each | no route | No |
| `/v1` learning suggestions | 2 | no route | No |
| Bulk action, 10 ids | 22 | no route | **Yes:** 2 for each id (A05) |
| Mark all read | 666 and 1,014 | no route | **Yes:** 1 for each unread notification (A02) |

No read endpoint has an N+1 pattern. The two write actions of the inbox have one.

### Query plans (L4)

PostgreSQL 16.16 in Docker Desktop on Windows 11, image `postgres:16`. The times change from run to run. Use them to compare, not as a promise.

The seed data: 200,000 events over 30 days (one each 13 s); 70 percent tenant `default` and 30 percent tenant `acme` (500 recipients); 100,000 delivery jobs (about 1 percent dead); 18,181 feedback rows; 46,666 state rows and 46,666 trail rows; 50,000 audit rows; 5,000 sessions and learning runs; 1,000 users and tenant rules. The payload of each event has about 500 bytes. Real GitHub payloads are larger.

| Statement | Time | Plan |
|---|---|---|
| Recent events (`LIMIT 1000`) | 1 to 3 ms | Index on `created_at`, backwards |
| Delayed, claim, feed, recipient, task and key lookups | less than 5 ms | Index |
| `inbox.All` (A01) | about 300 ms | Sequential scan of `events` and of `notification_state` |
| `inbox.RecentTrail` (A03) | 270 to 300 ms | Parallel sequential scan of `events`, then a sort |
| Delivery claim | 1 to 3 ms | `delivery_jobs_tenant_idx` and `delivery_jobs_due_idx` |
| Delivery status count (A06) | 48 to 170 ms | Sequential scan |
| Queue depth, daily SMS count | less than 10 ms | Index |
| Tenant signal count (A09) | 145 to 460 ms | Parallel sequential scan of `events` |
| Tenant feedback report (A08) | 1.1 to 1.8 s | Bitmap index scan, then a sort on disk |
| Learning feedback read (`LIMIT 5000`) | 4 to 11 ms | Index |
| All other statements | less than 25 ms | Small tables |

The Java statements have the same shape as the Go statements. Run with `psql`, they gave the same plans: recent events 3 ms, status count 77 ms, claim 2 ms, feedback 6 ms.

### SQL call sites (L2)

A number is the line of a call. **K**: a key or one row. **L**: `LIMIT`. **C**: the service sets a maximum (rules: 100 console, 1,000 for a tenant) or one day bounds the rows. The test helper `db/dbtest` has 3 more calls, which are not listed. In Java, some lines are calls of the `exec` and `count` helpers, and the helper is listed too.

**Go: 101 call sites.**

| File | Calls | Bounded by key or one row (K) | `LIMIT` (L) | Capped (C) | Unbounded (finding) |
|---|---|---|---|---|---|
| `actions/postgres.go` | 2 | 36, 64 | - | - | - |
| `attention/postgres.go` | 3 | 29, 77 | 54 | - | - |
| `auth/pgstore.go` | 16 | 50, 60, 65, 70, 77, 103, 130, 138, 148, 154, 166 | 173 | - | 85, 117, 124 (A10); 160 (A14) |
| `callbacks/postgres.go` | 3 | 24, 37, 50 | - | - | - |
| `contacts/postgres.go` | 3 | 24, 39, 51 | - | - | - |
| `db/migrate.go` | 2 | 59, 385 | - | - | - |
| `delivery/pgqueue.go` | 9 | 53, 69, 125, 135, 146 | 102, 158 | 203 | 182 (A06) |
| `event/feed.go` | 1 | - | 59 | - | - |
| `event/postgres_repository.go` | 9 | 31, 245, 266, 279, 309 | 132, 211, 229 | - | 293 (A13) |
| `event/postgres_reservation.go` | 4 | 11, 74, 96, 113 | - | - | - |
| `event/recipient_lookup.go` | 3 | 62, 78 | 96 | - | - |
| `feedback/postgres.go` | 4 | 23, 74 | 36, 95 | - | - |
| `feedback/tenant_signals.go` | 1 | - | - | - | 100 (A09) |
| `inbox/postgres.go` | 6 | 64, 79, 94, 101 | - | - | 44 (A01); 119 (A03) |
| `insights/tenant_feedback_postgres.go` | 1 | - | - | - | 60 (A08) |
| `learning/postgres.go` | 3 | 29, 39 | 52 | - | - |
| `learning/tuning_postgres.go` | 15 | 38, 50, 80, 121, 151, 158, 177, 203, 281, 285, 298 | 60, 191, 308 | - | 214 (A12) |
| `overrides/postgres.go` | 3 | 41, 52 | - | - | 23 (A11) |
| `preferences/personal.go` | 2 | 115, 135 | - | - | - |
| `preferences/postgres.go` | 2 | 23, 42 | - | - | - |
| `preferences/tenant_postgres.go` | 3 | 32, 57, 81 | - | - | - |
| `rules/store.go` | 3 | 91 | - | 52, 83 | - |
| `rules/tenant_store.go` | 3 | 115, 127 | - | 83 | - |

**Java: 53 call sites.**

| File | Calls | Bounded by key or one row (K) | `LIMIT` (L) | Capped (C) | Unbounded (finding) |
|---|---|---|---|---|---|
| `Database.java` | 1 | - | 69 | - | - |
| `DigestStores.java` | 3 | 71, 103 | 86 | - | - |
| `FeedbackStores.java` | 5 | 95, 117, 171 | 194 | - | 76 (A11) |
| `LearningStores.java` | 3 | 80, 95 | 111 | - | - |
| `PostgresAccountStore.java` | 15 | 43, 63, 101, 139, 151, 164, 169, 179, 212 | 192 | - | 86, 119, 129, 134 (A10); 174 (A14) |
| `PostgresDeliveryStore.java` | 12 | 67, 79, 110, 116, 118, 126, 134, 149 | 94, 164 | 181 | 196 (A06) |
| `PostgresEventRepository.java` | 3 | 49, 81 | 94 | - | - |
| `PostgresRuleStore.java` | 3 | 58 | - | 35, 55 | - |
| `TuningStores.java` | 8 | 135, 159, 193, 248, 255, 271 | 175, 290 | - | - |

### How to run the audit again

Start a database of your own:

```bash
docker run -d --name pg-audit -e POSTGRES_USER=attention -e POSTGRES_PASSWORD=attention \
  -e POSTGRES_DB=attention -p 55436:5432 postgres:16 -c log_statement=all
cd go-server/notification-service
export TEST_DATABASE_URL='postgres://attention:attention@localhost:55436/attention?sslmode=disable'
```

L4, the Go statements:

```bash
go test -count=1 -tags "integration audit" ./pkg/db -run TestAuditQueryPlans -v
```

L4, the Java statements, and the data for L3:

```bash
docker exec pg-audit createdb -U attention audit
DATABASE_URL='postgres://attention:attention@localhost:55436/audit?sslmode=disable' go run ./cmd/migrate
docker exec -i pg-audit psql -U attention -d audit < pkg/db/testdata/audit_seed.sql
docker exec -i pg-audit psql -U attention -d audit < pkg/db/testdata/audit_java_explain.sql
```

L3: start the service with the settings below. Send one marker statement with `psql`, call one endpoint, then send a second marker. Count the `statement:` and `execute` lines between the markers in `docker logs pg-audit`. Do not count the statements of the background work (the worker claim, the delayed list and the adjustment refresh). Repeat each call and use the smallest count.

```bash
API_KEY=audit-key PORT=18461 DISPATCHER_ENABLED=false EVENT_RETENTION=0 ATTENTION_WORKER_INTERVAL=1h \
  DATABASE_URL='postgres://attention:attention@localhost:55436/audit?sslmode=disable' \
  go run ./cmd/notification-service
curl -H 'X-API-Key: audit-key' http://localhost:18461/api/notifications
```

L5, Go: save this file as `errcheck.yml`, then run `golangci-lint run -c errcheck.yml ./...`. For Java, search for `catch` and for `executeUpdate`, `submit` and `schedule`, and read each result.

```yaml
version: "2"
run:
  tests: false
linters:
  default: none
  enable: [errcheck]
  settings:
    errcheck:
      check-blank: true
issues:
  max-issues-per-linter: 0
  max-same-issues: 0
```

Remove the database: `docker rm -f pg-audit`.

### Database changes
None. The seed data goes only into a database of your own. Java has no change.

### Tests
- **Harness:** `TestAuditQueryPlans` passed against PostgreSQL 16.16.
- **Gates:** `gofmt -l .`, `go vet` (tags `integration`, and `integration audit`) and `golangci-lint` v2.15.0 (0 issues, also on the harness).
- **Unit tests:** `go test ./...` passed. Total coverage 84.4 percent. No product code changed, so this phase does not change coverage.
- **Integration tests:** `go test -tags integration ./...` passed against a database of its own.
- **Docs:** the strict MkDocs build passed.
- **Critical path:** no pipeline code changed. The invariant tests and the contract files pass unchanged in Go. The Java tests were not run.

### Not done in this phase
- **`-race`.** This computer has no cgo. CI runs it.
- **The CI step.** No CI run shows the new `go vet` tags yet.
- **A production database.** The data is synthetic. The conclusions apply to the shapes that are stated above.
- **Java L3** counts only the routes in the table. Java has no inbox, analytics, activity or `/v1` routes.
- **Statement times with no logging.** The L3 runs had `log_statement=all`.

### Review checklist
- [ ] Select the findings for 46b. The **fix** rows are A01, A02, A03, A04 (state read), A05, A17, A18 (counter) and A19 to A23.
- [ ] Set retention periods, or decline them (A07).
- [ ] No file of product code changed.
- [ ] The CI step `go vet -tags "integration audit" ./...` passes on the pull request.

## Phase 46c: what was built

- **Table.** The CI job `go-service` writes a coverage table for each package to the job summary. The data comes from the `coverage:` lines in `test.log`.
- **Gate.** `go-server/notification-service/scripts/coverage-gate.sh` fails if a package is below 80 percent and is not an exception. It also fails in these conditions:
  - An exception has no reason.
  - An exception matches no package.
  - The log has no coverage lines.
- **Script tests.** `scripts/coverage-gate_test.sh` uses a sample log. CI runs it before the gate.
- **Exceptions** (`coverage-exceptions.txt`):

| Package | Reason |
|---|---|
| `cmd/migrate` | Process entry point. It connects to PostgreSQL, migrates and exits |
| `cmd/notification-service` | Process entry point. It only loads the settings and starts `pkg/server` |
| `pkg/db/dbtest` | Helper for integration tests. It has no tests of its own |

### Decisions made while building
- **Owner decisions of 2026-12-05.** CI measures coverage with the integration tests. There is a gate for each package with an exception file.
- **Database packages are not exceptions.** CI measures them with PostgreSQL, and they pass. An exception would remove their gate. The exception file names them in a comment.
- **The gate is a shell script.** It needs no new tool, and it runs on a sample log without Go.
- **No product code change.** A test calls `main` of `cmd/mcp-server` with pipes, so that package needs no exception.

### Database changes
None.

### Tests and coverage
| Package | Before | After |
|---|---|---|
| `cmd/mcp-server` | 60.9 | 82.6 |
| `pkg/mail` | 74.4 | 97.7 |
| `pkg/util` | 0.0 | 100.0 |

The other packages did not change. No test in `pkg/pipeline` or `pkg/delivery` changed.

### Not verified
- **`-race`.** This computer has no cgo. CI runs it.
- **The job summary.** A test writes the table to a local file. Read the summary of the CI run on the pull request.

### Known problem
- `TestPostgresSaveExistsListRoundTrip` in `pkg/event` failed one time in a full local integration run. It read two events, but it expects one. The package passed when it ran alone. The test uses the shared database. This phase does not change it.
- **Fixed later** (`fix/flaky-tests`, owner decision B2). The cause: the integration tests of all packages run at the same time on one database. An event that a test of a different package wrote came into `List`. Each test in `pkg/event/postgres_integration_test.go` now uses `dbtest.OpenIsolated`, so it has a database of its own. The tests no longer run `TRUNCATE events CASCADE` on the shared database, so they no longer remove the rows of other packages' tests.
- **Fixed later: `TestPostgresStoreContract` and `TestMigrateAllIsSafeUnderConcurrentStartup`** (`fix/flaky-ci`, owner question R6). Both tests failed in CI with the same fault, and the fault was in production code, not in a limit.
  - Symptoms. `TestPostgresStoreContract` (for example in `pkg/actions`) failed on `master` with `migrate: build index events_merged_into_idx: pq: canceling statement due to user request (57014)` and with `acquire migration lock: context deadline exceeded`, each after the 30 second setup limit. `TestMigrateAllIsSafeUnderConcurrentStartup` failed once in PR #109 after its 180 second limit. The next replica test logged `acquire migration lock: context deadline exceeded` three times and `build index events_held_idx: context deadline exceeded` once.
  - Cause. `CREATE INDEX CONCURRENTLY` takes its snapshots and then waits for the end of each transaction that was running a statement at that moment. `MigrateLocked` and `BuildIndexes` polled the advisory lock inside one transaction that stayed open between two polls. A poll that ran when the build took its snapshots put that transaction on the wait list of the build. The same transaction waited for the advisory lock that the build holds. Each waited for the other until the context ended. The chance is small for one poll, but many replicas or many test packages poll together on a fresh database.
  - Evidence. A run of 8 processes at once, 6 runs each, of the replica test gave 2 failed processes in each of two batches. While one build was stuck, `pg_stat_activity` and `pg_locks` showed `CREATE INDEX CONCURRENTLY` waiting (`virtualxid`, not granted) for a backend that was `idle in transaction` with the query `pg_try_advisory_xact_lock`. The build and the lock wait were in the same database. A build in a different database does not wait for it (checked with two databases). For the shared database, 10 processes of the `pkg/actions` contract test started together on a fresh database, 8 times: the old code failed 30 of 80 processes with the two messages above; the new code failed 0 of 80.
  - Fix (production code, small). `acquireLock` in `pkg/db/indexes.go` tries the lock in a transaction of its own and ends that transaction (`Rollback`) when the lock is not free. Only the transaction that holds the lock stays open. `MigrateLocked` and `BuildIndexes` use it. A side effect is good: a poll that took the lock while a build ran no longer keeps the lock.
  - Regression test. `TestAReplicaThatWaitsForTheLockKeepsNoTransactionOpen` holds the lock, lets a replica wait for 3 seconds and fails if a transaction of the replica is older than 2 seconds. It failed on the old code (`kept a transaction open for 2.1 s`) and passes on the new code.
  - No limit was made longer. The tests still use the same limits.
- **Fixed later: `SacredInvariantTest.aCollectorThatHangsNeverDelaysACriticalEvent`** (Java; `fix/flaky-ci`, owner question R6). It had not failed yet. Cause: the test measured speed. It failed when 20 events took 2 seconds or more, so a loaded machine could fail it with no fault in the code. Fix: the same way as `aScrapeStuckOnTheQueueDoesNotDelayACriticalEvent`. The collector waits on a latch that the test opens only after the 20 events end. The events run on their own thread, and the test waits for them with the guard time-out `HANG_GUARD` (30 seconds). The guard does not measure speed. The test still fails when an event waits for the collector. Mutation check: `OtlpExporter.export` changed to `queue.put(span)` (a blocking send) made the test fail with `20 critical events must not wait for the collector` after 30 seconds. The original code passes. The test still asserts that all 20 events are sent inline and that the full buffer drops spans. No production code changed.

## Phase 46b

Phase 46b is not started. Its scope is in the [plan](milestone-46-plan.md#phase-46b-fixes-from-the-audit-provisional). It gets its own section here when it starts.
