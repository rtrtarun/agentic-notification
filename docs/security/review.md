# Security review and scanning (milestone 49h)

This page is the security review of milestone 49h. It gives the scanners, their results, the concrete checks and each finding. It uses ASD-STE100 Simplified Technical English.

**Reviewed:** 2026-12-27, on `master` after milestone 49g (release 0.40.0 code). The plan is [milestone-49-plan.md](../milestones/milestone-49-plan.md#phase-49h-security-review-and-scanning), with owner decisions D4 (scanners) and D5 (database roles).

Related pages:

- [Threat model by entry point (STRIDE)](threat-model.md)
- [OWASP ASVS level 2: selected checklist](asvs-l2.md)
- [Threat register](../THREAT_MODEL.md) (the `TM-nn` threats)

## Rules for findings

- Each finding has an ID `Snn`. Do not change or use again an ID.
- **Severity:** High, Medium, Low or Info. The severity is for this platform as it is deployed today: Go on Render, the console on GitHub Pages, Java not deployed.
- **State:** *Open* (a fix PR is necessary), *Fixed in 49h*, *Accepted* (with the reason), or *Allow-listed* (a scanner entry with a reason and an expiry date, and a fix PR is necessary).
- Each fix is its own small `fix/` PR (plan, section 6). A fix that touches the pipeline carries the critical invariant test.
- The findings are also in [implementation-sync.md](../implementation-sync.md#6-audit-findings), section 6.

## Scanners

All scanners are pinned, like the other tools in CI.

| Scanner | Version | Where | What it scans | Gate | Allow-list |
|---|---|---|---|---|---|
| gitleaks | v8.30.1 (`go run`) | `ci.yml`, job `security` | The whole git history of the checked-out commit (`--log-opts=HEAD`) | Each finding not allow-listed | `.gitleaksignore` |
| Trivy | 0.77.0, image pinned by digest | `ci.yml`, job `security` | Go modules, npm runtime dependencies (`apps/web/package-lock.json`), `docs/requirements.txt` | High and critical with a fix | `.trivyignore.yaml` |
| Trivy | 0.77.0 | `ci.yml`, job `security` | The Go image and the Java image (operating system packages, the Go binaries, the Java jar with all Maven dependencies) | High and critical with a fix | `.trivyignore.yaml` |
| `npm audit` | npm of Node 20 | `ci.yml`, job `web` | Console runtime dependencies | Critical | None (Trivy gates high) |
| `npm audit` | npm of Node 20 | `ci.yml`, job `web` | All console dependencies, build and test tools included | Report only (S7) | None |
| OWASP ZAP baseline | 2.17.1 | `zap-baseline.yml`, each night and on demand | The Go service (from `/docs`) and the Java service in the Compose stack | Report only | None |
| `govulncheck` | v1.1.4 | `ci.yml`, job `go-service` (unchanged) | Reachable Go vulnerabilities | Each finding | None |

**Decisions.**

- **The Trivy GitHub action is not used.** CI runs the Trivy image pinned by version and digest. A digest cannot change; an action tag can (a supply-chain risk).
- **Maven dependencies are scanned in the Java image, not from `pom.xml`.** The jar in the image holds all of them. In the local run, Trivy got `429 Too Many Requests` from Maven Central when it resolved `pom.xml`.
- **Trivy does not see dependencies that are copied into the repository.** Swagger UI (`pkg/apidocs/assets`) is an example. The ZAP scan found its DOMPurify advisory (S11).
- **An allow-list entry has an expiry date.** After the date the entry stops working, CI fails, and a person must look at the finding again.
- **ZAP is report only.** It runs each night, not on each pull request, to save CI minutes. The reports are a workflow artifact.

### Local results (2026-12-27)

Run on the owner's machine (Windows 11, Docker 28.3.0, Go 1.26.12) on this branch.

| Scanner | Result before the allow-lists | Result with the allow-lists |
|---|---|---|
| gitleaks, whole history | 8 findings on `master`: all test fixtures and documentation examples (S12). 1 more on the unmerged branch `chore/m46a-audit`: the local example key `audit-key` | 0, passed |
| Trivy, Go and npm dependencies | `golang.org/x/crypto` v0.31.0: 11 high (S5). `react-router` 6.30.6: 1 high (S6). Medium and low not gated | 0, passed |
| Trivy, Go image | BusyBox: 1 high (S8). The Go binary: the same `x/crypto` advisories (S5). Alpine 3.21.9 is past end of support (S8) | 0, passed |
| Trivy, Java image | Ubuntu 22.04: 111 medium and low, no high or critical. Jackson 2.17.2: 8 high (S9) | 0, passed |
| `npm audit --omit=dev --audit-level=critical` | 1 high, 1 moderate (`react-router`) | passed (no critical) |
| `npm audit` (all) | 16: 3 critical, 7 high, 6 moderate, all in build and test tools (S7) | report only |
| ZAP baseline, Go service from `/` | 0 fail, 1 warning (cacheable content); the spider found 5 URLs because `/` answers 404 | report only |
| ZAP baseline, Go service from `/docs` | 0 fail, 8 warnings: a vulnerable DOMPurify in Swagger UI (S11), CSP `style-src 'unsafe-inline'` on `/docs` (TM-21, accepted), no `Permissions-Policy` and no cross-origin isolation headers (S1), cacheable content (S1), 3 informational | report only |
| `govulncheck` | Not changed in this phase; CI passes on `master` | |

The ZAP scan of the Java service did not run on the owner's machine (port 8080 was in use by another project). The nightly workflow scans it.

## Concrete checks

| Check | Result | Finding |
|---|---|---|
| Security headers on API answers | Go and Java send no `X-Content-Type-Options`, no `Cache-Control` and no `Referrer-Policy` on JSON answers | S1 |
| Security headers on the 40b action pages | `Cache-Control: no-store`, `Referrer-Policy: no-referrer`, `nosniff`, `X-Frame-Options: DENY`, CSP with `frame-ancestors 'none'` (`action_handlers.go:105-109`) | Passed (TM-21) |
| Security headers on `/docs` | CSP, `X-Frame-Options: DENY`, `nosniff` (`apidocs.go:135-166`) | Passed; S11 for the bundled library |
| CSP `<meta>` for the console on GitHub Pages | None (`apps/web/index.html`) | S2 |
| Cookie flags | `HttpOnly` always; `SameSite` from `AUTH_COOKIE_SAMESITE` (default `lax`); `Secure` follows the request scheme in `auto` mode | S10 |
| No tokens in logs | Go logs the path without the query, and the route template under `/v1/` (`middleware.go:105-124`). Java logs the path without the query (`HttpApi.java:382`). The capture test of 40b passes | Passed (TM-16) |
| Least-privilege database roles (D5) | The service ran with the owner role, which has DDL rights | S3, fixed in 49h |
| Secrets in the repository | No real secret in the history | S12 |

## Findings

| ID | Severity | Finding | Evidence | State | Proposed fix |
|---|---|---|---|---|---|
| S1 | Medium | API answers in Go and Java have no `X-Content-Type-Options: nosniff`, no `Cache-Control: no-store` on authenticated JSON, no `Referrer-Policy` and no `Permissions-Policy`. A browser or a shared proxy can keep an answer with personal data. HSTS is not set by the service | `go-server/notification-service/pkg/server/handlers.go:26-107` (no header middleware; only `apidocs.go:135` and `action_handlers.go:105-109` set headers); `curl -i /health` shows no security header; ZAP rule 10049 | Open | One Go middleware sets `nosniff`, `Referrer-Policy: no-referrer` and `Cache-Control: no-store` on each API answer (not on `/docs` assets). The same in Java `ApiSupport`. A contract step checks the headers in both services. HSTS stays at the TLS proxy (deployment guide) |
| S2 | Medium | The console has no content security policy. It keeps the API key in `sessionStorage`, so a script injected into the page can read the key | `apps/web/index.html:3-11`; `apps/web/src/lib/settings.ts:7-32` | Open | A CSP `<meta>` in `index.html`: `default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self' https: http://localhost:*; object-src 'none'; base-uri 'self'; form-action 'self'`. Test the demo mode and a live connection. A `<meta>` cannot set `frame-ancestors`; GitHub Pages cannot set headers |
| S3 | Medium | The services ran with the database owner role. A compromised service could create, change or drop tables | `go-server/notification-service/pkg/server/server.go` (`initEventRepository` ran `db.MigrateLocked` at each start) | **Fixed in 49h** (D5). `MIGRATE_ON_START=false`, `deploy/postgres/runtime-role.sql`, the migrator in the Go image (`./migrate`), and `TestRuntimeRoleWithoutDDLRunsTheServiceOnlyWithMigrateOnStartOff`. The owner applies it in production (49j) | Owner action: run the SQL file, then deploy with the runtime role ([deployment.md](../deployment.md#least-privilege-database-roles-milestone-49h)) |
| S4 | Medium | The Java HTTP server has 16 fixed worker threads and no time limit to read a request. A few slow clients can hold all threads, and a critical webhook then waits. Read from the code, not reproduced | `java-server/notification-service/src/main/java/com/agentpulse/notification/interfaces/HttpApi.java:146-148` | Open (Java is not deployed) | Set `sun.net.httpserver.maxReqTime` and `sun.net.httpserver.maxRspTime` at start, and document a proxy with request timeouts in front of Java. Add a test with a slow client |
| S5 | Low | `golang.org/x/crypto` v0.31.0 is old. Its 11 high advisories are in `ssh`, `ssh/agent`, `ssh/knownhosts` and `openpgp`. The service imports only `argon2`, and `govulncheck` finds no reachable call | `go-server/notification-service/go.mod:10`; the one import is `pkg/auth/password.go` (`golang.org/x/crypto/argon2`) | Allow-listed until 2027-02-28 | Bump `golang.org/x/crypto` (and `golang.org/x/sys`) to the current release in a fix PR; run the full Go gates |
| S6 | Low | `react-router` 6.30.6 has advisories: open redirects through `<Link>` and `useNavigate`, SSR hydration, and a ReDoS in `matchPath`. The console navigates only to fixed paths and does no server-side rendering. The ReDoS runs in the browser of the person only | `apps/web/package.json:16`; `apps/web/src/app/CommandPalette.tsx:35`, `AppTopBar.tsx:36` | Allow-listed until 2027-02-28 | Move to `react-router` 7 in a fix PR (a major version: test each screen in demo mode) |
| S7 | Medium | The build and test tools of the console have 3 critical and 7 high advisories: Vite 5.4.21 (dev server: remote code execution when exposed to the network, path traversal, Windows editor launch), Vitest 2.1.9, `tinypool`, `jsdom` 26.1.0, PostCSS, `nanoid`, `source-map-js`, `browserslist`. They do not go into the built console. They put the machine of a developer at risk, mostly when `vite --host` is used | `apps/web/package.json:7,23-26`; `npm audit` in the CI web job | Open; `npm audit` (all) is report only until fixed | Upgrade Vite, Vitest and jsdom to current major versions in a fix PR. Then make the full `npm audit` a gate at `high` |
| S8 | Medium | The Go image is built on `alpine:3.21`, which is past its end of support. BusyBox has a high advisory (fixed in `1.37.0-r15`). The service does not run the BusyBox HTTP server; the `HEALTHCHECK` uses BusyBox `wget` | `go-server/notification-service/Dockerfile:11`; Trivy image scan | Allow-listed until 2027-01-31 | Move to a supported Alpine release in a fix PR. Optional: a distroless image, with the health check left to the platform |
| S9 | High | Jackson 2.17.2 in the Java service has 8 high advisories. The two code execution advisories need polymorphic typing, which Java does not turn on (no default typing, no `@JsonTypeInfo`). The denial-of-service advisories apply to JSON from authenticated callers. Java is not deployed | `java-server/notification-service/pom.xml:12`; Trivy image scan of `notification-service.jar` | Allow-listed until 2027-01-31 (short) | Bump Jackson to 2.18.11 or later (or 2.21.7) in a fix PR; run `mvn verify` and the contract suite. Do this first |
| S10 | Low | In `auto` mode the `Secure` flag of the session cookie follows `X-Forwarded-Proto` or TLS. Behind a TLS proxy that does not send `X-Forwarded-Proto`, the cookie has no `Secure` flag | `go-server/notification-service/pkg/server/auth_handlers.go:96-107`; `java-server/.../interfaces/ApiSupport.java:61-70` | Open | The production checklist requires `AUTH_COOKIE_SECURE=true`. Optional: a start warning when `PUBLIC_URL` is `https` and the mode is `auto` |
| S11 | Medium | Swagger UI 5.36.0 on `/docs` bundles DOMPurify 3.4.17, which has advisories (CVE-2026-140391, CVE-2026-144292). `/docs` is off by default and shows only the spec of the service. Trivy does not scan copied files | `go-server/notification-service/pkg/apidocs/README.md:17`; `pkg/apidocs/assets/swagger-ui-bundle.js`; ZAP rule 10003 | Open | Update Swagger UI to a release with a fixed DOMPurify, with the steps in `pkg/apidocs/README.md` |
| S12 | Info | gitleaks found 8 matches in the history of `master` and 1 on the open branch `chore/m46a-audit`. All are test fixtures or documentation examples: an AWS example key id, a fake Slack token, fixed test signing secrets, the public callback test vector, and the local keys `local-dev-key` and `audit-key`. No real secret | `.gitleaksignore` (fingerprints with reasons) | Accepted | None. A new fixture must use an obviously fake value, or get an entry with a reason |

**By severity:** High 1 (S9). Medium 7 (S1, S2, S3, S4, S7, S8, S11). Low 3 (S5, S6, S10). Info 1 (S12).

**Older findings that this review confirms are still open:** F1 (no rate limit per caller), F6 (Java SSRF check before the request only), F11 (one address behind a proxy), F12 (sessions across sites).

## Order of the fix PRs (proposal)

1. S9: bump Jackson (Java).
2. S1: security headers in Go and Java, with a contract step.
3. S2: a CSP for the console.
4. S8 and S5: a supported Alpine base image; bump `golang.org/x/crypto`.
5. S11: update Swagger UI.
6. S7 and S6: the console tool chain and `react-router` 7.
7. S4 and S10: Java request time limits; `AUTH_COOKIE_SECURE=true` in the production checklist.
