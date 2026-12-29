# Go Notification Service

Run locally:

```bash
cd go-server/notification-service
API_KEY=dev-key ALLOW_UNSIGNED_WEBHOOKS=true go run ./cmd/notification-service
```

The API fails closed: with no `API_KEY` every protected route returns 503. Set `API_KEY`, or `ALLOW_UNAUTHENTICATED_API=true` for local experiments only.

## Configuration and endpoints

- **Environment variables:** every one, with its default, is in the [configuration reference](../../docs/configuration.md) (published at <https://rtrtarun.github.io/agentic-notification/configuration/>).
- **Endpoints:** every route, its auth and its answers are in the [API reference](../../docs/api-reference.md); the `/v1/` tenant API is explained in the [app integration guide](../../docs/app-integration.md).
- **Interactive reference:** with `API_DOCS_ENABLED=true` the service serves Swagger UI at `/docs` and the OpenAPI description at `/openapi.json` ([pkg/apidocs](pkg/apidocs/README.md)).
- **Kubernetes:** the manifests are in [`k8s/go/`](../../k8s/README.md). They use the published image.
- **How it works inside:** the [technical manual](../../docs/manual/README.md) (high-level and low-level design, every flow and feature, every setting) and the [architecture decision records](../../docs/adr/README.md).

Each secret setting also accepts `<NAME>_FILE`, the path of a file that holds the value. The service refuses to start on `change-me`. See [Secrets from files](../../docs/configuration.md#secrets-from-files-milestone-45g).

## Testing

```bash
go test ./...                                  # unit tests
go test -race -tags integration ./...          # plus PostgreSQL integration tests
```

Integration tests need `TEST_DATABASE_URL` (they skip without it):

```bash
docker run --rm -d -p 5433:5432 -e POSTGRES_PASSWORD=test postgres:16-alpine
TEST_DATABASE_URL='postgres://postgres:test@localhost:5433/postgres?sslmode=disable' go test -tags integration ./...
```

`-race` needs cgo. On Windows without a C compiler run it in Docker: `docker run --rm -v "$PWD:/src" -w /src golang:1.26 go test -race ./...`.

CI also runs `golangci-lint` (`.golangci.yml`), `govulncheck` and two coverage gates of 80 percent. One gate is for the total. `scripts/coverage-gate.sh` applies the other gate to each package. `coverage-exceptions.txt` lists the exceptions. To operate the service, read [docs/runbook.md](../../docs/runbook.md).
