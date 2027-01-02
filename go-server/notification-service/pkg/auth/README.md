# auth

People: accounts, passwords, sessions, roles, sign-in throttling, an audit trail and OpenID Connect. No HTTP lives here; `pkg/server` translates. The shared API key for services is handled by the server, not this package.

- `HashPassword` / `VerifyPassword` / `CheckPassword` — argon2id, 12 to 256 characters. A dummy hash keeps unknown-account logins as slow as real ones.
- `Service` — `Bootstrap` (first admin only when no account exists), `Login`, `LoginFederated`, `Authenticate`, `Logout`, `CreateUser`, `UpdateUser` (the last enabled admin cannot be removed; disabling or a password change ends sessions), `ChangePassword`, `Audit`.
- `Store` — users, identities, sessions, account tokens, audit. `MemoryStore` and `PostgresStore` (tables `users`, `user_identities`, `sessions`, `auth_tokens`, `audit_log`). Sessions store the SHA-256 of the cookie token.
- `Limiter` — locks an account after 5 failures in 15 minutes and an address at 25. In process.
- `OIDC` — authorization code with PKCE and nonce for any OpenID Connect provider. RS256 only; issuer, audience, expiry and nonce checked; keys cached. The token and key addresses must be `https`. At most `MaxWaitingSignIns` (4) calls of `Complete` run at the same time; the next one gets `ErrOIDCBusy` at once. `Begin` takes a place only when it must fetch the discovery document (S3); it reads a cached document without a place. `EntraIssuer(tenant)` builds a Microsoft Entra ID issuer. `SealTransaction` / `OpenTransaction` keep the in-flight state in a signed cookie.
- `LoginFederated` — finds the account by (issuer, subject). Without that link, it needs `email_verified == true` (a JSON boolean in the ID token) before it links an account by email or makes a new one. `Claims.EmailVerified` is false when the email comes from `preferred_username`. The first link by email to an account that has a password removes the password, ends all sessions of the account, and then links (S2). The audit line is `sso.linked`. Thus a password that another person set does not work after the link. A link sets `users.email_verified`. With `WithOpenSignup`, a new person whose domain is not allowed gets an account through open sign-up: the hook prepares the hosted workspace first, and the account is saved only after it (`ErrSignupClosed` when the deployment is full). The sign-up limit for each address applies.
- `ValidCSRF` — constant-time comparison with the session's token.
- Account links (milestone 47a): `RequestReset`, `ConfirmReset`, `RequestVerification`, `Verify` and `PurgeTokens`. `WithAccountMail` turns them on.
  - The table `auth_tokens` holds the SHA-256 of each token. A token works one time. A reset link works for 30 minutes and a verification link for 48 hours.
  - A new reset link cancels the older reset links of the account.
  - A pending account can reset its password. A reset marks the address as verified and ends all sessions.
  - An account gets a maximum of three mails of each purpose in one hour.
  - The answer to a request is the same for each email. The service finds the account and sends the mail after the answer.
- `Mailer` and `MailSender` send account mail. `MailSender` uses one goroutine, a buffer of 100 and a time limit of 10 seconds. `Close` empties the buffer.
  - `pkg/server` connects `Mailer` to the email provider. Account mail is not an event and does not use the pipeline.
  - The logs hold no address, no link and no provider error text.

Errors are deliberately uniform: `ErrInvalidCredentials` covers an unknown email, a wrong password, a disabled account and an SSO-only account.

Tests cover hashing, login and sessions, lock-out, role rules, federation (link, provision by domain, refuse), audit hygiene, and OIDC against a fake provider that signs real tokens, including `alg:none`, HMAC confusion and tampered state.
