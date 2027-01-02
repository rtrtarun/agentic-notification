# Threat model

This page lists the threats to the platform, the mitigation of each threat, the evidence and the risk that stays. It uses ASD-STE100 Simplified Technical English.

**Last reviewed:** 2026-12-27, in milestone 49h (release 0.40.0 code).

**Milestone 49h.** The [security review](security/review.md) adds a [threat model by entry point (STRIDE)](security/threat-model.md), a [selected ASVS level 2 checklist](security/asvs-l2.md), scanners in CI and the findings S1 to S12.

**Scope.** The Go service, the Java service, the web console and the MCP server. The deployment platform (Kubernetes, the network, the database host) is outside the scope. The [deployment guide](deployment.md) gives the controls for it.

**Status values.**

- **Mitigated:** a control is in the code, and a test proves it.
- **Accepted:** the risk stays. The reason is written in the table.
- **Not applicable now:** the threat applies to a feature that is not built.

## Assets

| Asset | Why it is important |
|---|---|
| Critical alerts | A lost or delayed alert can cause a security incident or an outage. |
| Event payloads | They can contain names, email addresses and repository data. |
| Contacts | Email addresses, Slack ids and phone numbers of tenant people. |
| Secrets | The API key, webhook and signing secrets, provider credentials, the session cookies. |
| Rules and learning | A change can hide events from people. |
| The audit log | The record of security actions. |

## Trust boundaries

```mermaid
flowchart LR
    subgraph Internet
        GH["GitHub"]
        APP["App backends"]
        BR["Browsers"]
        PERSON["Person with an action link"]
    end
    subgraph Service["Go service"]
        MW["Middleware:<br/>key, session, signature, token"]
        CORE["Pipeline and stores"]
    end
    subgraph Outside["Outside systems"]
        PROV["Providers"]
        LLM["Model provider"]
        CB["App callback URLs"]
    end
    GH --> MW
    APP --> MW
    BR --> MW
    PERSON --> MW
    MW --> CORE
    CORE --> PROV
    CORE --> LLM
    CORE --> CB
    CORE --- DB[("PostgreSQL, Redis")]
```

## Threats

| ID | Threat | Status | Mitigation | Evidence | Residual risk |
|---|---|---|---|---|---|
| TM-01 | A caller uses the API with no key. | Mitigated | `X-API-Key` (or Bearer on `/v1/`), compared in constant time. With no `API_KEY`, protected routes answer `503` ("fail closed"). | `TestHardeningDefaultsFailClosed`, `TestAuthMiddlewareRejectsMissingApiKeyWhenConfigured`, `TestBearerAndXAPIKeyBothAuthenticate` | `ALLOW_UNAUTHENTICATED_API=true` turns this off. Use it only on your own computer. |
| TM-02 | One shared API key is stolen. All callers and all tenants use it. | Accepted | Keep the key in a secret store. Rotate it with a restart. | The design (one key) | A holder of the key can act for each tenant. Per-tenant API keys are planned in milestone 50. |
| TM-03 | An attacker sends false GitHub webhooks. | Mitigated | HMAC SHA-256 over the raw body, in constant time. With no secret, the route answers `503`. | `TestWebhookAuthRejectsBadSignatures`, `TestWebhookAuthFailsClosedWithoutSecret` | `ALLOW_UNSIGNED_WEBHOOKS=true` turns this off. |
| TM-04 | An attacker replays a signed webhook. | Mitigated | The GitHub delivery id is part of the event id. A repeat answers `200 duplicate` and sends nothing. A replay that arrives while a critical event with that id is being sent answers `503 Retry-After: 5` and sends nothing (Go, milestone 45a; Java, milestone 45b). | `TestPipelineIgnoresRedeliveredEvent`, `TestCriticalInFlightAnswersInProgressWithoutSending` | None known. |
| TM-05 | A critical alert is suppressed by AI, a preference, an override, the budget, dedup or the worker. | Mitigated | One critical branch in the pipeline ([ADR 0001](adr/0001-critical-events-bypass-everything.md)). | `TestPipelineNeverMergesCriticalEvents`, `TestACriticalEventNeverReachesTheClassifier`, `TestOverridesNeverTouchACriticalEvent`, `TestACriticalEventNeverTouchesTheBudget` | A rule can give a wrong class. Rule changes are audited, and the built-in security rule is locked. |
| TM-06 | Text in an event changes the behaviour of a model (prompt injection). | Mitigated | The guard refuses critical events. A model can only move standard to background. The prompt has redacted facts only. | `TestGuardRejectsEscalationAndNonsense`, `TestPromptContainsOnlyRedactedFacts` | A model can move a standard event to background by error. Use the heuristic if this is not acceptable. |
| TM-07 | A caller makes the service send requests to internal hosts (SSRF). | Mitigated | `https` only, host allow-lists, private, loopback and link-local addresses refused when the connection opens, no redirects, no proxy. | `TestNotifyRejectsSSRFAndInjectionBeforeDelivery`, `TestGuardedClientRefusesRedirectsAndPrivateAddresses`, `TestSenderRefusesPrivateAddressesWhenConnecting`. Java (45f, finding F6): `aDnsAnswerThatChangesAfterTheCheckIsNeverUsed`, `anAddressThatIsNotPublicIsRefusedBeforeAnyConnection`, `tlsChecksTheCertificateAgainstTheHostNameNotTheAddress` | `ACTIONS_CALLBACK_ALLOW_INSECURE=true` turns off the block for callbacks. Only a start warning guards it. |
| TM-08 | A caller injects mail headers. | Mitigated | Addresses are parsed. Subjects and senders are made one line. | `TestBuildMessageFlattensHeaderInjection` | None known. |
| TM-09 | A caller injects SQL. | Mitigated | Parameterised SQL only, only in store implementations. | Code rule in `agents.md`; review | None known. |
| TM-10 | One tenant reads or changes the data of a different tenant, or the console sees tenant data. | Mitigated | A `tenant_id` filter in each query; `default` refused on `/v1/`; `404` for a different tenant's object ([ADR 0004](adr/0004-tenant-isolation-by-column.md)). | `TestConsoleStoresNeverSeeTenantRows`, `TestCallbackOfAnotherTenantIsNotVisible`, `TestActionTokenForAnotherTenantsEventIsInvalidAndWritesNothing` | A new query that forgets the filter. Add each new store method to the isolation test. |
| TM-11 | An attacker steals a session or makes a person's browser send a change (CSRF). | Mitigated | `HttpOnly` cookie, `SameSite`, `Secure`; the database stores a hash of the token; a CSRF token on each change. | `TestLoginSetsAHardenedCookieAndNeverReturnsTheToken`, `TestCSRFIsRequiredForCookieWritesOnly` | `AUTH_COOKIE_SECURE=false` sends the cookie over plain HTTP. |
| TM-12 | An attacker guesses passwords. | Mitigated | argon2id; lock-out after 5 failures for each account and 25 for each address; one error for all cases; a dummy hash for unknown accounts. | `TestRepeatedFailuresLockTheAccountAndTheAddress`, `TestBadLoginsAreGenericAndEventuallyLocked` | The lock-out counts in each replica, not across replicas. |
| TM-13 | An attacker forges an OpenID Connect token. | Mitigated | RS256 only; issuer, audience, expiry and nonce checked; PKCE; signed state. | `TestSignatureAndAlgorithmAttacksAreRejected`, `TestIDTokenChecksRejectBadTokens` | None known. |
| TM-14 | A member gets admin power, or changes a locked rule. | Mitigated | Roles are checked on the server. A locked rule cannot be changed or forged. The last admin cannot be removed. | `TestCreateCannotForgeALockedRule`, `TestLockedRuleIsProtectedOverHTTP`, `TestTheLastAdminCannotBeRemoved` | None known. |
| TM-15 | An action link is forged, replayed, used by a link scanner or used on a different tenant. | Mitigated | HMAC token, `GET` changes nothing, CSRF on `POST`, single use in one transaction ([ADR 0008](adr/0008-action-tokens-stay-out-of-logs.md)). | `TestCSRFIsBoundToTheToken`, `TestActIsNotReadyWithoutCallbacksAndLeavesTheTokenUsable`, `TestActionTokenForAnotherTenantsEventIsInvalidAndWritesNothing` | A person who gets a forwarded email can use its links until they expire (7 days). |
| TM-16 | Secrets, tokens or addresses go to logs, metrics, spans or stored errors. | Mitigated | Redaction of URLs and email addresses; allow-listed span attributes; route templates in logs. | `TestActionsNeverLeakTheTokenInLogsMetricsOrSpans`, `TestRecordedErrorsNeverContainWebhookSecrets`, `TestRedactErrorMasksEmailAddresses`, `TestSenderErrorsNeverCarryTheURLBodyOrSignature` | `LOG_LEVEL=debug` writes more records, but not secrets. |
| TM-17 | A scanner makes too many metric series. | Mitigated | A closed set of route labels. Unknown paths share `other`. | `TestRouteLabelBoundsCardinality` | None known. |
| TM-18 | A caller sends large bodies or slow requests. | Mitigated | `MAX_BODY_BYTES` on each route; read, write and request timeouts; a limit of 100 streams; Go: a rate limit for each caller and route group (`RATE_LIMIT_PER_MINUTE`, milestone 45d). | `TestWebhookAuthRejectsOversizedBody`, `TestNotifyRejectsOversizedBody` | The Go limit is for each replica. The Java service has no limit until 45e. Put a rate limit in the proxy for Java. |
| TM-19 | An attacker sends false callbacks to an app, or replays one. | Mitigated | `X-AgentPulse-Signature` (HMAC of the timestamp and the body); a stable `callbackId`. | `TestDispatcherRetriesWithTheSameBodyAndAFreshSignature`, `TestCallbackBodyHasAFixedKeyOrder` | The app must check the signature, the timestamp and the `callbackId`. |
| TM-20 | False feedback changes who gets interrupted (learning poisoning). | Mitigated | Proposals only; admin approval; a minimum of people; a cap for each person; critical and locked scopes refused ([ADR 0012](adr/0012-learning-needs-admin-approval.md)). | `TestFeedbackAboutCriticalEventsIsNeverLearnedFrom`, `TestAScopeCoveredByALockedOrCriticalRuleIsNeverProposed` | An admin can approve a bad proposal. The audit log records who approved it. |
| TM-21 | Script runs in a page that the service serves (XSS), or the page is put in a frame. | Mitigated | `html/template`; a strict content security policy; `X-Frame-Options: DENY`; no inline script on `/docs`. | `TestPagesEscapeAndTheFormHasNoAction`, `TestActionsAnswerWithTheSecurityHeadersAtEveryStatus`, `TestHandlerServesThePageWithAStrictPolicy` | Swagger UI needs `style-src 'unsafe-inline'`. |
| TM-22 | The API reference shows the API to attackers. | Mitigated | Off by default (`API_DOCS_ENABLED`). It contains no data. | `TestAPIDocsAreOffByDefault` | When it is on, anyone who can reach the port can read it. |
| TM-23 | Personal data stays for too long. | Mitigated | Retention deletes events after `EVENT_RETENTION` (90 days). Contacts are deleted by `DELETE`. | `TestPostgresDeleteOlderThanEnforcesRetention` | Backups keep data longer. Fields are not encrypted in the database; use encryption on the disk and TLS. |
| TM-24 | Event text goes to an outside model provider. | Accepted | Off by default (`heuristic`). Tenant events never go to a model. | `TestCriticalEventsNeverReachTheModel` | With `claude`, workspace text goes to Anthropic. Use `ollama` to keep data local. |
| TM-25 | A dependency has a vulnerability. | Mitigated | Four direct Go dependencies; a pinned toolchain; `govulncheck` and a pinned linter in CI; Swagger UI copied at a known version. From 49h: Trivy on the Go and npm dependencies and on both images, `npm audit`, and gitleaks, with allow-lists that have reasons and expiry dates. | CI jobs `go-service`, `web` and `security` | A new vulnerability between releases. Copied files (Swagger UI) are not seen by Trivy (S11). The open dependency findings are S5 to S9 and S11 in the [security review](security/review.md). |
| TM-26 | Two services on one database send a job through the wrong channels. | Accepted | Documentation: run one dispatcher, or configure both services alike. | `agents.md` section 4 | An operator error. |
| TM-27 | Tenant data at rest in a shared database, for a hosted product. | Not applicable now | Per-tenant keys, billing and a tenant console are in milestone 50. | [roadmap](roadmap.md) | |
| TM-28 | A compromised service changes or drops tables. | Mitigated | `MIGRATE_ON_START=false` and a runtime role without DDL rights (`deploy/postgres/runtime-role.sql`); the migrator runs as a one-off job (owner decision D5, milestone 49h). | `TestRuntimeRoleWithoutDDLRunsTheServiceOnlyWithMigrateOnStartOff` | The default is still `true`. Production uses the runtime role only after the owner applies it (S3). |
| TM-29 | A person with an unverified email at the identity provider signs in to the account of another person, or makes an account in an allowed domain. | Mitigated | A link by email and a new account need the boolean `email_verified == true`. The first link to an account with a password removes the password and ends its sessions (S2). | `TestSingleSignOnNeedsAVerifiedEmail`, `TestEmailVerifiedIsAStrictBoolean`, `TestTheFirstLinkToAnAccountWithAPasswordRemovesThePasswordAndTheSessions`, contract file 40 | Links that were made before the fix stay. A real owner with a password loses password sign-in at the first link. A provider that sets `email_verified` wrongly is trusted. |
| TM-30 | A slow identity provider uses all request handlers and delays `critical` events. | Mitigated (Go) | A maximum of four callbacks wait for the provider. The next one gets `503` at once. A start takes a place only when it must fetch the discovery document (S3). | `TestOnlyFourSignInsWaitForTheProvider`, `TestTheFifthWaitingCallbackGets503AtOnce` | Before the first fetch of the discovery document, four slow requests can stop a start. |

## How to update this page

1. Review the table at each release, and when a change adds a route, a secret or an outside system.
2. Add a new threat with the next number. Do not change the numbers of the existing threats.
3. Name the test that proves each mitigation.
4. Change the date in **Last reviewed**.
