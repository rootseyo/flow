# Self-host BrightFlow with Docker

Open **Agents** in the sidebar to see each workspace agent, its platform and its last connection.

Run the master on the host that serves the BrightFlow UI and API. The master stores workflow state and agent assignments in PostgreSQL. Put each agent on the host where its named tasks should run. A standard two-container installation can run without any agents.

```mermaid
flowchart LR
    operator["Browser"] -->|HTTPS| proxy
    subgraph master["Master node"]
        proxy["TLS reverse proxy"] --> bf["BrightFlow master"]
        bf --> pg[("PostgreSQL / River")]
    end
    subgraph remote["Agent node"]
        ag["BrightFlow agent"] --> task["Locally configured command"]
    end
    ag -->|"Outbound HTTPS: claim task and submit result"| proxy
```

Allow TCP 443 outbound from the agent to the master HTTPS origin and allow DNS resolution. Open HTTPS on the master's reverse proxy for the approved clients. The agent listens on no ports and needs no access to the master's database. Tasks may have their own network requirements. The reverse proxy must forward `POST /api/agent/v1/claim`, `POST /api/agent/v1/complete`, and `POST /api/agent/v1/heartbeat` with their authorization headers. Exclude these requests' headers and bodies from proxy logs.

## Choose an agent installation

BrightFlow SaaS and self-hosted masters use the same native agents. Build and Docker packaging provide separate Windows, Linux and macOS binaries for x64 and ARM64. Select the host OS and processor on the **Agents** page. The connection file uses the HTTPS origin you are signed into. For SaaS that is `https://app.brightnetworks.kr`. For self-hosting it is your master's HTTPS origin.

On SaaS, a workspace administrator registers or revokes agents in the **Agents** page. To use the same controls on a self-hosted master, configure `BRIGHTFLOW_AGENT_ENROLLMENT=managed` on the server and any separate workflow workers. The base Compose file takes this setting from `.env` or the shell. A master configured with a static registry instead uses the registry instructions below. Configure only one enrollment mode.

The registration form generates the credential in the browser and sends only its SHA-256 hash to the master. Download `brightflow-agent.json` during registration, keep it private and make it readable only by the agent's operator. If lost, revoke that registration and create a replacement. A revoked credential cannot claim work or submit results. Revocation does not stop a command already running on the agent host.

To run a native agent, put the connection file beside the binary and use the command shown for your platform on the Agents page. For example, on Windows x64 with PowerShell:

```powershell
.\brightflow-agent-windows-amd64.exe .\brightflow-agent.json
```

On Linux x64 with a POSIX shell:

```sh
chmod 600 ./brightflow-agent.json
chmod +x ./brightflow-agent-linux-amd64
./brightflow-agent-linux-amd64 ./brightflow-agent.json
```

On Apple Silicon with a POSIX shell:

```sh
chmod 600 ./brightflow-agent.json
chmod +x ./brightflow-agent-darwin-arm64
./brightflow-agent-darwin-arm64 ./brightflow-agent.json
```

These commands run in the foreground. Current native builds are not signed with a BrightNetworks publisher certificate. Use the authenticated master download and verify the binary against the published `SHA256SUMS`. For a private HTTPS certificate authority, set `caFile` in the connection JSON to the local path of its PEM root certificate. The Agents page considers an agent offline if it has not received an authenticated heartbeat for 45 seconds.

Use `version-check` as the first task. For additional tasks, add a `tasks` object to the connection JSON, with each name mapped to an array consisting of the absolute executable path followed by fixed arguments. Windows tasks require a trusted `.exe`. Start agents under an unprivileged account with access only to the resources their tasks need.

## Start the master

The commands below assume a checkout and a trusted HTTPS reverse proxy forwarding to the master's loopback port 8080. Start the existing installation to create a workspace, or use a workspace you already have.

```sh
docker compose up -d --build
```

Sign in and read `workspaceId` from the authenticated `GET /api/v1/auth/me` response. Generate a separate token for each agent on a trusted host. The token file stays on the agent. The master needs only the SHA-256 hash of the hexadecimal string, with the trailing newline removed.

```sh
mkdir -p .secrets
chmod 700 .secrets
umask 077
openssl rand -hex 32 > .secrets/agent-token
tr -d '\n' < .secrets/agent-token | openssl dgst -sha256
```

On the master, save `.secrets/agent-registry.json` with the exact workspace UUID and hash.

```json
{
  "build-01": {
    "workspace": "11111111-1111-4111-8111-111111111111",
    "tokenSha256": "REPLACE_WITH_THE_64_CHARACTER_HEX_HASH",
    "tasks": ["version-check"]
  }
}
```

Run Compose from the repository root. Make sure the registry file is readable by container UID 65532. The file contains hashes, while the actual token should be accessible only to the agent's runtime identity and its operator. For a separate BrightFlow server and worker installation, configure the same registry on both.

```sh
docker compose -f docker-compose.yml -f deployments/docker/compose.master.yml up -d
```

To revoke a static token, remove its entry or replace its hash, then recreate all server and worker containers with the new registry. Revocation prevents new claims and result submissions with that token. A task already executing on an agent runs until it ends or the agent operator stops it.

## Start an outbound agent

Transfer the agent token file over a secure channel. Load the BrightFlow image on the agent host or set `BRIGHTFLOW_AGENT_IMAGE` to the approved image. Use the same BrightFlow version on both nodes. The base image is distroless and includes the BrightFlow binary. A custom agent image can add audited executables and their dependencies.

Create a task allowlist on the agent host. Each task maps to an absolute executable path and fixed arguments. The example runs entirely in the base image.

```json
{
  "version-check": ["/brightflow", "version"]
}
```

Mount the token and allowlist read-only. Make both files readable inside the container by UID 65532 and protect their parent directory on the host. On a Linux host, for example, the operator can keep the directory private, set the token's owner to numeric UID 65532 and give it mode `0400`. Configure the agent using absolute paths.

```sh
export BRIGHTFLOW_AGENT_NAME=build-01
export BRIGHTFLOW_AGENT_MASTER_URL=https://flow.example.com
export BRIGHTFLOW_AGENT_TOKEN_PATH=/absolute/private/path/agent-token
export BRIGHTFLOW_AGENT_TASKS_PATH=/absolute/private/path/agent-tasks.json
docker compose -f deployments/docker/compose.agent.yml up -d
```

In the editor, add **Run agent task** after a trigger. Enter `build-01` and `version-check`, then publish and run the workflow. Check the execution history for the agent node result. A successful task produces `{"exitCode":0}`. The agent discards command output and reports only a result code.

The master allows one claimed task at a time per agent identity. A task can wait up to five minutes for a claim and run for up to ten minutes. A claimed task with a missing result fails as unknown after its lease expires. It is never automatically given to another process. Check the target system before manually running that workflow again.

A workflow can request any task allowed for its workspace and agent. Give those tasks only the privileges appropriate for every workflow editor in that workspace. Keep task executables and configuration under operator control. Commands run as the agent's UID and can read files available to that UID, including its token, so use only trusted executables. The container runs as an unprivileged user with a read-only filesystem, no added capabilities and no Docker socket. Use dedicated hosts or containers to separate workloads with different trust levels. Keep task artifacts and logs in operator-managed storage if needed.

Self-hosted Docker use is free for personal and internal business use without a license key. Donations are optional. [Buy Me a Coffee](https://buymeacoffee.com/seyo)
