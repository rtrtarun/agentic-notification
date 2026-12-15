# apidocs

Serves the OpenAPI description of the service and an interactive reference page, like the `/docs` page of a FastAPI service.

| Route | Answer |
|---|---|
| `GET /docs` | Swagger UI. |
| `GET /docs/swagger-ui-bundle.js`, `/docs/swagger-ui.css`, `/docs/init.js` | The page's files. No other file is served. |
| `GET /openapi.json` | `openapi.yaml`, converted to JSON when the service starts. |

The server mounts these routes only when `API_DOCS_ENABLED=true`. When the setting is off, they answer `404`. They need no key and send no CORS headers, because they hold no data. See [ADR 0013](../../../../docs/adr/0013-api-reference-embedded-and-off-by-default.md).

## Files

- `openapi.yaml`: the OpenAPI 3.1 description of every route. Edit it when you add or change a route.
- `assets/index.html`, `assets/init.js`: the page. `init.js` is a separate file, so the page has no inline script.
- `assets/swagger-ui-bundle.js`, `assets/swagger-ui.css`: Swagger UI 5.36.0 from the `swagger-ui-dist` npm package, unchanged. `SWAGGER-UI-LICENSE` (Apache 2.0) and `SWAGGER-UI-NOTICE` are its licence and notice.

## Security

- Content security policy: `script-src 'self'`, no `unsafe-eval`, `connect-src 'self'`, `frame-ancestors 'none'`. Swagger UI needs `style-src 'unsafe-inline'` for its style attributes.
- `validatorUrl: null`: the description is never sent to the online validator.
- `persistAuthorization: false`: the key is not kept after the page closes.

## Tests

- `apidocs_test.go`: the YAML parses; each operation has a tag, a summary and a response; each `$ref` resolves; the page, the files and the description are served with the right headers; other files and methods are refused.
- `pkg/server/apidocs_test.go`: the routes are off by default; they need no key; `TestEveryRouteIsDocumented` fails when a route label is missing from `openapi.yaml`; `TestEveryDocumentedPathIsRouted` fails when a documented path has no route.

## Upgrade Swagger UI

1. Download `swagger-ui-dist` (`npm pack swagger-ui-dist@5`) into an empty folder.
2. Copy `swagger-ui-bundle.js`, `swagger-ui.css`, `LICENSE` and `NOTICE` into `assets/`. Rename the last two.
3. Change the version in this README. Run `go test ./pkg/apidocs/ ./pkg/server/`.
4. Open `/docs` and check that **Try it out** works.
