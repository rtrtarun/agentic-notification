# 0013. The API reference is embedded in the binary and off by default

Status: accepted.

## Context

Developers need an interactive API reference, like the `/docs` page of a FastAPI service. A reference that loads files from a CDN fails without internet access, and it lets a third party run script on the service's origin. A reference written by hand drifts from the routes.

## Decision

- `pkg/apidocs/openapi.yaml` (OpenAPI 3.1) describes each route. The service serves it as JSON at `/openapi.json`.
- Swagger UI (Apache 2.0) is embedded in the binary with `go:embed`. The page is at `/docs`.
- The page has no inline script and a strict content security policy: `script-src 'self'`, no `unsafe-eval`, `frame-ancestors 'none'`.
- The reference needs no key, because it holds no data. It is off unless `API_DOCS_ENABLED=true`. Docker Compose turns it on.
- `TestEveryRouteIsDocumented` and `TestEveryDocumentedPathIsRouted` compare the description with the routes.

## Consequences

- The binary is about 2 MB larger.
- A new route fails CI until it is in `openapi.yaml`.
- Upgrade Swagger UI by a copy of `swagger-ui-bundle.js` and `swagger-ui.css` from the `swagger-ui-dist` package.
- The Java service does not serve the reference.
