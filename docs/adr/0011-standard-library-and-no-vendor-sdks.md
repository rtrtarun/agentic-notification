# 0011. Go standard library, and no vendor SDKs

Status: accepted.

## Context

Each dependency adds risk: vulnerabilities, licence changes, size and upgrade work. Vendor SDKs (AWS, OpenTelemetry, Anthropic, Prometheus) are large, and the service uses a small part of each.

## Decision

- HTTP routing uses `net/http` and `ServeMux`. There is no web framework.
- The service has small clients of its own: Amazon SNS with Signature V4, the Anthropic Messages API, Ollama, Novu, Slack, OTLP/HTTP JSON and Prometheus text.
- Each client uses a guarded HTTP client with a timeout and no redirects. Errors carry a status, never a response body.
- The direct dependencies are four: the PostgreSQL driver (`lib/pq`), the Redis client, `golang.org/x/crypto` (argon2id) and `yaml.v3`.

## Consequences

- The binary is small, and `govulncheck` has little to check.
- Each client needs its own tests against a fake server. The SigV4 signer is tested against the AWS test vector.
- A new provider feature needs code, not an SDK upgrade.
