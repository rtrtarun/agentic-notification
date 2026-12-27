# metrics

Counters, one gauge and latency histograms rendered in the Prometheus text format (no client library). Every name, type and label is documented in `docs/metrics.md`; a test fails when the two differ.

- `ObserveRequest(route, status, duration)` - route must be a fixed pattern, never the raw path.
- `Decided`, `BudgetChecked`, `InlineDelivered` - `pipeline.Recorder`.
- `DeliveryAttempted`, `DeliveryCapped` - `delivery.Recorder`.
- `DigestStored` - `attention.DigestRecorder`.
- `SetQueueDepth`, `SetSpanStats` - values read at scrape time; set them while wiring.
- `WritePrometheus(ctx, w)` - served by `GET /metrics`. An error means only the queue gauge was left out. Only one queue read runs at a time: a scrape that arrives during one leaves the gauge out without reading.

The counters are lock-free atomic increments over closed label sets, built at start-up, so every series exists from zero and no value outside the set can become a label. A nil `*Registry` ignores every call.

`CallbackDead()` counts a tenant callback that was dead-lettered; it is rendered as `callbacks_dead_total` (milestone 40b-2). It has no labels on purpose: a tenant or URL label would be unbounded and could leak.

`docs/contract/providers/metrics-render.txt` holds the render of a fixed registry, so another implementation can be compared byte for byte.

Compute P99 in Prometheus: `histogram_quantile(0.99, sum by (le, route) (rate(http_request_duration_seconds_bucket[5m])))`.
