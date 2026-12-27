# Milestone 42: metrics (Go counters, Java `/metrics`, Java analytics)

Plan: [milestone-42-plan.md](milestone-42-plan.md) (approved by the owner 2026-12-05; the owner's answers to its questions are at the end of that file). Slices 42a to 42c, one PR each against `master`, stopping after each.

**State (2026-12-27): 42a is built and awaiting review.** 42b and 42c are not started.

| Slice | Phase | Scope | Status |
|---|---|---|---|
| 42a | 42a | Go: decision, budget, digest, delivery and span-export counters, the queue gauge, the `/metrics` method check, `docs/metrics.md`, the dashboard and scrape files, contract file `30-metrics.json` | built, awaiting review |
| 42b | 42b | Java: `/metrics` with the same names, `/healthz`, `Authorization: Bearer`, route labels | not started |
| 42c | 42c | Java: `/api/analytics`, `/api/activity` and the read-only inbox projection (contract `31-analytics.json`) | not started |

## Phase 42a: Go metrics, names and dashboard

### What was built
- **Counters and gauge** (names, labels and closed label sets in [metrics.md](../metrics.md)):
  - `attention_decisions_total{class,status}`, counted at ingest only.
  - `attention_budget_checks_total{result}`, never for a critical event.
  - `attention_digests_total` and `attention_digest_events_total`, counted when a digest is stored.
  - `delivery_inline_total{result}`, one per finished inline delivery of a critical event.
  - `delivery_jobs_total{channel,result}` (`sent`, `retry`, `dead`) and `delivery_capped_total{channel}`.
  - `span_export_spans_total{result}`, read from the OTLP exporter at each scrape.
  - `delivery_queue_jobs{status}` gauge (`pending`, `sending`, `dead`), read from the store at each scrape.
- **Hooks, by constructor injection:** `pipeline.Recorder` (`WithRecorder`), a dispatcher `Recorder` (`delivery.Dispatcher.WithRecorder`) and a digest `DigestRecorder` (`attention.Generator.WithRecorder`). `*metrics.Registry` implements all three. A nil recorder is a no-op.
- **`delivery.Store.Depth`** on the memory store and on PostgreSQL. It counts `pending`, `sending` and `dead` jobs of every tenant with one grouped query on the existing columns. No migration.
- **Scrape-time read:** the queue gauge runs with a 2-second timeout. If it fails, only its lines are left out, the answer is still 200, and the log line `metrics gauge unavailable` is written without the error text's secrets (`delivery.RedactError`).
- **`GET /metrics` method check:** any method other than GET answers 405 `method not allowed` with `Allow: GET`.
- **Documentation:** [metrics.md](../metrics.md) (new, in the site navigation). It covers each metric's type, labels, meaning and reporter, what is counted when, aggregation across replicas (sum the counters; `max` for the database gauge), PromQL examples, suggested alerts and scraping.
- **Deploy files:** `deploy/grafana/attention-overview.json` (Grafana JSON model: request rate, p99 by route, 5xx ratio, decisions by class and status, critical inline failures, budget exceeded, digests, queue depth, dead letters, capped by channel, dropped spans) and `deploy/prometheus/prometheus.yml` (scrapes both services with a Bearer `credentials_file`). No container is added.
- **Contract:** `docs/contract/30-metrics.json`, marked `goOnly` until 42b. The plan named it `29-metrics.json`; 28 is SMS (41a) and 29 is reserved for the channels phase 41d, so the file takes 30. `docs/contract/providers/metrics-render.txt` is a render of a fixed registry, read by `TestRenderMatchesTheSharedFixture`; 42b must match it byte for byte. The Go contract runner gains `headers`, `textContains` and `textAbsent`; the Java runner gains them in 42b.
- **Contract numbering from here:** later files shift by one. 41d is `29-channels`, 42c is `31-analytics`, 43g is `32-inbox`, 43h is `33-inbox-actions`. Plans and records written before this note keep their old numbers.
- **Other:** `/metrics` is listed in [api-reference.md](../api-reference.md); `agents.md` section 4 records `Depth` as the deliberate tenant-filter exception; the package READMEs (`metrics`, `pipeline`, `delivery`, `attention`, `server`) and `docs/contract/README.md` are updated.

### Decisions made while building
- **Scope:** the whole deployment, all tenants, no tenant label (owner question 1). `Depth` is the one new exception to the tenant filter.
- **Closed label sets exist from start-up at zero.** Every `class` and `status` pair, every `channel` and `result` pair, and the queue statuses are written on every scrape from the first one. The two HTTP metrics appear after their first request, as before.
- **A critical Slack direct message to an app user counts in `delivery_inline_total` separately from its email.** Each is a separate inline send with its own result. A person with no way to be reached inline counts nothing.
- **A capped job counts twice:** once in `delivery_capped_total` and once as `delivery_jobs_total{result="dead"}`.
- **Decisions are counted at ingest only** (owner question 5). With `ATTENTION_ASYNC=true` an event the worker decides later shows as `queued`. This keeps the count the same in Go and in Java, which has no worker.
- **`_sum` of the latency histogram is written with `strconv.FormatFloat(..., 'f', -1, 64)`**, not `%g`, so a very small sum is never written in exponent form. This changes the text of an existing line; the value is the same.
- **`/metrics` answers 405 for other methods** (owner question 4).
- **The queue gauge is a whole-deployment read.** Two replicas report the same numbers, so the dashboard uses `max` for it.

### Database changes
None. `Depth` reads existing columns and the existing status index. No migration was added or changed, and Java has nothing to do in this phase.

### Tests
Tests that exist (names checked in the repository):
- `pkg/metrics`: `TestRenderMatchesTheSharedFixture` (the render fixture), `TestInstrumentCountsAndClosedLabelSets`, `TestSpanCountsAreShownWhenExportIsOff`, `TestAFailingGaugeLeavesOutOnlyTheGauge`, `TestNilRegistryIgnoresRecorderCalls`, `TestConcurrentCounting`, `TestEveryPipelineDecisionHasASeries`, `TestEveryRenderedMetricIsDocumented` (every rendered name is in `docs/metrics.md`), `TestDashboardQueriesUseOnlyDocumentedMetrics` (every name in the dashboard JSON is documented). The existing `metrics_test.go` tests still pass.
- `pkg/delivery`: `depthContract` run on the memory store (`TestMemoryStoreDepth`) and on PostgreSQL (`TestPostgresStoreDepth`, integration tag); `TestDispatcherRecordsSentRetryAndDead`, `TestDispatcherRecordsACappedJob`.
- `pkg/pipeline`: `TestRecorderSeesDecisionsBudgetAndInlineSends` (includes no budget call for a critical event), `TestRecorderSeesAnUnavailableBudget`, `TestCriticalEventIsUnchangedByTheRecorder` (same stored result with the recorder on and off), `TestRecorderSeesTenantDecisionsAndCriticalSends`, `TestRecorderSeesTheCriticalSlackMessage`.
- `pkg/attention`: `TestGeneratorRecordsEveryStoredDigest`.
- `pkg/server`: `TestContract` runs `30-metrics.json` on Go; `TestMetricsAnswersOnlyGet`, `TestMetricsShowTheQueueAndTheDecisions`, `TestMetricsKeepAnsweringWhenTheQueueCannotBeRead`, `TestASlowScrapeDoesNotDelayACriticalEvent` (timed: a scrape blocked on `Depth` does not hold up a critical webhook), `TestMetricsShowTheSpanExportersCounts`.

Coverage of the changed packages, measured in this phase with `go test -count=1 -cover` (no `-race`, see below): `pkg/metrics` 97.2 percent, `pkg/pipeline` 96.3, `pkg/delivery` 82.5, `pkg/attention` 89.4, `pkg/server` 86.5. The CI gate is 80 percent. The total coverage of the whole module was not measured in this phase.

**Verified in this phase:** `go test -count=1` passes for `pkg/metrics`, `pkg/pipeline`, `pkg/delivery`, `pkg/attention` and `pkg/server`.

**Not verified in this phase:**
- `TestPostgresStoreDepth` and the other PostgreSQL integration tests: no `TEST_DATABASE_URL` was set.
- `-race`: no cgo compiler on the machine. CI runs it.
- The dashboard JSON was not imported into a running Grafana. The test checks metric names only, not that Grafana loads the file or that the panels render.
- The Prometheus example was not run against a server.
- Java: nothing was run. Java is unchanged in 42a and skips `30-metrics.json` as a Go-only file.
- `govulncheck`: it is **not** reported as passing. It lists four standard-library vulnerabilities in the pinned `go1.26.11` toolchain, which this change does not touch.

### Not done in this phase
- Java `/metrics`, `/healthz`, `Authorization: Bearer` and the Java route labels (42b).
- Java analytics, activity and the inbox projection (42c).
- Importing the dashboard into Grafana, and any Prometheus or Grafana container. The owner chose files only (question 2); the container question is for milestone 49.
- Tenant-level metrics. The scope is the whole deployment (question 1).

### Review checklist
- [ ] Every name and label in [metrics.md](../metrics.md) matches the code (the render and dashboard tests check the names).
- [ ] No label holds a tenant, person, event, rule, address, repository or path.
- [ ] The `Depth` exception is recorded in `agents.md` section 4, and `Depth` is not shown to any person.
- [ ] The critical tests pass with the recorder on and off, and no budget call is made for a critical event.
- [ ] Import `deploy/grafana/attention-overview.json` into Grafana by hand and check that every panel loads.
- [ ] The 405 answer for other methods, and the new `_sum` text, are accepted.
- [ ] The contract numbering note above is accepted: 30 for metrics, and later files shift by one.
