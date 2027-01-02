# Benchmark (milestone 48a)

This folder measures the delivery queue and the scale of the service. Use it on your own machine. It is not for a deployed system.

## Run

```bash
deploy/bench/run.sh                       # 1 Go replica, default load
deploy/bench/run.sh -r 3 -j -- -rate 50 -duration 15m
```

`run.sh` starts PostgreSQL with `pg_stat_statements`, Redis, the Go replicas, the optional Java replica and the SMTP sink. It then runs `loadgen run` and writes a JSON report to `deploy/bench/out/`. At the end it removes the containers and volumes.

## What the report shows

- Answer latency per class (`critical`, `standard`, `background`). Critical events run inline, so their latency is separate.
- Sends per second, queue wait (due to claimed) p50, p95 and p99, and due to sent p95, read from `delivery_jobs`. Java is measured the same way, with no Java metrics.
- Claim statement mean and maximum, and its share of database time, from `pg_stat_statements`. The extension exists only in this bench database. The migration never creates it.
- `problems`: the run fails if a request fails in transport, if an answer is not 200 or 202, or if a critical row that is not `direct` is in `delivery_jobs`.

## Settings

Set `SINK_DELAY` (default `100ms`) to change the provider delay. The gates in [milestone-48.md](../../docs/milestones/milestone-48.md) use 100 ms.

`loadgen` flags are in [the tool README](../../go-server/notification-service/cmd/loadgen/README.md). The tool refuses targets that are not local or private. Only the owner can use `-allow-remote`.

## Limits

- The numbers describe your machine. Record the hardware, run three times, and compare before and after.
- The sink is not a real provider. Real providers are in phase 49c.
