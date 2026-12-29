# Local supporting services

`deploy/docker-compose.local.yml` starts only the supporting services, for running a service from source on your machine:

- PostgreSQL 16 (`attention` / `attention` on port 5432), for events, rules, the delivery queue and accounts
- Ollama, for the optional local language model behind Attention Intelligence (`ATTENTION_PROVIDER=ollama`, Go service only)

```bash
docker compose -f deploy/docker-compose.local.yml up -d
```

Then run the Go service (`go run ./cmd/notification-service` in `go-server/notification-service`; it migrates the schema) and, if you want, the Java service and the console.

To run everything in containers instead (PostgreSQL, Redis, the Go service and the Java service), use the root `docker-compose.yml`: `docker compose up --build`. Going live, secrets and releases are in [docs/deployment.md](../docs/deployment.md).

## Secrets

The Compose files have published secret defaults for local development only. Set your own values in your shell or in a `.env` file. `env.example` lists the names. Compose passes only the names that a file lists under `environment`. Do not set `<NAME>_FILE` for a setting that the Compose file also sets; set that setting to an empty value first.

## Metrics

`prometheus/prometheus.yml` is an example scrape configuration. `grafana/attention-overview.json` is a dashboard to import. No Prometheus or Grafana container ships with the project. See [docs/metrics.md](../docs/metrics.md).
