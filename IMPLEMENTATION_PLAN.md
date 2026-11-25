# BrightFlow implementation plan

BrightFlow is a private-source, self-hosted, connector-driven workflow integration platform (SPEC.md). Jira Cloud is the first connector; polling is the default event source. Build incrementally on the existing modular monolith (Go, PostgreSQL, River, embedded React) without new infrastructure. Run build, lint, unit and integration tests at each gate. Record decisions in docs/adr, verified outcomes in TASKS.md and the current-state comparison in docs/architecture/gap-analysis.md.

## Delivered foundation (original phases 1–4)

Administrator setup and sessions, workspace, Goose and River migrations, container packaging; encrypted Jira connections with SSRF-safe transport; workflow DSL, registry, CEL budgets, version-pinned durable execution; visual editor with drafts, layout, publish, manual runs and live progress.

## Revised roadmap

| Phase | Deliverables | Acceptance gate | Status |
| --- | --- | --- | --- |
| 1. Architecture review | Gap analysis, strategy, compliance checklist, ADRs 0005–0011, updated docs | Documents reflect verified Atlassian sources | Done |
| 2. Authentication & connections | AuthProvider interface, service account OAuth 2.0 token manager, connection status/health, usage metrics | Valid/invalid secret, expiry, concurrent refresh, revoked permission, recovery tested against mock | Done (mock); live tenant pending |
| 3. Polling engine | Shared streams, leases, overlap windows, pagination, snapshots, normalization, deduplication, checkpoints | New/changed issues, equal timestamps, pagination, partial failure, index delay, 429, restart tested | Done (mock); changelog-based detection open |
| 4. Workflow integration | Unified event router, `jira.trigger`, activation, idempotent job registration; Jira action nodes with idempotency; scheduled trigger; loop prevention | Event → workflow → approved Jira write, no duplicates | Router, triggers (polling, schedule), actions and loop prevention done |
| 5. UI | Connections with auth and status, trigger configuration, Test JQL, activation, Event sources, API usage | Configure and observe a polling trigger in the browser | Done (basic), executions page and system health; Administration open |
| 6. Hybrid event mode | Webhook gateway on a separate listener, registration, HMAC where supported, cross-source dedup, reconciliation | Same change via webhook and polling runs once | Not started |
| 7. Migration & release | Jira Automation analyzer with recommended event mode, Docker packaging checks, proxy/custom CA, security review, docs, private beta | Final acceptance criteria in SPEC.md | Not started |

## Next steps, in order

1. Changelog-based change events; create-issue action design.
2. Administration pages (users and roles, retention settings).
3. Docker daemon verification (two-container restart, image layer scan, AMD64/ARM64).
4. Live test-tenant verification and Atlassian written confirmation for item 4 of the compliance checklist.

Publication, production deployment and changes to customer Jira require separate approval.
