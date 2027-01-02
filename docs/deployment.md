# Deployment and hosting

> **Status after milestone 40a-4a** (merged to `master` 2026-12-06; released as `0.40.0`; whether the live service has picked them up is in "Where we have deployed" and the log below).
>
> Two services exist: the Go service (the one the console talks to) and the Java service (milestones 34 to 39b; see "The Java service" at the end). Both have accounts and sign-up with admin approval, the delivery retry queue, feedback, heuristic Attention Intelligence, learning, agent traces, an MCP server, single sign-on, SMS, Novu and analytics; only the Go service has optional Ollama or Claude and the inbox. The environment variables for all of it are in "Production reference" at the end of this document, and each milestone document lists its own settings.

The platform has two deployable parts. They are hosted differently.

| Part | What it is | Where it can run |
|---|---|---|
| Console (`apps/web`) | Static files: HTML, CSS, JavaScript | GitHub Pages, or any static host |
| Service (`go-server/notification-service`) | A Go server that needs PostgreSQL (and optionally Redis) | Any container host: Docker Compose, Kubernetes, Fly.io, Render, AWS |

GitHub Pages cannot run the service. It only serves static files, so until a service is hosted the console runs in **demo mode** (sample data).

## Where we have deployed
What is running, where, and how to check it. No secrets here: values live in the host dashboards and in the (git-ignored) local `env.txt`.

| Part | Where | Address | Notes |
|---|---|---|---|
| Documentation site | GitHub Pages, from [pages.yml](../.github/workflows/pages.yml) (MkDocs, `mkdocs.yml`) | https://rtrtarun.github.io/agentic-notification/ | Built from `docs/` on every push to `master` that touches `docs/**` or `mkdocs.yml` |
| Console | GitHub Pages, from the same [pages.yml](../.github/workflows/pages.yml) | https://rtrtarun.github.io/agentic-notification/console/ (it was at the site root before the documentation site moved there; old `#/` console links are forwarded) | Built with the repository variable `BACKEND_URL` set to the service below, so it is not in demo mode; **Try the demo** still works from the welcome screen |
| Go service | Render web service, image `ghcr.io/rtrtarun/agentic-notification/notification-service` (set to `:latest` on 2026-11-07) | https://agentpulse-rpyb.onrender.com | Environment variables set: `PORT`, `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL`, `CORS_ALLOWED_ORIGINS`, `AUTH_BOOTSTRAP_EMAIL`, `AUTH_BOOTSTRAP_PASSWORD`; Slack is configured only in the local `env.txt`, not yet on Render |
| Database | Neon PostgreSQL (AWS `us-east-2`), **direct** host (no `-pooler`) with `binary_parameters=yes` | project in the Neon dashboard | The pooler broke prepared statements; see the Neon note below |
| Image registry | GitHub Container Registry (public packages) | `ghcr.io/rtrtarun/agentic-notification/` | Two images, see "Releases and images" |
| Java service | **Not deployed anywhere** | none | Images are published from milestone 36; no host runs one |
| Releases | GitHub Releases, created by `publish-image.yml` | https://github.com/rtrtarun/agentic-notification/releases | One per version (`v0.36.0` once milestone 36 is merged); none exist yet |
| CI | GitHub Actions | the repository's Actions tab | `ci.yml` (six jobs, including `docs` and `k8s`), `pages.yml`, `publish-image.yml` (versioned images, then the GitHub Release) |

**What the live service is running.** `GET https://agentpulse-rpyb.onrender.com/health` returns the release in `version` once it runs `0.36.0` or later. Before that it returns no `version` field, which means a release older than milestone 36 (the one deployed on 2026-11-07 predates it). Webhooks are not connected to a repository yet.

## Secrets and variables
Names only. This repository holds no value. The first table lists each secret, where it lives and how to rotate it. A change or a rotation must touch each place.

- **Local:** the Compose files have published defaults for local development only. Set your own values in your shell or in a `.env` file. `deploy/env.example` lists the names. Git ignores `.env` and `env.txt`.
- **Render:** the **Environment** tab of the service. Render can also hold a secret file. Then set `<NAME>_FILE` to its path.
- **Kubernetes:** the Secret `notification-service-secrets`. `k8s/secret.example.yaml` shows the command, and the `_FILE` mount alternative. The manifests pass `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL`, `REDIS_URL` and `SMTP_PASSWORD`. For a different setting, add the key to the Secret and an `env` entry to the Deployment.
- **Each secret** also accepts `<NAME>_FILE`. See [configuration.md](configuration.md#secrets-from-files-milestone-45g).

| Name | Used by | Local | Render | GitHub | Kubernetes | How to rotate |
|---|---|---|---|---|---|---|
| `API_KEY` | Go, Java | `env.txt`; Compose default `local-dev-key` | yes | **secret** `API_KEY` (set 2026-11-07, no workflow uses it yet) | Secret key `API_KEY` | Make a new value with `openssl rand -hex 32`. Update the service and each caller. Restart |
| `GITHUB_WEBHOOK_SECRET` | Go, Java | `env.txt`; Compose default `local-dev-webhook-secret` | yes | no | Secret key `GITHUB_WEBHOOK_SECRET` | Make a new value. Set it on the service and in each GitHub webhook. Restart |
| `DATABASE_URL` | Go, Java, `cmd/migrate` | `env.txt`; Compose builds it from `POSTGRES_PASSWORD` | yes (Neon **direct** host, `sslmode=require`, `binary_parameters=yes`) | no | Secret key `DATABASE_URL` | Change the password of the database role. Update the URL. Restart |
| `REDIS_URL` | Go, Java | Your shell or `.env` | not set | no | Secret key `REDIS_URL` | Change the password at the Redis provider. Update the URL. Restart |
| `SMTP_PASSWORD` | Go, Java | Compose default `password` | not set | no | Secret key `SMTP_PASSWORD` | Make a new password at the mail provider. Update and restart. Delete the old one |
| `NOVU_API_KEY` | Go, Java | Your shell or `.env` | not set | no | Secret, you add the key | Make a new key in Novu. Update and restart. Revoke the old key |
| `ANTHROPIC_API_KEY` | Go | Your shell or `.env` | not set | no | Secret, you add the key | Make a new key in the Anthropic console. Update and restart. Delete the old key |
| `AUTH_BOOTSTRAP_PASSWORD` | Go, Java | `env.txt` | yes | no | Secret, you add the key | The service uses it only when no account exists. Change the admin password in the console. Then remove the setting |
| `AUTH_SECRET` | Go | Your shell or `.env` | not set | no | Secret, you add the key | Set a new value on each replica. Restart. A single sign-on in progress fails |
| `OIDC_CLIENT_SECRET` | Go | Your shell or `.env` | not set | no | Secret, you add the key | Make a new client secret at the identity provider. Update and restart. Delete the old one |
| `OTEL_EXPORTER_OTLP_HEADERS` | Go, Java | Your shell or `.env` | not set | no | Secret, you add the key | Make a new token at the collector. Update and restart. Revoke the old token |
| `AWS_ACCESS_KEY_ID` | Go, Java | Your shell or `.env` | not set | no | Secret, you add the key | Make a new access key in AWS IAM. Update it and `AWS_SECRET_ACCESS_KEY`. Restart. Delete the old key |
| `AWS_SECRET_ACCESS_KEY` | Go, Java | Your shell or `.env` | not set | no | Secret, you add the key | Make a new access key in AWS IAM. Update it and `AWS_ACCESS_KEY_ID`. Restart. Delete the old key |
| `AWS_SESSION_TOKEN` | Go, Java | Your shell or `.env` | not set | no | Secret, you add the key | It is temporary. Set the new token with its new keys. Restart |
| `SMS_HTTP_HEADERS` | Go, Java | Your shell or `.env` | not set | no | Secret, you add the key | Make a new token at the SMS gateway. Update and restart. Revoke the old token |
| `SLACK_WEBHOOK_URL` | Go, Java | `env.txt` | not set | no | Secret, you add the key | Make a new webhook in Slack. Update and restart. Delete the old webhook |
| `TEAMS_WEBHOOK_URL` | Go, Java | Your shell or `.env` | not set | no | Secret, you add the key | Make a new webhook in Teams. Update and restart. Delete the old webhook |
| `SLACK_BOT_TOKEN` | Go | Your shell or `.env` | not set | no | Secret, you add the key | Rotate the token in the Slack app. Update and restart |
| `ACTIONS_SIGNING_SECRET` | Go | Your shell or `.env` | not set | no | Secret, you add the key | Set a new value and restart. **Each open action link stops working** |
| `ACTIONS_CALLBACK_SECRET` | Go | Your shell or `.env` | not set | no | Secret, you add the key | Set the new value in the app and in the service together. Restart. The app rejects callbacks while the two differ |
| `AGENTPULSE_API_KEY` | `cmd/mcp-server` | Your shell or the MCP client settings | not set | no | None. The MCP server runs on the computer of the client | Use the new `API_KEY` of the service. Restart the MCP client |

The other names that a deployment uses are not secrets, or are only public values:

| Name | Render service (environment) | GitHub repository | Local `env.txt` (git-ignored) | Used for |
|---|---|---|---|---|
| `AUTH_BOOTSTRAP_EMAIL` | yes | no | yes | The address of the first admin |
| `NOTIFY_STANDARD_CHANNELS` | **not yet** | no | yes | Sending `standard` alerts to Slack |
| `CORS_ALLOWED_ORIGINS` | yes (`https://rtrtarun.github.io`, a public value). After the move to one site (milestone 45h): `https://console.<domain>` | no | yes | Letting the console call the service |
| `AUTH_COOKIE_SAMESITE` | yes, `none` (checked 2026-11-07: the sign-in cookie is `SameSite=None; Secure`). After the move to one site (milestone 45h): `lax`, or remove it | no | yes | Letting a session cookie work between the console (`github.io`) and the service (`onrender.com`). With `none`, the service logs a warning at start-up. See "Console and API on one site" |
| `AUTH_SIGNUP` | **not yet** (needs the milestone 36 release) | no | no | Sign-up with admin approval |
| `BACKEND_URL` | no | **variable** `BACKEND_URL` (the service address, public) | no | Building the console with the service address |
| `CONSOLE_BASE_PATH` | no | **variable** `CONSOLE_BASE_PATH` (milestone 45h, public). **Not set yet.** Set it to `/console/` after the move to a custom domain | no | The path of the console on the Pages site. Empty means `/<repository>/console/` |

- **A GitHub secret can be used by a workflow**, for example a post-deploy smoke check (`/health` for the version, then an authenticated call). Nothing does that yet.
- **Never put a secret in the console build.** Anything in a built bundle is public; the API key is typed in or, better, people sign in with an account.
- **Secrets pasted into a chat or a log are exposed**: the Neon password and the Slack webhook were shared in conversation on 2026-11-07 and should be rotated.

## Deployment log
What was done to get here, newest first. Dates are 2026-11-07 unless stated.

1. **2026-12-28: milestone 45h prepared, not deployed.** The Pages workflow reads the new repository variable `CONSOLE_BASE_PATH`. Both services log a warning at start-up when `AUTH_COOKIE_SAMESITE=none`. The live console and the live service did not move. The owner steps are in "Console and API on one site".
1. **2026-12-06: release `0.40.0` prepared** (`VERSION` and [releases/0.40.0.md](releases/0.40.0.md)); merging it to `master` publishes both images as `0.40.0` and creates the GitHub Release `v0.40.0`. Upgrade Go first (Java needs `events.tenant_id`). The live service still has to be pointed at the new tag.
1. **2026-11-21: release `0.39.0` prepared** (`VERSION` and [releases/0.39.0.md](releases/0.39.0.md)); merging it to `master` publishes both images as `0.39.0` and creates the GitHub Release `v0.39.0`. The live service still has to be pointed at the new tag.
1. **2026-11-21: milestones up to 39b are on `master`**: milestone 37 (PR #14, 2026-11-10), 38 (PRs #17 to #19, 2026-11-11), 39a and 39b (PRs #20 and #21, 2026-11-21). "Publish service images" succeeded on the merges of PRs #18, #20 and #21 (runs 42976237449, 44879506245, 44879871660), so `notification-service` and `notification-service-java` at `latest` and `0.36.0` now carry milestone 39b; `VERSION` was not bumped, so no new GitHub Release was made. Not checked: whether Render redeployed the new `latest` image.
1. **`AUTH_COOKIE_SAMESITE=none` set on Render** (confirmed from outside: the sign-in cookie changed from `SameSite=Lax` to `SameSite=None; Secure`). Not yet verified in a browser; Safari and some privacy settings block third-party cookies even with `none`.
1. **Milestone 36 built, not deployed.** Sign-in first, sign-up with admin approval, Java accounts, two versioned images, `VERSION` `0.36.0`, CI on `master`. On branch `feature/signup-and-sign-in`; merging it will run the publish workflow and redeploy the console.
2. **Repository secret `API_KEY` added** (from the local `env.txt`) with the GitHub CLI after signing in as the repository owner.
3. **Test events sent to the live service** (a push, a star, a security advisory, a repeat delivery and an agent step) through the signed webhook endpoint and `POST /api/events`: all decided correctly, the repeat answered `duplicate`. They are stored in the Neon database under the repository `acme/billing` and show in the Inbox and Traces.
4. **Console connected to the service:** repository variable `BACKEND_URL` set and "Deploy console to GitHub Pages" re-run; the live site was built without demo mode.
5. **CORS fixed:** the first preflight from the console origin had no `Access-Control-Allow-Origin`; after `CORS_ALLOWED_ORIGINS=https://rtrtarun.github.io` was corrected and the service redeployed, it returned the exact origin.
6. **Neon pooler problem found and fixed:** with a `-pooler` host the delivery dispatcher and the retention purge failed every few seconds with prepared-statement errors. Using the direct host with `binary_parameters=yes` gave a clean start (see the Neon note in the worked example).
7. **Service created on Render** from the public image `notification-service:latest`, with Neon as the database (`/health` 200, unsigned requests 401 as designed).
8. **Pull requests #9 and #10 merged to `master`:** the Pages workflow and the image workflow ran green; the Go image was published and made public.
9. **Earlier, in the same project:** the console on GitHub Pages in demo mode; CI green for the Go, Java, web and SDK jobs on the feature branch.

Not done yet: webhooks from a real repository, Slack on the live service, `AUTH_SIGNUP` on Render (after the milestone 36 release), deploying a versioned tag, a post-deploy smoke check, and running the Java service anywhere.

## Releases and images
Every release publishes **two images** to GitHub Container Registry, built by [publish-image.yml](../.github/workflows/publish-image.yml):

| Image | Service | Used by |
|---|---|---|
| `ghcr.io/rtrtarun/agentic-notification/notification-service` | Go (the one the console talks to) | Render today |
| `ghcr.io/rtrtarun/agentic-notification/notification-service-java` | Java | nothing yet |

- **The release number is the `VERSION` file** at the repository root (`0.40.0` for milestone 40 up to phase 40a-4a; `0.39.0` was milestones 37 to 39b; `0.36.0` was milestone 36). Pre-1.0 the minor number follows the milestone; patch numbers are fixes.
- **Tags on each image:** `0.40.0` (this release), `0.40` (latest patch of that minor), `latest`, and `sha-<commit>` (always unique).
- **Running service identification:** the version is baked into the image (`APP_VERSION`, also the `org.opencontainers.image.version` label) and `GET /health` returns it, so you can tell what is running without a commit hash. A build outside the workflow reports `dev`.
- **GitHub Release:** after both images are pushed, the workflow creates a GitHub Release named `v<VERSION>` (for example `v0.36.0`) on the default branch only, targeting the merged commit. It is marked a **pre-release** while the version starts with `0.`; its notes list the two image references, how to check `/health`, the hand-written **"Changes included"** note from `docs/releases/<VERSION>.md` (highlights, what changed, upgrade notes, what was and was not checked, known issues), links to this changelog and deployment guide, and the pull requests merged since the previous release. A release that already exists is never changed (the run prints a notice), so a version is released once.
- **To release:** do these steps in order:
  - Edit `VERSION`.
  - Write `docs/releases/<VERSION>.md`. Copy the previous release file to start.
  - Update `docs/CHANGELOG.md`.
  - Set the image tags in `k8s/go/deployment.yaml` and `k8s/java/deployment.yaml` to the new version.
  - Merge to the default branch. The workflow runs when `VERSION`, a service or the workflow changes. You can also run it by hand from the Actions tab.
- **Existing version:** a version that already exists moves the image tags to the new build, and the workflow prints a warning. It leaves the existing GitHub Release unchanged. The `sha-` tag never moves.
- **Bump `VERSION` for every release that needs a new GitHub Release.**
- **To deploy a release:** point the host at a version tag instead of `latest`, for example `notification-service:0.40.0`, so a restart never picks up an unreviewed build. On Render: the service's settings, image URL, then redeploy.
- **Check:** `docker run --rm -p 8080:8080 -e API_KEY=k ghcr.io/rtrtarun/agentic-notification/notification-service:0.39.0` then `curl localhost:8080/health`.

## Go live under GitHub

GitHub can host the **console** (GitHub Pages) and store the **service image** (GitHub Container Registry). It cannot run the Go service, which needs a server and PostgreSQL. So a fully live system is two steps: Pages for the console, then any container host for the service.

### Step 1: publish the docs and the console (live in minutes, no other account)

Workflow: [.github/workflows/pages.yml](../.github/workflows/pages.yml).

1. Push the repository to GitHub and merge to the default branch (`master` or `main`):
   ```bash
   git push origin feature-impl
   # then open a pull request into master on GitHub and merge it
   ```
   The workflow runs on pushes to `main` or `master` that touch `apps/web/**`, `docs/**` or `mkdocs.yml`, or by hand from the Actions tab (Run workflow).
2. In the repository open **Settings, then Pages**, and set **Source** to **GitHub Actions**.
3. Open the **Actions** tab, wait for "Deploy docs and console to GitHub Pages", and open the address it prints: `https://<user>.github.io/<repository>/` is the documentation, and `https://<user>.github.io/<repository>/console/` is the console.

With nothing else configured the console opens in **demo mode** (sample data, nothing sent or saved), so it is live and explorable at once. The workflow runs the console's unit tests, builds it with `VITE_BASE=/<repository>/console/` (a project site lives under a sub-path), builds the documentation with `mkdocs build --strict` and publishes both as one site. Nothing is stored on a server; settings stay in the visitor's browser.

The Pages environment may only deploy from the default branch. If a run from another branch is refused, merge to `main` or change the rule under Settings, then Environments, then github-pages.

### Step 2: publish the service images

See "Releases and images" above: both the Go and the Java image are published, with the release from `VERSION`. The rest of this step describes the Go image, which is the one the console uses.

Workflow: [.github/workflows/publish-image.yml](../.github/workflows/publish-image.yml). On a push to `main` that touches the service, it builds the Docker image and pushes `ghcr.io/<owner>/<repository>/notification-service:latest` (and a tag per commit) using the built-in token. No secrets to create. To let a host pull it without logging in, set the package to public under your profile's Packages, then the package's settings.

### Step 3: run the service somewhere

Any host that runs a container works: Render, Fly.io, Railway, Azure Container Apps, AWS App Runner or a small VM with Docker. Give it:

| Setting | Value |
|---|---|
| Image | `ghcr.io/<owner>/<repository>/notification-service:latest` |
| Port | `8080` (the service reads `PORT`) |
| `API_KEY` | A long random value (the key people type into the console) |
| `GITHUB_WEBHOOK_SECRET` | A long random value, also entered in the GitHub webhook |
| `DATABASE_URL` | A PostgreSQL connection string. Without one, events live in memory and vanish on restart |
| `CORS_ALLOWED_ORIGINS` | `https://<user>.github.io` (origin only: no path, no trailing slash) |
| `REDIS_URL` | Optional; needed only for more than one replica |

Check it with `https://<service>/health` (expect 200). It must be served over **https**.

### Step 4: connect the live console to the live service

1. In the repository open **Settings, then Secrets and variables, then Actions, then Variables**, and add a variable `BACKEND_URL` with the service address, for example `https://notifications.example.com`.
2. Re-run "Deploy docs and console to GitHub Pages". The console is now built without demo mode and with that address pre-filled; visitors choose **Connect your service** and enter the API key. (Remove the variable to go back to demo mode.)
3. In your GitHub repository's webhook settings, set the payload URL to `https://<service>/webhooks/github`, content type `application/json`, and the same secret as `GITHUB_WEBHOOK_SECRET`.

Build the console locally the way the workflow does:

```bash
cd apps/web
VITE_BASE=/agentic-notification/console/ VITE_DEFAULT_DEMO=true npm run build   # Git Bash: prefix MSYS_NO_PATHCONV=1
npx vite preview     # serves dist/
```

## Run the whole platform

On one machine, with Docker:

```bash
docker compose up --build postgres redis go-notification-service   # service on :8080, PostgreSQL, Redis
cd apps/web && npm install && npm run dev      # console on :3000
```

Enter `http://localhost:8080` and the value of `API_KEY` in Connection settings. Compose allows the console origins `http://localhost:3000` and `http://localhost:5173` for CORS.

On a server, build the service image from `go-server/notification-service/Dockerfile`. The Dockerfile is multi-stage and non-root, and it has a health check. Run the image with the environment variables in the service README. On Kubernetes, use the manifests in `k8s/` instead (see "Kubernetes" below). Set secrets (`API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL`) in your platform's secret store. Never put them in the image or the repository.

## Kubernetes

The manifests are in one directory, [`k8s/`](../k8s/README.md), since milestone 46d. The service-level `go-server/notification-service/k8s/` and `java-server/notification-service/k8s/` directories are removed; do not deploy from an old copy of them.

| Path | What it holds |
|---|---|
| `k8s/secret.example.yaml` | The keys of the one Secret, `notification-service-secrets`, that both services read. A template: create the real Secret out of band |
| `k8s/go/` | The Go service: Deployment (two replicas), Service (port 80 to 8080), ConfigMap |
| `k8s/java/` | The optional Java service, the same shape |

1. Provision PostgreSQL and, for two or more replicas, Redis. Without Redis set `replicas: 1`.
2. Create the Secret with `API_KEY`, `GITHUB_WEBHOOK_SECRET` and `DATABASE_URL`, and optionally `REDIS_URL` and `SMTP_PASSWORD` (the command is in `k8s/secret.example.yaml`). No secret value is in a ConfigMap or a Deployment.
3. `kubectl apply -f k8s/go/`. The Go service migrates the schema when it starts.
4. Optionally `kubectl apply -f k8s/java/`. The Java service never migrates: it waits up to 60 seconds for the schema, exits, and Kubernetes restarts it until the Go service has migrated. Its ConfigMap sets `DISPATCHER_ENABLED=false`, `ATTENTION_DIGEST_EVERY=0s` and `LEARNING_TRAIN_EVERY=0s`, so only the Go service claims queued deliveries, makes digests on a schedule and trains. (The Java service refuses a bare `0` for a duration; use `0s`.)
5. Check `/health` on each Service, for example with `kubectl port-forward service/notification-service 8080:80`.

- **Images:** `ghcr.io/rtrtarun/agentic-notification/notification-service:0.40.0` and `notification-service-java:0.40.0`, pinned to the current release. Bump both tags with each release (see "Releases and images").
- **Pods:** non-root (user 10001), read-only root file system, no privilege escalation, all capabilities dropped, `RuntimeDefault` seccomp, no service account token, probes on `/health`, resource requests and memory limits.
- **Validation:** CI job `k8s` runs [kubeconform](https://github.com/yannh/kubeconform) (pinned, strict mode) over `k8s/`. Not included: Ingress, TLS and autoscaling (milestone 49).

## Kubernetes

The manifests are in one directory, [`k8s/`](../k8s/README.md). This directory was made in milestone 46d. The service-level directories `go-server/notification-service/k8s/` and `java-server/notification-service/k8s/` are deleted. Do not deploy from an old copy of them.

| Path | What it holds |
|---|---|
| `k8s/secret.example.yaml` | The keys of the one Secret, `notification-service-secrets`, that both services read. A template: create the real Secret out of band |
| `k8s/go/` | The Go service: Deployment (two replicas), Service (port 80 to 8080), ConfigMap |
| `k8s/java/` | The optional Java service, with the same structure |

1. Provision PostgreSQL. For two or more replicas, also provision Redis. Without Redis, set `replicas: 1`.
2. Create the Secret with `API_KEY`, `GITHUB_WEBHOOK_SECRET` and `DATABASE_URL`. Optionally add `REDIS_URL` and `SMTP_PASSWORD`. The command is in `k8s/secret.example.yaml`. No secret value is in a ConfigMap or a Deployment.
3. Apply the Go manifests: `kubectl apply -f k8s/go/`. The Go service migrates the schema when it starts.
4. Optionally apply the Java manifests: `kubectl apply -f k8s/java/`.
   - The Java service never migrates. It waits up to 60 seconds for the schema, then exits. Kubernetes restarts it until the Go service has migrated.
   - The Java ConfigMap sets `DISPATCHER_ENABLED=false`, `ATTENTION_DIGEST_EVERY=0s` and `LEARNING_TRAIN_EVERY=0s`. So only the Go service claims queued deliveries, makes digests on a schedule and trains.
   - The two services share the learning and retention schedules through the database. Java makes no scheduled digest with a database.
   - The replica that takes a lease uses its own settings. Set the same values on all replicas, for example `EVENT_RETENTION`, `ATTENTION_DIGEST_EVERY` and `LEARNING_TRAIN_EVERY`.
   - The Java service refuses a bare `0` for a duration. Write `0s` instead.
5. Check `/health` on each Service. For example, run `kubectl port-forward service/notification-service 8080:80`.

- **Images:** the Go and Java images are pinned to release `0.40.0`: `ghcr.io/rtrtarun/agentic-notification/notification-service:0.40.0` and `ghcr.io/rtrtarun/agentic-notification/notification-service-java:0.40.0`. Bump both tags with each release. See "Releases and images".
- **Pods:** the containers run as non-root user 10001. The root file system is read-only. Privilege escalation is off, all capabilities are dropped, and the seccomp profile is `RuntimeDefault`. No service account token is mounted. Probes use `/health`. Each container has resource requests and memory limits.
- **Validation:** the CI job `k8s` runs [kubeconform](https://github.com/yannh/kubeconform) in strict mode over `k8s/`. The tool version is pinned. Ingress, TLS and autoscaling are not included. They belong to milestone 49.

## Notes on connecting a hosted console

1. Host the service on a public **https** address. A page served over https cannot call a plain-http server (browsers block it as mixed content). The one exception is `http://localhost`, which most browsers except Safari allow.
2. Set `CORS_ALLOWED_ORIGINS` on the service to the exact console origin, for example `https://<user>.github.io` (origin only: no path, no trailing slash). Without it the browser blocks the calls and the console says "Can't reach ...".
3. Open the hosted console, choose Connection settings, enter the service address and `API_KEY`, and save. The key is kept in that tab only.
4. For sign-in, put the console and the service on one site. See "Console and API on one site" below.

## Console and API on one site

Milestone 45h, finding F12. Use this set-up for a hosted console that people sign in to.

**The problem.** The console is on `github.io` and the service is on `onrender.com`. These are two different sites. So the session cookie is a third-party cookie, and it needs `AUTH_COOKIE_SAMESITE=none`. Safari and strict privacy settings block third-party cookies. In these browsers, people sign in and then return to the sign-in page.

**The fix.** Put the console and the service on two names of one domain, for example `console.<domain>` and `api.<domain>`. Two names of one domain are one site, but two origins. The browser then sends a `SameSite=Lax` cookie on each call from the console to the service. No browser blocks it as a third-party cookie. CORS with credentials for one exact origin already works, so the service needs no code change.

**The start-up warning.** When `AUTH_COOKIE_SAMESITE=none`, the Go service and the Java service log one warning at start-up. The warning starts with `AUTH_COOKIE_SAMESITE=none:` and points to this section. It contains no setting value, no secret and no cookie.

**What moves.** A GitHub Pages custom domain applies to the full Pages site. After the move, these addresses apply:

| Part | Address before | Address after |
|---|---|---|
| Documentation | `https://rtrtarun.github.io/agentic-notification/` | `https://console.<domain>/` |
| Console | `https://rtrtarun.github.io/agentic-notification/console/` | `https://console.<domain>/console/` |
| Service | `https://agentpulse-rpyb.onrender.com` | `https://api.<domain>` |

GitHub Pages sends old `github.io` addresses to the custom domain. The console uses a hash router, so the path after `#` does not change.

### Console path: `/console/` or the root path

The console can open at `https://console.<domain>/console/` or at `https://console.<domain>/`. Choose one path before you do the owner steps. Each path needs a different build value and different service settings.

| Item | Path `/console/` (recommended) | Root path `/` |
|---|---|---|
| Console address | `https://console.<domain>/console/` | `https://console.<domain>/` |
| Documentation address | `https://console.<domain>/` | A different host, for example `docs.<domain>` |
| Host | GitHub Pages, with the current workflow | A static web host of your own |
| Build value | Repository variable `CONSOLE_BASE_PATH=/console/` | No `VITE_BASE`. The default is `/` |
| `CONSOLE_URL` on the service | `https://console.<domain>/console/` | `https://console.<domain>/` |
| `CORS_ALLOWED_ORIGINS` on the service | `https://console.<domain>` | `https://console.<domain>` |

**Why GitHub Pages uses `/console/`.** A custom domain applies to the full Pages site. The Pages workflow puts the documentation at the root of the site. It copies the console into `console/`. Thus, on GitHub Pages, the console is always at `/console/`. `CONSOLE_BASE_PATH=/console/` makes the console load its scripts from `/console/assets/`.

**Do not set `CONSOLE_BASE_PATH` to `/` on GitHub Pages.** Then the console asks for its scripts at `/assets/`, but the files are at `/console/assets/`. The console shows an empty page. To serve the console at the root of the Pages site, the Pages workflow must change. That change is an owner decision, because the documentation must then move to a different place.

**The value of `CONSOLE_BASE_PATH`.** Write only the path, not the domain. Start and end the path with `/`, for example `/console/`. With no value, the workflow uses `/<repository>/console/`, the path of a project site on `github.io`.

**`CONSOLE_URL` follows the path.** The service makes password reset and verification links from `CONSOLE_URL`, and single sign-on sends the browser back to it. Thus `CONSOLE_URL` must include the console path. Write `https://console.<domain>/console/` for the `/console/` path. Write `https://console.<domain>/` for the root path.

**Steps for the `/console/` path.** Do the owner steps below.

**Steps for the root path (self-hosting).**

1. Go to `apps/web`, and run `npm ci`.
2. Run `VITE_BACKEND_URL=https://api.<domain> npm run build`. Do not set `VITE_BASE`.
3. Copy the files in `apps/web/dist` to the web root of the host for `console.<domain>`.
4. Make sure that the host sends `index.html` for `/`. The console uses a hash router, so the host needs no other rewrite rule.
5. On the service, set `CORS_ALLOWED_ORIGINS` to `https://console.<domain>`.
6. Set `CONSOLE_URL` to `https://console.<domain>/`.
7. Set `PUBLIC_URL` to `https://api.<domain>`.
8. Set `AUTH_COOKIE_SAMESITE` to `lax`, or remove it.
9. Do the browser check below. Use the address `https://console.<domain>/`.

### Owner steps

Do these steps in this sequence. Agents do not do them, because they change DNS and live hosts. Replace `<domain>` with your domain.

The hosted console does not work from step 6 until step 19, because Pages serves the old build on the new domain. Do steps 6 to 19 in one session.

**DNS**

1. Get a domain that you control.
2. Add a `CNAME` record from `console.<domain>` to `rtrtarun.github.io`.
3. Add a `CNAME` record from `api.<domain>` to `agentpulse-rpyb.onrender.com`. Use the target that Render shows if it is different.

**GitHub Pages**

4. Open the account **Settings**, then **Pages**, and verify `<domain>`. A verified domain prevents a takeover of the name by a different account.
5. In the repository, open **Settings**, then **Pages**.
6. Type `console.<domain>` in **Custom domain**, and select **Save**.
7. Wait until the DNS check passes.
8. Select **Enforce HTTPS**.
9. Open **Settings**, then **Secrets and variables**, then **Actions**, then **Variables**.
10. Add the variable `CONSOLE_BASE_PATH` with the value `/console/`.
11. Change the variable `BACKEND_URL` to `https://api.<domain>`.

**Render**

12. Open the service, then **Settings**, then **Custom Domains**.
13. Add `api.<domain>`, and wait until Render shows the certificate as issued.
14. Open **Environment**, and set `CORS_ALLOWED_ORIGINS` to `https://console.<domain>`.
15. Set `PUBLIC_URL` to `https://api.<domain>`.
16. Set `CONSOLE_URL` to `https://console.<domain>/console/`. Single sign-on uses `PUBLIC_URL` and `CONSOLE_URL`. Password reset and verification links also use `CONSOLE_URL` (Go, phase 47a).
17. Keep `AUTH_COOKIE_SAMESITE=none` for now. The old console address uses it until the new console is live.
18. Save, and let Render deploy the service again.

**Publish the console**

19. Run "Deploy docs and console to GitHub Pages" from the **Actions** tab.
20. Open `https://console.<domain>/console/`, and make sure that the scripts load with status 200.
21. Run `curl -s https://api.<domain>/health`, and make sure that the status is 200.

**Change the cookie and check in browsers**

22. On Render, set `AUTH_COOKIE_SAMESITE` to `lax`, or remove it. The default is `lax`.
23. Let Render deploy the service again. Make sure that the start-up log has no line that starts with `AUTH_COOKIE_SAMESITE=none:`.
24. Do the browser check below in Chrome, Firefox and Safari.
25. Write the results in [milestone-45.md](milestones/milestone-45.md), phase 45h, "Browser check".
26. Change the F12 row in [implementation-sync.md](implementation-sync.md) to closed.
27. Change `site_url` in `mkdocs.yml` to `https://console.<domain>/`, and change the addresses in "Where we have deployed".

**Browser check (each browser)**

1. Open `https://console.<domain>/console/` in a private window.
2. Sign in.
3. Reload the page. The console must stay signed in.
4. Open the inbox and one event.
5. In the developer tools, find the session cookie. Make sure that it shows `SameSite=Lax` and `Secure`.
6. Sign out.
7. Reload the page. The console must show the sign-in page.

**Go back.** If the check fails, set `AUTH_COOKIE_SAMESITE=none` again on Render. Add `https://rtrtarun.github.io` to `CORS_ALLOWED_ORIGINS` again. Then the old address works again.

**Self-hosting.** Use the same pattern: serve the console and the service from two names of one domain. Alternatively, put both behind one reverse proxy on one origin. The Go service does not serve the console itself (owner decision F12-2).

## Trusted proxy

A proxy hides the address of the person. Without a setting, each person has the address of the proxy. Then all people share the per-address limits for sign-in and sign-up, and the audit trail shows the proxy.

`TRUSTED_PROXY` names the addresses of the proxy. Go and Java use the same rule:

- If the connection does not come from a trusted address, the service ignores `X-Forwarded-For`.
- If the connection comes from a trusted address, the service reads the entries from right to left. It skips trusted entries. The first entry that is not trusted is the client address.
- An entry that is not an IP address stops the search. The service then uses the address of the connection.
- If all entries are trusted, the service uses the leftmost entry.

The service uses the client address for these items only: the sign-in limit, the sign-up limit, the limits for password reset and email verification, the audit trail and the log line for a rejected webhook. The rate limits (`RATE_LIMIT_PER_MINUTE`) count callers, not addresses.

**Find the range of your proxy.**

1. Leave `TRUSTED_PROXY` unset.
2. Send a `POST` request with a wrong signature to `/webhooks/github`. This needs `GITHUB_WEBHOOK_SECRET`.
3. Find the log line `rejected webhook with invalid signature`. The value `remote` is the address of the connection.
4. Set `TRUSTED_PROXY` to the narrowest range that holds this address. On Render, send more than one request, because the address can change.

**Cautions.**

- A range that is too narrow has no bad effect: the service behaves as before.
- A range that is too wide lets a caller in that range select its own address.
- The services refuse to start with `0.0.0.0/0`, `::/0` or a different range of length 0.
- The proxy must add the address of its peer to `X-Forwarded-For`, or replace the header. A proxy that passes the header of the client without a change lets the client select its address.

## Security notes for a public console

- The console is public static code. It contains no secrets; the API key is typed in by the person using it.
- The service must stay fail-closed: set `API_KEY` and `GITHUB_WEBHOOK_SECRET`, and leave `ALLOW_UNAUTHENTICATED_API` and `ALLOW_UNSIGNED_WEBHOOKS` unset. Both exist only for local development.
- Anyone who knows the service address can send it requests. The API key gates services; people sign in with an account (milestone 23): set `AUTH_BOOTSTRAP_EMAIL` and `AUTH_BOOTSTRAP_PASSWORD` once to create the first admin (they are used only when no account exists), and use `AUTH_COOKIE_SECURE` and `PUBLIC_URL` for an https deployment. Prefer sign-in over typing the key into the console.
- Do not set `VITE_API_KEY` in a hosted build. Anything in a built bundle is public.

## Checks before announcing a deployment

| Check | How |
|---|---|
| Console loads at the Pages address | Open it; the welcome or demo view appears |
| Assets load from the sub-path | Browser network tab shows `/<repository>/assets/...` with 200 |
| Service is healthy | `GET https://<service>/health` returns 200 |
| CORS is right | Connection settings save without "Can't reach" |
| Signed webhook accepted | Send a test delivery from the GitHub webhook page; expect 202 |

## Production reference

Everything in the earlier steps, as one checklist for going live at `https://rtrtarun.github.io/agentic-notification/console/` (console) and your own HTTPS service address (API). Variables marked **planned** belong to a milestone that is not built yet; setting them today does nothing.

### Order of work
1. Settings, then Pages, source **GitHub Actions**; merge to `main`. The console is live in demo mode.
2. Merge a change under `go-server/notification-service` to `main`; the image is pushed to `ghcr.io/rtrtarun/agentic-notification/notification-service:latest`. Make the package public.
3. Provision PostgreSQL (Neon, Supabase or Render) and, only for more than one replica, Redis (Upstash). Run the image on port 8080 with the variables below.
4. Add the repository variable `BACKEND_URL`, re-run the Pages workflow, and add the GitHub webhook.

### Service environment

| Group | Variable | Production value |
|---|---|---|
| Security (fail closed) | `API_KEY` | 32+ random bytes, for example `openssl rand -hex 32` |
| | `GITHUB_WEBHOOK_SECRET` | Random secret, identical to the one in the GitHub webhook |
| | `CORS_ALLOWED_ORIGINS` | `https://rtrtarun.github.io` (origin only, no path, no trailing slash) |
| | `ALLOW_UNAUTHENTICATED_API`, `ALLOW_UNSIGNED_WEBHOOKS` | Leave unset |
| | `RATE_LIMIT_PER_MINUTE` | Go only. Keep the default `600`. After an upgrade, the limit is on. A sender that needs more gets `429` |
| | `TRUSTED_PROXY` | The narrowest range of your proxy. Leave it unset until you know the range. See [Trusted proxy](#trusted-proxy) |
| Data | `DATABASE_URL` | `postgres://user:pass@host:5432/db?sslmode=verify-full`. Java needs one more parameter; see [Managed PostgreSQL and Redis](#managed-postgresql-and-redis-milestone-49a) |
| | `REDIS_URL` | `rediss://default:pass@host:6379`; shared deduplication across replicas |
| | `EVENT_RETENTION` | For example `2160h` (90 days) |
| | `DEDUP_WINDOW` | `10m` |
| Attention | `ATTENTION_PROVIDER` | `heuristic` (default), `ollama` or `claude`; a model that fails falls back to the heuristic |
| | `ANTHROPIC_API_KEY` | Required when the provider is `claude` |
| | `OLLAMA_URL`, `OLLAMA_MODEL` | When the provider is `ollama` |
| | `ATTENTION_CLASSIFY`, `ATTENTION_DIGEST_EVERY` | `true`, and for example `1h` |
| Channels | `SLACK_WEBHOOK_URL` | Your Slack incoming webhook |
| | `NOTIFY_ALLOWED_WEBHOOK_HOSTS` | `hooks.slack.com,webhook.office.com` (the SSRF allow-list) |
| | `NOTIFY_STANDARD_CHANNELS`, `NOTIFY_DIGEST_CHANNELS` | For example `slack,email` |
| Tenant callbacks (milestone 40b-2, Go only) | `ACTIONS_CALLBACK_ALLOWED_HOSTS` | Hosts an app's callback URL may use, exact or `*.suffix`, for example `taskify.example.com`. Empty (the default) refuses every URL. Separate from `NOTIFY_ALLOWED_WEBHOOK_HOSTS` |
| | `ACTIONS_CALLBACK_SECRET` | At least 32 bytes, shared with the app, used to sign callbacks (`X-AgentPulse-Signature`). A secret: never logged. Unset means no callback is sent. Needs the Go dispatcher on (`DISPATCHER_ENABLED` not `false`) |
| | `ACTIONS_CALLBACK_ALLOW_INSECURE` | Tests only; never in production. It allows http and turns off the private-address block, so a callback URL could reach internal hosts (SSRF). Only a warning is logged at start. Leave unset |
| Action links (milestones 40b-3 and 40b-4, Go only) | `ACTIONS_PUBLIC_BASE_URL` | Where action links point, for example `https://attention.example.com` (https; http only for `localhost` or `127.0.0.1`; no query, fragment or user info; a path prefix is allowed). Unset means messages carry no action links: tenant emails go out exactly as before (milestone 40b-4 adds the links to the text body of a tenant email, queued or critical). If a proxy strips a path prefix, set the prefix here: the confirmation form posts back to the URL it was served from. The proxy must let `/v1/actions/` through **without an API key** (the person who clicks has none) and should keep the path out of its own logs (it holds the token). Keep `EVENT_RETENTION` at 7 days or more |
| | `ACTIONS_SIGNING_SECRET` | At least 32 bytes, required when `ACTIONS_PUBLIC_BASE_URL` is set, different from `ACTIONS_CALLBACK_SECRET` (start fails otherwise). Signs the tokens in links. A secret: never logged. **Rotating it voids every open link.** Without it `/v1/actions/{token}` answers 404 to every link |
| Slack direct messages to app users (milestone 40d-2, Go only) | `SLACK_BOT_TOKEN` | A Slack bot token (`xoxb-...`, the Bot User OAuth Token of a Slack app installed in your workspace with the `chat:write` scope). Unset means Slack direct messages are off (the service says so once at start and carries on). Must start with `xoxb-` or start fails (the error never repeats the value). A secret: never logged, never in an error, `last_error`, metric or span. One Slack workspace per deployment. To create it: api.slack.com/apps, create an app, add the bot scope `chat:write`, install it to the workspace, copy the token. Rotating it needs a restart |
| Personal delivery (milestone 47d, Go) | `PERSONAL_DELIVERY` | Keep the default `off` until the upgrade is complete. See "Turn on personal delivery" |
| | `SLACK_API_URL` | **Tests only**; leave unset. Slack's API base (default `https://slack.com/api`). Only https on `slack.com` (or a subdomain) and http(s) on `localhost` or `127.0.0.1` (a fake Slack) are accepted, so the token can only go to Slack or the machine itself |
| Attention budget (milestone 29) | `ATTENTION_BUDGET_PER_HOUR` | Standard interruptions per rolling hour (default `10`, `0` off); shared across replicas through `REDIS_URL` |
| | `ATTENTION_ASYNC`, `ATTENTION_WORKER_INTERVAL` | Defer the attention step to a background worker (default off); poll interval (default `2s`) |
| Email (milestone 32; Java since 41b) | `NOVU_API_KEY`, `NOVU_API_URL`, `NOVU_WORKFLOW_ID` | Email through Novu, with SMTP as the fallback when SMTP is configured; exactly one provider sends each email. `NOVU_API_URL` defaults to `https://api.novu.co` and must be http or https (both services refuse a bad value at start). `NOVU_WORKFLOW_ID` defaults to `attention-orchestration`. `NOVU_API_KEY` is a secret: never logged. A trigger counts only when Novu answers `acknowledged` with the status `processed`. Each other answer is a failed send |
| | `SMTP_REQUIRE_STARTTLS` | `true` refuses to send mail over a plaintext connection |
| Text messages through Amazon SNS (milestone 41c; Java since 41c) | `SMS_GATEWAY=sns`, `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` | With `SMS_GATEWAY=sns`, set `AWS_REGION`, `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. Without them, the service refuses to start. `AWS_SESSION_TOKEN` is optional. Set it only for temporary credentials. Role-based credentials are not supported. The keys and the token are secrets. Neither service logs or prints them. Java also refuses to start with a key or token that has a character outside printable ASCII. Real SNS is not checked in either service (finding F9, milestone 49) |
| Span export (milestone 39c, both services) | `OTEL_EXPORTER_OTLP_ENDPOINT` | The collector's base URL, for example `http://jaeger:4318` (`/v1/traces` is added). Unset: nothing is exported. No user, password, query or fragment |
| | `OTEL_EXPORTER_OTLP_HEADERS` | For a hosted collector: `name=value,name2=value2`, values URL-encoded. A secret: never logged, and a bad entry is reported by position only |
| | `OTEL_SERVICE_NAME` | Defaults `notification-service` (Go) and `notification-service-java` (Java) |
| | `OTEL_EXPORT_BATCH`, `OTEL_EXPORT_BUFFER` | Spans per request (default `100`, at most `1000`) and spans waiting (default `2048`); when the buffer is full new spans are dropped, never waited for |

The budget, the worker, agent traces and the Novu provider are implemented. Their PostgreSQL, Redis and real-service parts have only run in CI or against local fakes; try Novu with one test recipient before relying on it. 

### Turn on personal delivery (milestone 47d)

1. Upgrade all Go replicas to a release with milestone 47d.
2. Upgrade all Java replicas on the same database to a release with milestone 47d.
3. **Owner step:** add the bot scope `users:read.email` to the Slack app. Then install the app again. Without this scope, console people get no Slack message.
4. Set `PERSONAL_DELIVERY=on` on the Go service. Then restart it.
5. Sign in. Call `POST /api/me/delivery/test`.

Do not set the switch `on` while an old replica runs. An old replica can send a personal job to the workspace targets. **To go back to an older release:**

A `dead` personal job stays in the queue. An older release lets a person retry it. It then sends the job to the workspace targets. Thus delete these jobs before the rollback.

1. Set `PERSONAL_DELIVERY=off` on the Go service. Then restart it.
2. Wait until this query returns `0`:
   ```sql
   SELECT count(*) FROM delivery_jobs
   WHERE tenant_id = 'default' AND recipient_id IS NOT NULL AND status IN ('pending', 'sending');
   ```
3. Delete the `dead` personal jobs:
   ```sql
   DELETE FROM delivery_jobs
   WHERE tenant_id = 'default' AND recipient_id IS NOT NULL AND status = 'dead';
   ```
4. Do not retry a personal job between step 3 and the rollback.
5. Install the older release.

### App notifications (`POST /v1/notify`, milestone 40a-4c)
- App developers: the integration guide is [app-integration.md](app-integration.md).
- The endpoint is Go only and needs the API key (`X-API-Key` or `Authorization: Bearer`). Java needs no change and does not serve it. Run one implementation per database (the dispatcher landmine in `agents.md` section 4).
- **Email to app users needs two things.** An email provider (SMTP with `SMTP_HOST` and `SMTP_SENDER`, or Novu with `NOVU_API_KEY`); without one, nothing is queued or sent and every app user is told "in-app only" in the decision reason. And, for any email that is not critical, a Go dispatcher with `DISPATCHER_ENABLED=true` (the default) on at least one replica: a standard event is queued and the dispatcher sends it, to the address the person has at that moment, read from their contact. A **critical** event is emailed inline in the request and does not need the dispatcher.
- A person with no contact gets in-app only (critical included): a tenant event is never sent to the workspace's Slack, Teams, SMS or default email recipients.
- Quiet hours are decided once, when the event arrives: the email job waits in `delivery_jobs.next_attempt_at` until the window ends and its status stays `delayed`. The budget is not checked again at that time.
- Layer 2 for app events is the built-in heuristic only, whatever `ATTENTION_PROVIDER` says, until there is a per-tenant opt-in for a model.
- `POST /v1/notify` answers 503 with `Retry-After: 5` for every failure that is not a bad request; Taskify retries it. A critical event whose inline email failed is stored nowhere, so the retry delivers it.

### Metrics (milestone 42a)
- `GET /metrics` needs the API key or a signed-in session. No setting is added. [metrics.md](metrics.md) describes each series and what it means.
- Prometheus sends the key as a Bearer token. The token is read from a file: `authorization: {type: Bearer, credentials_file: ...}`. `deploy/prometheus/prometheus.yml` is a complete example. Keep the key file out of version control. The Java service serves the same names (milestone 42b).
- `deploy/grafana/attention-overview.json` is a dashboard. Import it into Grafana and choose your Prometheus data source. The optional `observability` profile runs both (see "Seeing metrics locally").
- With several replicas, each replica reloads the rules, the overrides and the workspace preferences at each `CONFIG_REFRESH_INTERVAL` (default 10 seconds). Thus a new `critical` rule reaches the other replicas in one interval or less.
- With several replicas, set `REDIS_URL`. Live updates then reach the consoles of every Go replica through the channel `stream:default`. A proxy must not buffer `GET /api/stream`.
- With several replicas, sum the counters across them. Use `max` for `delivery_queue_jobs`, because every replica reads the same database.

### Seeing traces locally (slice 39d)
The optional `observability` profile adds Jaeger 2.11.0 (OTLP over HTTP on 4318, the UI on http://localhost:16686, traces kept in memory). Both services read `OTEL_EXPORTER_OTLP_ENDPOINT` from your shell and leave export off when it is empty:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=http://jaeger:4318 docker compose --profile observability up -d --build
python scripts/verify_jaeger.py            # --go and --java if the services are not on 8080 and 8081
```

The script sends a step to each service with a `traceparent`, then reads the traces back from Jaeger's query API and checks what Jaeger stored: service names, the span tree, times, kinds, attribute types, the attribute allow-list, and that the payload is not exported. In the Jaeger UI pick `notification-service` or `notification-service-java`. A root span's parent shows as missing when the caller does not export its own span; that is expected.

### Seeing metrics locally (milestone 49e-2)
The `observability` profile also starts Prometheus v3.5.0 and Grafana 12.1.0. The profile is off by default. Both ports bind to `127.0.0.1` only.

```sh
docker compose --profile observability up -d --build
```

1. Open Prometheus at http://localhost:9090. Open the page Status, then Targets. The jobs `attention-go` and `attention-java` must show `UP`.
2. Open Grafana at http://localhost:3000. Log in as `admin` with `GRAFANA_ADMIN_PASSWORD`. The local default is `admin`. Set your own value in your shell when other people can reach your machine.
3. Open the dashboard "Attention overview". The data source `Prometheus` is set for you.

Prometheus reads the API key from `API_KEY` (the local default is `local-dev-key`). The start command writes it to a file inside the container, so no key is in the repository. Prometheus and Grafana keep no data after you remove the containers.

### MCP clients (built in milestone 31, checked with real clients in slice 39d)
Build the MCP server once with `go build -o bin/mcp-server ./cmd/mcp-server` in `go-server/notification-service`. The same tools are also served over HTTP at `POST /api/mcp` by both services; `AGENTPULSE_URL` may point at either. Checked on 2026-11-21 with Claude Code 2.1.328 and the MCP Inspector 2.16.0 against both services (protocol `2024-11-05`; both clients propose `2025-11-25` and accept it).

Claude Code:

```sh
claude mcp add agentpulse -e AGENTPULSE_URL=http://localhost:8080 -e AGENTPULSE_API_KEY=local-dev-key -- /path/to/bin/mcp-server
claude mcp list      # agentpulse ... Connected
```

MCP Inspector (Node 22 or 24; it warns below Node 24.22.1 but works):

```sh
npx @modelcontextprotocol/inspector@2.16.0 --cli /path/to/bin/mcp-server \
  -e AGENTPULSE_URL=http://localhost:8080 -e AGENTPULSE_API_KEY=local-dev-key --method tools/list
```

Claude Desktop, Cursor and other clients take the usual JSON:

```json
{
  "mcpServers": {
    "agentpulse": {
      "command": "/path/to/go-server/notification-service/bin/mcp-server",
      "env": { "AGENTPULSE_URL": "https://your-service", "AGENTPULSE_API_KEY": "your-api-key" }
    }
  }
}
```

### Smoke checks
- `GET https://<service>/health` returns 200.
- Redeliver a ping from the GitHub webhook page to `https://<service>/webhooks/github`: first delivery is accepted (202), a redelivery of the same event answers `{"status":"duplicate"}` with 200.
- `GET https://<service>/api/attention/status` with the API key shows the provider and a closed breaker.
- `GET https://<service>/metrics` with the API key answers 200. The answer holds `# TYPE delivery_queue_jobs gauge`. If the `delivery_queue_jobs` line is missing, the queue read failed. See the runbook.

### Delivery provider checks (milestone 49c)
Before you rely on email, Novu or SNS, check them with real accounts. The checks send real messages and can cost money.

- Adapter checks: Go tests with the build tag `live`, and the Java Maven profile `live`.
- End-to-end check: `scripts/verify_delivery.py`.
- The steps and the variables are in the runbook: [Check the delivery providers with real accounts](runbook.md#check-the-delivery-providers-with-real-accounts).

A critical event is delivered inline on every configured channel. If one channel fails, the delivery fails in both services, and the sender sends the event again. A channel that accepted the first send then gets the message again.

### Managed PostgreSQL and Redis (milestone 49a)
The repository holds the settings and the checks. Nobody has run them against a managed service yet. The [milestone record](milestones/milestone-49.md#phase-49a-managed-postgresql-and-redis) lists the owner actions.

**PostgreSQL connection**

1. Use the direct host. The pooled host is not supported yet (see below). On Neon, the pooled host has `-pooler` in its name.
2. Set `sslmode=verify-full`. With `sslmode=require`, the client encrypts but does not check who answers.
3. For Java, also set `sslrootcert=/etc/ssl/certs/ca-certificates.crt`. The Go service accepts the same parameter in its image, so one `DATABASE_URL` works for both.
4. Remove `channel_binding` if the provider's string has it. The check script gives only `sslmode` and its own parameters to the drivers.

The pooled Neon host is not supported until the fix for finding MS5 is merged and tested with `LIVE_POOLED=1`. Use the direct host.

A version without that fix cannot write `JSONB` values with `binary_parameters=yes`. The affected writes are rules, preferences, digests and learning, and a new database does not start. Do not set this parameter on such a version. The direct host does not need it.

For the Java service, a pooled host needs `prepareThreshold=0`. This is not proven either. Each parameter is for one service only. The Go driver sends a parameter that it does not know to the server, and the server refuses the connection. The migration lock is transaction scoped, so transaction pooling allows it.

**Redis connection**

1. Use `rediss://default:<password>@<host>:<port>`. Both services check the certificate and the host name.
2. Use a provider that supports Lua scripts (`EVAL`). The attention budget needs them. Without them, the budget fails open: it holds nothing and the service logs a warning.

**Indexes on large tables**

A plain `CREATE INDEX` blocks writes to its table, `critical` events included. The indexes of the large tables are built with `CREATE INDEX CONCURRENTLY` after the migration transaction. Writes continue during the build.

- On a test machine, a plain build blocked writes for 46 seconds to more than 2 minutes (1 to 10 million events). A concurrent build made one write wait for 3 seconds at most. See the [milestone record](milestones/milestone-49.md#lock-time-measurements).
- The service builds the missing indexes before it listens. A large table makes the first start after an upgrade slow.
- With more than 1 million events, run `./migrate` as a one-off job before the rollout. The old version continues to serve during the build.
- A platform health check must allow for the build time. `k8s/go/deployment.yaml` has a startup probe of 30 minutes.
- If a build fails, the service starts without that index and logs `index build failed`. The next start builds it again.

**Check the managed services**

Run `scripts/verify_managed_db.sh` against a separate database project or branch and a separate Redis. The tests delete rows. The script stops at the production host.

```bash
PRODUCTION_DATABASE_HOST=<production host> \
LIVE_DATABASE_URL='postgres://user:pass@host/db?sslmode=verify-full' \
LIVE_REDIS_URL='rediss://default:pass@host:6379' \
  sh scripts/verify_managed_db.sh
```

Then run it again with the pooled host and `LIVE_POOLED=1`. Run it only with a version that has the fix for finding MS5.

### Backups (milestone 49g)
- **Self-hosted:** schedule `scripts/backup_postgres.sh` nightly. Keep the backups 14 days, on encrypted storage, with a copy away from the database host (owner decision D9).
- **Managed PostgreSQL (Neon, RDS):** turn on point-in-time recovery. The target RPO is 5 minutes.
- **Before you go live:** run `scripts/restore_drill.sh` on a recent backup. It must end with `RESULT: PASSED` in less than 1 hour (the RTO target).
- Redis needs no backup. Backups contain personal data: never commit them.
- The procedure, the settings and the restore of a live install are in the runbook: [Backup and recovery](runbook.md#backup-and-recovery).

### Least-privilege database roles (milestone 49h)
By default the Go service migrates the schema when it starts. It then needs the owner role of the tables, which can create, change and drop tables. Owner decision D5: in production (AWS, milestone 49j), run the services with a runtime role without DDL rights. On other platforms this is optional.

1. Keep the role that owns the tables as the **migrator**.
2. As the migrator, run [`deploy/postgres/runtime-role.sql`](https://github.com/rtrtarun/agentic-notification/blob/master/deploy/postgres/runtime-role.sql) on the service database. It makes the role `attention_runtime`. That role can read and write rows only. The file is idempotent and contains no password.
3. Set the password in `psql` with `\password attention_runtime`. Keep it in your secret store only.
4. Before each rollout, run the migrator as a one-off job with the migrator `DATABASE_URL`. The Go image contains it from 49h: `docker run --rm -e DATABASE_URL=... <image> ./migrate`. From source, run `go run ./cmd/migrate`. Go first, as always.
5. Run the Go service with the runtime `DATABASE_URL` and `MIGRATE_ON_START=false`. The Java service can use the same runtime URL; it never migrates.

With `MIGRATE_ON_START=true` (the default) and the runtime role, the service does not start: the migration fails with `permission denied`. The integration test `TestRuntimeRoleWithoutDDLRunsTheServiceOnlyWithMigrateOnStartOff` runs the SQL file and proves both cases, and that a critical event is sent inline with the runtime role.

### Security scanning (milestone 49h)
- CI job `security` runs gitleaks on the whole history, Trivy on the Go and npm dependencies, and Trivy on the Go and Java images. The web job runs `npm audit`. The allow-lists are `.gitleaksignore` and `.trivyignore.yaml`, with a reason for each entry.
- The workflow `zap-baseline.yml` runs an OWASP ZAP baseline scan of the Compose stack each night and on demand. It is report only.
- The findings and their states are in the [security review](security/review.md).

### Language models (milestone 49b, Go only)
Real Ollama and Claude are not verified yet. The checks are in the repository, and the owner runs them.

**Settings.** `ATTENTION_PROVIDER` chooses the provider. `OLLAMA_MODEL` or `ATTENTION_MODEL` chooses the model.

| Provider | Model setting | Choice |
|---|---|---|
| `ollama` | `OLLAMA_MODEL` (default `llama3.2`) | For a CPU check, use `llama3.2:1b`. Pull the model before you start the service |
| `claude` | `ATTENTION_MODEL` (default `claude-haiku-5-5`) | Use `claude-haiku-5-5`. The client disables thinking, and `claude-sonnet-5-6` and `claude-opus-5-6` reject that with HTTP 400. With them, the heuristic answers each event |

**Timeout.** `ATTENTION_TIMEOUT` is `5s` by default. A standard event waits for the model during the request, unless `ATTENTION_ASYNC=true`. A critical event never waits. A CPU server can need more than 5 seconds, and its first call also loads the model. If `fallbacks` in `GET /api/attention/status` increases, do one of these:
- Increase `ATTENTION_TIMEOUT`.
- Set `ATTENTION_ASYNC=true`.
- Use a smaller model.

**Spend.** `ATTENTION_MAX_CALLS_PER_MIN` (default `60`) limits the calls of one replica per minute. It is not a money limit. Set a spend limit in the Anthropic Console also. For the check run, set the value to `20` (owner decision D1: a maximum of 200 calls per run).

**Check Ollama.**
1. Start the services with the model:
   ```bash
   export ATTENTION_PROVIDER=ollama OLLAMA_URL=http://ollama:11434 OLLAMA_MODEL=llama3.2:1b
   docker compose --profile verification up -d --build postgres redis go-notification-service ollama ollama-pull
   ```
2. Wait until `docker compose logs ollama-pull` shows `success`.
3. Run `python scripts/verify_models.py --provider ollama --breaker`.
4. Run the live tests from `go-server/notification-service`:
   ```bash
   LIVE_OLLAMA_URL=http://localhost:11434 LIVE_OLLAMA_MODEL=llama3.2:1b \
     go test -tags live -count=1 -v -run Live ./pkg/attention/llm/ ./pkg/ollama/
   ```

**Check Claude.** This check costs money.
1. Set `ANTHROPIC_API_KEY` in your shell. Do not put it in a file of the repository.
2. Start the services:
   ```bash
   export ATTENTION_PROVIDER=claude ATTENTION_MAX_CALLS_PER_MIN=20
   docker compose up -d --build postgres redis go-notification-service
   ```
3. Run `python scripts/verify_models.py --provider claude`.
4. Run the live tests from `go-server/notification-service`:
   ```bash
   LIVE_ANTHROPIC_API_KEY="$ANTHROPIC_API_KEY" \
     go test -tags live -count=1 -v -run Live ./pkg/attention/llm/ ./pkg/claude/
   ```

The live tests also read `LIVE_ATTENTION_MODEL` and `LIVE_ATTENTION_TIMEOUT`. They skip a provider that has no `LIVE_*` variable. CI does not run them.
### Password reset and email verification (milestone 47a)

1. Set `CONSOLE_URL` to the console address.
2. Set an email provider: `SMTP_HOST` and `SMTP_SENDER`, or `NOVU_API_KEY`.
3. To verify new sign-ups, set `AUTH_EMAIL_VERIFICATION=required`.

With Novu, the Novu workflow gets the link in the message. Thus Novu can read the link.

A Java service on the same database does not verify its sign-ups (phase 47b). Set `AUTH_SIGNUP=off` on Java before you set `required` on Go.

The limit for each client address uses the connecting address. Behind a proxy, all people share the limit of the proxy.

To test the mail on your computer, start Mailpit:

```bash
SMTP_HOST=mailpit SMTP_PORT=1025 CONSOLE_URL=http://localhost:5173 docker compose --profile mail up -d --build
```

Read the mail at http://localhost:8025.

### Hosted sign-up with Google (milestone 50, MVP step 3)

New people sign in with Google and get a workspace of their own. Merge MVP steps 3 and 4 first. A workspace gets its alerts in its own in-app inbox only (no email or Slack yet). In Settings, the owner makes an agent key and gives it to the agent.

1. In the Google Cloud console, make an OAuth client of type **Web application**. Add the redirect URI `<PUBLIC_URL>/api/auth/oidc/callback`.
2. On the OAuth consent screen, use the scopes `openid`, `email` and `profile`. While the screen is in **Testing**, only its test users can sign in. Publish it to let any Google account sign in.
3. Set `OIDC_ISSUER=https://accounts.google.com`, `OIDC_NAME=Google`, `OIDC_CLIENT_ID` and `OIDC_CLIENT_SECRET` (a secret). Set `AUTH_SECRET`, `PUBLIC_URL` and `CONSOLE_URL`.
4. Set `TRUSTED_PROXY` ([trusted proxy](#trusted-proxy)). Without it, all people share one sign-up limit of 20 in one hour.
5. Use PostgreSQL. Make a database backup. Then set `HOSTED_MODE=on`, and `HOSTED_SIGNUP_LIMIT` if 100 is not correct. At start-up the service makes the table `memberships`.

To stop new sign-ups, set `HOSTED_SIGNUP_LIMIT=0`. People who signed up can still sign in. To stop one workspace, an operator suspends it (`PATCH /api/orgs/{id}`).

## Worked example: Render and Neon
One concrete path through "Order of work". Dashboard labels change; match by meaning. Not tested on these providers.

1. **Secrets:** run `openssl rand -hex 32` twice: the first is `API_KEY`, the second `GITHUB_WEBHOOK_SECRET`. Keep them in a password manager; never commit them.
2. **Database (Neon):** create a project and copy the connection string (`postgres://user:pass@host/db?sslmode=require`) as `DATABASE_URL`. For a stronger check, use `sslmode=verify-full` (see "Managed PostgreSQL and Redis"). The service creates its tables at start-up.
3. **Service (Render):** New, Web Service, deploy an existing image: `ghcr.io/rtrtarun/agentic-notification/notification-service:0.36.0` (public; use a version tag so restarts do not pick up a new build, or `:latest` to follow releases). Use a plan that stays running (a sleeping service can miss GitHub's webhook timeout). Health check path `/health`. Variables:

| Variable | Value |
|---|---|
| `PORT` | `8080` |
| `API_KEY`, `GITHUB_WEBHOOK_SECRET` | the two secrets |
| `DATABASE_URL` | the Neon **direct** string (host without `-pooler`) with `?sslmode=require` (see the Neon note and the warning below) |
| `CORS_ALLOWED_ORIGINS` | `https://console.<domain>` when the console and the service are on one site (see "Console and API on one site"). `https://rtrtarun.github.io` without a custom domain |
| `AUTH_BOOTSTRAP_EMAIL`, `AUTH_BOOTSTRAP_PASSWORD` | creates the first admin once |
| `AUTH_COOKIE_SAMESITE` | Leave it unset (`lax`) when the console and the service are on one site. Use `none` only when they are on different sites, for example `github.io` and `onrender.com`. `none` forces `Secure`, Safari can still block the cookie, and the service logs a warning at start-up |
| `PUBLIC_URL`, `CONSOLE_URL` | `https://api.<domain>` and `https://console.<domain>/console/`, for single sign-on |
| `AUTH_SIGNUP` | `approval` to let people ask for an account (an admin approves each one); leave unset to keep sign-up off |
| `TRUSTED_PROXY` | the range of the Render proxy. Leave it unset until you know the range. See [Trusted proxy](#trusted-proxy) |
| `SLACK_WEBHOOK_URL`, `NOTIFY_STANDARD_CHANNELS=slack` | recommended, so alerts have somewhere to go |

   Leave `ALLOW_UNAUTHENTICATED_API` and `ALLOW_UNSIGNED_WEBHOOKS` unset.
4. **Check:** `/health` returns 200; `/events` without a key returns 401 and with `X-API-Key` returns 200; `/api/attention/status` shows the provider.
5. **Console:** add the repository variable `BACKEND_URL` (the Render address) and re-run "Deploy docs and console to GitHub Pages"; choose Connect your service and enter the key, or sign in with the bootstrap account.
6. **Webhook:** in the monitored repository add `https://<service>/webhooks/github`, `application/json`, the same secret. The ping shows 202; Redeliver answers 200 `duplicate`.

**Neon note (found deploying 2026-11-07).** With a `-pooler` host the service logged `bind message has 15 result formats but query has 18 columns` (the delivery dispatcher) and `bind message supplies 1 parameters, but prepared statement "" requires 3` (the retention purge) every few seconds. Neon's pooler is PgBouncer in transaction mode: the Go driver's two-step queries from two background workers (the dispatcher's 15-column job query and the attention worker's 18-column event query) landed on one backend connection and clashed. The fix that worked: the direct host and `binary_parameters=yes` on `DATABASE_URL`; after the redeploy the start-up log was clean. Not tested: the direct host alone, or `binary_parameters=yes` alone. The service also takes a lock while migrating, which a pooler can break.

**Warning (finding MS5, milestone 49a).** Version 0.40.0 cannot write `JSONB` values with `binary_parameters=yes`. Rules, preferences, digests and learning fail to save. The fix is not released yet. Use the direct host. The pooled host is not supported until the fix is merged and tested with `LIVE_POOLED=1`.

If Slack is not configured a critical delivery can fail and answer 500; that is the designed behaviour (the sender retries). The Go service limits inbound requests with `RATE_LIMIT_PER_MINUTE` (default 600 for each caller and route group). The Java service has no limit yet (milestone 45e). Keep `API_KEY` private. Fly.io, Railway or a VM with Docker take the same image and variables.

## The Java service
Image: `ghcr.io/rtrtarun/agentic-notification/notification-service-java` (published with every release, tagged like the Go image), or built from `java-server/notification-service/Dockerfile`; Compose service `java-notification-service` on port 8081.

- **Run:** `docker compose up --build postgres redis go-notification-service java-notification-service`, then `curl localhost:8081/health`. The Go service must start first because it creates the schema (Java never migrates; it waits up to 60 seconds for the `events` table, since milestone 40a-3 for its `tenant_id` column, and since milestone 45b for its `reserved_until` column. So upgrade the Go service before the Java one). `go run ./cmd/migrate` in the Go module can create the schema on its own.
- **Settings:** the Go service's names: `PORT`, `API_KEY`, `GITHUB_WEBHOOK_SECRET`, `DATABASE_URL`, `REDIS_URL`, `RULES_PATH`, `DEDUP_WINDOW`, `SMTP_*`, `NOVU_API_KEY`, `NOVU_API_URL`, `NOVU_WORKFLOW_ID`, `SMS_*` (41a), `AWS_*` (41c), `SLACK_WEBHOOK_URL`, `TEAMS_WEBHOOK_URL`, `NOTIFY_*`, `EVENT_RETENTION`, `LOG_LEVEL`. **Email (41b):** with `NOVU_API_KEY` set, Java sends email through Novu, and SMTP (when configured) is the fallback. Exactly one provider sends each email; with neither set, email is off. With `REDIS_URL` set it refuses to start if Redis is unreachable.
- **Retention (milestone 43a):** the Java service deletes events older than `EVENT_RETENTION`, as the Go service does. On a shared database, set the same value on both services. If the values differ, the shorter period wins.
- **Rules:** it refuses rules that use `payloadMatch` or per-rule `channels` (Go only). Do not share a `rules.yaml` that uses them.
- **Do not run both services against one database with different delivery settings.** Both run a dispatcher on `delivery_jobs`; a queued job goes to whichever claims it first and can be dead-lettered by a service that lacks the channel. Run one implementation per database, or configure both alike.
- **Critical events on one database (milestones 45a and 45b).** Both services store a critical event as `sending` before they send it. Each service obeys the reservation of the other one. Do not run a Java release from before milestone 45b with the Go service on one database. That release treats a `sending` event as a duplicate. So it can lose an alert.
- **Accounts (milestone 36):** the same sign-in, sign-up with admin approval and sessions as Go, shared database tables, settings `AUTH_BOOTSTRAP_EMAIL`, `AUTH_BOOTSTRAP_PASSWORD`, `AUTH_SESSION_TTL`, `AUTH_COOKIE_SECURE`, `AUTH_COOKIE_SAMESITE`, `AUTH_SIGNUP`. No CORS, so the console uses the Go service.
- **Single sign-on (milestone 47c):** the settings `OIDC_*`, `ENTRA_TENANT_ID`, `AUTH_SECRET`, `PUBLIC_URL` and `CONSOLE_URL`, as in Go. Register `<PUBLIC_URL>/api/auth/oidc/callback` with the provider. When both services serve one address, set the same `AUTH_SECRET` and `PUBLIC_URL` on both.
- **Not in Java:** a language model for Attention Intelligence, analytics (agent traces since milestone 39a, MCP since 39b). See [java-service.md](java-service.md).
- **Smoke checks:** same as the Go service for `/health`, `/events`, `/webhooks/github` and `/notify`; the shared contract in [contract/](contract/README.md) is the reference for behaviour.
