# Changelog

## Unreleased

- Execution history shows multi-line output fields, such as logs and command output, as readable text with a download button.
- A "Stop with failure" step (`core.fail`) ends a run as failed, so a workflow that records an external job's result can mark failed jobs.
- Workflow tiles show the trigger and a readable schedule (for example "Weekdays 10:00") even while the workflow is off.
- Administrators can edit a managed agent's allowed task names on the Agents page (`PUT /api/v1/agents/{name}/tasks`, audited). Before, the list set at registration could not change, so a workflow step naming a task added later failed with agent_task_unavailable.
- The workflow list is a dashboard: summary counts, filters (failures, runs later today, active, off) and a tile per workflow whose border shows the last run (green succeeded, red failed, amber running, gray never run), with the next scheduled run and 24-hour run and failure counts.
- Workflows can be deleted (Administrator or Editor, after confirmation): the trigger stops and the versions, draft and run history are removed; the deletion is audited.
- Workflows can be exported from the editor as a workflow file and imported from the workflow list; each imported workflow is created through the regular API, so it is validated and audited, and starts inactive.
- Jira rate limits follow Atlassian's documented reasons: only quota limits pause a connection, burst and per-issue limits delay just the request that hit them, polling slows down when Jira reports less than 20% of the hourly quota left, and connections show why and until when they are paused. Migration 00028. See ADR 0027.
- Added test inputs to the run panel: load the latest event that started the workflow or an example event for its trigger, and see the fields available to expressions.
- Added the webhook trigger: a workflow can start from `POST /api/hooks/{token}` with a JSON body, with a secret URL shown once at activation, URL rotation, Idempotency-Key deduplication, credential headers removed, a per-URL rate limit and an optional separate listener (`BRIGHTFLOW_WEBHOOK_ADDR`). Migration 00027. See ADR 0026.
- Added a per-step error policy: a step can continue the run when it fails and route to an error branch that reads `nodes.<step>.error` (`onError`, `when: "error"`, migration 00026). See ADR 0025.
- Added failure alerts: Administrators get one email digest about every five minutes listing failed runs with links, switchable on the Members page (`GET`/`PUT /api/v1/workspace/notifications`, migration 00025). Requires SMTP or Resend. See ADR 0024.
- Added URL deep-link routing (`/workflows`, `/workflows/{id}`, `/executions`, `/executions/{id}`, `/events`, `/agents`, `/system`, `/members`, `/connections`, `/account`) with browser back/forward support and unsaved-change guards.
- Added an Overview getting-started checklist and recent-failures card, plus a workspace usage limit warning banner at 80% and 100%.
- Added active/off status badges, trigger kind, last execution status, alphabetical search (`q`, cursor pagination), and inline workflow renaming (`PATCH /api/v1/workflows/{id}`).
- Added collapsible execution input inspection and a confirmed "Run again" action in execution details.
- Added browser language detection (`ko`/`en`), translated workspace role names and help text, a skip-to-content link, `prefers-reduced-motion` support, accessible confirmation dialogs (`ConfirmDialog`), and fixed template connection error label overlap.

- Renamed the "Jira connections" menu and page to "Connections" ("연결"). BrightFlow now connects to Atlassian Cloud only: new Jira Data Center connections are refused (`data_center_not_available`) unless `BRIGHTFLOW_JIRA_DATA_CENTER=allow`, the connection form and new-workflow panel no longer offer Data Center, and existing Data Center connections keep working. See ADR 0022.
- Introduced the Phase 1 single-binary foundation and transactional first-run setup. See ADR 0001.
- Set BrightNetworks-kr/B-Flow as the canonical source repository and added Phase 1 build, test and Compose validation in GitHub Actions.
- Added administrator-managed Jira Cloud connections, encrypted token storage, cached metadata, and issue, JQL, transition and comment operations. See ADR 0002.
- Added the Phase 3 workflow engine: versioned JSON Schema DSL, node registry, CEL condition/transform/forEach nodes, immutable versions, version-pinned executions and per-node checkpoints that resume after worker restarts. See ADR 0003.
- Added the Phase 4 visual workflow editor: React Flow canvas, schema-driven step forms, shared drafts with layout metadata, publish and run from the editor, and live execution progress over Server-Sent Events. See ADR 0004.
- Changed the product strategy to a private-source, self-hosted integration platform. LICENSE no longer grants Apache-2.0 rights; terms are pending legal review. See ADR 0005 and SPEC.md.
- Added service account OAuth 2.0 client-credentials connections with encrypted token caching and cross-process renewal, connection status and health, and API usage metrics. API-token methods are labelled internal use only. See ADR 0006 and docs/compliance/atlassian.md.
- Added the polling engine: shared streams per connection and JQL scope, leases, overlap windows, pagination, snapshot-based change detection, unified events with deduplication, idempotent routing to workflows, backoff and rate-limit pauses, and the `poller` role. See ADRs 0007–0010.
- Added the Jira polling trigger node, workflow activation, Test JQL, the Event sources page (streams, runs, event history, API usage) and side navigation.
- Added Jira action nodes (update issue, transition issue, add comment). Each attempt is recorded with an idempotency key; uncertain or interrupted writes are reconciled against Jira before any retry. BrightFlow's own changes are recognised when polled back and are not delivered unless a trigger opts in, and runs per issue are capped to stop loops.
- Added outbound proxy support (`HTTPS_PROXY`, `NO_PROXY`) and additional trusted CAs (`BRIGHTFLOW_CA_FILE`) without weakening destination checks or TLS verification.
- Added the `core.schedule` cron trigger (one run per tick, no replay of missed ticks, works without polling) and daily retention of events and operational history. See ADR 0013.
- Added the Executions page (workspace-wide history with filters, paging and per-step results) and the System health page (database, queue and workers, executions, polling, schedules, connections). Executions now record whether they were started manually or by an event (migration 00008).
- Added hosted operation: Bright SSO sign-up and sign-in with a workspace per new account, workspace suspension, account deactivation, and an operator API for the Bright admin console on a separate token-protected listener (migration 00009, `deployments/docker/compose.hosted.yml`). See ADR 0014.
- Replaced first-run setup and Bright SSO with BrightFlow-managed SaaS accounts: email sign-up with verification, password reset, Google sign-in, account settings and account deletion (migration 00010, `create-account` command). Jira API-token connections are refused unless `BRIGHTFLOW_INTERNAL_AUTH=allow`. See ADR 0015.
- Added `/terms` and `/privacy` pages (static, embedded in the binary). They carry the review drafts and a draft notice until the text is approved.
- Added the BrightFlow app icon (favicon, SVG, Apple touch icon, web app manifest), drawn from the sidebar logo.
- Finalised the terms of service and privacy policy (version 2026-11-26) and generate their pages from docs/legal with `scripts/render-legal.py`. The sign-up consent now confirms the user is 14 or older.
- Added Jira Data Center (OAuth 2.0 incoming link with PKCE), Confluence Cloud (service account OAuth 2.0) and Gmail (gmail.send, opt-in with `BRIGHTFLOW_GMAIL_CONNECTOR=enabled`) connections, the `jira.searchIssues`, `confluence.createPage`, `confluence.addComment` and `gmail.sendEmail` nodes, eight workflow templates, and a new-workflow panel that starts from Jira Cloud, Jira Data Center, Confluence, Gmail, a schedule or a manual run (migration 00011). See ADR 0016.
- Added the `http.request` workflow step and HTTP connections (base URL with an encrypted bearer token, Basic password or custom header). Requests use the SSRF-restricted outbound transport, do not follow redirects, refuse Atlassian hosts and secret headers in workflows, and never repeat a POST or PATCH unless an Idempotency-Key is sent (migration 00023). See ADR 0021.
