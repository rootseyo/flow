# 0015. SaaS-first accounts managed by BrightFlow

Accepted 2026-11-26. Supersedes the Bright SSO parts of ADR 0014; the operator API and suspension rules of ADR 0014 stay.

## Context

BrightFlow is now operated as a SaaS at `https://app.brightnetworks.kr`. Two earlier designs no longer fit:

- The first-run "instance setup" wizard came from the self-hosted product, where one administrator is created per installation.
- Bright SSO (ADR 0014) handed sign-up to the separate admin application.

The product owner decided that BrightFlow manages its own accounts, and that users sign up with Google or with an email address.

## Decision

- **No instance setup.** The setup API, the wizard and the "instance"/"self-hosted" wording are removed. Operators can create a verified password account with its own workspace through `brightflow create-account`. It reads `BRIGHTFLOW_NEW_EMAIL`, `BRIGHTFLOW_NEW_WORKSPACE`, and the password from stdin.
- **Email sign-up.**
  - The sign-up form requires name, email, a password of 12+ characters, and acceptance of the current terms and privacy versions.
  - The account is unverified until the user opens the emailed link (single use, 24 hours). Opening the link verifies the address, creates the user's workspace (Administrator) and signs them in.
  - Sign-up answers 202 whether or not the address is taken, so it cannot be used to discover accounts. An unverified account gets a new link; a verified one gets nothing.
  - Password sign-in to an unverified account is refused with `email_not_verified`, but only after the password was checked.
- **Password reset.** The emailed link is single use and lasts one hour. Setting the new password also verifies the address and ends every session of the account. Requests for unknown addresses get the same answer.
- **Email limits.** At most three emails of each kind per account per hour. Only the token hashes are stored.
- **Google sign-in.**
  - OAuth authorization code flow with PKCE S256 and a nonce.
  - The pending sign-in is bound to the browser by an HttpOnly cookie and consumed once.
  - The code is exchanged on the server. The ID token comes directly from Google's token endpoint over TLS, so its claims are checked (issuer, audience, expiry, nonce, `email_verified`) without signature verification (OpenID Connect Core 3.1.3.7).
  - The Google `sub` identifies the account. A new account requires the terms box to be ticked before leaving for Google.
  - An address that already belongs to another account is never linked automatically (`email_in_use`).
- **One account per email address.** Email addresses are unique across all accounts (migration 00010).
- **Account settings.** Users can change their name and password, and delete the account.
  - Deletion removes every workspace the user alone belongs to, together with its workflows, executions, connections and stored secrets, events and audit records. A workspace with other members blocks deletion.
  - Password accounts confirm deletion with the password; Google-only accounts type their email address.
- **Sign-up is closed** until the policy URLs and versions are configured, and email delivery (SMTP, or the Resend API since 2026-11-30) or Google sign-in is available. Sign-in to existing accounts still works.
- **API tokens** for Jira are refused unless `BRIGHTFLOW_INTERNAL_AUTH=allow`.
- **Rate limits** are keyed by client address and by action plus email address. Behind the reverse proxy, the client address comes from `BRIGHTFLOW_CLIENT_IP_HEADER` (for example `CF-Connecting-IP`), trusted only from loopback peers.

## Consequences

- The `sso_logins` and `user_identities` tables are reused for Google. Bright SSO code and configuration are removed. The admin console keeps its operator pages but no longer lists BrightFlow as an SSO client.
- Self-hosted installations can still run the same image; they need SMTP or Google settings for sign-up, or `create-account`.
- Invitations to an existing workspace, linking Google to an existing password account, and email address changes are not implemented yet.
