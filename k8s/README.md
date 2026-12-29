# Kubernetes manifests

This is the one Kubernetes directory of the repository. It was made in milestone 46d. It deploys the images that the release workflow publishes to GitHub Container Registry. The Go service is the main deployment. The Java service is optional.

```text
k8s/
├── README.md
├── secret.example.yaml   the keys of the one Secret that both services read (template only)
├── go/                   the Go service: deployment.yaml, service.yaml, configmap.yaml
└── java/                 the optional Java service, with the same structure
```

The service-level directories `go-server/notification-service/k8s/` and `java-server/notification-service/k8s/` are deleted. Their content is in this directory now.

## What you need first
- A PostgreSQL database. Both services use the same database.
- Redis, for two or more replicas. Without Redis, set `replicas: 1` in each Deployment. Otherwise, each replica keeps its own dedup state.
- The Secret `notification-service-secrets` in the namespace. Create it out of band. Do not create it from a file in the repository. `secret.example.yaml` shows the keys and a `kubectl create secret` command:

| Key | Required | Used for |
|---|---|---|
| `API_KEY` | yes | The `X-API-Key` header that services send |
| `GITHUB_WEBHOOK_SECRET` | yes | Verifies signed GitHub webhooks |
| `DATABASE_URL` | yes | PostgreSQL |
| `REDIS_URL` | no | Shared dedup across replicas |
| `SMTP_PASSWORD` | no | SMTP authentication |

No secret value is in a ConfigMap or a Deployment. Each secret setting can also come from a mounted file (`<NAME>_FILE`); `secret.example.yaml` shows how. The services refuse to start on the value `change-me`. Settings that are not secret are in each `configmap.yaml`. Every setting is in [docs/configuration.md](../docs/configuration.md).

## Deploy

Deploy the Go service first. Deploy the Java service after it, if you run Java:

```bash
kubectl create secret generic notification-service-secrets --from-literal=...   # see secret.example.yaml
kubectl apply -f k8s/go/
kubectl apply -f k8s/java/        # optional
```

- **Go** migrates the schema when it starts. It uses an advisory lock, so its replicas can start together.
- **Java never migrates.** It waits up to 60 seconds for the schema, then exits. Kubernetes restarts it until the Go service has migrated. Then the restarts stop. There is no init container. If the Java pods keep restarting, check that the Go pods are ready first.

Each Service listens on port 80 in the cluster: `notification-service` and `notification-service-java`. Each one forwards to container port 8080. To test one service locally, run these commands:

```bash
kubectl port-forward service/notification-service 8080:80
curl -s localhost:8080/health
```

There is no Ingress, TLS or autoscaling here. Production hardening is milestone 49.

## Two services on one database

Both services claim queued deliveries, run digests and run learning. For each database, only one service may do each of these tasks. So `k8s/java/configmap.yaml` turns them off in the Java service:

| Setting | Java value | Meaning |
|---|---|---|
| `DISPATCHER_ENABLED` | `false` | The Go service alone claims `delivery_jobs` |
| `ATTENTION_DIGEST_EVERY` | `0s` | Digests only on request |
| `LEARNING_TRAIN_EVERY` | `0s` | Learning runs only when an admin starts one |

The Java service reads durations with a unit. It refuses to start on a bare `0`. Write `0s` instead. Critical events are still delivered inline by whichever service receives them.

## Images and releases

| Service | Image |
|---|---|
| Go | `ghcr.io/rtrtarun/agentic-notification/notification-service:0.40.0` |
| Java | `ghcr.io/rtrtarun/agentic-notification/notification-service-java:0.40.0` |

The tags are pinned to the current release. The release is set in the `VERSION` file. So a pod restart never gets a build that was not reviewed. **Bump both tags with each release.** Make the change in the same pull request as `VERSION`. See "Releases and images" in [docs/deployment.md](../docs/deployment.md#releases-and-images).

## Security
- Pods run as user 10001. The images create this user. The user is not root.
- The root file system is read-only. An `emptyDir` volume is mounted at `/tmp`.
- Privilege escalation is not allowed. All capabilities are dropped. The seccomp profile is `RuntimeDefault`.
- No service account token is mounted.
- `/health` needs no API key, so the probes need none.
- Both containers have resource requests and memory limits.

## Validation

The CI job `k8s` validates every manifest in this directory with [kubeconform](https://github.com/yannh/kubeconform). It uses strict mode. The job is in `.github/workflows/ci.yml`. The kubeconform version and the Kubernetes schema version are pinned there.

To run the same check locally, install Go. Then run this command:

```bash
go run github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0 -strict -summary -kubernetes-version 1.35.0 k8s/
```
