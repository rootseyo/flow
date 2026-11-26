# 0014. Hosted (SaaS) operation with Bright SSO and an operator API

Accepted 2026-11-26. The Bright SSO sign-in part is superseded by ADR 0015 (BrightFlow-managed accounts); the operator API and enforcement rules remain.

## Context

BrightNetworks runs BrightFlow as a hosted service at `https://app.brightnetworks.kr`, in addition to the self-hosted distribution (ADR 0005). Customers sign up themselves with Bright SSO, the Bright Networks account service at `admin.brightnetworks.kr`. Service operators manage tenants from the Bright admin console. That console is a separate application and does not share BrightFlow's database.

## Decision

**Hosted mode** is enabled by configuring Bright SSO (`BRIGHTFLOW_SSO_*`). In hosted mode:

- First-run setup is disabled (`POST /api/v1/setup` → 403 `setup_disabled`). The UI offers only "Continue with Bright account".
- `/api/auth/sso/start` stores a pending login (`sso_logins`: state hash, browser-binding hash and PKCE verifier, 10 minutes), sets an HttpOnly binding cookie and redirects to the authorize endpoint. `/api/auth/sso/callback` consumes the pending login once and checks the binding cookie, state and `iss`. It exchanges the code on the server, reads the profile, and checks `iss`, `aud` and the configured terms/privacy versions. The browser never sees SSO tokens.
- The SSO `sub` is the only account key (`user_identities(provider, subject)`). Bright SSO emails are unverified, so they are never used to find or merge accounts. Email uniqueness now applies to local (password) accounts only.
- A new subject gets a user, a workspace (`created_via = sso`, time zone `BRIGHTFLOW_DEFAULT_TIMEZONE`) and the Administrator role. Inviting members to an existing workspace is future work.
- Internal-use-only connection methods (API tokens) are refused (`auth_method_not_available`): a hosted service must not collect customers' API tokens.

**Operator API** (`/operator/v1`, `internal/operator`) is served on a separate listener (`BRIGHTFLOW_OPERATOR_ADDR`). It is published on the host loopback only and never routed by the public reverse proxy. It requires `Authorization: Bearer <token>` (`BRIGHTFLOW_OPERATOR_TOKEN_FILE`, 32+ characters, compared as SHA-256 in constant time). Endpoints:

- Read: overview (counts, 7-day sign-ups in KST, executions, instance health), workspace list (search, status filter, keyset paging) and workspace detail (members, connection summaries, 30-day usage, workspace health).
- Change: suspend or resume a workspace, disable or enable an account, change a member's role.

It returns no secrets. Operator actions are written to `audit_logs` with `actor = operator`. The admin console records the administrator who made the change in its own audit log.

**Enforcement**:
- Suspension ends the workspace's sessions, blocks sign-in (`workspace_suspended`), and makes the polling dispatcher and schedule dispatcher skip the workspace. Executions already queued finish. A suspended schedule runs once after resumption; missed ticks are not replayed (ADR 0013).
- Disabling an account ends its sessions everywhere and blocks sign-in.
- A role change applies on the next request. A workspace always keeps one enabled Administrator.

## Consequences

- Login throttling keyed by client address does not distinguish users behind the reverse proxy, so the SSO start endpoint is not throttled. Bright SSO throttles per account and per IP. Trusted-proxy client addresses are follow-up work.
- Customer-supplied service-account OAuth credentials in a hosted service fall under compliance item 4 (REQUIRES_VERIFICATION). Hosted operation does not change that status.
- Rolling migration 00009 back requires that no SSO-only accounts exist.
