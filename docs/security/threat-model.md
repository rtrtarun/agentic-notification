# Threat model by entry point (STRIDE)

This page is the threat model of milestone 49h. It examines each entry point and each trust boundary with STRIDE. It uses ASD-STE100 Simplified Technical English.

**Reviewed:** 2026-12-27, on `master` after milestone 49g (release 0.40.0 code).

**How to read this page.**

- STRIDE has six threat types: **S**poofing, **T**ampering, **R**epudiation, **I**nformation disclosure, **D**enial of service and **E**levation of privilege.
- `TM-nn` is a threat in the [threat register](../THREAT_MODEL.md). That page gives the mitigation, the test and the residual risk of each threat.
- `Snn` is a finding of this review. The [security review](review.md) gives the evidence, the severity, the state and the proposed fix of each finding.
- `Fnn` and `Lnn` are older findings in [implementation-sync.md](../implementation-sync.md#6-audit-findings).
- "Not built" means that the feature does not exist yet. The threat applies when it is built.

## Trust boundaries

| Boundary | Inside | Outside |
|---|---|---|
| B1 Internet to service | Go service, Java service | GitHub, app backends, browsers, people with action links, MCP clients |
| B2 Service to data | The services | PostgreSQL, Redis |
| B3 Service to outside systems | The services | Delivery providers, model providers, app callback URLs, the OpenID provider, the span collector |
| B4 Operator | Configuration, secrets, images | The person or pipeline that deploys |
| B5 Static console | The console in a browser | GitHub Pages, the service the person connects to |

## Entry points

### GitHub webhooks (`POST /webhooks/github`, B1)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S | A false sender | HMAC SHA-256 over the raw body; no secret answers `503` | TM-03 |
| T | A changed body | The HMAC covers the body | TM-03 |
| R | The sender denies a delivery | The GitHub delivery id is stored in the event id | TM-04 |
| I | Payload text in logs | Logs carry ids and decisions only | TM-16 |
| D | Large bodies, many requests | `MAX_BODY_BYTES`, timeouts; a rate limit per caller in Go only (45d) | TM-18, F1 |
| E | A false critical event | Rules decide the class; the built-in security rule is locked | TM-05, TM-14 |

### The service key (`X-API-Key` on `/notify`, `/events`, `/api/*`, `/metrics`, B1)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S | A caller without the key | Constant-time compare; no key configured answers `503` | TM-01 |
| S | A stolen key | One shared key; rotate with a restart | TM-02 |
| I | The key in a URL or a log | The key goes in a header only; logs carry the path, not the query | TM-16 |
| I | A browser keeps an answer in its cache | No `Cache-Control: no-store` on API answers | **S1** |
| D | Floods | Body limit and timeouts; a rate limit per caller in Go only (45d) | TM-18, F1 |

### The tenant API (`/v1/*`, B1)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S | A caller acts for a tenant | Bearer or `X-API-Key`; tenant `default` refused | TM-01, TM-10 |
| T, I | One tenant reads or changes the data of another | `tenant_id` filter in each query; `404` for another tenant | TM-10 |
| E | A tenant reaches console data | Console queries filter `tenant_id = 'default'` | TM-10 |

### Action tokens and callbacks (`/v1/actions/{token}`, outbound callbacks, B1 and B3)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S, T | A forged or changed token | HMAC token, checked before any database access | TM-15 |
| R | A replayed action | Single use, in one transaction | TM-15 |
| I | The token in logs, metrics or spans | Route template `/v1/actions/{token}` only | TM-16, [ADR 0008](../adr/0008-action-tokens-stay-out-of-logs.md) |
| I | The page in a frame (clickjacking) | `X-Frame-Options: DENY`, CSP `frame-ancestors 'none'` | TM-21 |
| T | A false callback to an app | `X-AgentPulse-Signature` with a timestamp | TM-19 |
| E | Server-side request forgery (SSRF) through a callback URL | `https` only, host allow-list, private addresses refused at dial time | TM-07 |

### Console sessions, CSRF and CORS (`/api/auth/*`, cookies, B1 and B5)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S | Password guessing | argon2id, lock-out | TM-12 |
| S, I | A stolen session cookie | `HttpOnly`, `SameSite`; `Secure` follows the request scheme in `auto` mode | TM-11, **S10** |
| T | Cross-site request forgery | A CSRF token on each cookie write | TM-11 |
| I | A cross-origin read | CORS allows only listed origins; credentials only for exact origins | `TestCORSAllowsCredentialsOnlyForExactOrigins` |
| I | Script injection in the console steals the API key from `sessionStorage` | React escapes text; no content security policy on the console | **S2** |
| E | A member gets admin power | Roles checked on the server | TM-14 |

### Single sign-on (`/api/auth/oidc/*`, B1 and B3)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S | A forged ID token | RS256 only, issuer, audience, expiry, nonce, PKCE, signed state | TM-13 |
| S, E | An unverified email at the provider takes over an account | A link by email and a new account need `email_verified == true` | THREAT_MODEL TM-29 |
| D | A slow provider uses all request handlers | Four sign-ins can wait; the next gets `503` | THREAT_MODEL TM-30 |
| I | The authorization code in logs | Logs carry the path, not the query | TM-16 |

### MCP (`/api/mcp`, `cmd/mcp-server`, B1)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S | A client without the key | The service key, like the REST API | `TestTheMCPEndpointNeedsAuthAnswersNotificationsQuietlyAndRefusesBadMessages` |
| T | A tool call skips validation | Tools call the same pipeline and validation as REST | `TestTheMCPNotifyToolIsValidatedLikeTheRESTEndpoint` |
| D | Many tool calls | A rate limit per caller in Go only (45d) | F1 |

### The event stream (`/api/stream`, B1)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S | A listener without the key | The key in a header (the console reads the stream with `fetch`) | `TestStreamRequiresKeyAndRespectsTheCap` |
| I | Event text on the stream | The stream sends ids and classes only | `TestStreamSendsReadyThenPublishedMessages` |
| D | Many open streams | A limit of 100 streams | TM-18 |

### Account email links (milestone 47a, B1)

Not built. When milestone 47a adds verification and reset links, their tokens go in URLs. They must follow the action token rules: route templates in logs, single use, expiry, and `Referrer-Policy: no-referrer` on the page.

### Redis (B2)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| S, T | A false or changed dedup key | Redis on a private network; `rediss://` and a password in the URL are supported | [deployment.md](../deployment.md) |
| D | Redis is down | Dedup and the budget fail open; critical events never depend on Redis | TM-05, F7 |

### PostgreSQL (B2)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| T | SQL injection | Parameterised SQL in stores only | TM-09 |
| E | A compromised service changes the schema | Before 49h the service ran with the owner role. Now `MIGRATE_ON_START=false` and a runtime role without DDL rights are available | **S3**, TM-28, `TestRuntimeRoleWithoutDDLRunsTheServiceOnlyWithMigrateOnStartOff` |
| I | Data at rest | Disk encryption and TLS of the host | TM-23 |

### Delivery and model providers (B3)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| T | Mail header injection | Addresses parsed; one-line subjects | TM-08 |
| I | Event text to a model provider | Off by default; tenant events never go to a model | TM-24 |
| E | Prompt injection | Critical events never reach a model; a model can only lower standard to background | TM-06 |

### Logs and spans (B3 and B4)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| I | Secrets, tokens or addresses in logs, metrics or spans | Redaction, route templates, allow-listed span attributes | TM-16 |
| D | Too many metric series | A closed set of route labels | TM-17 |

### Images, dependencies and the repository (B4)

| STRIDE | Threat | Control | Reference |
|---|---|---|---|
| T | A vulnerable dependency or base image | `govulncheck`; Trivy on Go, npm, the Go image and the Java image; `npm audit` | TM-25, S5 to S9 |
| I | A secret committed to the repository | gitleaks on the whole history in CI | S12 |

## Review steps

1. Review this page with the [threat register](../THREAT_MODEL.md) at each release, and when a change adds an entry point, a secret or an outside system.
2. Give each new finding the next `S` number in the [security review](review.md).
3. Name the test or the CI step that proves each control.
