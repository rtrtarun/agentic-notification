# cmd/loadgen

A load generator and an SMTP sink for the benchmark of milestone 48a. It uses only the standard library and `lib/pq`.

## Commands

- `loadgen run`: sends a fixed arrival rate (an open model, so a slow answer does not hide latency). It sends signed GitHub webhooks and `/api/events` calls to the targets in turn. It writes a JSON report to standard output.
- `loadgen sink`: an SMTP server that accepts each message after `-delay` and counts it.

## Main flags of `run`

| Flag | Default | Meaning |
|---|---|---|
| `-targets` | `http://localhost:8080` | Base URLs, comma-separated |
| `-rate`, `-duration` | 20, 1m | Arrivals per second, and the length of the load |
| `-critical`, `-standard` | 0.05, 0.6 | Class shares. The rest is background |
| `-api-share` | 0.3 | Share sent to `/api/events`. The rest are webhooks |
| `-database-url` | none | Read the queue result after `-settle` (or `LOADGEN_DATABASE_URL`) |
| `-lease` | 2m | Lease length of the service, used for queue wait |
| `-allow-remote` | false | Owner only. Allows targets that are not local or private |

The API key and the webhook secret come from `LOADGEN_API_KEY` and `LOADGEN_WEBHOOK_SECRET`. The tool never prints them.

## Limits

- Queue wait counts jobs that were sent on the first attempt.
- `pg_stat_statements` gives a mean and a maximum, not a percentile, for the claim statement.
