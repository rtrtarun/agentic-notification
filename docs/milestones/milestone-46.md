# Milestone 46: core resilience and audit

Plan: [milestone-46-plan.md](milestone-46-plan.md) (approved 2026-12-05, with the owner's decisions of the same date). Phases 46a to 46d, one pull request each against `master`, stopping after each.

**State (2026-12-27): phase 46d is built and awaiting review.** Phases 46a to 46c are not started.

| Phase | Scope | Branch | Status |
|---|---|---|---|
| 46a | Audit of L2 to L5 in Go and Java: a results table, no product code change | `chore/m46a-audit` | not started |
| 46b | Fixes the owner approves from the 46a table (provisional; may split into 46b-1 and 46b-2) | `fix/m46b-audit-fixes` | not started |
| 46c | Coverage: per-package numbers in CI, every Go package at 80 percent or more | `chore/m46c-coverage` | not started |
| 46d | One Kubernetes directory that deploys what is published | `chore/m46d-k8s` | built, awaiting review |

## Phase 46d: what was built

### What was built
- **One `k8s/` directory**, at the repository root, as the plan's layout:
  - `k8s/README.md`: what to create first, the deploy order, the two-services-on-one-database rule, the image tags and the validation command.
  - `k8s/secret.example.yaml`: the keys of the one Secret, `notification-service-secrets`, with a `kubectl create secret` command. A template only.
  - `k8s/go/` (`deployment.yaml`, `service.yaml`, `configmap.yaml`): the Go service. Two replicas, probes on `/health`, resource requests and limits, the security context below. Secrets come from the Secret: `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL` (required), `REDIS_URL` and `SMTP_PASSWORD` (optional).
  - `k8s/java/` (`deployment.yaml`, `service.yaml`, `configmap.yaml`): the optional Java service, the same shape. A startup probe of 150 seconds covers the wait for the Go service's migration.
- **Images** are the published GHCR names, pinned to the release: `ghcr.io/rtrtarun/agentic-notification/notification-service:0.40.0` and `ghcr.io/rtrtarun/agentic-notification/notification-service-java:0.40.0`. The README says to bump both tags with each release.
- **Removed:**
  - `go-server/notification-service/k8s/` and `java-server/notification-service/k8s/` (moved with `git mv`, then the directories deleted).
  - The root `k8s/deployment.yaml`, `k8s/service.yaml` and `k8s/configmap.yaml`. The old root pod ran both containers on container port 8080, so one of them could not bind. Its image names were not the published names, and no `DATABASE_URL` or `REDIS_URL` reached the pod.
  - The duplicate `go-server/notification-service/k8s/secret.example.yaml`.
- **Java ConfigMap:** `DISPATCHER_ENABLED=false`, `ATTENTION_DIGEST_EVERY=0s` and `LEARNING_TRAIN_EVERY=0s`. The plaintext `SMTP_PASSWORD` is gone from the ConfigMap; it is a `secretKeyRef` now.
- **Security context (both Deployments):** non-root user 10001, read-only root file system with an `emptyDir` at `/tmp`, no privilege escalation, all capabilities dropped, `RuntimeDefault` seccomp profile, no service account token mounted.
- **CI:** new job `k8s` in `.github/workflows/ci.yml`. It runs kubeconform v0.8.0 in strict mode, against Kubernetes 1.35.0, over `k8s/`. Both are pinned in the workflow. It runs through `go run` with the Go toolchain from the Go module, so it adds no separate binary to the runner.
- **Docs:** `docs/deployment.md` (Kubernetes section and releases), `docs/runbook.md` (release and first-deploy steps), `docs/manual/hld.md`, `docs/architecture.md`, `docs/java-service.md`, the service READMEs and `agents.md` section 7 (the CI job list).

### Decisions made while building
- **Layout:** one root `k8s/` with `k8s/go/` and `k8s/java/`, as the owner decided on 2026-12-05. Both service-level `k8s/` directories are deleted.
- **Java stays as optional manifests** with the three settings above, because the owner chose to keep them.
- **Validation is kubeconform in CI.** It is a pinned CI tool, not infrastructure. The alternative, a manual run on Docker Desktop's Kubernetes, is not done (see below).
- **Java needs `0s`, not `0`.** Found while writing the ConfigMap: the Go service accepts a bare `0` for these durations, and the Java service refuses it at start-up. The Java ConfigMap and `docs/java-service.md` use `0s`. The Java behaviour is not changed in this phase.

### Database changes
None. Java: no code change; only its manifests change.

### Tests
- **Manifest validation:** kubeconform in strict mode, run locally against Kubernetes 1.33, 1.34 and 1.35: 7 of 7 files valid on each version. The CI job `k8s` runs the same command. Not yet seen on a CI run for this branch.
- **Docs:** the strict MkDocs build (`NO_MKDOCS_2_WARNING=1 mkdocs build --strict`), as CI runs it. See the result in the phase report.
- **Go and Java:** no code changes in this phase. Their test suites are not run again for 46d.
- **Not tested:** the Deployments were not applied to a cluster. No probe, restart or migration-ordering behaviour has been seen at run time.

### Not done in this phase
- **The manual run on Docker Desktop Kubernetes** from the plan's acceptance criteria: `/health` on both services, and a signed `security_advisory` webhook that returns 202 and sends the critical event. This needs the owner's Docker Desktop with Kubernetes turned on. Until it is done, the manifests are valid YAML against the schema, not proven to run.
- **Image re-publish on merge.** The service folders changed, so `publish-image.yml` runs on merge and re-publishes the `0.40.0` tags. The workflow warns "already published" and does not fail; the images are not changed by this phase.
- **The Java duration fix.** Java should accept a bare `0` as the Go service does. This is a candidate for the 46b audit fixes; the manifests work around it with `0s`.
- **Ingress, TLS and autoscaling** are not in the manifests. Production hardening is milestone 49.
- **Coverage gate:** not part of this phase (46c).

### Review checklist
- [ ] `git status` on the branch shows the moves to `k8s/go/` and `k8s/java/`, and the two service-level `k8s/` directories gone.
- [ ] No secret value appears in any file under `k8s/`. `secret.example.yaml` holds placeholders only.
- [ ] `k8s/java/configmap.yaml` has `DISPATCHER_ENABLED: "false"` and the two `0s` settings, and no `SMTP_PASSWORD`.
- [ ] The CI job `k8s` passes on the pull request.
- [ ] The Docker Desktop Kubernetes run (above) is done, or the owner accepts it as not done.
- [ ] The owner has read the "already published" note on merge.

## Phases 46a to 46c

Not started. Their scope is in the [plan](milestone-46-plan.md#phase-46a-audit-l2-to-l5). Each one gets its own section here when it starts.
