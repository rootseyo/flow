# BrightFlow

**Workflow automation for Jira and your team's tools.**

BrightFlow is a workflow automation service from BrightNetworks, operated as a SaaS at https://app.brightnetworks.kr. People sign up with Google or an email address and get their own workspace. The service runs as two containers, the application and PostgreSQL, and needs only outbound HTTPS to reach the systems it connects to.

What works today:

- A visual workflow editor with drafts, immutable published versions, CEL conditions and transforms, and live execution progress.
- A durable workflow engine: executions are pinned to a version and resume after worker restarts without re-running completed steps.
- Jira Cloud connections with service account OAuth 2.0 client credentials, connection health, and API usage tracking.
- A polling engine. Workflows with a Jira polling trigger detect created, updated and transitioned issues in a JQL scope. No inbound port is needed. Workflows on the same connection and scope share one polling stream. Events are normalized and deduplicated, and each event starts a workflow at most once.
- Jira action steps (search, update, transition, comment) that never repeat an uncertain write blindly, with loop prevention, and cron schedules.
- Confluence Cloud (create pages, comment) and Gmail (send mail, opt-in) connections; Confluence is not yet verified against a live site. See ADR 0016. Atlassian products are connected on Cloud only: new Jira Data Center connections are refused, existing ones keep working (ADR 0022).
- Agents that act as build nodes: a one-line command installs the agent as a service on Windows, Linux or macOS, the Agents page shows connection status, and administrators run commands on hosts that allow them, from the page or from workflow steps, and see the output.
- Workflow templates and a start panel: begin from Jira Cloud, Confluence, Gmail, a schedule or a manual run.

Webhook and hybrid event modes, issue creation and further connectors are planned; see IMPLEMENTATION_PLAN.md. Read [docs/compliance/atlassian.md](docs/compliance/atlassian.md) before connecting a customer's Jira site.

The repository is private: [BrightNetworks-kr/B-Flow](https://github.com/BrightNetworks-kr/B-Flow).

## Start locally

Install Docker with the Compose plugin. From this directory run:

```sh
docker compose up -d --build
docker compose ps
```

Create an account for local use, then open **http://localhost:8080** and sign in:

```sh
echo 'a-password-of-12+-chars' | docker compose exec -T -e BRIGHTFLOW_NEW_EMAIL=me@example.com -e BRIGHTFLOW_NEW_WORKSPACE=Dev brightflow /brightflow create-account
```

Self-service sign-up (email verification and password reset, Google sign-in) needs `BRIGHTFLOW_PUBLIC_URL`, the policy URLs and versions, and email (Resend API or SMTP) or Google settings; see .env.example and ADR 0015. Set `BRIGHTFLOW_SECURE_COOKIE=true` behind HTTPS. With an https `BRIGHTFLOW_PUBLIC_URL` the server also sends Strict-Transport-Security (one year; `BRIGHTFLOW_HSTS_MAX_AGE` overrides it, 0 turns it off). Raising `BRIGHTFLOW_TERMS_VERSION` or `BRIGHTFLOW_PRIVACY_VERSION` asks every account to accept the new policies before it can use the API again.

The default project builds the application locally. PostgreSQL has no published port. The application listens on the host loopback interface. Set `BRIGHTFLOW_PORT` to change the host port. See .env.example. Restart with `docker compose restart`. Named volumes hold database data and the generated application database password. Preserve both volumes when moving an installation. The initial database superuser password is random. The application uses a separate database owner role. The host must support Linux containers.

## Run from source

Use Go 1.27.1 or newer, Node 24 LTS and PostgreSQL 18. Create an empty database owned by a dedicated login role. Configure standard pgx/libpq environment variables or DATABASE_URL. To use a mounted Docker secret, point BRIGHTFLOW_DB_PASSWORD_FILE at its contents. The program reads it on startup.

```sh
make build
export PGHOST=localhost PGDATABASE=brightflow PGUSER=brightflow
# Configure a password file readable by your account using standard libpq conventions.
BRIGHTFLOW_SECURE_COOKIE=false bin/brightflow serve
```

The default native listener is 127.0.0.1:8080. Node is required only to build or test the UI. Goose and River migrations run before the listener opens. The executable includes timezone data.

| Command | Behavior |
| --- | --- |
| serve | UI, API, workflow workers and pollers (default) |
| server | UI and API only |
| worker | Workflow execution workers |
| poller | Polling workers only; needs the credential key |
| agent | Executes configured tasks on a separate node using outbound HTTPS |
| migrate | Apply Goose and River migrations and exit |
| healthcheck | Probe local readiness |
| version | Print build version and revision |

Set BRIGHTFLOW_MODE to select the role or pass a command to override it. BRIGHTFLOW_ADDR sets the HTTP listener. BRIGHTFLOW_WORKERS sets per-process workflow job concurrency and BRIGHTFLOW_POLL_WORKERS the polling concurrency (default 2). BRIGHTFLOW_MIN_POLL_INTERVAL sets the shortest polling interval workflows may use, in seconds (default 60, minimum 30). Connections and polling require BRIGHTFLOW_CREDENTIAL_KEY or BRIGHTFLOW_CREDENTIAL_KEY_FILE. Behind a corporate proxy set HTTPS_PROXY (and NO_PROXY); add trusted CA certificates with BRIGHTFLOW_CA_FILE. TLS verification cannot be disabled. BRIGHTFLOW_EVENT_RETENTION_DAYS keeps normalized events (default 90, minimum 31). BRIGHTFLOW_LIMIT_CONNECTIONS, BRIGHTFLOW_LIMIT_ACTIVE_WORKFLOWS and BRIGHTFLOW_LIMIT_MONTHLY_EXECUTIONS cap each workspace (unset or 0 means unlimited; ADR 0017). BRIGHTFLOW_AGENTS_PLAN=premium limits machine agents to workspaces on the premium plan (unset or all: every workspace; ADR 0028). AI agents need the credential key. BRIGHTFLOW_CLIENT_IP_HEADER names the reverse proxy's client address header, trusted from loopback and the networks in BRIGHTFLOW_TRUSTED_PROXIES. scripts/backup-db.sh and scripts/restore-db.sh back up and restore the database of a Compose installation. The gateway and scheduler roles are reserved and not available yet.

## Verification

```sh
make build
make lint test
# Use a PostgreSQL installation with initdb and pg_ctl, running as a non-root user.
# Install the Playwright Chromium browser once or pass BROWSER_CHANNEL=chrome.
(cd web && npx playwright install chromium)
make integration PG_BIN="$(pg_config --bindir)"
```

The integration suite creates and removes its own private PostgreSQL clusters. It tests concurrent migrations, accounts (sign-up, verification, reset, Google, deletion), cross-origin rejection, login, expiration, durable sessions, River processing and sign-up in the browser. The frontend unit suite uses mocked HTTP responses. The browser suite uses the actual HTTP API, bundled UI and database.

SQL query bindings are committed. Regenerate after editing database/queries with `sqlc generate` (v1.31.1). See docs/adr, docs/api and TASKS.md for decisions, API contracts and verification status.

## License

BrightFlow can be self-hosted with Docker for personal or internal business use without a fee or license key. See the [Docker master and agent guide](docs/deployment/self-hosted-agents.md) for the topology and setup. Donations are optional via [Buy Me a Coffee](https://buymeacoffee.com/seyo). See [LICENSE](LICENSE) for image use terms and NOTICE and THIRD_PARTY_LICENSES.txt for third-party notices.

With a running Docker engine and Compose 2.24.4 or newer, run `make compose-test` to build a disposable two-container installation, create its administrator, restart both services, verify the existing session, and log in again. This test uses a unique Compose project, an ephemeral loopback port and its own volumes. The Phase 1 GitHub Actions workflow runs the same smoke test on pushes to main and on pull requests.

For the locally generated image archives, use `docker load -i bin/brightflow-linux-arm64.tar` or select the amd64 archive for an x86 host. Run `docker compose build postgres` to build the PostgreSQL image with Alpine security updates, then run `docker compose up -d --no-build`. Archives are local build artifacts under bin. Regenerate the TypeScript contract after changing the OpenAPI document with `cd web && npm run generate:api`.

The Jira Cloud connector, supported authentication modes and API examples are documented in [the Jira connector guide](docs/connectors/jira.md).
