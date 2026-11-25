# Security

Run first-time setup from the local host. Enable secure cookies behind an HTTPS reverse proxy that preserves the original Host header. Restrict direct access to the database, its credentials volume and backups. Sessions expire after twelve hours. Login and setup share a per-peer rate limit and a bounded number of concurrent password hashes per server. When a reverse proxy connects from a single address its users share that limit.

Report vulnerabilities to the BrightNetworks project maintainers through a private channel. Include the affected version, deployment configuration and impact. Remove credentials, session cookies and customer data from reports.

Keep the Jira credential encryption key outside of the database and repository. Back up the key separately from PostgreSQL and restore both before using saved Jira connections. Access to Jira connections is limited to workspace administrators.

## Integrations

Connections store secrets (OAuth client secrets, internal-use API tokens) and cached OAuth access tokens encrypted with AES-256-GCM. The ciphertext is bound to the workspace and connection, so a row copied elsewhere does not decrypt. Secrets and tokens are never returned by the API or written to logs; Jira error bodies are discarded. Outbound requests go only to Atlassian's public hosts over HTTPS 443 after the resolved addresses are checked against private and special-purpose ranges, and redirects are not followed.

Polling needs no inbound port. Keep the default outbound-only deployment unless webhooks are required; the future webhook endpoint will use a listener separate from the administrative UI. TLS certificate verification cannot be disabled. Outbound requests can use a corporate proxy (`HTTPS_PROXY`, `NO_PROXY`, credentials in the proxy URL) and additional trusted CAs (`BRIGHTFLOW_CA_FILE`). Only the configured proxy address may be private; direct connections remain limited to public addresses on port 443, and Jira hostnames remain fixed. Through a proxy, Jira's addresses are resolved by the proxy, so restrict the proxy's own egress as well.

Use a dedicated Atlassian service account with the smallest scopes and project permissions the workflows need. Event payloads stored in PostgreSQL contain Jira issue data; restrict database access and backups accordingly. Resetting a polling checkpoint can run workflows again and is limited to administrators with explicit confirmation.
