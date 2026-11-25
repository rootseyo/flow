# MVP deployment on a Raspberry Pi

The MVP runs on a single Raspberry Pi (Debian 13, arm64, Docker 26 with Compose 2.26) next to other services. The image is built on the Pi from the committed source.

## Layout

```
~/work/brightflow/
├── .env                  # 0600; Compose project, files, port, key path
├── app/                  # `git archive HEAD` of this repository
└── secrets/              # 0700
    └── credential-key    # base64 32-byte key, generated on the Pi; never copied off it
```

`.env`:

```
COMPOSE_PROJECT_NAME=brightflow
COMPOSE_FILE=app/docker-compose.yml:app/deployments/docker/compose.jira.yml
BRIGHTFLOW_PORT=8090
BRIGHTFLOW_WORKERS=4
BRIGHTFLOW_SECURE_COOKIE=false
BRIGHTFLOW_CREDENTIAL_KEY_PATH=/home/<user>/work/brightflow/secrets/credential-key
```

The key file is mode 0644 so the container user (65532) can read the bind-mounted secret; the 0700 directory keeps other host users out. Losing the key makes stored Jira secrets unreadable: back it up together with the `brightflow_database` and `brightflow_credentials` volumes.

The application listens on `127.0.0.1:8090` only (8080 and 8081 are used by other services). Open it through an SSH tunnel:

```
ssh -L 8090:127.0.0.1:8090 pi-local-server   # then browse http://localhost:8090
```

Exposing it through the Pi's nginx with HTTPS requires `BRIGHTFLOW_SECURE_COOKIE=true` and a separate decision.

## First install

```
ssh pi-local-server 'mkdir -p ~/work/brightflow/app ~/work/brightflow/secrets && chmod 700 ~/work/brightflow/secrets'
git archive --format=tar HEAD | ssh pi-local-server 'tar -x -C ~/work/brightflow/app'
ssh pi-local-server 'cd ~/work/brightflow && (umask 077; head -c 32 /dev/urandom | base64 > secrets/credential-key) && chmod 644 secrets/credential-key'
# write .env as above, then:
ssh pi-local-server 'cd ~/work/brightflow && docker compose build && docker compose up -d'
```

Complete first-run setup (administrator account) immediately after the first start.

## Update

```
git archive --format=tar HEAD | ssh pi-local-server 'rm -rf ~/work/brightflow/app.new && mkdir ~/work/brightflow/app.new && tar -x -C ~/work/brightflow/app.new'
ssh pi-local-server 'cd ~/work/brightflow && rm -rf app.old && mv app app.old && mv app.new app && docker compose build && docker compose up -d'
```

Migrations run on start. Roll back by restoring `app.old` and rebuilding; a schema rollback needs a database backup taken before the update.
