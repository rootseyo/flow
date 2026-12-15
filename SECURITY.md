# Security

Run first-time setup from the local host. Enable secure cookies behind an HTTPS reverse proxy that preserves the original Host header. Restrict direct access to the database, its credentials volume and backups. Sessions expire after twelve hours. Login and setup share a per-peer rate limit and a bounded number of concurrent password hashes per server. When a reverse proxy connects from a single address its users share that limit.

Report vulnerabilities to the BrightNetworks project maintainers through a private channel. Include the affected version, deployment configuration and impact. Remove credentials, session cookies and customer data from reports.

Keep the Jira credential encryption key outside of the database and repository. Back up the key separately from PostgreSQL and restore both before using saved Jira connections. Access to Jira connections is limited to workspace administrators.

## Integrations

Connections store secrets (OAuth client secrets, internal-use API tokens) and cached OAuth access tokens encrypted with AES-256-GCM. The ciphertext is bound to the workspace and connection, so a row copied elsewhere does not decrypt. Secrets and tokens are never returned by the API or written to logs; Jira error bodies are discarded. Outbound requests go only to Atlassian's public hosts over HTTPS 443 after the resolved addresses are checked against private and special-purpose ranges, and redirects are not followed.

The `http.request` workflow step (ADR 0021) uses the same transport for any public HTTPS host on port 443 except Atlassian's, never follows redirects and limits time, request and response sizes. Credentials for it are kept in HTTP connections (bearer token, Basic password or header value, encrypted like other secrets); `Authorization` and cookie headers written into a workflow are refused, and a connection's credential is only sent below its base URL. Workflow editors can still send workflow data to any public host with this step, as with email; restrict who may edit workflows accordingly.

Polling needs no inbound port. Webhook triggers (ADR 0026) receive requests at `/api/hooks/{token}`; the token is a 256-bit secret stored only as its SHA-256, credentials and proxy headers are dropped before the event is stored, and each URL is limited to 120 requests per minute. To keep the administrative UI internal, set `BRIGHTFLOW_WEBHOOK_ADDR` to start a listener that serves only webhooks and expose only that one. TLS certificate verification cannot be disabled. Outbound requests can use a corporate proxy (`HTTPS_PROXY`, `NO_PROXY`, credentials in the proxy URL) and additional trusted CAs (`BRIGHTFLOW_CA_FILE`). Only the configured proxy address may be private; direct connections remain limited to public addresses on port 443, and Jira hostnames remain fixed. Through a proxy, Jira's addresses are resolved by the proxy, so restrict the proxy's own egress as well.

Use a dedicated Atlassian service account with the smallest scopes and project permissions the workflows need. Event payloads stored in PostgreSQL contain Jira issue data; restrict database access and backups accordingly. Resetting a polling checkpoint can run workflows again and is limited to administrators with explicit confirmation.
