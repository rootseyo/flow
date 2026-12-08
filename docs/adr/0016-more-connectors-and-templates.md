# 0016. Jira Data Center, Confluence Cloud, Gmail and workflow templates

Accepted 2026-11-26.

## Context

Workflows could only use Jira Cloud, and new users started from an empty canvas. The owner asked for templates and
for Jira Cloud, Jira Data Center, Confluence and Gmail as starting points.

## Decision

**Connections are connector-typed.** `connections.connector` is `jira`, `confluence` or `gmail` (migration 00011).
Node schemas mark their `connectionId` with `x-connector`, the editor offers only matching connections, and actions
refuse a connection of another connector (`wrong_connection_type`). Polling triggers and Jira operations accept Jira
connections only.

**OAuth tokens are connector-neutral.** `internal/oauth.Manager` takes a `Request` function per connection and keeps
the row lock, cache and encrypted token storage of ADR 0006. A refresh runs inside the locked transaction, so a rotated
refresh token is stored atomically.

**Authorization code connections** (`oauth_authorization_code`) use PKCE (S256) and a state value, both stored as
hashes in `connection_authorizations` for ten minutes, plus a binding cookie on the callback path: the session cookie
is SameSite=Strict and is not sent on the provider's redirect. The callback is `/api/connections/oauth/callback` for
every provider. The client secret (Data Center) and refresh token are stored encrypted as one credential.

- **Jira Data Center** (8.22+; closed to new connections by ADR 0022): the customer creates an incoming application link (OAuth 2.0) in their own Data Center
  with BrightFlow's redirect URL and the `WRITE` scope, as Atlassian documents. Requests use REST API version 2;
  search uses offset pagination and comments are plain text. Refresh tokens rotate on every grant. Only public HTTPS
  sites on port 443 are reachable (the existing destination checks apply). Labelled `pending_verification`: it has not
  been run against a live Data Center instance.
- **Gmail** reuses BrightFlow's Google OAuth client with `openid email` and `gmail.send` only (sensitive, not
  restricted: no security assessment). The connection cannot read mail. A consent without `gmail.send` is refused.
  Gmail has no idempotency key and reading sent mail would need a restricted scope, so a send is never repeated: every
  failure ends the node and an attempt whose outcome is unknown is reported (`gmail_send_uncertain`). The connector is
  opt-in (`BRIGHTFLOW_GMAIL_CONNECTOR=enabled`) because the scope and redirect URI must first be added to the Google
  client, and Google shows an unverified-app warning until the app is verified.

**Confluence Cloud** uses service account OAuth 2.0 client credentials, which Atlassian documents for Confluence
through `api.atlassian.com/ex/confluence/{cloudId}`; same `pending_verification` label as Jira Cloud. Actions create a
page (titles are unique per space, so reconciliation looks the title up) and add a footer comment (reconciliation looks
for the same text among recent comments). Plain text is escaped into storage format. There is no Confluence trigger
yet: the polling engine is Jira-specific.

**Jira search** (`jira.searchIssues`) is a read action returning issues, keys, count and a ready-made `text` list, so
mail and page bodies need no string functions in CEL.

**Templates** are defined in Go (`integrations.Templates`) and validated by tests. Connection IDs (`"$jira"`, …) and
localized text (`@@key@@`) are placeholders the web client fills in. The new-workflow panel asks where the workflow
starts (Jira Cloud, Jira Data Center, Confluence, Gmail, schedule, manual run) and offers a blank workflow and the
matching templates. Confluence and Gmail have no trigger; choosing them lists templates that use them.

## Consequences

- Before enabling Gmail on a hosted instance: add the scope and redirect URI to the Google client, submit the app
  for Google verification, and add Gmail processing to the privacy policy.
- Confluence triggers need a connector-neutral polling engine (open).
- Data Center rotation means a refresh whose response is lost leaves the connection needing re-authorization.
