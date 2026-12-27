# Metrics

`GET /metrics` answers in the Prometheus text format (`text/plain; version=0.0.4`). Only the Go service serves it; the Java service gets the same names in milestone 42b.

The metrics describe the **whole deployment**: all tenants together. There is no tenant label, and no label holds a tenant, person, event, rule, repository, address or raw path. Every label value comes from a closed list; a value outside it is counted as `other` (channel) or `none` (decision status). Nothing reads a metric to decide anything.

Counters are kept in memory, per process, and start at zero. Every series of a closed label set exists from start-up, except the two HTTP metrics, which appear after the first request of a route and status class.

## All metrics

| Name | Type | Labels | Meaning | Reported by |
|---|---|---|---|---|
| `notifications_accepted_total` | counter | none | `/notify` requests accepted | API |
| `callbacks_dead_total` | counter | none | Tenant callbacks that used every attempt or were refused for good | dispatcher |
| `http_requests_total` | counter | `route`, `code` | Finished requests; `code` is the status class (`2xx`) | API |
| `http_request_duration_seconds` | histogram | `route`, `code` | Request latency, buckets 5 ms to 30 s | API |
| `attention_decisions_total` | counter | `class`, `status` | Decisions returned at ingest | pipeline |
| `attention_budget_checks_total` | counter | `result` | Consultations of the attention budget; never for a critical event | pipeline, attention worker |
| `attention_digests_total` | counter | none | Digests stored, for the workspace or one person | digest generator |
| `attention_digest_events_total` | counter | none | Events covered by those digests | digest generator |
| `delivery_inline_total` | counter | `result` | Finished inline deliveries of critical events | pipeline |
| `delivery_jobs_total` | counter | `channel`, `result` | Finished dispatcher attempts | dispatcher |
| `delivery_capped_total` | counter | `channel` | Jobs dead-lettered by the daily cap | dispatcher |
| `span_export_spans_total` | counter | `result` | Spans of the OTLP exporter; all zero when export is off | exporter, read at scrape time |
| `delivery_queue_jobs` | gauge | `status` | Jobs in the queue that are not sent | delivery store, read at scrape time |

## Label values

| Label | Values |
|---|---|
| `class` | `critical`, `standard`, `background` |
| `status` of `attention_decisions_total` | `sent`, `queued`, `merged`, `digest`, `delayed`, `budget_exceeded`, `none` |
| `result` of `attention_budget_checks_total` | `allowed`, `exceeded`, `unavailable` |
| `result` of `delivery_inline_total` | `sent`, `failed` |
| `channel` | `email`, `slack`, `teams`, `sms`, `other` (for example app callbacks) |
| `result` of `delivery_jobs_total` | `sent`, `retry`, `dead` |
| `result` of `span_export_spans_total` | `sent`, `dropped`, `failed` |
| `status` of `delivery_queue_jobs` | `pending`, `sending`, `dead` |
| `route` | the service's fixed route list, or `other` |

## What is counted when

- **Decisions** are counted once, at ingest. A redelivery and a failed request count nothing. With `ATTENTION_ASYNC=true` an event the worker decides later shows as `queued`.
- **Inline deliveries:** a console critical event counts one delivery, whatever channels it reaches. An app (tenant) critical event counts its inline email and, separately, its best-effort Slack direct message. A Slack message whose recipient cannot be read from the contact store counts as `result="failed"`. A person with no way to be reached inline counts nothing. A Slack message skipped because too many were already in flight also counts nothing: it is only logged as a warning, and the email is unaffected.
- **Dispatcher attempts:** a capped job counts in `delivery_capped_total` and also as `result="dead"`.
- **Queue gauge:** read from the store on each scrape, with a 2-second timeout. Only one read runs at a time: a scrape that arrives during another one leaves the gauge lines out. If the read fails, its lines are left out, the rest of the answer is still 200, and a warning is logged. `dead` includes failed critical deliveries from the delivery log, and stays until a person retries them.

## Several processes

- **Counters:** add them, for example `sum by (class, status) (rate(attention_decisions_total[5m]))`.
- **`delivery_queue_jobs`:** every process reads the same database and reports the same numbers. Use `max by (status) (delivery_queue_jobs)`, never `sum`.

## PromQL examples

```promql
# p99 latency by route
histogram_quantile(0.99, sum by (le, route) (rate(http_request_duration_seconds_bucket[5m])))

# share of requests answered 5xx
sum(rate(http_requests_total{code="5xx"}[5m])) / sum(rate(http_requests_total[5m]))

# decisions per second by class
sum by (class) (rate(attention_decisions_total[5m]))
```

## Suggested alerts

| Alert | Expression |
|---|---|
| A critical delivery failed | `sum(increase(delivery_inline_total{result="failed"}[5m])) > 0` |
| Dead letters rising | `sum by (channel) (increase(delivery_jobs_total{result="dead"}[15m])) > 0` |
| Queue growing | `max(delivery_queue_jobs{status="pending"}) > 100` for 15 minutes |
| Spans dropped | `sum(increase(span_export_spans_total{result="dropped"}[15m])) > 0` |

Choose the thresholds for your own traffic.

## Scraping

`/metrics` needs the API key or a signed-in session. Prometheus sends the key as a Bearer token from a file:

```yaml
authorization:
  type: Bearer
  credentials_file: /etc/prometheus/attention-api-key
```

`deploy/prometheus/prometheus.yml` is a complete example, and `deploy/grafana/attention-overview.json` is a Grafana dashboard to import (choose your Prometheus data source). No Prometheus or Grafana container ships with the project.
