# BrightFlow architecture

BrightFlow is a modular monolith: one Go binary with the React UI embedded, PostgreSQL as the only stateful dependency, and River (PostgreSQL-backed) as the job queue.

```
External systems (Jira Cloud, …)
        ▲   outbound HTTPS only (polling); inbound webhooks planned
        │
┌───────┴───────────────────────────── brightflow ─────────────────────────────┐
│ HTTP (chi): auth, connections, workflows, activation, event sources, SSE      │
│ Connection manager ── AuthProvider ── OAuth token manager / static tokens     │
│ Connectors (connectors/jira) implement pkg/connector interfaces               │
│ Polling engine: dispatcher → leased poll jobs → normalize → dedupe → route    │
│ Workflow engine: registry (core + connector node types), CEL, checkpointed    │
│                  per-node execution                                           │
│ River queues: default (workflows, cleanup), polling (dispatch, polls)         │
└──────────────────────────────────────┬────────────────────────────────────────┘
                                       ▼
PostgreSQL: users, workspaces, sessions, connections, credentials, oauth_tokens,
workflows, workflow_versions, workflow_drafts, ai_agents, ai_agent_calls, workflow_executions, workflow_approvals, node records,
polling_streams, polling_subscriptions, polling_runs, resource_snapshots,
normalized_events, event_deliveries, api_request_metrics, audit_logs, river_*
```

## Packages

| Path | Responsibility |
| --- | --- |
| pkg/connector | Public-candidate SDK: Connector, AuthProvider, ConnectionValidator, PollingProvider, EventNormalizer, Event, error classes. Imports nothing internal. |
| connectors/jira | Jira Cloud client, SSRF-safe transport, OAuth token request, operations, polling, normalization |
| internal/approvals | Requests and decisions of `core.approval` steps, approver emails; wakes the waiting River job (ADR 0029). Not the passkey approval of agent commands, which is internal/agent/approval |
| internal/report | Approval and execution report for auditors as CSV (ADR 0031) |
| internal/connection | Connection manager: CRUD, secrets, runtime resolution, health and usage. Refuses new Jira Data Center connections unless `BRIGHTFLOW_JIRA_DATA_CENTER=allow` (ADR 0022) |
| internal/oauth | Client-credentials token cache with cross-process single flight |
| internal/polling | Engine (dispatch, poll, commit, route) and management (activation, streams, events, usage) |
| internal/integrations | Registers connector node types (jira.trigger, Jira, Confluence, Gmail and HTTP actions) with the workflow core and runs action handlers |
| internal/workflow | DSL, registry, CEL, versions, drafts, execution worker |
| internal/agent | Agent authentication, task assignment, result reporting and command execution |
| connectors/ai | Anthropic, OpenAI and Gemini calls with a customer API key over the shared outbound transport; model lists; stable error codes (ADR 0028) |
| internal/aiagent | AI agents: encrypted keys, test runs, recorded calls with token usage, 30-day usage |
| internal/usage | API request metrics and error-to-status mapping |
| internal/quota | Per-workspace usage limits: connections, active workflows, monthly executions (ADR 0017) |
| internal/accounts | Accounts: email sign-up and verification, password reset, emailed sign-in codes after a correct password (`login_codes`, hashed and bound to a random challenge), Google sign-in, account settings and deletion (anonymisation, ADR 0019), Google linking and email change (ADR 0020), workspace members and invitations (ADR 0018); Resend API and SMTP mailers |
| internal/webhook | Generic webhook trigger: URL tokens (hash only), receiving requests as events that start executions (ADR 0026) |
| internal/notify | Failure email digests to workspace Administrators: periodic River job, per-workspace cursor and setting (ADR 0024) |
| internal/operator | Operator API for the Bright admin console (separate listener, bearer token) |
| internal/privacy | Reports stored Atlassian accounts to Atlassian and erases their personal data on request: periodic River job (ADR 0033). A new place that stores Jira user data must be added to its scan and erasure |
| internal/system | Read-only health checks (database, River queue and leader, executions, polling, schedules, connections) |
| internal/server | HTTP API and SSE |
| internal/queue | River client per process role |
| database | Goose migrations, sqlc queries |
| web | React UI (React Flow editor, i18next) |

## Event flow (polling)

1. River's leader inserts `polling.dispatch` every 10 s; the dispatcher leases due streams and enqueues `polling.stream` jobs in the same transaction.
2. The poll job resolves the connection (decrypting secrets, obtaining an OAuth token), reads the time window page by page and records usage.
3. One transaction: verify lease → load snapshots → normalize each issue → insert events (`ON CONFLICT DO NOTHING`) → for each new event and matching subscription insert a River job, an execution and a delivery row → upsert snapshots → advance checkpoint → record the run.
4. Workflow workers execute the version-pinned execution node by node. Action nodes record an attempt, call the connector outside the transaction, then store the result; retries reconcile first (ADR 0012). Writes are recorded so their polled-back changes are marked `origin = brightflow` and not delivered by default.

## Agent steps in a flow

The server registers the `agent.run` extension at startup. The workflow core uses the same node registry and versioned execution model as connector actions. The editor can create a flow with a manual, schedule or Jira trigger connected to an agent task. Target names and task names are stored in the workflow version. Agent enrollment and host management live on the Agents page. See [ADR 0023](docs/adr/0023-agent-steps-in-flows.md).

## Process roles

| Role | HTTP | Workflow queue | Polling queue |
| --- | --- | --- | --- |
| serve | yes | yes | yes (if credential key set) |
| server | yes | enqueue only | enqueue only |
| worker | health only | yes | no |
| poller | health only | no | yes |
| agent | none | fetches named tasks from the master over HTTPS | no |

Managed enrollment stores only a credential hash. The registration binds the agent to one workspace and its task allowlist. Heartbeats track the agent independently of claims so a running task does not hide its presence. An `agent.run` step records a task or a fixed shell command in PostgreSQL and releases its River worker while awaiting a result. Administrators can also queue commands from the Agents page; those jobs have no execution. Commands reach only agents whose host operator allowed them, which the agent reports with each request and enforces itself. Only administrators can publish a workflow containing a command: an extension marks such node configurations with `AdministratorOnly`, and the workflow core checks it when publishing. The agent reports the last 16 KiB of combined output with the result. Install scripts served by the master download the binary with the agent's credential and register a systemd, launchd or Windows service. The agent claims it over HTTPS. The master binds completion to the claim and stores the result for the resumed workflow. Registrations made on the Agents page hold the hash of a one-time enrollment code, valid for an hour, that `brightflow-agent enroll` uses once at `POST /api/agent/v1/enroll` to register an Ed25519 public key generated on the host; the code also authorizes the binary download until it is used. Enrolled agents sign each request (`BrightFlow-Signature`: method, path, agent, time, nonce, body hash); the master accepts a five-minute clock window and records nonces in `agent_nonces` to refuse replays. Older registrations and static registries keep a bearer token stored as a hash. Commands carry a WebAuthn approval (`internal/agent/approval`): the browser signs a payload naming the run or the workflow's command steps with a passkey registered in `agent_signers`; the master verifies console approvals before queueing (run ID = approval ID, so each is used once) and stores the approval with the job; the agent verifies it again against the signer keys pinned in its configuration, the master origin and the command, and refuses with result -2. A job may target a label instead of an agent: any agent of the workspace with that label can claim it, and claiming binds the job to the claimant and its credential. While a job runs, the agent posts new output to `/progress` every two seconds; the answer tells it to stop when an administrator cancelled the run (result -4). Failed `agent.run` steps keep the exit code and end of output as the node output through `ActionError.Detail`. Agent administration and commands are written to `audit_logs`. See the [Docker master and agent guide](docs/deployment/self-hosted-agents.md).

## AI agents

AI agents hold a provider API key sealed with the credential key. The `ai.prompt` node is registered by internal/integrations; its prompt and system prompt are template fields whose `{{ }}` parts are CEL expressions evaluated by the workflow core. The step calls the provider through internal/aiagent, which records each call in `ai_agent_calls`. With `BRIGHTFLOW_AGENTS_PLAN=premium`, machine agent registration, commands and `agent.run` steps need `workspaces.plan = premium`, set through the operator API. See [ADR 0028](docs/adr/0028-ai-agents.md).

The System health page treats a live River leader as proof that a worker-capable process is running. A `poller`-only deployment also holds leadership, so a stopped `worker` shows up as a queue backlog warning rather than `workers_offline`.

Decisions: docs/adr. Current gaps: docs/architecture/gap-analysis.md. Compliance: docs/compliance/atlassian.md.
