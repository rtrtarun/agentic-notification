# Service level objectives

This page gives the SLOs of the notification services and the alerts that guard them. The window is 30 days. The rules are in `deploy/prometheus/alerts.yml`. Each rule uses a metric from [metrics.md](metrics.md).

## Objectives

| SLI | Target | Measured with | Alerts |
|---|---|---|---|
| Answers of `/webhooks/github`, `/api/events` and `/v1/notify` that are not 5xx | 99.9 % | `http_requests_total` | `IngestAvailabilityFastBurn`, `IngestAvailabilitySlowBurn` |
| Critical events delivered inline | No failure | `delivery_inline_total{result="failed"}` | `CriticalDeliveryFailed` |
| Queued jobs sent within 60 s of being due | 99 % | `delivery_queue_wait_seconds` (Go only) | `QueueWaitFastBurn` |
| Requests on `/api/events` refused by the rate limit | None | `http_rate_limited_total` (Go only) | `RateLimitedCritical` |
| p95 latency of `/api/notifications` and `/events` | Under 500 ms | `http_request_duration_seconds` | `ReadLatencyP95High` |

## Burn-rate alerts

- A fast alert needs two windows, 1 hour and 5 minutes, both above 14.4 times the allowed error ratio.
- A slow alert needs two windows, 6 hours and 30 minutes, both above 6 times the allowed error ratio.
- `RateLimitedCritical` has no window. Any refused request (`429`) on `/api/events` pages, because the request can carry a critical event. The Java service has no rate limit, so it has no such series.
- `CriticalDeliveryFailed` has no window. Any failed inline critical delivery pages.

## Not measured yet

- **Critical delivery within 10 seconds.** No `critical_delivery_seconds` metric exists. The plan allows one if milestone 42 lacks it. A later change adds it. Until then, `CriticalDeliveryFailed` covers failures only.
- **Personal digests within 5 minutes of due.** No metric measures the digest delay.
- **Queue wait on Java.** The Java service has no queue timing series. The queue alert reads the Go series only.
- **Compose profile and dashboard.** The `observability` profile has no Prometheus or Grafana container. This needs the owner decision D2 (new local images). The dashboard `deploy/grafana/attention-overview.json` is unchanged.

## Check the rules

CI has no `promtool`. The Go test `TestTheSLOAlertsAreDefined` in `pkg/rules` parses the file and checks the alerts, the windows and the metric names. To check the syntax, run `promtool check rules deploy/prometheus/alerts.yml`.
