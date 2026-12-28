# BrightFlow product specification

## Product

- **Name**: BrightFlow, by BrightNetworks
- **Type**: Workflow automation and integration SaaS operated by BrightNetworks at app.brightnetworks.kr; users sign up with Google or email and get their own workspace (ADR 0015). The same Docker image can still be self-hosted.
- **Source**: Private. Third-party notices are kept.
- **Model**: Hosted service; pricing and terms under review (drafts in docs/legal)
- **First connector**: Jira Cloud. Generic REST/webhook follow; later connectors only after their interfaces are needed.

A flow connects a trigger to steps that run in BrightFlow, call a connected app, ask an AI agent, or delegate work to a workspace agent. A manual, scheduled or Jira-triggered flow can start with a named agent task. The Agents page manages the machines available to those steps.

## Principles

SaaS first with self-service accounts; workspace isolation; customer data deletable on request (account deletion); API first; connector-driven; security by design. Protective limits (worker concurrency, rate limits, timeouts, resource limits) are allowed.

## Functional scope

1. **Connections** — central management per workspace; connector type, authentication type, status (CONNECTED, DISCONNECTED, AUTHENTICATION_FAILED, PERMISSION_DENIED, TOKEN_EXPIRED, RATE_LIMITED, UNREACHABLE, CONFIGURATION_REQUIRED), last test, last success, last error. Workflows reference connections by ID and never contain credentials.
2. **Authentication** — provider interface; Jira Cloud app authorization (OAuth 2.0 3LO) through Atlassian consent; existing service account OAuth 2.0 connections (pending Atlassian confirmation for distributed use); API tokens for internal use only. New Jira Data Center connections are refused and existing ones keep working (ADR 0022).
3. **Event sources** — polling (default, outbound only), schedules, generic webhooks (a secret URL per workflow, ADR 0026), manual runs; Jira webhooks and hybrid mode are planned. All share normalization, deduplication, routing and execution.
4. **Polling** — shared streams per connection and JQL scope; intervals 30 s–1 h and custom, default 5 min, administrator minimum; overlap window; atomic checkpoints; pagination with failure recovery; adaptive backoff; management UI (enable, disable, poll now, runs, reset checkpoint with confirmation).
5. **Events** — unified envelope (ADR 0008); deterministic deduplication keys (ADR 0010); history UI.
6. **Workflows** — visual editor, drafts, immutable versions, CEL, version-pinned durable execution; Jira polling trigger with connection, events, JQL, fields, interval, initial sync; Test JQL; activation per published version.
7. **API usage** — requests, failures, rate-limited requests and latency per connection and kind, for capacity planning only.
8. **Migration** — Jira Automation export analysis with recommended event mode; drafts only; never disables Atlassian rules.
9. **Agents** — machines act as nodes. Workflow steps can delegate named, operator-configured tasks or fixed shell commands to a workspace-scoped agent, and administrators can run commands from the Agents page and read the exit code and output. Commands run only on hosts whose operator allowed them at installation. Agents initiate HTTPS requests to SaaS or self-hosted masters for heartbeats, assignments and results. The Agents page lists presence, version, labels and command consent, and gives a one-line command that installs the agent as a service on Windows, Linux or macOS (x64 and ARM64). The command carries a one-time enrollment code valid for an hour; with it the agent registers an Ed25519 public key it generated, and signs every later request with the private key, which never leaves the host (timestamped, single-use nonces). Every remote command needs a passkey approval from a workspace administrator that the agent verifies itself against the passkey public keys it was installed with, so a stolen session or a compromised master cannot run unapproved commands. A step can target a label instead of a named agent. Running commands show their output as it arrives and can be stopped. Agent administration and commands are audited.
12. **Approvals** — a workflow step can wait for a person: the approver sees the request, approves or rejects it with a comment from a computer or phone, and the run continues on the matching branch. Requests expire, the person who started a manual run cannot approve it unless the step allows that, and every decision is audited (ADR 0029). A workspace can let only Administrators publish workflows with agent tasks (ADR 0030). Administrators can download the approvals and executed steps of a period as CSV (ADR 0031).
11. **AI agents** — administrators add AI agents with their own Anthropic, OpenAI or Google Gemini API key (stored encrypted, never shown again), choose a model from the provider's list and test them. A workflow step sends a prompt with `{{ expression }}` placeholders to an agent and passes the answer (and parsed JSON) to later steps. The Agents page shows each agent's 30-day calls and tokens, tokens per day and every call's prompt and answer (90 days). Machine agents (item 9) can be limited to premium workspaces in hosted operation (ADR 0028).
10. **Sign-in verification** — when the service can send email, a correct password is followed by a six-digit code emailed to the account (10 minutes, five attempts, ten codes per 15 minutes). Google sign-in relies on Google's own verification.

## Non-functional

Two core containers (application, PostgreSQL) with optional agent containers on separate nodes; roles `serve`, `server`, `worker`, `poller`, `agent`, `migrate` (`gateway`, `scheduler` reserved); AMD64 and ARM64; distroless runtime with only the binary, embedded assets, certificates and licence notices; English and Korean UI; code and technical documents in English.

## Final acceptance criteria

1. Start BrightFlow and PostgreSQL with Docker Compose. 2. Create the administrator. 3. Register a Jira Cloud connection with a supported method. 4. Open no inbound port. 5. Create a polling trigger. 6. Set project and JQL. 7. Set the interval. 8. Configure conditions and actions in the editor. 9. Publish. 10. Change an issue in Jira. 11. The poller detects it. 12. It becomes a unified event. 13. Duplicates are removed. 14. A River job is registered. 15. The workflow runs. 16. An approved Jira test action is performed. 17. Execution log and API usage are visible. 18. The checkpoint survives a container restart. 19. Events never run twice. 20. Webhook or hybrid mode can be added.

Status per criterion is tracked in TASKS.md.
