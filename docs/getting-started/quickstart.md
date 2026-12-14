# Quickstart

Run the service and the console on your machine in a few minutes. No API keys are needed: Claude, Novu, SMTP and SMS are all optional.

!!! tip "Just want to look around?"
    The hosted [console](https://rtrtarun.github.io/agentic-notification/console/) has a **Try the demo** button with sample data. Nothing is sent or saved.

## Prerequisites

| Need | For | Version |
|---|---|---|
| Go | Running or testing the service without Docker | 1.21+ (the toolchain pinned in `go.mod` downloads itself) |
| Node.js and npm | The console | Node 20+ |
| Docker and Docker Compose | The full stack with PostgreSQL and Redis | Recent |
| Docker (Maven image) | Building and testing the Java service without a local JDK | Recent |
| Python | The SDK and its example | 3.8+ (tested on 3.12 and 3.13) |

## Install

```bash
git clone https://github.com/rtrtarun/agentic-notification.git
cd agentic-notification
cd apps/web && npm install && cd ../..
```

The Go service has nothing to install; `go run` fetches modules.

## Run the service

=== "In memory (fastest)"

    No database: everything is lost on restart.

    ```bash
    cd go-server/notification-service
    API_KEY=dev-key ALLOW_UNSIGNED_WEBHOOKS=true CORS_ALLOWED_ORIGINS=http://localhost:3000 \
      go run ./cmd/notification-service
    curl http://localhost:8080/health
    ```

    The examples in [your first events](first-events.md) use the key `dev-key`.

=== "With PostgreSQL and Redis"

    Migrations run at start-up, under a lock, and every statement is idempotent.

    ```bash
    docker compose up --build postgres redis go-notification-service
    curl http://localhost:8080/health
    ```

    The API is on `http://localhost:8080` with the key `local-dev-key`, set in the Compose file. Change it for anything but local use.

=== "Both services"

    The Go service creates the schema, so it starts first; the Java service waits for it.

    ```bash
    docker compose up --build postgres redis go-notification-service java-notification-service
    curl http://localhost:8081/health
    ```

!!! warning "The service fails closed"
    Without `API_KEY` every protected route answers `503`. `ALLOW_UNSIGNED_WEBHOOKS=true` is for local use only. Every setting is in the [configuration reference](../configuration.md).

## Run the console

```bash
cd apps/web
npm run dev          # http://localhost:3000
```

Choose **Try the demo** for sample data with no backend, or **Connect your service**, which opens the sign-in page for `http://localhost:8080`.

To sign in with an account, start the service with `AUTH_BOOTSTRAP_EMAIL` and `AUTH_BOOTSTRAP_PASSWORD`: it creates that admin once, when no account exists. With `AUTH_SIGNUP=approval` other people can ask for access and an admin approves them on the **Users** screen. An API key is still accepted under **Advanced**, for services.

## Next steps

- [Send your first events](first-events.md): a webhook, an agent step, a rule.
- [Integrate an app](../app-integration.md) through the `/v1/` tenant API.
- [Understand the design](../architecture.md): the four layers and the critical-event rule.
- [Go live](../deployment.md): hosting the service and the console.
