# metrics

The package renders counters, two gauges and latency histograms in the Prometheus text format. It uses no client library. Each name, type and label is documented in `docs/metrics.md`. A test fails when the two differ.

- `ObserveRequest(route, status, duration)`: the route must be a fixed pattern. Never use the raw path.
- `RateLimited(route)`: one request that the rate limit refused. The route must be a fixed pattern. Nothing is rendered before the first call.
- `Decided`, `BudgetChecked`, `InlineDelivered`: methods of `pipeline.Recorder`.
- `DeliveryAttempted`, `DeliveryCapped`: methods of `delivery.Recorder`.
- `DigestStored`: the method of `attention.DigestRecorder`.
- `SetQueueDepth`, `SetSpanStats`, `SetRulesRefused`: values read at scrape time. Set them while the service is wired. `SetRulesRefused` feeds the gauge `rules_stored_list_refused` (phase 48c-2).
- `WritePrometheus(ctx, w)`: served by `GET /metrics`. An error means that only the queue gauge was left out. Only one queue read runs at a time. A scrape that arrives during one read leaves the gauge out and does not read the queue.

The counters are lock-free atomic increments. Their label sets are closed and built at start-up. Every series exists from zero. No value outside a set can become a label. A nil `*Registry` ignores every call.

`CallbackDead()` counts a tenant callback that was dead-lettered; it is rendered as `callbacks_dead_total` (milestone 40b-2). It has no labels on purpose: a tenant or URL label would be unbounded and could leak.

`docs/contract/providers/metrics-render.txt` holds the render of a fixed registry. Another implementation can be compared with it, byte for byte.

Compute P99 in Prometheus: `histogram_quantile(0.99, sum by (le, route) (rate(http_request_duration_seconds_bucket[5m])))`.
