# Self-host BrightFlow with Docker

Open **Agents** in the sidebar to see each workspace agent, its platform, version, whether its host allows remote commands, and its last connection. An agent works like a build node: administrators can run shell commands on it from the Agents page or from a workflow step and read the result.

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

Allow TCP 443 outbound from the agent to the master HTTPS origin and allow DNS resolution. Open HTTPS on the master's reverse proxy for the approved clients. The agent listens on no ports and needs no access to the master's database. Tasks may have their own network requirements. The reverse proxy must forward `POST /api/agent/v1/claim`, `POST /api/agent/v1/complete`, `POST /api/agent/v1/heartbeat`, `POST /api/agent/v1/progress`, `POST /api/agent/v1/enroll`, `GET /api/agent/v1/install.sh`, `GET /api/agent/v1/install.ps1` and `GET /api/agent/v1/download/*` with their authorization headers. Exclude these requests' headers and bodies from proxy logs; completion and progress bodies contain command output.

## Install an agent with one command

In **Agents → Add an agent**, enter a name, choose the operating system and decide whether the machine allows remote commands, then register. The page shows one command. Run it on the machine:

| OS | Where to run it | Installs |
| --- | --- | --- |
| Linux | A terminal, with `sudo`; systemd is required | The systemd service `brightflow-agent`, running as the `brightflow-agent` system user. Binary in `/usr/local/bin`, configuration in `/etc/brightflow-agent`, working directory `/var/lib/brightflow-agent`. Logs: `journalctl -u brightflow-agent`. |
| macOS | Terminal, as the user the agent should run as. With `sudo` it installs for the user who ran `sudo` | A launchd agent `kr.brightnetworks.brightflow-agent` that runs while that user is logged in. Files in `~/Library/Application Support/BrightFlow Agent`, log in `~/Library/Logs/BrightFlow Agent.log`. |
| Windows | PowerShell opened with **Run as administrator** | The Windows service `BrightFlowAgent` (delayed automatic start, restart on failure), running as `NT AUTHORITY\LocalService`. Binary in `C:\Program Files\BrightFlow Agent`, configuration and working directory in `C:\ProgramData\BrightFlow Agent`. |

For example, on Linux:

```sh
curl -fsSL https://flow.example.com/api/agent/v1/install.sh | sudo sh -s -- --url https://flow.example.com --name build-01 --code <code> --allow-commands --signer <public key>
```

On Windows:

```powershell
& ([scriptblock]::Create((irm https://flow.example.com/api/agent/v1/install.ps1))) -Url https://flow.example.com -Name build-01 -Code <code> -AllowCommands -Signer <public key>
```

On Linux and macOS, `--dir /absolute/path` (set as **Install folder** under **Advanced** on the page) puts the binary, connection file, working directory and, on macOS, the log in one folder instead of the defaults; pass the same `--dir` to `--uninstall`. Windows always uses the default folders. The script detects the processor, downloads the matching binary, verifies it against `SHA256SUMS`, runs `brightflow-agent enroll`, writes the connection file and the agent's private key readable only by the service account and administrators, and starts the service. Running it again replaces the binary, key and configuration. The command carries a one-time enrollment code generated in the browser; the master stores only its SHA-256 hash. The code works for one hour after registration and only once: the script downloads the binary with it, then `enroll` generates an Ed25519 key pair on the host and registers the public key at `POST /api/agent/v1/enroll`. The private key never leaves the host. A used or expired code left in shell history is useless.

### How agents authenticate

An agent enrolled this way signs every request with its private key: the `Authorization` header is `BrightFlow-Signature keyId=…,ts=…,nonce=…,sig=…`, an Ed25519 signature over the method, path, agent name, Unix time, a random nonce and the SHA-256 of the body. The master checks the signature against the registered public key, accepts a time within five minutes of its own clock and accepts each nonce once, so a captured request cannot be replayed or changed and the database holds nothing that lets anyone act as the agent. Keep the agent host's clock synchronized. Agents registered before key enrollment, and static registries, keep using a bearer token whose hash the master stores; reinstall them with **New install command** to switch to a key. On Linux and macOS the script passes secrets to `curl` through a private file rather than the command line. To reinstall an agent or recover a lost key, use **New install command** (the key button) on the agent's row: it opens a new code, and the agent's current key keeps working until the new code is used. A revoked agent exits with status 3, which systemd does not restart. To remove an agent, run the uninstall command shown on the page (`--uninstall` or `-Uninstall`), then revoke it.

## Run commands on an agent

Remote commands are off unless the host operator turns them on: `--allow-commands` / `-AllowCommands` in the install command, or `"allowCommands": true` in the connection file. The agent reports this with each request, and the master sends commands only to agents that report it. The agent also refuses commands itself when the setting is off, so a compromised master account cannot enable them.

### Passkey approval of commands

Every command must also be approved with a passkey of a workspace administrator, and the agent itself verifies the approval, so neither a stolen BrightFlow session, a stolen password nor a compromised master can run a command the administrator did not approve.

1. Each administrator who runs commands registers a passkey (Touch ID, Windows Hello, a security key or a phone) under **Command signing passkeys** on the Agents page. The master stores the passkey's public key; the private key stays in the authenticator.
2. The install command lists the public keys of the workspace's passkeys (`--signer` / `-Signer`). The agent keeps them in its connection file as `signers` and trusts only those keys; the master cannot add keys to an installed agent. When a passkey is added or removed, reinstall agents with a new install command to update their list. Registering an agent that allows commands needs at least one passkey.
3. Running a command from the Agents page asks for the passkey. The browser signs a payload naming the run ID, the agent, the exact command and an expiry of at most 15 minutes. Publishing a workflow with command steps asks for the passkey once and signs every command step with its agent or label; the signature stays valid while the workflow is unchanged.
4. The agent checks that the signature comes from one of its signers, that the passkey verified the user, that the origin is the master URL it was installed with, and that the approval covers this agent (or one of its labels) and this exact command. A console run ID is accepted once, even across restarts (`.brightflow-agent-runs.json` in the working directory). An agent with commands allowed but no signers refuses every command.

A refused command fails with exit code -2 and the agent's reason. Named tasks are fixed by the host operator and need no approval.

- **Agents page:** a workspace administrator opens **Commands** on an online agent, enters a command and runs it. Recent runs (the last 50 per agent are kept, 20 are listed) show who ran them, the state, exit code, duration and output. A running command shows its output as it arrives (the agent reports it every two seconds), and **Stop** ends it: a queued run at once, a running one within a few seconds. Registrations, label changes, new install codes, revocations, commands and stops are recorded in the workspace audit log.
- **Workflow step:** **Run on agent** takes an agent name or an agent label, and either a named task or a fixed command. With a label, any agent of the workspace that carries it (and has the task, or allows commands) runs the step. Set labels when adding an agent (under **Advanced**) or with the label button on its row. Only workspace administrators can publish a workflow that contains a command, and the command is not an expression, so event data cannot change it. A successful step outputs `{"exitCode":0,"output":"..."}`; a non-zero exit code fails the step and keeps the exit code and output as the step's result in the execution history.

Linux and macOS run commands with `/bin/sh -c`; Windows runs them with Windows PowerShell (`-NoProfile -NonInteractive`). A command runs in the agent's working directory with the service account's environment, minus variables starting with `BRIGHTFLOW_`. Standard output and error are combined and only the last 16 KiB is reported. Each command can run for up to ten minutes, and an agent runs one task or command at a time.

Commands run with the privileges of the agent's service account. Allow remote commands only on machines where every workspace administrator may run arbitrary code, and grant that account only the access the work needs.

## Enrollment modes and manual installation

BrightFlow SaaS and self-hosted masters use the same native agents. Build and Docker packaging provide separate Windows, Linux and macOS binaries for x64 and ARM64. Select the host OS and processor on the **Agents** page. The connection file uses the HTTPS origin you are signed into. For SaaS that is `https://app.brightnetworks.kr`. For self-hosting it is your master's HTTPS origin.

On SaaS, a workspace administrator registers or revokes agents in the **Agents** page. To use the same controls on a self-hosted master, configure `BRIGHTFLOW_AGENT_ENROLLMENT=managed` on the server and any separate workflow workers. The base Compose file takes this setting from `.env` or the shell. A master configured with a static registry instead uses the registry instructions below. Configure only one enrollment mode.

The registration form generates the enrollment code in the browser and sends only its SHA-256 hash to the master. Keep `agent.key` private and make it readable only by the agent's operator. If it is lost, use **New install command** on the agent's row. A revoked agent cannot claim work or submit results. Revocation does not stop a command already running on the agent host.

To install by hand, for example on a host without systemd or with a master behind a private certificate authority, use **Install manually** on the Agents page: download the binary, enroll it with the one-time code, then start it with the connection file `enroll` wrote. For example, on Linux x64:

```sh
printf '%s' '<code>' > code.txt
chmod +x ./brightflow-agent-linux-amd64
./brightflow-agent-linux-amd64 enroll --url https://flow.example.com --name build-01 --code-file code.txt \
  --config-out agent.json --key-out agent.key --key-path "$PWD/agent.key" --work-dir "$PWD" \
  --allow-commands --signer <public key>
./brightflow-agent-linux-amd64 agent.json
```

`enroll` also takes `--ca-file` for a private certificate authority. On a master with a static registry, put a token connection file beside the binary and start it as below. For example, on Windows x64 with PowerShell:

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

### Named tasks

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

Transfer the agent token file over a secure channel. Load the BrightFlow image on the agent host or set `BRIGHTFLOW_AGENT_IMAGE` to the approved image. Use the same BrightFlow version on both nodes. The base image is distroless and includes the BrightFlow binary. It has no shell, so remote commands need a custom agent image that adds `/bin/sh` and the tools the commands use, plus `BRIGHTFLOW_AGENT_ALLOW_COMMANDS=true` and an absolute `BRIGHTFLOW_AGENT_WORK_DIR`. A custom agent image can add audited executables and their dependencies.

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

In the editor, add **Run agent task** after a trigger. Enter `build-01` and `version-check`, then publish and run the workflow. Check the execution history for the agent node result. A successful task produces `{"exitCode":0,"output":"..."}` with the end of the task's output.

The master allows one claimed task at a time per agent identity. A task can wait up to five minutes for a claim and run for up to ten minutes. A claimed task with a missing result fails as unknown after its lease expires. It is never automatically given to another process. Check the target system before manually running that workflow again.

A workflow can request any task allowed for its workspace and agent. Give those tasks only the privileges appropriate for every workflow editor in that workspace. Keep task executables and configuration under operator control. Commands run as the agent's UID and can read files available to that UID, including its token, so use only trusted executables. The container runs as an unprivileged user with a read-only filesystem, no added capabilities and no Docker socket. Use dedicated hosts or containers to separate workloads with different trust levels. Keep task artifacts and logs in operator-managed storage if needed.

Self-hosted Docker use is free for personal and internal business use without a license key. Donations are optional. [Buy Me a Coffee](https://buymeacoffee.com/seyo)
