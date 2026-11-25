# 0006. OAuth-first authentication with pluggable providers

Accepted 2026-11-25.

Outgoing requests are authorized through `connector.AuthProvider` (`Authorize`, `Invalidate`). Connectors do not know how credentials are stored. Two providers exist: a static provider for the legacy API-token types and the OAuth client-credentials manager.

**Jira service account OAuth 2.0 (2LO)** is the primary method. The manager requests `POST https://auth.atlassian.com/oauth/token` with `grant_type=client_credentials` (form-encoded), takes the lifetime from `expires_in` and renews when the smaller of five minutes or a fifth of the lifetime remains. Tokens are cached in memory and in `oauth_tokens`, encrypted with the connection's key binding. A row lock on `oauth_tokens` serializes renewal across all processes, and an in-process mutex keeps waiting goroutines from holding database connections. A 401 from the API discards the token; reads are retried once with a new token, writes never. Token-endpoint failures mark the connection `AUTHENTICATION_FAILED`; API 403 marks `PERMISSION_DENIED`; 429 marks `RATE_LIMITED`.

Whether a vendor-distributed product may store a customer's service account client credential is not addressed by Atlassian's published guidance; the method is labelled `pending_verification` until Atlassian confirms (docs/compliance/atlassian.md).

**API tokens** (account, scoped, service-account) are labelled `internal_use_only`: Atlassian prohibits third-party products from collecting them.

**OAuth 3LO** is Planned. Atlassian requires one vendor-owned distributable app; its client secret must not ship in customer images, which implies a broker. A mandatory central broker would conflict with the self-hosted principle. Options (optional hosted broker, customer-operated broker with vendor credentials, Forge) need a separate security design.

Generic Bearer, Basic, API-key and no-auth providers will be added with the generic HTTP connector.
