# 0007. One HTTP contract, replayed by the Go and Java services

Status: accepted (milestone 34).

## Context

Two implementations in two languages drift apart with time. Tests in each language check only that language's idea of the behaviour.

## Decision

- `docs/contract/*.json` defines the behaviour that both services must share. Each file is a list of steps: a request and the expected answer.
- Go `TestContract` and Java `ContractTest` replay the same files.
- A file marked `goOnly` is skipped by Java (for example the `/v1/` API).
- A parity milestone adds contract steps before it adds Java code.

## Consequences

- One change to the contract fails the service that does not obey it.
- The contract is also a readable example of each route.
- Evidence: `TestContract` and `ContractTest`, in the `go-service` and `java-service` CI jobs.
