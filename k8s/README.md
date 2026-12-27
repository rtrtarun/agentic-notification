# Kubernetes manifests

The one Kubernetes directory of the repository (milestone 46d). It deploys the images that the release workflow publishes to GitHub Container Registry. The Go service is the main deployment; the Java service is optional.

```text
k8s/
├── README.md
├── secret.example.yaml   the keys of the one Secret both services read (template only)
├── go/                   the Go service: deployment.yaml, service.yaml, configmap.yaml
└── java/                 the optional Java service, the same shape
```

The service-level directories `go-server/notification-service/k8s/` and `java-server/notification-service/k8s/` were removed in 46d. Their content is here.

## What you need first
- A PostgreSQL database. Both services must use the same one.
- Redis for two or more replicas. Without Redis, set `replicas: 1` in each Deployment; every replica would otherwise keep its own dedup state.
- The Secret `notification-service-secrets` in the namespace. Make it out of band, never from a file in the repository. `secret.example.yaml` shows the keys and a `kubectl create secret` command:

| Key | Required | Used for |
|---|---|---|
| `API_KEY` | yes | The `X-API-Key` that services send |
| `GITHUB_WEBHOOK_SECRET` | yes | Verifies signed GitHub webhooks |
| `DATABASE_URL` | yes | PostgreSQL |
| `REDIS_URL` | no | Shared dedup across replicas |
| `SMTP_PASSWORD` | no | SMTP authentication |

No secret value is in a ConfigMap or a Deployment. Settings that are not secret are in each `configmap.yaml`; every setting is in [docs/configuration.md](../docs/configuration.md).

## Deploy

Go first, then optionally Java:

```bash
kubectl create secret generic notification-service-secrets --from-literal=...   # see secret.example.yaml
kubectl apply -f k8s/go/
kubectl apply -f k8s/java/        # optional
```

- **Go** migrates the schema when it starts, under an advisory lock, so its replicas can start together.
- **Java never migrates.** It waits up to 60 seconds for the schema, then exits. Kubernetes restarts it until the Go service has migrated; the restarts then stop. There is no init container. If the Java pods keep restarting, check that the Go pods are ready first.

Each Service listens on port 80 inside the cluster (`notification-service`, `notification-service-java`) and forwards to container port 8080. To try one locally:

```bash
kubectl port-forward service/notification-service 8080:80
curl -s localhost:8080/health
```

There is no Ingress, TLS or autoscaling here; production hardening is milestone 49.

## Two services on one database

Both services claim queued deliveries, run digests and run learning. Only one of each may run per database, so `k8s/java/configmap.yaml` turns them off in the Java service:

| Setting | Java value | Meaning |
|---|---|---|
| `DISPATCHER_ENABLED` | `false` | The Go service alone claims `delivery_jobs` |
| `ATTENTION_DIGEST_EVERY` | `0s` | Digests only on request |
| `LEARNING_TRAIN_EVERY` | `0s` | Learning runs only when an admin starts one |

The Java service needs `0s`, not a bare `0`: it reads durations with a unit and refuses to start on `0`. Critical events are still delivered inline by whichever service receives them.

## Images and releases

| Service | Image |
|---|---|
| Go | `ghcr.io/rtrtarun/agentic-notification/notification-service:0.40.0` |
| Java | `ghcr.io/rtrtarun/agentic-notification/notification-service-java:0.40.0` |

The tags are pinned to the current release (the `VERSION` file), so a pod restart never picks up an unreviewed build. **Bump both tags with each release**, in the same pull request as `VERSION`. See "Releases and images" in [docs/deployment.md](../docs/deployment.md#releases-and-images).

## Security
- Pods run as user 10001 (the user the images create), non-root, with a read-only root file system (an `emptyDir` at `/tmp`), no privilege escalation, all capabilities dropped, the `RuntimeDefault` seccomp profile and no service account token.
- `/health` is unauthenticated, so the probes need no API key.
- Resource requests and memory limits are set on both containers.

## Validation

CI validates every manifest here with [kubeconform](https://github.com/yannh/kubeconform) in strict mode (job `k8s` in `.github/workflows/ci.yml`; kubeconform and the Kubernetes schema version are pinned there). Run the same check locally, with Go installed:

```bash
go run github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0 -strict -summary -kubernetes-version 1.35.0 k8s/
```
