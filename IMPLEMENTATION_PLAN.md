# BrightFlow implementation plan

BrightFlow is a hosted workflow service with a self-hosting option (SPEC.md). A flow can combine connector actions with tasks delegated to workspace agents. Jira Cloud is the first connector; polling is the default event source. Build incrementally on the existing modular monolith (Go, PostgreSQL, River, embedded React) without new infrastructure. Run build, lint, unit and integration tests at each gate. Record decisions in docs/adr, verified outcomes in TASKS.md and the current-state comparison in docs/architecture/gap-analysis.md.

## Delivered foundation (original phases 1–4)

Administrator setup and sessions, workspace, Goose and River migrations, container packaging; encrypted Jira connections with SSRF-safe transport; workflow DSL, registry, CEL budgets, version-pinned durable execution; visual editor with drafts, layout, publish, manual runs and live progress.

## Revised roadmap

| Phase | Deliverables | Acceptance gate | Status |
| --- | --- | --- | --- |
| 1. Architecture review | Gap analysis, strategy, compliance checklist, ADRs 0005–0011 and 0023, updated docs | Documents reflect verified Atlassian sources and describe hosted and self-hosted agent flows | Done (Agent Flow review refreshed 2026-12-07, ADR 0023) |
| 2. Authentication & connections | AuthProvider interface, service account OAuth 2.0 token manager, connection status/health, usage metrics | Valid/invalid secret, expiry, concurrent refresh, revoked permission, recovery tested against mock | Done (mock); live tenant pending |
| 3. Polling engine | Shared streams, leases, overlap windows, pagination, snapshots, normalization, deduplication, checkpoints | New/changed issues, equal timestamps, pagination, partial failure, index delay, 429, restart tested | Done (mock); changelog-based detection open |
| 4. Workflow integration | Unified event router, `jira.trigger`, activation, idempotent job registration; Jira action nodes with idempotency; scheduled trigger; loop prevention | Event → workflow → approved Jira write, no duplicates | Router, triggers (polling, schedule), actions and loop prevention done |
| 5. UI | Connections with auth and status, trigger configuration, Test JQL, activation, Event sources, API usage | Configure and observe a polling trigger in the browser | Done (basic), executions page and system health; Administration open |
| 6. Hybrid event mode | Webhook gateway on a separate listener, registration, HMAC where supported, cross-source dedup, reconciliation | Same change via webhook and polling runs once | Not started |
| 7. Migration & release | Jira Automation analyzer with recommended event mode, Docker packaging checks, proxy/custom CA, security review, docs, private beta | Final acceptance criteria in SPEC.md | Proxy/custom CA done; ARM64 image verified on the Pi; rest open |

## Backlog (SaaS-first, planned 2026-11-28)

BrightFlow is a hosted SaaS at app.brightnetworks.kr (ADR 0014, 0015). The backlog is ordered by what is needed to open sign-up. Start the items with long external lead times (P0.4 and P2.6) early, in parallel.

### First customer (decided 2026-12-26)

IT and operations teams of companies with 50–500 people that use Jira, served by the hosted service plus in-house agents. The first flow is Jira request → approval → task on an in-house server → record.

1. Approval step in workflows. Done (ADR 0029); delivery through a real mail provider is not verified. Only Administrators change a flow that has the step, and a workspace can reserve publishing agent tasks to them (ADR 0030).
2. Live verification of that flow: a Jira Cloud test tenant (P1.4) and an agent installed on real Linux and Windows hosts.
3. Approval and execution report for auditors. Done as CSV (ADR 0031); runs of deleted workflows are missing from it, and only Administrators may delete workflows with approvals or agent tasks in their runs (ADR 0032).

### P0 — before sign-up opens

1. Resend (API mailer added; domain and key pending) and Google OAuth client on app.brightnetworks.kr: verification mail, password reset and Google sign-in verified against the real providers.
2. Automated PostgreSQL backups on the Pi (scheduled `pg_dump`, retention policy) and a recorded restore rehearsal. Scripts (ADR 0017), daily cron job and restore rehearsal on the Pi done (2026-12-27); off-host copies and failure alerts open.
3. Per-workspace usage limits: executions, connections, active workflows; the minimum polling interval already existed. Done (ADR 0017); per-workspace overrides open.
4. Legal review of the terms and privacy policy. Before charging: business registration number, address, mail-order registration and payment processor.
5. Security review of authentication, sessions, the operator API and the SSRF-safe transport; image layer and secret scan. Code review done 2026-11-29 (docs/security/review-2026-11-29.md); image, dependency and secret scan done 2026-11-29 (docs/security/scan-2026-11-29.md); client address spoofing closed by nginx realip (Cloudflare ranges only); the origin itself is still reachable directly.

### P1 — accounts and collaboration

1. Member invitations to an existing workspace. Done (ADR 0018); account anonymisation for former members done (ADR 0019).
2. Linking Google to an existing password account; email address change. Done (ADR 0020).
3. Administration pages: users and roles, retention settings.
4. Live Jira Cloud test-tenant verification and written Atlassian confirmation for item 4 of the compliance checklist.

### P2 — product capabilities

1. Changelog-based change events (intermediate changes between polls).
2. Jira create-issue action with a reconciliation strategy.
3. `RateLimit-*` header handling, circuit breaker and request budgets.
4. Connector-neutral polling engine, then the Confluence trigger (design together with P2.1).
5. Test trigger: load a sample event and preview the payload.
6. Gmail on app.brightnetworks.kr: consent screen scope, redirect URI and Google app verification.
7. Live verification of Jira Data Center and Confluence.

### P3 — later

1. Phase 6 hybrid event mode: webhook gateway, HMAC, cross-source deduplication.
2. Jira Cloud OAuth 3LO: register and share the vendor app, configure the deployment, and verify the consent and refresh flow on a live test tenant.
3. Phase 7: Jira Automation analyzer and private beta.
4. Observability: OpenTelemetry and alerting for the single-host deployment.
5. Remaining Docker verification: AMD64 image, restart with data and a polling workload (ARM64 is verified on the Pi).

Publication, production deployment and changes to customer Jira require separate approval.

Hosted and self-hosted installations can delegate named workflow tasks to outbound agents. In a Docker deployment, the master and agent use the same BrightFlow image with separate Compose configurations. See the [deployment guide](docs/deployment/self-hosted-agents.md) and TASKS.md for verification.
