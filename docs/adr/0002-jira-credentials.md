# 0002. Use workspace-scoped, encrypted Jira connections

Accepted for the Phase 2 self-hosted integration.

Use PostgreSQL for connection metadata and a separate ciphertext row. Encrypt tokens with AES-256-GCM and a fresh random nonce. Authenticate the workspace, connection and key version as associated data. Inject the master key at runtime. Keep the service disabled when the key is absent. Preserve the key independently of the PostgreSQL backup. Connection edits and token replacement commit together. Use the revision for concurrent update and delete checks and invalidate cached metadata as part of the update.

Allow workspace administrators to use the stored Jira principal. The network client permits HTTPS to the canonical Atlassian Cloud domain or Atlassian API gateway. Each new connection resolves the host, filters the addresses and dials the vetted IP while TLS verifies the specified hostname. Redirects are disabled. Keep upstream error bodies out of BrightFlow errors and logs.

Allow token modes for local development and approved internal use. Atlassian’s published guidance for distributed apps that collect customer API tokens requires review before customer distribution. The product authentication path will be decided before release. See [Atlassian’s authentication guidance](https://developer.atlassian.com/cloud/jira/platform/basic-auth-for-rest-apis/).

Treat uncertain Jira mutation responses as an explicit error. Record each requested mutation in the audit log before sending it. Present Retry-After to the caller and leave distributed backoff, write reconciliation and worker scheduling to the event-driven phase.
