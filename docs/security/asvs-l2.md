# OWASP ASVS level 2: selected checklist

This page is the selected OWASP Application Security Verification Standard (ASVS) level 2 checklist of milestone 49h. It uses ASD-STE100 Simplified Technical English.

**Reviewed:** 2026-12-27, on `master` after milestone 49g. The section numbers are the ASVS 4.0.3 chapters.

**Selection.** The list has the level 2 requirements that apply to an API service with a browser console. It does not have the chapters for features that the platform does not have (file upload, payment, mobile clients, GraphQL).

**Status values.**

- **Pass:** the control is in the code. A test or a CI step proves it.
- **Partial:** the control is in the code for some paths, or it depends on an operator setting.
- **Gap:** the control is not in place. A finding (`Snn` in the [security review](review.md), or `Fnn`) tracks it.
- **Operator:** the control is a deployment setting. The [deployment guide](../deployment.md) gives it.

| ASVS | Requirement (short) | Status | Evidence or finding |
|---|---|---|---|
| V1.4 | Access control is enforced on a trusted service layer | Pass | Middleware on each route; TM-01, TM-14 |
| V1.14 | Components are separated; least privilege between them | Partial | Runtime database role available from 49h; not used in production yet (S3) |
| V2.1 | Passwords: length, no truncation, breached-password check | Partial | Minimum length and argon2id (TM-12). No breached-password check |
| V2.2 | Anti-automation on authentication | Pass | Lock-out per account and per address (TM-12). Behind a proxy, all callers share one address (F11) |
| V2.4 | Passwords stored with an approved slow hash | Pass | argon2id (TM-12) |
| V2.10 | Service secrets are not in source code | Pass | gitleaks on the whole history in CI; local defaults only in Compose (L1, S12) |
| V3.2 | Session tokens are random and bound to the session | Pass | The database stores a hash of the token (TM-11) |
| V3.3 | Logout and expiry end the session | Pass | `AUTH_SESSION_TTL`; logout deletes the session (TM-11) |
| V3.4 | Cookies: `Secure`, `HttpOnly`, `SameSite`, path | Partial | `HttpOnly` and `SameSite` always. `Secure` depends on the request scheme in `auto` mode (S10) |
| V3.5 | Tokens for APIs (OIDC) are checked | Pass | TM-13 |
| V4.1 | Deny by default | Pass | No `API_KEY` answers `503` (TM-01) |
| V4.2 | No access to the objects of others (IDOR) | Pass | Tenant filter and `404` (TM-10) |
| V4.2.2 | CSRF protection for cookie sessions | Pass | TM-11 |
| V5.1 | Input validation with allow-lists | Pass | Tenant and user ids by pattern; body limits (TM-18) |
| V5.2 | Sanitisation of output to HTML, mail and URLs | Pass | `html/template`, one-line mail headers (TM-08, TM-21) |
| V5.2.6 | SSRF protection | Pass | Go: at dial time (TM-07). Java: before the request only (F6) |
| V5.3 | Output encoding; parameterised queries | Pass | TM-09 |
| V7.1 | Logs contain no secrets or tokens | Pass | TM-16; the route template for action tokens (ADR 0008) |
| V7.4 | Errors give no internal details to the caller | Pass | Generic error bodies; internal errors are logged with a request id |
| V8.1 | Sensitive answers are not cached | Gap | No `Cache-Control: no-store` on authenticated JSON answers (S1) |
| V8.3 | Personal data has a retention limit | Pass | `EVENT_RETENTION` (TM-23) |
| V9.1 | TLS for all client connections | Operator | TLS ends at the proxy or the platform; HSTS is set there (S1) |
| V9.2 | TLS to databases and outside services | Operator | `sslmode=require` and `rediss://` in production URLs ([deployment.md](../deployment.md)) |
| V10.3 | Dependencies come from trusted sources and are checked | Pass | `govulncheck`, Trivy and `npm audit` in CI; pinned tool versions (S5 to S9) |
| V11.1 | Business limits and anti-automation | Partial | Go limits each caller (45d). Java has no limit until 45e (F1) |
| V12.6 | No SSRF through server-side requests | Pass | TM-07 |
| V13.1 | API: no keys in URLs | Pass | The key goes in a header; the stream uses `fetch` |
| V13.2 | REST: methods, content types and CORS are checked | Pass | `405` with `Allow`; CORS allow-list (TM-18) |
| V14.2 | Dependencies are current; unused ones removed | Partial | The console's build and test tools and `golang.org/x/crypto` are behind (S5, S7); the Go base image is past end of support (S8) |
| V14.4 | HTTP security headers on each answer | Partial | Action pages and `/docs` have them (TM-21). API answers in Go and Java do not (S1). The console has no CSP (S2) |
| V14.5 | Request headers: origin checks, CORS | Pass | `TestCORSAllowsCredentialsOnlyForExactOrigins` |

## Summary

- **Pass:** 22. **Partial:** 5. **Gap:** 2. **Operator:** 2.
- The gaps and partial items have a finding with an ID and a state in the [security review](review.md).
