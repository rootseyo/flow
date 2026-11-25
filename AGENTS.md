# Instructions for coding agents

- Read SPEC.md, ARCHITECTURE.md, IMPLEMENTATION_PLAN.md and docs/architecture/gap-analysis.md before changing behaviour. Keep working features; refactor or extend instead of rewriting.
- Code, comments and technical documents are English. User-facing strings exist in English and Korean (web/src/locale.ts). Progress reports to the project owner are in Korean.
- Keep the modular monolith: Go, PostgreSQL, River, embedded React. Do not add Redis, Kafka, RabbitMQ or other infrastructure.
- Connectors live under connectors/ and implement pkg/connector. The workflow core (internal/workflow) must not import connector packages; register node types through internal/integrations.
- Follow docs/compliance/atlassian.md. Do not add authentication methods, endpoints or marketing claims that Atlassian has not documented or confirmed. Never collect API tokens as a production feature.
- Schema changes are new Goose migrations; never edit an applied migration. Regenerate sqlc (v1.31.1) after changing database/queries and the TypeScript client (`cd web && npm run generate:api`) after changing docs/api/openapi.yaml.
- Every gate: `make build`, `make lint test`, and `make integration PG_BIN=… BROWSER_CHANNEL=chrome` for database, queue, polling, auth or UI changes. Do not mark a feature done in TASKS.md unless a test exercises it; record what was not verified.
- Never log or return secrets or tokens. Protect existing environment variables and credentials.
- Do not push, publish, deploy, or change customer data or a real Jira site without explicit approval.
