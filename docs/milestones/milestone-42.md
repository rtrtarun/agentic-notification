# Milestone 42: metrics (Go counters, Java `/metrics`, Java analytics)

Plan: [milestone-42-plan.md](milestone-42-plan.md). The owner approved it on 2026-12-05. The owner's answers to its questions are at the end of that file. There are three slices, 42a to 42c. Each slice has one PR against `master`. Work stops after each slice.

**State (2026-12-27): 42a, 42b and 42c are merged.**

| Slice | Phase | Scope | Status |
|---|---|---|---|
| 42a | 42a | Go: decision, budget, digest, delivery and span-export counters, the queue gauge, the `/metrics` method check, `docs/metrics.md`, the dashboard and scrape files, contract file `30-metrics.json` | merged |
| 42b | 42b | Java: `/metrics` with the same names, `/healthz`, `Authorization: Bearer`, route labels | merged |
| 42c | 42c | Java: `/api/analytics`, `/api/activity` and the read-only inbox projection (contract `31-analytics.json`) | merged (PR #87) |

## Phase 42a: Go metrics, names and dashboard

### What was built
- **Counters and gauge** (names, labels and closed label sets are in [metrics.md](../metrics.md)):
  - `attention_decisions_total{class,status}`. Counted at ingest only.
  - `attention_budget_checks_total{result}`. Never counted for a critical event.
  - `attention_digests_total` and `attention_digest_events_total`. Counted when a digest is stored.
  - `delivery_inline_total{result}`. One count for each finished inline delivery of a critical event.
  - `delivery_jobs_total{channel,result}` (`sent`, `retry`, `dead`) and `delivery_capped_total{channel}`.
  - `span_export_spans_total{result}`. Read from the OTLP exporter at each scrape.
  - `delivery_queue_jobs{status}` gauge (`pending`, `sending`, `dead`). Read from the store at each scrape.
- **Hooks, by constructor injection:** `pipeline.Recorder` (`WithRecorder`), a dispatcher `Recorder` (`delivery.Dispatcher.WithRecorder`) and a digest `DigestRecorder` (`attention.Generator.WithRecorder`). The type `*metrics.Registry` implements all three. A nil recorder does nothing.
- **`delivery.Store.Depth`** on the memory store and on PostgreSQL. It counts `pending`, `sending` and `dead` jobs of every tenant. It uses one grouped query on the existing columns. No migration is needed.
- **Scrape-time read:** the queue gauge has a 2-second timeout. If the read fails, only its lines are left out. The answer is still 200. The service writes the log line `metrics gauge unavailable`. The log line holds no secret from the error text (`delivery.RedactError`).
- **`GET /metrics` method check:** any method other than GET gets 405 `method not allowed` with `Allow: GET`.
- **Documentation:** [metrics.md](../metrics.md) is new, and it is in the site navigation. It covers the type, labels, meaning and reporter of each metric. It also covers what is counted when, aggregation across replicas (sum the counters; use `max` for the database gauge), PromQL examples, suggested alerts and scraping.
- **Deploy files:**
  - `deploy/grafana/attention-overview.json` is the Grafana JSON model. Its panels show: request rate, p99 by route, 5xx ratio, decisions by class and status, critical inline failures, budget exceeded, digests, queue depth, dead letters, capped jobs by channel and dropped spans.
  - `deploy/prometheus/prometheus.yml` scrapes both services with a Bearer `credentials_file`.
  - No container is added.
- **Contract:** `docs/contract/30-metrics.json` is marked `goOnly` until 42b. The plan named it `29-metrics.json`. But 28 is SMS (41a), and 29 is reserved for the channels phase 41d. So the file takes number 30. `docs/contract/providers/metrics-render.txt` is the render of a fixed registry. `TestRenderMatchesTheSharedFixture` reads it. 42b must match it byte for byte. The Go contract runner gains `headers`, `textContains` and `textAbsent`. The Java runner adds them in 42b.
- **Contract numbering from here:** later files shift by one number. 41d is `29-channels`. 42c is `31-analytics`. 43g is `32-inbox`. 43h is `33-inbox-actions`. Plans and records written before this note keep their old numbers.
- **Other:**
  - `/metrics` is listed in [api-reference.md](../api-reference.md).
  - `agents.md` section 4 lists `Depth` as the deliberate tenant-filter exception.
  - The package READMEs (`metrics`, `pipeline`, `delivery`, `attention`, `server`) and `docs/contract/README.md` are updated.

### Decisions made while building
- **Scope:** the whole deployment, all tenants, no tenant label (owner question 1). `Depth` is the one new exception to the tenant filter.
- **Closed label sets exist at zero from start-up.** Each `class` and `status` pair, each `channel` and `result` pair, and each queue status is written on every scrape, from the first scrape. The two HTTP metrics appear after their first request, as before.
- **A critical Slack direct message to an app user counts in `delivery_inline_total`, apart from its email.** Each one is a separate inline send with its own result. A person who cannot be reached inline counts nothing.
- **A capped job counts twice.** It counts once in `delivery_capped_total`, and once as `delivery_jobs_total{result="dead"}`.
- **Decisions are counted at ingest only** (owner question 5). With `ATTENTION_ASYNC=true`, an event that the worker decides later shows as `queued`. This keeps the count the same in Go and in Java. Java has no worker.
- **The `_sum` value of the latency histogram is written with `strconv.FormatFloat(..., 'f', -1, 64)`, not `%g`.** A very small sum is never written in exponent form. This changes the text of an existing line. The value is the same.
- **`/metrics` answers 405 for other methods** (owner question 4).
- **The queue gauge is read for the whole deployment.** Two replicas report the same numbers. The dashboard uses `max` for this gauge.

### Database changes
None. `Depth` reads existing columns and the existing status index. No migration was added or changed. Java has no work in this phase.

### Tests
These tests exist in the repository:
- `pkg/metrics`: `TestRenderMatchesTheSharedFixture` (the render fixture), `TestInstrumentCountsAndClosedLabelSets`, `TestSpanCountsAreShownWhenExportIsOff`, `TestAFailingGaugeLeavesOutOnlyTheGauge`, `TestNilRegistryIgnoresRecorderCalls`, `TestConcurrentCounting`, `TestEveryPipelineDecisionHasASeries`, `TestEveryRenderedMetricIsDocumented` (every rendered name is in `docs/metrics.md`), `TestDashboardQueriesUseOnlyDocumentedMetrics` (every name in the dashboard JSON is documented). The existing `metrics_test.go` tests still pass.
- `pkg/delivery`: `depthContract` runs on the memory store (`TestMemoryStoreDepth`) and on PostgreSQL (`TestPostgresStoreDepth`, integration tag). `TestDispatcherRecordsSentRetryAndDead` and `TestDispatcherRecordsACappedJob`.
- `pkg/pipeline`: `TestRecorderSeesDecisionsBudgetAndInlineSends` (includes no budget check for a critical event), `TestRecorderSeesAnUnavailableBudget`, `TestCriticalEventIsUnchangedByTheRecorder` (same stored result with the recorder on and off), `TestRecorderSeesTenantDecisionsAndCriticalSends`, `TestRecorderSeesTheCriticalSlackMessage`.
- `pkg/attention`: `TestGeneratorRecordsEveryStoredDigest`.
- `pkg/server`: `TestContract` runs `30-metrics.json` on Go. `TestMetricsAnswersOnlyGet`, `TestMetricsShowTheQueueAndTheDecisions`, `TestMetricsKeepAnsweringWhenTheQueueCannotBeRead`, `TestASlowScrapeDoesNotDelayACriticalEvent` (timed: a scrape blocked on `Depth` does not hold up a critical webhook), `TestMetricsShowTheSpanExportersCounts`.

Coverage of the changed packages. Measured in this phase with `go test -count=1 -cover`, without `-race` (see below): `pkg/metrics` 97.2 percent, `pkg/pipeline` 96.3, `pkg/delivery` 82.5, `pkg/attention` 89.4, `pkg/server` 86.5. The CI gate is 80 percent. The coverage of the whole module was not measured in this phase.

**Verified in this phase:** `go test -count=1` passes for `pkg/metrics`, `pkg/pipeline`, `pkg/delivery`, `pkg/attention` and `pkg/server`.

**Not verified in this phase:**
- `TestPostgresStoreDepth` and the other PostgreSQL integration tests did not run. No `TEST_DATABASE_URL` was set.
- `-race` did not run. The machine has no cgo compiler. CI runs it.
- The dashboard JSON was not imported into a running Grafana. The test checks metric names only. It does not check that Grafana loads the file or that the panels render.
- The Prometheus example did not run against a server.
- Java: nothing was run. Java is unchanged in 42a. It skips `30-metrics.json` as a Go-only file.
- `govulncheck` is **not** reported as passing. It lists four standard-library vulnerabilities in the pinned `go1.26.11` toolchain. This change does not touch them.

### Not done in this phase
- Java `/metrics`, `/healthz`, `Authorization: Bearer` and the Java route labels (42b).
- Java analytics, activity and the inbox projection (42c).
- Import of the dashboard into Grafana, and any Prometheus or Grafana container. The owner chose files only (question 2). The container question belongs to milestone 49.
- Tenant-level metrics. The scope is the whole deployment (question 1).

### Review checklist
- [ ] Every name and label in [metrics.md](../metrics.md) matches the code. The render and dashboard tests check the names.
- [ ] No label contains a tenant, person, event, rule, address, repository or path.
- [ ] The `Depth` exception is in `agents.md` section 4. `Depth` is not shown to any person.
- [ ] The critical tests pass with the recorder on and off. No budget check is made for a critical event.
- [ ] Import `deploy/grafana/attention-overview.json` into Grafana by hand. Check that every panel loads.
- [ ] The 405 answer for other methods, and the new `_sum` text, are accepted.
- [ ] The contract numbering note above is accepted: 30 for metrics. Later files shift by one number.

## Phase 42b: Java `/metrics`, `/healthz` and Bearer key

### What was built
- `infrastructure/Metrics` counts with `LongAdder` and renders the Go text. The label sets are closed, and each series exists from start-up.
- `application/Ports.Recorder` is the hook. `Pipeline`, `Dispatcher`, `Digests.Generator` and `NotifyApi` call it. Its methods do nothing by default.
- `GET /metrics` (`interfaces/MetricsApi`): 200, 401, 405 with `Allow: GET`, and 503. It needs the API key or a session.
- `DeliveryStore.depth()` on the memory store and on PostgreSQL, with Go's SQL. It counts every tenant.
- The span counts come from `OtlpExporter.stats()` at each scrape.
- `GET /healthz` gives the `/health` answer. It needs no key and has no trace.
- `Authorization: Bearer <key>` works on each protected route. `X-API-Key` wins when a request has both.
- `Routes` has Go's full route list, the `/v1/` collapse and the action link label. The log writes a `/v1/` path as its label.
- `ContractTest` now applies `textContains` and `textAbsent`. File `30-metrics.json` runs on both services.

### Decisions made while building
- **Unknown paths are not counted.** The Go service does not count a path that it does not serve. Java does the same.
- **The request is counted before the first byte of the answer leaves.** Thus a caller that has the answer also finds it counted.
- **A failed count changes nothing.** `GuardedRecorder` catches a `RuntimeException` from a recorder. The pipeline, the dispatcher and the digest generator use it. The first failure is logged with its type only.
- **The queue read has a 2-second bound.** The bound includes the wait for a database connection. The query also has a timeout.
- **A configured key is necessary for a header to count as a key.** Without `API_KEY`, a session can still sign the caller in, as in Go.

### Database changes
None. No migration. Java creates and alters no table.

### Tests
- `MetricsTest`: the shared render fixture, the closed label sets, the buckets, a failed and a slow queue read.
- `MetricsRecorderTest`: each call site in the pipeline, the dispatcher and the digest generator.
- `MetricsApiTest`: 401, 405, 503, the Bearer form, `/healthz`, route counts and a failed gauge.
- `RoutesTest`: the cases of Go's route label tests.
- `SacredInvariantTest`: a critical event is delivered and stored the same with and without metrics. No budget check occurs. A blocked scrape does not delay it.
- `SacredInvariantTest`: a recorder that throws does not stop the send or the save. A failed send behaves the same with and without metrics.
- `PostgresTenantIsolationTest`: `depth()` counts every tenant and no sent job.
- `ContractTest`: `30-metrics.json`.

### Verification
- `mvn clean verify` without a database: 513 tests, 0 failures. All coverage checks pass.
- `mvn clean verify` with PostgreSQL 16, with the schema from `go run ./cmd/migrate`: 552 tests, 0 failures. The 5 Redis tests are skipped.
- `go test ./pkg/server -run TestContract` passes.
- The strict documentation build passes.
- Redis tests did not run. CI runs them.

### Not done in this phase
- Java analytics, activity and the inbox projection (42c).
- A live Prometheus scrape of either service. No Prometheus server ran.

### Follow-ups from the critical invariant review
The `critical-invariant-guard` review passed with notes. The notes that stay open are these:
- No test shows the effect of scrape clients that stop reading. Add a test for stalled scrape clients.
- All requests share one pool of 16 threads. Stalled clients can use threads that a critical webhook needs.
- `depth()` can wait 5 seconds for a database connection. The 2-second query timeout does not include this wait. The scrape answers after 2 seconds, but the read continues.

### Later fix: a scrape test that failed under load
`SacredInvariantTest.aScrapeStuckOnTheQueueDoesNotDelayACriticalEvent` failed three times on a busy computer (owner decision M2, `fix/flaky-tests`). The causes:

- The critical webhook had a 1-second HTTP time-out. On a busy computer, the first request can take longer.
- The scrape used the 2-second gauge time-out. After 2 seconds the scrape ended, so the check "the scrape still waits" could fail.

The test now uses latches, not a speed limit. The queue read waits until the test opens a latch. The scrape gets a gauge time-out of 120 seconds through the now public constructor `Metrics(Duration)`, so it cannot end before the latch opens. The waits of the test are 30 seconds. They only stop a broken build from hanging. The test still proves the same fact: a webhook that waits for the scrape reaches its time-out, and the test fails.

### Review checklist
- [ ] Compare the Java `/metrics` text with the Go text on a running stack.
- [ ] Scrape both services with `deploy/prometheus/prometheus.yml`.
- [ ] Accept that unknown paths are not counted.

## Phase 42c: Java analytics and activity

### What was built
- `GET /api/analytics?range=24h|7d|30d` and `GET /api/activity?limit=1..200` in Java (`interfaces/InsightsApi`). An empty range means `7d`. A limit of 0 or no limit means 50.
- `application/Insights` is a port of the Go `insights` package: the totals, the attention summary, the time series, the top lists and the timeline.
- `application/InboxItems` is a port of the Go level, outcome and item rules. `domain/Level` and `domain/Outcome` are new.
- `application/Ports.InboxStateReader` reads state and trail rows. It has no write method.
- `infrastructure/InboxStateStores` has a PostgreSQL reader and a memory reader. The memory reader is empty, because Java does not write state before milestone 43.
- The PostgreSQL reader takes only rows of events with `tenant_id = 'default'`, with the same `EXISTS` filter as Go.

### Decisions made while building
- **The source is the newest 1,000 events** (owner question 42c Q1). Milestone 43 replaces it with SQL aggregates. `Insights.analyze` then stays as the memory implementation and the test oracle.
- **A level is a string, not an enum.** A stored priority override goes to the answer as it is, as in Go.
- **The contract file takes number 31.** The plan named it `30-analytics.json`, but number 30 is the metrics file.
- **A `limit` is read as Go reads it.** Only ASCII digits with an optional sign are a number. A number outside 1 to 200 gets the range message.

### Database changes
None. No migration. Java reads `notification_state` and `event_trail` and writes neither.

### Differences from Go
- A time in Java has 0, 3, 6 or 9 decimal places. Go removes all zeros at the end. Both forms are RFC 3339 in UTC.
- Without a database, Java has no state to read. The Go service can record inbox actions in memory, but Java has no inbox yet.

### Tests
- `InsightsTest`: the cases of the Go `insights_test` and of the Go level and outcome tests, the limits of the range, equal counts in byte order, and a critical event with a lower stored override.
- `InsightsApiTest`: the text of `null` and of whole numbers, the action lines, the limit forms, 500 and 503. Its event repository refuses each write.
- `PostgresTenantIsolationTest.inboxStateAndTrailAreNotRead`: a state row is read with all its columns. Tenant rows are not read.
- `ContractTest` and `TestContract`: `31-analytics.json`.

### Verification
- `mvn clean verify` without a database: 550 tests, 0 failures, 5 skipped (PostgreSQL and Redis), 91.7 percent of lines. All coverage checks pass.
- `mvn clean verify` with PostgreSQL 16, with the schema from `go run ./cmd/migrate`: 590 tests, 0 failures, 5 skipped (Redis), 95.5 percent of lines.
- `go test ./...` in the Go module passes, and `TestContract` runs `31-analytics.json`.
- `-race` did not run. No Redis test ran. CI runs both.

### Not done in this phase
- The inbox API and inbox actions in Java (milestone 43).
- SQL aggregates for the two paths (milestone 43).
- The contract file does not check action lines of the timeline. No shared path writes an action before milestone 43. Unit tests check them.

### Review checklist
- [ ] Compare `/api/analytics` and `/api/activity` of both services on one database with inbox actions.
- [x] Accept the number 31 for the contract file. Owner decision, 2026-12-28: accepted.
- [ ] Accept that a memory run of Java has no inbox state.
