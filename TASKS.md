# Delivery tracker

## Self-hosted agents

- [x] Claim a named workflow task and complete it with a workspace-scoped agent credential. PostgreSQL integration covers unauthorized claims, cross-workspace completion, idempotent reporting and expired claims. A native master smoke run verified River resuming the workflow and recording the result.
- [x] Execute only a locally configured command. The agent unit test checks fixed arguments and verifies the agent environment is not passed to the command.
- [x] Validate the master and agent Compose configurations and document the outbound HTTPS deployment.
- [x] List workspace agents with presence and platform, and let administrators register or revoke SaaS agents. PostgreSQL tests cover isolation across workspaces, credential revocation and a native macOS ARM64 heartbeat over TLS. The frontend test covers navigation and selecting a native download.
- [x] Build Windows, Linux and macOS executables for x64 and ARM64 and verify their checksums.
- [x] Run shell commands on agents whose host allowed them, from the Agents page and from workflow steps, and return the exit code and the end of the output. PostgreSQL integration covers consent reporting, refusal without consent, claims, output validation, run history and workspace isolation; the native macOS ARM64 agent ran a command over TLS and reported its output and exit code. The runner unit test covers consent, environment filtering, working directory and output trimming. The workflow unit test covers the administrator-only publishing check. The frontend test covers the install commands and running a command from the Agents page.
- [x] Install with a one-time enrollment code instead of a long-lived token: the browser registers the hash of a code valid for one hour, the install script downloads the binary with it and exchanges it once for a new credential, and administrators can open a new code for a registered agent (reinstall or lost credential) while the current credential keeps working until the code is used. PostgreSQL integration covers download with the code, single use, expiry, replacement of the old credential, code-only registrations and workspace isolation. The frontend test covers the visible code, register and copy, and reissuing. The install scripts' exchange step was syntax-checked only (sh -n); it was not run against a server.
- [x] Labels: administrators label agents, and an `agent.run` step can target a label so any agent of the workspace carrying it claims the job. PostgreSQL integration covers label validation, isolation, a label job claimed by the right agent, binding to the claimant and a missing label.
- [x] Live output and stopping: agents report new output every two seconds while a job runs and stop it when an administrator asks; queued runs stop at once. PostgreSQL integration covers progress, output kept on empty reports, cancelling, refused late progress and queued cancellation; the runner unit test stops a real shell command; the frontend test covers the live output and Stop button. The Windows runner path was only cross-compiled.
- [x] Audit agent registrations, label changes, new install codes, revocations, commands and stops in the workspace audit log, and show who ran each command. PostgreSQL integration checks the registration, command and stop entries.
- [x] Keep the end of a failed agent step's output as the node output, so the execution history shows it. The workflow unit test covers the classification and the PostgreSQL test the failure detail; storage through the River worker was not exercised end to end.
- [x] Serve install scripts and agent binaries authenticated by the agent credential. Integration tests cover script delivery and credential checks on downloads; the script's argument validation was run locally.
- [x] Agent key authentication: `brightflow-agent enroll` generates an Ed25519 key on the host and registers the public key with the one-time code; requests are signed with a timestamp and single-use nonce. PostgreSQL integration covers key enrollment, a replayed request, a wrong key, an old timestamp, a request changed after signing, and the native macOS ARM64 binary enrolling and connecting over TLS. The install scripts' enroll step was syntax-checked only (sh -n); install.ps1 was not parsed (no PowerShell here).
- [x] Passkey approval of commands: administrators register passkeys; install commands pin their public keys on the agent; console commands and published workflow command steps carry a WebAuthn signature that the master (console) and the agent verify. The approval unit tests cover P-256, Ed25519 and RSA keys, origin, flags and payload checks; runner unit tests cover refusal without signers, untrusted keys, other commands, agents and labels, and single use across restarts; PostgreSQL integration covers signer CRUD, rejected and reused approvals, the approval reaching the agent for workflow steps, and the native agent running an approved command. Frontend tests use a stubbed `navigator.credentials`; a real passkey ceremony in Chrome was not run.
- [x] Sign-in codes: after a correct password, a six-digit code is emailed and must be entered to get a session (10 minutes, five attempts, ten codes per 15 minutes; Google sign-in excluded). TestAccountsAndOperator covers wrong codes, the attempt limit, codes of other attempts, expiry, hashed storage and the send limit; the members test covers an account without a workspace; the frontend test covers the code form. Not verified with real mail delivery before deployment.
- [ ] Run the install scripts on real hosts: Linux with systemd, macOS launchd, and Windows PowerShell 5.1 and 7 as a LocalService service. Not run: installing would change this Mac's launchd and no Linux or Windows host was available; install.ps1 was not even parsed because PowerShell is not installed here.
- [ ] Run the Windows and Linux executables on their native hosts and verify production artifact signing. The Windows command runner and service handler were only cross-compiled and vetted.
- [ ] Review and publish the agent section of the privacy policy (draft in docs/legal/privacy-agents-draft.ko.md); bump the policy version and collect consent again.
- [ ] Run the master and agent images on separate Docker hosts behind a TLS reverse proxy. The local Docker daemon was unavailable.

## Phase 1 — foundation

- [x] Initialize the monorepo and document the architecture and implementation sequence.
- [x] Pin runtime dependencies and base-image indexes. Include license texts and River source notice.
- [x] Embed the bilingual React login and workspace overview in the Go binary (first-run setup later replaced by SaaS accounts, ADR 0015).
- [x] Define the OpenAPI contract, generate frontend types and generate sqlc queries.
- [x] Apply Goose and River migrations under one PostgreSQL advisory lock.
- [x] Verify concurrent migrations and first-admin setup with a restricted database owner.
- [x] Verify Argon2id, rate-limit windows, cross-origin rejection, session revocation and expiration.
- [x] Verify session persistence across an HTTP-server and actual PostgreSQL restart.
- [x] Start a River worker, run the session cleanup job and confirm database effects.
- [x] Run the compiled native executable and complete first setup, sign-in, reload and sign-out in Chrome.
- [x] Build static Linux AMD64 and ARM64 executables and assemble local distroless image archives.
- [x] Validate both archives with crane validate and validate the Compose configuration.
- [x] Align the Go module, documentation and image metadata with BrightNetworks-kr/B-Flow.
- [x] Define a GitHub Actions workflow that runs the build, PostgreSQL and Chromium integration tests, and Compose smoke test.
- [ ] Run the Dockerfile build and two-container restart smoke test on a machine with a Docker daemon.

## Verification record

2026-11-25, macOS ARM64. The native executable and Linux image binaries used Go 1.27.4. Race-enabled Go tests, go vet, sqlc vet, TypeScript, Vite, ESLint, Vitest, Playwright and npm audit passed. Integration tests created disposable PostgreSQL 18.4 clusters. The packaged Compose database uses PostgreSQL 18.6. Browser tests exercised the real server and database. Frontend component tests used mocked HTTP responses.

Compose configuration validation passed. Docker Desktop was detected during the follow-up run. The local shell could not connect to its Docker socket. The two image archives use verified upstream distroless layers and cross-compiled application binaries. Neither a Dockerfile build nor execution of these Linux images was verified by a Docker daemon here. Run make compose-test to close this acceptance gate.

The canonical repository is BrightNetworks-kr/B-Flow. The GitHub Actions workflow passed actionlint locally. The workspace Git configuration is read-only in this session, so origin is pending. The first push and hosted workflow run are pending.

## Phase 2 — Jira Cloud connector

- [x] Add workspace-scoped connection CRUD, optimistic revisions and administrative audit entries.
- [x] Encrypt credentials with AES-256-GCM and bind ciphertext to its workspace and connection.
- [x] Use canonical Jira Cloud hosts and verify destination addresses before dialing.
- [x] Implement account, scoped account and service account tokens and connection tests.
- [x] Implement issue retrieval, enhanced JQL search, create and edit, validated transitions and ADF comments.
- [x] Add metadata retrieval, a five-minute cache for unfiltered resources, and explicit refresh.
- [x] Add the English and Korean connections screens and generate the OpenAPI and SQL bindings.
- [ ] Verify the connector with an approved Jira Cloud test tenant.
- [ ] Review the authentication approach and applicable Atlassian terms before distributed customer use.
- [ ] Run the Jira secret overlay with a real Compose installation.

The PostgreSQL integration suite uses a local HTTPS Jira mock. It checks authentication routes, tenant isolation, token redaction, encrypted persistence, metadata refresh, issue operations, transition validation and Retry-After. The Chrome tests exercise setup and connection management with real BrightFlow HTTP handlers. The Compose configurations passed validation. The current Docker socket is inaccessible from this session.

## Phase 3 — workflow engine

- [x] Define the versioned workflow JSON Schema and a registry of node types with configuration schemas and branches.
- [x] Validate graphs for a single trigger, reachability, cycles, duplicate edges and declared branches.
- [x] Evaluate condition, transform and bounded forEach nodes with CEL cost, time, depth and size limits.
- [x] Publish immutable versions with optimistic base-version conflicts and audit entries.
- [x] Pin each execution to its requested version and enqueue it with River in the same transaction.
- [x] Checkpoint one node per transaction and resume retried or rescued jobs at the first unrecorded node.
- [x] Expose schema, validation, workflow, version, execution and execution-detail endpoints and generate frontend types.
- [ ] Add side-effecting connector nodes with idempotent retries (Phase 5).

Unit tests cover branching, merging, skip propagation, runtime limits and 17 validation failures. The PostgreSQL integration test creates a branching workflow over HTTP. It queues a version 1 run, publishes version 2 before a worker starts and confirms that the run uses version 1. It covers both branches and a loop-limit failure. It injects a failure while the final node is stored and restarts the worker. The earlier node records stay unchanged and the run finishes on the next attempt. A run whose job was removed is reported as interrupted.

## Phase 4 — visual editor

- [x] Add a React Flow canvas with branch handles, drag, connect, delete and an inspector for keyboard editing.
- [x] Render node configuration forms from the registry's JSON Schema, including required fields, limits and defaults.
- [x] Store one shared draft per workflow with optimistic revisions. Invalid drafts are kept and report the validation problem.
- [x] Store layout metadata with drafts and published versions. Publishing removes the matching draft.
- [x] Run a published version from the editor, list recent executions and show per-node results on the canvas and in a detail panel.
- [x] Stream execution snapshots over Server-Sent Events with stream caps, heartbeats and write deadlines.
- [x] Load the editor on demand and add English and Korean text.

The PostgreSQL integration test covers draft creation, conflicting saves, invalid layouts and drafts, stale draft revisions on publish, layout persistence, the execution list and the event stream. In Chrome, the Playwright test creates a workflow on the canvas. It adds a condition and two branch transforms and sees the server's validation detail for an empty expression. It drags a step, saves the draft, validates and publishes. It runs the published version and follows the live result. It checks the skipped and succeeded steps on the canvas and the stored layout, and confirms that the page logs no Content Security Policy violations. Vitest covers the graph model, renaming, connection rules and the schema form.

## Integration platform (strategy update 2026-11-25)

Architecture review
- [x] Analyze the workspace and write the gap analysis (docs/architecture/gap-analysis.md).
- [x] Verify Atlassian sources for service account OAuth, API token policy, 3LO, enhanced search and rate limits; record the compliance checklist.
- [x] Write ADRs 0005–0011 and AGENTS.md, SPEC.md, ARCHITECTURE.md; update plan, READMEs, SECURITY and CHANGELOG.
- [x] Replace the Apache-2.0 licence statements with an all-rights-reserved notice pending legal review. Nothing had been published.
- [ ] Legal review of the licence and Atlassian terms; written Atlassian confirmation for distributed use of service account client credentials.

Agent Flow architecture review (2026-12-07)
- [x] Record the hosted and self-hosted design for agent steps in ADR 0023 and the gap analysis. Chrome verifies creation of a manual flow with the connected agent node and selected task. Vitest verifies the Jira starter keeps its connection and links the agent node. TestAgentDispatch checks workspace isolation, task claims and result handling.
- [x] Verify the scheduled agent starter in Chrome. The browser test creates a schedule connected to an agent task, checks the schedule is rendered as a trigger without an input handle, and validates the resulting flow.
- [ ] Run a flow created in the browser against an enrolled host.

Authentication and connections
- [x] AuthProvider interface; legacy tokens as a static provider labelled internal use only.
- [x] Service account OAuth 2.0 client credentials: token request, `expires_in`-based renewal, encrypted cache, cross-process single flight, invalidation and retry on 401.
- [x] Connection status, last test/success/error, account time zone, event mode (polling only), usage metrics.
- [ ] OAuth 3LO (planned, needs broker design).
- [ ] Verify with an approved Jira Cloud test tenant.

Polling, events and routing
- [x] Shared polling streams with leases, overlap window, time-zone-aware JQL windows, pagination, truncation and atomic checkpoints.
- [x] Snapshot-based change detection, normalized events, deduplication keys, event deliveries.
- [x] Backoff with jitter, `Retry-After` pause per connection, stream failure tracking and run history.
- [x] `jira.trigger` node, activation with confirmation for historical sync, Test JQL preview.
- [x] Poller role and River dispatcher; restart resumes from the checkpoint.
- [ ] Changelog-based change events, comment events, circuit breaker.
- [x] Jira rate-limit headers (ADR 0027, migration 00028): `RateLimit-Reason` (quota pauses the connection, burst and per-issue limits delay only the stream or action), `X-RateLimit-Reset` when `Retry-After` is absent, `X-RateLimit-NearLimit` slows polling to twice its interval; an in-flight success cannot lift a pause; the connection shows the pause end, its reason and the near-limit warning; System health warns. Verified by TestRateLimitHeaders (every documented reason, reset-only wait, unknown reason, 503, near-limit on success and failure), TestPollingEngine (burst does not pause the connection, quota pause with reason survives a concurrent success, slowdown and return to the interval; both fail when the feature is disabled) and Connections.test.tsx. Not verified: against a real Atlassian site (Atlassian asks not to test rate limits on cloud tenants), the near-limit signal for actions (not collected), the health warning in the browser.
- [ ] Webhook gateway and hybrid mode (Phase 6).

Workflow and UI
- [x] Connections UI with OAuth, status and compliance notices; trigger configuration with connection picker, event checkboxes and Test JQL; activation panel; Event sources page (streams, runs, events, API usage); side navigation.
- [x] Jira action nodes (update, transition, comment) with recorded attempts, reconciliation of uncertain or interrupted writes, 429 snooze, self-caused change suppression and a per-issue loop limit. Verified by TestJiraActions (500 after apply, 503 before apply, crash after write, permanent failure, 429, loop limit, manual run) and in the browser.
- [x] Scheduled trigger (`core.schedule`) with one run per tick under concurrent dispatchers, no replay of missed ticks, and operation without a credential key; daily retention of events, write records, polling runs and usage counters. Verified by TestScheduleTrigger.
- [ ] Jira create-issue action (needs a reconciliation strategy).
- [x] Executions page: workspace-wide history (newest first, 50 per page with an opaque keyset cursor, status and workflow filters), trigger kind kept after event retention, first failed step, and per-step detail that follows a running execution. Verified by TestExecutionHistoryAndHealth and in the browser.
- [x] System health page and `GET /api/v1/system/health`: database latency and schema version; River backlog, retries, discards and worker liveness (a live River leader); stalled executions; late or failing polling streams; late schedules; unhealthy or rate-limited connections. Verified by TestExecutionHistoryAndHealth (no worker → workers_offline, stalled run → warning, worker started → online) and in the browser.
- [ ] Administration pages (users and roles, retention settings).

Hosted operation (ADR 0014, 0015)
- [x] SaaS accounts managed by BrightFlow: email sign-up with verification links, password reset, Google sign-in (PKCE, nonce, server-side exchange, subject mapping, no automatic linking), account settings and account deletion with all workspace data; first-run setup removed; sign-up closed until policies and SMTP or Google are configured; API-token connections refused unless explicitly allowed. Verified by TestAccountsAndOperator (mock mailer and mock Google) and in Chrome by the sign-up browser test against the real binary and a fake SMTP relay.
- [x] Operator API on a separate token-protected listener: overview, workspace search and paging, detail, suspend/resume (sessions ended, sign-in blocked, schedules held), account disable/enable, role changes with a last-Administrator guard, operator audit entries, no secrets in responses. Verified by TestAccountsAndOperator.
- [x] Bright admin console pages (`../admin`, /admin/brightflow) for workspaces, members, usage and health. Deployed; checked that the admin server reaches the operator API. Not yet used against real accounts.
- [x] Workspace members and invitations (ADR 0018, migration 00014): invite by address and role with a copyable link (emailed when SMTP is configured), acceptance only by the matching verified address, invited sign-ups (email or Google) join instead of getting their own workspace, role changes and removal with a last-Administrator guard, leaving, workspace switching, a new workspace at sign-in for accounts left without one. Verified by TestMembersAndInvitations and the browser test (invite → sign up from the link signed out → joined as Viewer; members page and invitation list). Found and fixed: i18next escaped apostrophes in interpolated names ("Olivia&#39;s").
- [x] Linking Google to an account and changing the email address (ADR 0020, migration 00016): linking from account settings only for the same verified address and an unused subject, bound to the browser; unlinking with the password; email change by a link to the new address, which reveals no other accounts, invalidates old reset links and notifies the old address. Verified by TestAccountLinkingAndEmailChange (mock Google, fake mailer) and in Chrome by the sign-up browser test (email change through the fake SMTP relay). Not verified: linking in a browser and against real Google.
- [x] Account anonymisation (ADR 0019, migration 00015): deleting an account whose work remains in a workspace it left removes its personal data, identities, links and sign-in instead of failing; the email is free again. Verified by TestMembersAndInvitations (published workflow kept, address reusable for an invitation).
- [x] `tests/compose_smoke.py` creates its account with `create-account` instead of the removed setup endpoint. Not run: no Docker daemon on the development machine.
- [x] Resend API mailer (`BRIGHTFLOW_MAIL_PROVIDER=resend`, key from a secret file) as an alternative to SMTP. Verified by TestResendMailer and TestResendConfiguration against a fake Resend endpoint (payload, bearer key, error name only, no key or address in errors). Not verified against the real Resend API.
- [ ] Resend domain and API key, and the Google OAuth client, for app.brightnetworks.kr; not verified against Google or Resend.
- [x] Published terms of service and privacy policy for BrightFlow, version 2026-11-26, served at /terms and /privacy from docs/legal via scripts/render-legal.py. Values confirmed by the owner; not legally reviewed. Before charging: business registration number, address and mail-order registration in the company information, payment processor in the privacy policy.

More connectors and templates (ADR 0016)
- [x] Connector-typed connections (`connections.connector`, migration 00011), `x-connector` on node schemas, editor and actions accept only matching connections; polling and Jira operations Jira-only. Verified by TestConnectors (wrong type → `wrong_connection_type`, Confluence refresh refused).
- [x] OAuth 2.0 authorization code connections with PKCE, hashed state, binding cookie and encrypted refresh tokens; connector-neutral token manager with rotation inside the token row lock. Verified by TestConnectors (tampered binding refused, rotation stored, plaintext absent).
- [x] Jira Data Center: incoming link authorization, REST v2, offset search, plain-text comments, user key identity, Data Center metadata paths. Verified against a mock Data Center only; not run against a real instance.
- [x] Confluence Cloud: service account OAuth 2.0, connection test, create page (escaped storage format, reconciliation by title), footer comment (reconciliation by text). Verified against a mock Confluence only.
- [x] Gmail: gmail.send authorization (consent without the scope refused), send with header-injection checks, never repeated after an unknown outcome; opt-in with `BRIGHTFLOW_GMAIL_CONNECTOR=enabled`. Verified against a mock Google only; Google app verification not started.
- [x] `jira.searchIssues`, eight templates validated by tests, new-workflow start panel (Jira Cloud, Jira Data Center, Confluence, Gmail, schedule, manual). Verified by unit tests and the browser tests (blank workflow path; Data Center notice and disabled Gmail in the connection form).
- [x] `http.request` step and HTTP connections (ADR 0021, migration 00023): method, CEL URL/query/headers/body, status/headers/body output, timeout and response limit, SSRF-restricted shared transport without redirects, Atlassian hosts refused, secrets only in encrypted connections (bearer, Basic, custom header), POST/PATCH never repeated unless an Idempotency-Key is sent. Verified by connectors/httprequest and internal/integrations unit tests (private addresses refused by the real transport, redirects not followed, truncation, retry rules) and TestConnectors against a mock HTTPS service (stored secret encrypted, chained requests, one POST after a 503, retried POST with the same key, refused secret header, outside URL and Atlassian host, lenient 404); the connection form by Connections.test.tsx. Not verified: a real external service, a corporate proxy, and the form in the browser test.
- [x] Atlassian Cloud only (ADR 0022): new Jira Data Center connections refused unless `BRIGHTFLOW_JIRA_DATA_CENTER=allow`, Data Center hidden from the connector catalogue, connection form and new-workflow panel (unless the workspace already has one); "Connections" menu name. Verified by TestConnectors (default create refused, catalogue without the method, existing connection renamed, authorized and run after the refusal), Connections.test.tsx, NewWorkflow.test.tsx and the browser test (no Data Center choice, "Connections" navigation). Not verified: an existing Data Center connection in the browser.
- [ ] Confluence trigger (needs a connector-neutral polling engine).
- [ ] Gmail on app.brightnetworks.kr: Google consent screen scope, redirect URI and Google verification. The terms and privacy policy cover Jira Data Center, Confluence and Gmail since 2026-11-26 (updated before any customer sign-up, version unchanged).

Hosted operation readiness (backlog 2026-11-28, see IMPLEMENTATION_PLAN.md)
- [x] Backup and restore scripts (ADR 0017): `scripts/backup-db.sh` (custom-format dump, 0600, `pg_restore --list` check, 14-day pruning) and `scripts/restore-db.sh` (confirmation, single transaction). Verified 2026-11-28 with `BRIGHTFLOW_BACKUP_LOCAL=1` against a disposable PostgreSQL 18.7 cluster laid out like Compose (database owned by `brightflow`, dump and restore as the superuser): data deleted after the dump came back, table ownership stayed `brightflow`, the app migrated and created an account afterwards, a truncated dump was refused with the database unchanged, only old `brightflow-*.dump` files were pruned. Not verified: the `docker compose exec` path and the cron job on the Pi.
- [ ] Install the backup cron job on the Pi, run one restore rehearsal there, and copy dumps off the host (needs approval for the production host).
- [x] Per-workspace usage limits (ADR 0017): connections, active workflows and monthly executions from `BRIGHTFLOW_LIMIT_*` (0 = unlimited; hosted defaults 20/20/10,000), `GET /api/v1/workspace/usage`, usage panel on System health. The minimum polling interval already existed (`BRIGHTFLOW_MIN_POLL_INTERVAL`). Verified by TestUsageLimits: four concurrent connection requests with two free slots create two; updates and other workspaces unaffected; second activation refused, re-activation allowed, deactivation frees the slot; one manual run, one schedule tick and one routed event fill a limit of 3; the next event and tick are recorded as `execution_limit` suppressions and the schedule advances; the next manual run gets 403 `execution_limit_reached`; a new month starts from zero; migration 00012 rolls back and re-applies. The browser test checks the usage panel.
- [ ] Per-workspace limit overrides (plans, operator adjustments in the admin console).
- [x] Security review of authentication, sessions, accounts, the operator API, workspace isolation and the outbound transport (docs/security/review-2026-11-29.md). Fixed and covered by tests: account pre-hijacking through an earlier unverified sign-up (verification links carry their sign-up's password, migration 00013; the test fails without the fix), unverified accounts blocking Google sign-up, one shared rate-limit bucket for all clients behind Docker (`BRIGHTFLOW_TRUSTED_PROXIES`, TestClientIP), password changes keeping other sessions. Not covered: image layer and secret scan, nginx/Cloudflare origin restriction, penetration test.
- [x] Pi nginx trusts `CF-Connecting-IP` only from Cloudflare (realip) and passes `X-Real-IP`; deployed with a004cce on 2026-11-29 after a pre-deploy backup through `scripts/backup-db.sh` (first run of the Compose path). Verified in production: `/readyz` 200 locally and publicly, schema 13, startup log shows limits 20/20/10000; eleven failed sign-ins from one client through Cloudflare → the eleventh 429, while a request from the Pi itself with a forged `CF-Connecting-IP` was not throttled.
- [x] Security fixes (2026-12-08). Tenant `GET /api/v1/system/health` counts only the River jobs of the caller's workspace (its workflow executions and polling streams) and omits the schema version; instance-wide figures stay in the operator API (TestExecutionHistoryAndHealth). Re-consent after a policy change (terms 3(2), privacy policy 11): an account whose accepted versions differ from `BRIGHTFLOW_TERMS_VERSION`/`BRIGHTFLOW_PRIVACY_VERSION` gets `policiesPending` from `/auth/me`, every other signed-in API answers 403 `policies_acceptance_required` except reading or deleting the account and `POST /api/v1/account/policies`; the UI shows a consent screen in English and Korean (TestMembersAndInvitations, App.test.tsx). Accounts made by the operator command accept on first sign-in. HSTS (`BRIGHTFLOW_HSTS_MAX_AGE`, default one year when the public URL is https, off for http) (TestHSTSHeader). Not verified: the consent screen in a real browser and the header through Cloudflare.
- [x] UX improvements bundle 1 (2026-12-08):
  - URL deep-link routing & SPA fallback: `TestSPARoutes`, `route.test.ts`, `App.test.tsx`, `navigation.spec.ts`.
  - Overview getting-started checklist: `Overview.test.tsx`, `overview.spec.ts`.
  - Usage limit warning banner & recent failures card: `UsageBanner.test.tsx`, `Overview.test.tsx`. Not verified: usage banner in browser e2e (배너 e2e 미검증: test fixture limits are fixed).
  - Workflow list status, recent execution, search & rename (`PATCH /api/v1/workflows/{id}`): `TestWorkflowEngine/list_search_pagination_and_rename`, `Workflows.test.tsx`, `navigation.spec.ts`.
  - Execution input inspection & rerun action: `ExecutionDetail.test.tsx`, `Executions.test.tsx`, `navigation.spec.ts`.
  - i18n browser language detection & role translations: `locale.test.ts`, `App.test.tsx`.
  - Accessibility (skip link, `prefers-reduced-motion`, `ConfirmDialog`): `ConfirmDialog.test.tsx`, `App.test.tsx`, `Agents.test.tsx`, `navigation.spec.ts`.
  - Template connection error label overlap CSS fix: `navigation.spec.ts`.
- [x] Failure alerts (ADR 0024, migration 00025): a periodic job emails one digest per workspace to verified, active Administrators listing failures since the last digest; per-workspace setting on the Members page with audit entries. Verified by TestFailureNotifications (recipients exclude Editors and unverified Administrators; one digest for three failures; nothing repeated; a mail outage keeps the cursor and the failure is sent once afterwards; off sends nothing; turning back on does not report the backlog; suspended workspace skipped; Editors get 403), the notify unit test (subject and body, line breaks removed from names, time zone, overflow count) and FailureAlerts.test.tsx. Not verified: delivery through real SMTP or Resend, the panel in the browser e2e test, and the periodic River schedule itself (the test calls the notifier directly).
- [x] Per-step error policy (ADR 0025, migration 00026): `onError: continue` records the failure as the step's result, follows only its `error` edges and lets the run finish. Verified by TestContinueOnError and TestErrorBranchValidation (unit), TestJiraActions (a permanent Jira transition failure takes the error branch, which comments with `nodes.move.error`; the normal path is skipped; the run succeeds; `failedNode` stays empty; migrations 00025 and 00026 roll back and re-apply), model.test.tsx (round trip, connection guard, rename, switching back to stop) and workflows.spec.ts in Chrome (choosing the policy, the error handle and connecting and removing an error edge). Not verified: a resumed execution after a crash on a handled failure (restore logic is covered only by reasoning and the shared addResult path), agent and HTTP steps with continue.
- [x] Generic webhook trigger (ADR 0026, migration 00027): `core.webhook`, secret URL shown once and stored as SHA-256, kept across versions, rotation, deactivation, `POST /api/hooks/{token}` without a session, payload `{body, headers, query}` with credential and proxy headers removed, Idempotency-Key, per-URL rate limit, monthly execution limit as a suppressed delivery, optional `BRIGHTFLOW_WEBHOOK_ADDR` listener. Verified by TestWebhookTrigger (all of the above, including a cross-origin request, which fails without the exemption, input errors that start nothing, a suspended workspace, the workflow list's trigger kind and the migration rollback), Activation.test.tsx (URL shown once, rotation with confirmation) and workflows.spec.ts in Chrome (webhook start option, trigger without input, validation). Not verified: the activation panel in the browser (the browser fixture runs without the activation manager), a real outside sender through Cloudflare and nginx, and the separate listener started by the binary (only its handler was tested).
- [x] Workflow files: **Export** in the editor downloads the current definition and layout (`brightflow.workflows`, version 1); **Import** in the workflow list creates 1–20 workflows through `POST /api/v1/workflows` (validated and audited; imported workflows start inactive) and reports each failure with its detail. Verified by ImportWorkflows.test.tsx (format round-trip, rejected shapes, partial failure) and workflows.spec.ts in Chrome (import a schedule workflow, open it, export it and compare). Not verified: importing on a phone browser.
- [x] Workflow dashboard and deletion: tiles with last-run borders, next scheduled run, 24-hour run and failure counts, summary counts and filters; `DELETE /api/v1/workflows/{id}` removes the trigger, versions, draft and history in one audited transaction. Verified by Workflows.test.tsx (tile states, summary, filters, delete confirm and cancel, Viewer controls) and TestScheduleTrigger (list fields, deletion, 404 after, no runs from a deleted schedule, unrelated rows kept). Not verified: deleting a workflow that shares a Jira polling stream (the stream refresh reuses the deactivation query).
- [x] Agent task list editing: `PUT /api/v1/agents/{name}/tasks` (Administrator, audited, 1–32 names) and an editor on the Agents page. Verified by TestManagedAgentEnrollment/tasks and Agents.test.tsx. Inactive workflow tiles show their trigger and schedule (TestScheduleTrigger, Workflows.test.tsx).
- [x] Logs in execution history: multi-line text fields of a node output render as log blocks with a download (ExecutionDetail.test.tsx); `core.fail` step (TestRuntimeFailures). Not verified in a browser end to end.
- [x] Dashboard upgrade: KPI cards, filter counts, sort, tile/table view kept in localStorage, auto-refresh, humming glow for running workflows. Verified by Workflows.test.tsx (order, counts, KPI text, running class, sort, table view remembered) and screenshots in Chrome (light, dark, table). Not verified: the auto-refresh timing in a browser.
- [x] Run from the dashboard and no wheel zoom in the editor. Verified by Workflows.test.tsx (confirm and cancel, active version and empty input, running state, disabled when unpublished or running, Operator without delete, Viewer without run) and workflows.spec.ts in Chrome (wheel leaves the canvas transform unchanged).
- [x] Run logs from the dashboard. Verified by RunLogs.test.tsx (latest run chosen and followed until it ends, one-line agent output shown as a log, older run selectable, empty state, viewers can open it) and workflows.spec.ts in Chrome (panel opens from a tile, lists runs and step results, closes on Escape).
- [ ] Legal review of the terms and privacy policy.
- [x] Test trigger: the run panel loads the input of the workflow's latest event-started run or an example event of its trigger (Jira, schedule, webhook; the same envelope as real events, placeholder IDs) and lists the CEL paths of the input's fields. `GET /api/v1/workflows/{id}/sample-inputs`. Verified by TestTriggerSamples (every trigger example is a valid input of the right type; the Jira example matches the normalizer's reduced change), TestWebhookTrigger (latest event, manual runs excluded, example run succeeds, manual trigger has no example, 404, long trigger rejected), TestInput.test.tsx (paths, loading) and workflows.spec.ts in Chrome (no event yet, example, field list, successful run). Not verified: loading the latest Jira event in the browser (the browser fixture has no Jira events).
- [ ] Observability: OpenTelemetry and alerting.
- [ ] Update gap-analysis.md to the SaaS decision (ADR 0015).

Operations
- [x] Corporate proxy (CONNECT with Basic credentials, NO_PROXY) and custom CA support; verified against a local authenticating proxy and a TLS server with a private CA; untrusted certificates and non-proxy private addresses stay rejected.
- [x] ARM64 image built and run by a Docker daemon (Raspberry Pi, Debian 13, Docker 26.1): both containers healthy, `/readyz` 200 before and after `docker compose restart`, non-root user, read-only root filesystem, all capabilities dropped; 24.5 MB image. This found and fixed two defects: a clean `npm ci` failed on an openapi-typescript peer conflict hidden by a local `legacy-peer-deps` setting, and `start-db.sh` leaked `umask 077` into the PostgreSQL entrypoint so the first start could not create PGDATA. See docs/deployment/raspberry-pi.md.
- [x] Image layer, dependency and secret scan (docs/security/scan-2026-11-29.md): application image clean; PostgreSQL pinned to 18.7-alpine, remaining libxml2 and gosu findings assessed as unreachable; test fixtures in `.gitleaksignore`. `make compose-test` passed locally (Docker 29.9) after fixing the port lookup after restart.
- [ ] Docker daemon verification still open: AMD64 image, restart with data and a polling workload.

### Verification record

2026-11-25, macOS ARM64, PostgreSQL 18.4 disposable clusters, Chrome. A mock Jira serves the Atlassian token endpoint and the Jira API on the real hostnames through the SSRF-safe client.

- Authentication: invalid client secret → AUTHENTICATION_FAILED; correction → CONNECTED with account time zone; access token stored encrypted; 16 concurrent requests from two service instances with cold caches → one token request; revoked token → one new token and a successful retry; 403 → PERMISSION_DENIED; no response contains the secret.
- Polling: issues created after activation detected, older issues ignored; two issues with the same timestamp across pages of two; overlapping windows produce no duplicates; two status changes between polls reported as one To Do → Done change and a transition event; priority-only subscriptions receive only the priority change; an issue hidden by index delay is found by the next overlapping poll; a failing second page commits nothing and the next poll recovers; HTTP 429 sets RATE_LIMITED, pauses the connection for Retry-After and is counted; River dispatcher and workers resume from the checkpoint after a restart without repeated events or deliveries; routed executions receive the event envelope.
- Administration: Test JQL, shared stream with two subscriptions, Poll now, checkpoint reset requires confirmation, deactivation pauses an idle stream, historical sync requires confirmation.
- Migration: Phase 4 data survives upgrade to schema 5, rollback to 4 and re-apply.
- Browser: create a workflow, switch the trigger to the Jira polling trigger, choose the connection, Test JQL, publish, activate, Poll now from Event sources, see the event, and see the succeeded run.
- A deadlock in concurrent token renewal (lock holder waiting for a second pooled connection) and a false change report caused by comparing `jsonb` bytes were found by these tests and fixed.

Not verified: a real Jira Cloud tenant, the Docker image and Compose restart, proxies and custom CAs, webhooks.

## Remaining milestones

See IMPLEMENTATION_PLAN.md for the revised roadmap (workflow actions, hybrid event mode, migration and release).
