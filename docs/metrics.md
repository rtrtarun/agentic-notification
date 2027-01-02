# Metrics

`GET /metrics` answers in the Prometheus text format (`text/plain; version=0.0.4`). The Go service and the Java service answer on this route with the same names. [Java differences](#java-differences) lists what differs.

The metrics describe the **whole deployment**. All tenants are counted together. No label contains a tenant, a person, an event, a rule, a repository, an address or a raw path.

Each label value comes from a closed list. A value outside the list is counted as `other` (channel) or `none` (decision status). No part of the service reads a metric to make a decision.

Counters are kept in memory for each process. They start at zero. Every series of a closed label set exists from start-up. The exception is the three HTTP metrics. `http_requests_total` and `http_request_duration_seconds` appear after the first request of a route and status class. `http_rate_limited_total` appears after the first refused request.

## All metrics

| Name | Type | Labels | Meaning | Reported by |
|---|---|---|---|---|
| `notifications_accepted_total` | counter | none | Accepted `/notify` requests | API |
| `callbacks_dead_total` | counter | none | Tenant callbacks that used all attempts or were refused permanently | dispatcher |
| `http_requests_total` | counter | `route`, `code` | Finished requests. `code` is the status class (`2xx`) | API |
| `http_request_duration_seconds` | histogram | `route`, `code` | Request latency. Buckets from 5 ms to 30 s | API |
| `http_rate_limited_total` | counter | `route` | Requests that the rate limit refused (`429`). Go only | API |
| `attention_decisions_total` | counter | `class`, `status` | Decisions returned at ingest | pipeline |
| `attention_budget_checks_total` | counter | `result` | Checks of the attention budget. Never made for a critical event | pipeline, attention worker |
| `attention_digests_total` | counter | none | Digests stored, for the workspace or one person | digest generator |
| `attention_digest_events_total` | counter | none | Events in those digests | digest generator |
| `delivery_inline_total` | counter | `result` | Finished inline deliveries of critical events | pipeline |
| `delivery_jobs_total` | counter | `channel`, `result` | Finished dispatcher attempts | dispatcher |
| `delivery_capped_total` | counter | `channel` | Jobs dead-lettered by the daily cap | dispatcher |
| `delivery_queue_wait_seconds` | histogram | `channel` | Time from due to claimed, first attempt only. Buckets from 5 ms to 120 s | dispatcher |
| `delivery_send_seconds` | histogram | `channel` | Time to send one job | dispatcher |
| `delivery_claim_seconds` | histogram | none | Time of one claim statement | dispatcher |
| `delivery_jobs_claimed_total` | counter | none | Jobs returned by claim statements | dispatcher |
| `rules_stored_list_refused` | gauge | none | 1 while the last check refused the stored rules, else 0. See [the runbook](runbook.md) | rules service, read at scrape time |
| `span_export_spans_total` | counter | `result` | Spans of the OTLP exporter. All values are zero when export is off | exporter, read at scrape time |
| `delivery_queue_jobs` | gauge | `status` | Jobs in the queue that are not sent | delivery store, read at scrape time |

## Label values

| Label | Values |
|---|---|
| `class` | `critical`, `standard`, `background` |
| `status` of `attention_decisions_total` | `sent`, `queued`, `merged`, `digest`, `delayed`, `budget_exceeded`, `none` |
| `result` of `attention_budget_checks_total` | `allowed`, `exceeded`, `unavailable` |
| `result` of `delivery_inline_total` | `sent`, `failed` |
| `channel` | `email`, `slack`, `teams`, `sms`, `other` (for example, app callbacks) |
| `result` of `delivery_jobs_total` | `sent`, `retry`, `dead` |
| `result` of `span_export_spans_total` | `sent`, `dropped`, `failed` |
| `status` of `delivery_queue_jobs` | `pending`, `sending`, `dead` |
| `route` | The fixed route list of the service, or `other` |

## What is counted when

- **Decisions** are counted once, at ingest.
  - A redelivery counts nothing.
  - A failed request counts nothing.
  - With `ATTENTION_ASYNC=true`, an event that the worker decides later shows as `queued`.
- **Inline deliveries:**
  - A console critical event counts as one delivery, for every channel it reaches.
  - An app (tenant) critical event counts its inline email. It also counts its best-effort Slack direct message, as a separate delivery.
  - A Slack message counts as `result="failed"` when its recipient cannot be read from the contact store.
  - A person who cannot be reached inline counts nothing.
  - A Slack message that is skipped, because too many Slack messages run at the same time, counts nothing. The service logs only a warning. The email is not affected.
- **Dispatcher attempts:** a capped job counts in `delivery_capped_total`. It also counts as `result="dead"`.
- **Queue gauge:**
  - The service reads the queue from the store at each scrape. The read has a timeout of 2 seconds.
  - Only one read runs at a time. A scrape that starts during another read leaves out the gauge lines.
  - If the read fails, the service leaves out the gauge lines. The rest of the answer is still 200. The service logs a warning.
  - `dead` counts the failed critical deliveries in the delivery log. They stay counted until a person retries them.

## Java differences

Except for `http_rate_limited_total`, the names, help texts, labels, buckets and order are the same. A shared fixture proves it: `docs/contract/providers/metrics-render.txt`. The Java values differ in these cases:

- The Java service has no rate limit and no `http_rate_limited_total` until milestone 45e.
- The Java service has no queue timing series (`delivery_queue_wait_seconds`, `delivery_send_seconds`, `delivery_claim_seconds`, `delivery_jobs_claimed_total`). The Go service shows them after the first claim. Java is measured from the database (milestone 48a).
- `callbacks_dead_total` is always zero. The Java service sends no tenant callbacks.
- `delivery_inline_total` counts only console critical events. The Java service has no `/v1` API.
- `attention_budget_checks_total` counts only the pipeline. The Java service has no attention worker.
- A path that the Java service does not serve, but that has a Go route label, counts as `code="4xx"`. An example is `/api/analytics`.

In both services, a request for an unknown path is not counted.

## Several processes

- **Counters:** sum them across processes. For example: `sum by (class, status) (rate(attention_decisions_total[5m]))`.
- **`delivery_queue_jobs`:** each process reads the same database, so each reports the same numbers. Use `max by (status) (delivery_queue_jobs)`. Do not use `sum`.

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
| Locked rules refused | `max(rules_stored_list_refused) == 1` for 5 minutes. The file `deploy/prometheus/alerts.yml` has this alert (`LockedRulesRefused`). |

Set the thresholds for your own traffic.

## Scraping

`/metrics` needs the API key or a signed-in session. Configure Prometheus to send the key as a Bearer token. Prometheus reads the token from a file:

```yaml
authorization:
  type: Bearer
  credentials_file: /etc/prometheus/attention-api-key
```

- `deploy/prometheus/prometheus.yml` is a complete example. It loads `deploy/prometheus/alerts.yml` with `rule_files`.
- `deploy/grafana/attention-overview.json` is a Grafana dashboard. Import it, then choose your Prometheus data source.
- No Prometheus or Grafana container ships with the project.
