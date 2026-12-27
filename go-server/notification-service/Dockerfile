FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/notification-service ./cmd/notification-service
# The migrator, for a one-off job before each rollout when the service runs with MIGRATE_ON_START=false
# and a runtime database role without DDL rights (milestone 49h, D5): docker run <image> ./migrate
RUN CGO_ENABLED=0 go build -trimpath -o /out/migrate ./cmd/migrate

FROM alpine:3.21
# The release this image belongs to; /health reports it. Set by the publish workflow from the VERSION file.
ARG VERSION=dev
ENV APP_VERSION=$VERSION
LABEL org.opencontainers.image.version=$VERSION
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 app
WORKDIR /app
COPY --from=build /out/notification-service /out/migrate ./
COPY config ./config
USER app
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s \
  CMD wget -qO- http://127.0.0.1:8080/health >/dev/null || exit 1
CMD ["./notification-service"]
