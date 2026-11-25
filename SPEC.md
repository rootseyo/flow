# BrightFlow product specification

## Product

- **Name**: BrightFlow, by BrightNetworks
- **Type**: Self-hosted workflow automation and integration platform, distributed as a Docker image; also operated by BrightNetworks as a hosted service at app.brightnetworks.kr (Bright SSO sign-up, ADR 0014)
- **Source**: Private. Third-party notices are kept.
- **Model**: Free self-hosted use for personal and internal business purposes (terms under legal review), enterprise services
- **First connector**: Jira Cloud. Generic REST/webhook follow; later connectors only after their interfaces are needed.

## Principles

Self-hosted first; customer-controlled infrastructure and data; no artificial user, workflow or execution limits; no execution credits; no mandatory telemetry, licence server or BrightNetworks service; API first; connector-driven; security by design. Protective limits (worker concurrency, rate limits, timeouts, resource limits) are allowed.

## Functional scope

1. **Connections** — central management per workspace; connector type, authentication type, status (CONNECTED, DISCONNECTED, AUTHENTICATION_FAILED, PERMISSION_DENIED, TOKEN_EXPIRED, RATE_LIMITED, UNREACHABLE, CONFIGURATION_REQUIRED), last test, last success, last error. Workflows reference connections by ID and never contain credentials.
2. **Authentication** — provider interface; Jira service account OAuth 2.0 client credentials (primary, pending Atlassian confirmation for distributed use); API tokens for internal use only; OAuth 3LO planned.
3. **Event sources** — polling (default, outbound only), webhooks and hybrid (planned), schedules and manual runs. All share normalization, deduplication, routing and execution.
4. **Polling** — shared streams per connection and JQL scope; intervals 30 s–1 h and custom, default 5 min, administrator minimum; overlap window; atomic checkpoints; pagination with failure recovery; adaptive backoff; management UI (enable, disable, poll now, runs, reset checkpoint with confirmation).
5. **Events** — unified envelope (ADR 0008); deterministic deduplication keys (ADR 0010); history UI.
6. **Workflows** — visual editor, drafts, immutable versions, CEL, version-pinned durable execution; Jira polling trigger with connection, events, JQL, fields, interval, initial sync; Test JQL; activation per published version.
7. **API usage** — requests, failures, rate-limited requests and latency per connection and kind, for capacity planning only.
8. **Migration** — Jira Automation export analysis with recommended event mode; drafts only; never disables Atlassian rules.

## Non-functional

Two containers (application, PostgreSQL); roles `serve`, `server`, `worker`, `poller`, `migrate` (`gateway`, `scheduler` reserved); AMD64 and ARM64; distroless runtime with only the binary, embedded assets, certificates and licence notices; English and Korean UI; code and technical documents in English.

## Final acceptance criteria

1. Start BrightFlow and PostgreSQL with Docker Compose. 2. Create the administrator. 3. Register a Jira Cloud connection with a supported method. 4. Open no inbound port. 5. Create a polling trigger. 6. Set project and JQL. 7. Set the interval. 8. Configure conditions and actions in the editor. 9. Publish. 10. Change an issue in Jira. 11. The poller detects it. 12. It becomes a unified event. 13. Duplicates are removed. 14. A River job is registered. 15. The workflow runs. 16. An approved Jira test action is performed. 17. Execution log and API usage are visible. 18. The checkpoint survives a container restart. 19. Events never run twice. 20. Webhook or hybrid mode can be added.

Status per criterion is tracked in TASKS.md.
