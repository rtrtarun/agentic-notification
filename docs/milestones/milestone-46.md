# Milestone 46: core resilience and audit

Plan: [milestone-46-plan.md](milestone-46-plan.md) (approved 2026-12-05, with the owner's decisions of the same date). There are four phases, 46a to 46d. Each phase has one pull request against `master`. The work stops after each phase.

**State (2026-12-27): phase 46d is built and awaiting review.** Phases 46a to 46c are not started.

| Phase | Scope | Branch | Status |
|---|---|---|---|
| 46a | Audit of L2 to L5 in Go and Java: a results table, no product code change | `chore/m46a-audit` | not started |
| 46b | Fixes that the owner approves from the 46a table. Provisional: may split into 46b-1 and 46b-2 | `fix/m46b-audit-fixes` | not started |
| 46c | Coverage: per-package numbers in CI. Every Go package at 80 percent or more | `chore/m46c-coverage` | not started |
| 46d | One Kubernetes directory that deploys what is published | `chore/m46d-k8s` | built, awaiting review |

## Phase 46d: what was built

### What was built
- **One `k8s/` directory** at the repository root. It has the layout that the plan defines:
  - `k8s/README.md`: the first steps, the deploy order, the rule for two services on one database, the image tags and the validation command.
  - `k8s/secret.example.yaml`: the keys of the one Secret, `notification-service-secrets`, with a `kubectl create secret` command. This file is a template only.
  - `k8s/go/` (`deployment.yaml`, `service.yaml`, `configmap.yaml`): the Go service. It has two replicas, probes on `/health`, resource requests and limits, and the security context below. The Secret supplies `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL` (required), `REDIS_URL` and `SMTP_PASSWORD` (optional).
  - `k8s/java/` (`deployment.yaml`, `service.yaml`, `configmap.yaml`): the optional Java service. It has the same structure. A startup probe of 150 seconds covers the wait for the Go service's migration.
- **Images** are the published GHCR names, pinned to the release: `ghcr.io/rtrtarun/agentic-notification/notification-service:0.40.0` and `ghcr.io/rtrtarun/agentic-notification/notification-service-java:0.40.0`. The README says to bump both tags with each release.
- **Deleted:**
  - `go-server/notification-service/k8s/` and `java-server/notification-service/k8s/`. The files were moved with `git mv`. Then the directories were deleted.
  - The root `k8s/deployment.yaml`, `k8s/service.yaml` and `k8s/configmap.yaml`. The old root pod ran both containers on container port 8080, so one of them could not bind. Its image names were not the published names. No `DATABASE_URL` or `REDIS_URL` reached the pod.
  - The duplicate `go-server/notification-service/k8s/secret.example.yaml`.
- **Java ConfigMap:** `DISPATCHER_ENABLED=false`, `ATTENTION_DIGEST_EVERY=0s` and `LEARNING_TRAIN_EVERY=0s`. The ConfigMap no longer holds `SMTP_PASSWORD` in plain text. It uses a `secretKeyRef` now.
- **Security context (both Deployments):**
  - The containers run as non-root user 10001.
  - The root file system is read-only. An `emptyDir` volume is mounted at `/tmp`.
  - Privilege escalation is not allowed. All capabilities are dropped.
  - The seccomp profile is `RuntimeDefault`.
  - No service account token is mounted.
- **CI:** the new job `k8s` is in `.github/workflows/ci.yml`. It runs kubeconform v0.8.0 in strict mode. It checks `k8s/` against Kubernetes 1.35.0. The workflow pins both versions. The job uses `go run` with the Go toolchain from the Go module. So it adds no separate binary to the runner.
- **Docs:** these files changed: `docs/deployment.md` (Kubernetes section and releases), `docs/runbook.md` (release and first-deploy steps), `docs/manual/hld.md`, `docs/architecture.md`, `docs/java-service.md`, the service READMEs and `agents.md` section 7 (the CI job list).

### Decisions made while building
- **Layout:** one root `k8s/` with `k8s/go/` and `k8s/java/`, as the owner decided on 2026-12-05. Both service-level `k8s/` directories are deleted.
- **Java stays as optional manifests** with the three settings above, because the owner chose to keep them.
- **Validation is kubeconform in CI.** kubeconform is a pinned CI tool, not infrastructure. The other option, a manual run on Docker Desktop's Kubernetes, is not done. See below.
- **Java needs `0s`, not `0`.** This was found while writing the ConfigMap. The Go service accepts a bare `0` for these durations. The Java service refuses it at start-up. The Java ConfigMap and `docs/java-service.md` use `0s`. This phase does not change Java behaviour.

### Database changes
None. Java has no code change. Only its manifests change.

### Tests
- **Manifest validation:** kubeconform in strict mode. Run locally against Kubernetes 1.33, 1.34 and 1.35, all 7 files are valid on each version. The CI job `k8s` runs the same command. No CI run for this branch shows it yet.
- **Docs:** the strict MkDocs build (`NO_MKDOCS_2_WARNING=1 mkdocs build --strict`), as CI runs it. See the result in the phase report.
- **Go and Java:** no Go or Java code changed in this phase. Their test suites were not run for 46d.
- **Not tested:** the Deployments were not applied to a cluster. No probe, restart or migration order was seen at run time.

### Not done in this phase
- **The manual run on Docker Desktop Kubernetes.** The plan's acceptance criteria need it. It checks `/health` on both services. It also checks that a signed `security_advisory` webhook returns 202 and sends the critical event. This run needs the owner's Docker Desktop with Kubernetes turned on. Until the run is done, the manifests are valid against the schema only. They are not proven to run.
- **Image re-publish on merge.** The service directories changed. So `publish-image.yml` runs on merge and publishes the `0.40.0` tags again. The workflow warns "already published" and does not fail. This phase does not change the images.
- **The Java duration fix.** Java should accept a bare `0`, as the Go service does. This is a candidate for the 46b audit fixes. The manifests use `0s` as a workaround.
- **Ingress, TLS and autoscaling.** The manifests do not include them. Production hardening is milestone 49.
- **Coverage gate.** This phase does not include it. It is phase 46c.

### Review checklist
- [ ] `git status` on the branch shows the moves to `k8s/go/` and `k8s/java/`. The two service-level `k8s/` directories are gone.
- [ ] No secret value appears in any file under `k8s/`. `secret.example.yaml` holds placeholders only.
- [ ] `k8s/java/configmap.yaml` has `DISPATCHER_ENABLED: "false"` and the two `0s` settings, and no `SMTP_PASSWORD`.
- [ ] The CI job `k8s` passes on the pull request.
- [ ] The Docker Desktop Kubernetes run (above) is done. Or the owner accepts that it is not done.
- [ ] The owner has read the "already published" note on merge.

## Phases 46a to 46c

Phases 46a to 46c are not started. Their scope is in the [plan](milestone-46-plan.md#phase-46a-audit-l2-to-l5). Each phase gets its own section here when it starts.
