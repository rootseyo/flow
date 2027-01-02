# Gap analysis: integration platform strategy (2026-11-25)

BrightFlow is a hosted workflow service with a self-hosting option (ADRs 0014 and 0015). Jira Cloud remains the first connector and polling remains the default event source. A flow can delegate steps to workspace agents in either deployment (ADR 0023). The tables retain the original classifications and track current gaps. See TASKS.md for verification evidence.

## Verified external facts

Initial review on 2026-11-25. The service-account OAuth and 3LO guidance was rechecked on 2026-12-07. Recheck before release.

| Topic | Finding | Source |
| --- | --- | --- |
| Service account OAuth 2.0 | Client credentials (2LO) are documented for service accounts. `POST https://auth.atlassian.com/oauth/token`, `application/x-www-form-urlencoded`, `grant_type=client_credentials`, `client_id`, `client_secret`. The sample response has `expires_in: 3600`. No refresh token; request a new token. API calls go to `https://api.atlassian.com/ex/jira/{cloudId}/…` with a Bearer token. Scopes are fixed when the credential is created. Requires centralized user management. | [Create OAuth 2.0 credential for service accounts](https://support.atlassian.com/user-management/docs/create-oauth-2-0-credential-for-service-accounts/) |
| API tokens in third-party products | Third-party apps must not collect and store API tokens, for user accounts **and** service accounts. Enforcement started 2026-01-01. Asking customers to create one OAuth app per tenant is also listed as non-compliant. | [Atlassian guidance for third-party apps](https://www.atlassian.com/blog/development/building-secure-and-scalable-integrations-our-guidance-for-third-party-apps), [Developer Community announcement](https://community.developer.atlassian.com/t/reminder-migrate-from-using-api-tokens-to-officially-supported-authentication-for-atlassian-apps-integrations/97221) |
| Service account 2LO in a distributed product | Atlassian documents third-party OAuth apps as a use case. The guidance does not explicitly address collection and storage of customer-created credentials by a multi-tenant SaaS or vendor-distributed self-hosted product. Written confirmation remains open (compliance item 4). | — |
| OAuth 3LO | Recommended method; must be a single distributable app owned by the vendor. | [Security for other integrations](https://developer.atlassian.com/cloud/jira/platform/security-for-other-integrations/) |
| Enhanced JQL search | `POST /rest/api/3/search/jql` uses `nextPageToken`; no `total`. Search is eventually consistent; `reconcileIssues` (≤ 50 IDs) gives read-after-write only for named issues. | [Issue search](https://developer.atlassian.com/cloud/jira/platform/rest/v3/api-group-issue-search/), [Search and reconcile](https://developer.atlassian.com/cloud/jira/platform/search-and-reconcile/) |
| Rate limits | Points-based hourly quotas plus burst limits; `Retry-After` is a minimum wait; on a quota 429 pause **all** requests for that tenant until it passes. `RateLimit-Reason` identifies the limit. | [Rate limiting](https://developer.atlassian.com/cloud/jira/platform/rate-limiting/) |
| JQL date literals | Minute precision, evaluated in the time zone of the calling account. Exact ordering must therefore use the issue's `updated` field, not the JQL bound. | Jira JQL documentation (to be re-verified with a test tenant) |

## Classification

### Product, licensing and distribution

| Item | Class | Notes | Status |
| --- | --- | --- | --- |
| Apache-2.0 LICENSE, README licence statements, image `licenses` label | REMOVE | Nothing has been pushed or distributed (no commits, no origin). Replaced with an all-rights-reserved notice pending legal review. Third-party notices retained. | Done |
| Private repository, binary-only image | KEEP | Multi-stage build already ships only the static binary, embedded assets and licence notices. Source maps are not generated. | Verified by Dockerfile review; image layer scan REQUIRES_VERIFICATION with a Docker daemon |
| Final commercial licence, resale/white-label restrictions | REQUIRES_VERIFICATION | Legal review. | Open |
| Website positioning | REQUIRES_VERIFICATION | The website is not in this repository. | Open |

### Authentication and connections

| Item | Class | Notes | Status |
| --- | --- | --- | --- |
| AES-256-GCM credential storage bound to workspace and connection | KEEP | Reused for client secrets and cached access tokens. | Done |
| SSRF-safe Jira transport (public addresses only, no redirects) | KEEP | Extended to `auth.atlassian.com`. | Done |
| `api_token`, `scoped_token`, `service_account` (API-token based) | DEPRECATE | Allowed only for internal testing and the customer's own integrations. Labelled "internal use" in UI and docs. Not offered as a production connection type for distributed use. | Done |
| Service account OAuth 2.0 client credentials (2LO) | ADD + REQUIRES_VERIFICATION | Implemented: token cache, `expires_in` handling, cross-process single flight, invalidation on 401, status tracking. Marked "pending Atlassian confirmation" for distributed use. | Done |
| OAuth 3LO (authorization code) | ADD | Jira Cloud uses an operator-configured app. The callback checks that Atlassian granted the requested site. The app secret is supplied at runtime. | Live app registration and tenant verification pending |
| Connection status, health, last test/success/error | REFACTOR | Columns added to `connections` instead of a new `connector_connections` table. | Done |
| Connector type on connections | REFACTOR | `connector` column, default `jira`. | Done |
| Connection options for non-administrators | ADD | Read-only list for workflow editors (no secrets). | Done |
| Generic REST / Bearer / Basic / API key / no-auth providers | ADD | Implemented via `http.request` step and encrypted HTTP connections (ADR 0021) with SSRF-safe transport, no redirects, and Idempotency-Key-gated retries on POST/PATCH. | Done (mock) |

### Event ingestion and processing

| Item | Class | Notes | Status |
| --- | --- | --- | --- |
| Polling engine (shared streams, leases, checkpoints, overlap window, pagination, backoff) | ADD | MVP core. | Done |
| Resource snapshots and field change detection | ADD | Snapshot diff for supported fields; changelog-based reconstruction of intermediate changes is not yet implemented and is documented as a limitation. | Snapshot done; changelog Open |
| Unified event envelope and `normalized_events` | ADD | Unique `(workspace_id, deduplication_key)`. | Done |
| Event deduplication | ADD | PostgreSQL unique constraint; deterministic keys from cloud ID, issue ID, event type and `updated` timestamp. Same key format reserved for webhooks. | Done (polling); cross-source Open |
| Event router and idempotent job registration | ADD | `event_deliveries` unique per event and workflow; execution and River job inserted in the poll's commit. | Done |
| Workflow activation (trigger subscriptions) | ADD | Workflows are bound to a published version; activation creates a polling subscription. | Done |
| Generic webhook trigger (any sender) | ADD | `core.webhook`, secret URL per workflow, Idempotency-Key, optional separate listener (ADR 0026). HMAC verification open. | Done |
| Webhook gateway, registration, HMAC, renewal | ADD (Phase 6) | Jira webhooks and hybrid mode not implemented. The generic receiver and its separate listener exist (ADR 0026). | Open |
| Comment-created and deletion events | REQUIRES_VERIFICATION | Need separate APIs; deletions cannot be recovered by polling. | Open |
| Schedules (robfig/cron) | ADD | `core.schedule` trigger, dispatched every 15 s with one run per tick (ADR 0013). | Done |
| `serve`/`worker`/`poller` roles | REFACTOR | `poller` runs only the polling queue; `worker` only workflow jobs; `serve` both. `gateway`/`scheduler` reserved. | Done |

### Workflow engine and editor

| Item | Class | Notes | Status |
| --- | --- | --- | --- |
| DSL, registry, CEL budgets, version pinning, checkpointed execution | KEEP | Unchanged semantics. | — |
| Single `core.trigger` requirement | REFACTOR | Generalised to "exactly one trigger node" (`core.trigger` or `jira.trigger`). | Done |
| `jira.trigger` node with connection, events, JQL scope, fields, interval, initial sync | ADD | Schema-driven; renders in the existing editor. | Done |
| Jira action nodes (create, update, transition, comment) | ADD | Recorded attempts with idempotency keys, reconciliation of uncertain or interrupted writes (ADR 0012). `jira.createIssue` uses entity-property (`brightflow.action`) reconciliation via `POST /search/jql`. | Done (`createIssue` unit-tested; live tenant pending) |
| Loop prevention for BrightFlow-originated Jira changes | ADD | Own writes recorded and recognised when polled back; per-resource run cap. | Done |
| Editor, drafts, layout, SSE | KEEP | | — |
| Agent tasks in the workflow editor | ADD | Manual, scheduled and Jira starters can include a connected `agent.run` step for a named task. The Agents page manages execution hosts. | Manual and scheduled starters verified in Chrome. The Jira starter definition is covered by a unit test. |
| AI prompt steps with customer API keys | ADD | `ai.prompt` with template prompts; AI agents per workspace with encrypted Anthropic, OpenAI or Gemini keys, model lists, test runs, call history and token usage (ADR 0028). Streaming, tools, budgets and cost estimates open. | Done (mock providers) |
| Per-step error policy and error branches | ADD | `onError: continue`, `error` edges, handled failures recorded on the step (ADR 0025). Configurable retries per step open. | Done |
| Test trigger (sample event, test JQL) | ADD | Test JQL (approximate count and recent matches) in the API and the editor. The run panel loads the latest event input or a trigger example and lists the input's field paths (`GET /api/v1/workflows/{id}/sample-inputs`). | Done |

### Operations and UI

| Item | Class | Notes | Status |
| --- | --- | --- | --- |
| API request metrics | ADD | Hourly counters per connection and request kind. | Done |
| Rate limiting | REFACTOR | `Retry-After` and `X-RateLimit-Reset` honoured; quota 429s pause the connection, burst and per-issue 429s only the failing request; `X-RateLimit-NearLimit` slows polling (ADR 0027); exponential backoff with jitter, per-connection concurrency cap. Circuit breaker and request budgets open. | Partial |
| Polling management page, event history, API usage | ADD | | Done (basic) |
| Full navigation (Executions, Connectors, Schedules, Templates, Administration…) | ADD | Only pages with working backends are added. Executions, System health, Usage & limits, and an Administrator-only workspace Audit Log viewer (inside Members, `GET /api/v1/audit-logs`) are in place. Deep links for top-level pages, workflows and executions. | Partial |
| Tailwind CSS, shadcn/ui, TanStack Query | REQUIRES_VERIFICATION | Listed in the revised stack but not used today; migrating the existing UI is a separate decision. | Open |
| Per-workspace usage limits | ADD | Connections, active workflows, monthly executions (ADR 0017). Overrides per workspace open. | Done |
| Database backup and restore | ADD | `scripts/backup-db.sh`, `scripts/restore-db.sh`, `scripts/pull-backup.sh` (ADR 0017). Daily on the Pi, encrypted copies on a Mac. `scripts/backup-and-alert.sh` emails failures. | Partial |
| Failure alerts to workspace Administrators | ADD | Email digest of failed executions every five minutes, per-workspace setting (ADR 0024). Other channels and per-user preferences open. | Done (email) |
| OpenTelemetry | ADD | Not yet. | Open |
| Corporate proxy and custom CA | ADD | `HTTPS_PROXY`/`NO_PROXY` with proxy credentials; the dialer permits only the configured proxy beyond public 443 addresses; `BRIGHTFLOW_CA_FILE` extends trust. Proxy authentication schemes other than Basic are not supported. | Done |
| Docker build, two-container restart, ARM64/AMD64 images | KEEP | Docker daemon verification still pending from Phase 1. | Open |
| Outbound agents for SaaS and self-hosting | ADD | Workspace-scoped enrollment, presence, claims and results use HTTPS; the same OS-specific binaries connect to either deployment. Remote shell commands with host consent, live output, stopping, labels, audit entries, one-time enrollment codes, host-generated Ed25519 agent keys with signed requests, passkey-approved commands verified by the agent, and one-line service installers. | PostgreSQL and native macOS ARM64 heartbeat and command run verified. Install scripts on real hosts, Windows and Linux runtime, artifact signing and Docker runtime verification remain open. |

## Database mapping of requested tables

| Requested | Implementation |
| --- | --- |
| connector_connections, connection_health | Extended `connections` |
| credentials | Existing `credentials` (now also holds client secrets) |
| oauth_tokens | New |
| polling_streams, polling_subscriptions, polling_runs, resource_snapshots | New |
| polling_checkpoints | Columns on `polling_streams` (one checkpoint per stream; committed atomically with events) |
| normalized_events, event_deduplication | `normalized_events` with a unique deduplication key |
| api_request_metrics | New |
| webhook_registrations | Phase 6 |
