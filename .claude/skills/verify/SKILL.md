---
name: verify
description: The exact local commands that mirror CI for this repo (Go format, vet, lint, race tests, coverage gate, govulncheck; Vitest and the web build; Java Maven in Docker; Python and TypeScript SDK tests; the strict docs site build). Use before committing, before opening a PR, or when asked to check that everything passes.
---

# Verify like CI

Run only the sections for the parts you changed, plus Go whenever the schema or contract changed. Report each command and its result; don't say "passes" for anything you didn't run.

## Go (`go-server/notification-service`)

```bash
cd go-server/notification-service
gofmt -l .                                  # must print nothing
go vet -tags integration ./...
golangci-lint run                           # CI uses v2.15.0; skip and say so if not installed
go run golang.org/x/vuln/cmd/govulncheck@v1.1.4 ./...
go test -race -coverprofile=coverage.out ./...
go tool cover -func=coverage.out | tail -1  # total must be >= 80%
```

Integration tests need PostgreSQL. With `docker compose up -d postgres` running:

```bash
TEST_DATABASE_URL=postgres://attention:attention@localhost:5432/attention?sslmode=disable \
  go test -race -tags integration ./...
```

`-race` needs cgo. On Windows without a C compiler, run without `-race` and say so.

## Web console (`apps/web`)

```bash
cd apps/web && npm test -- --run && npm run build
```

## Java (`java-server/notification-service`)

No local JDK; Docker Desktop must be running. From the repo root in Git Bash:

```bash
MSYS_NO_PATHCONV=1 docker run --rm -v "$(pwd -W):/app" -v m2cache:/root/.m2 \
  -w /app/java-server/notification-service maven:3.9-eclipse-temurin-17 mvn clean verify
```

## Python SDK (`sdk/python`)

```bash
cd sdk/python && python -m unittest -v
```

## TypeScript SDK (`sdk/typescript`)

Node 20 in CI (the SDK itself needs Node 18 or later). The live run builds and starts the Go service; it needs Go, bash and curl.

```bash
cd sdk/typescript
npm ci
npm ls --omit=dev --all                          # must show (empty): no runtime dependencies
npx tsc --noEmit
npm run coverage                                 # every fake-mode contract file; fails below 80 percent
npm run build
bash ../contract/start-service.sh npm run test:live
```

## Documentation site (`mkdocs.yml`, `docs/`)

Run whenever `docs/` or `mkdocs.yml` changes. Strict mode fails on any broken link or anchor, a page missing from the `nav`, or a warning.

```bash
pip install -r docs/requirements.txt          # once; a virtual environment keeps it apart
NO_MKDOCS_2_WARNING=1 mkdocs build --strict   # from the repository root; output in site/ (git-ignored)
```

## Kubernetes manifests (`k8s/`)

Run whenever `k8s/` changes. The schemas download from GitHub, so it needs network access.

```bash
go run github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0 -strict -summary -kubernetes-version 1.35.0 k8s/
```

## Before committing

- `git status` shows no build output (`dist/`, `site/`, `*.tsbuildinfo`, `coverage.out`, binaries).
- `docs/CHANGELOG.md` has an entry for the change.
