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
BRIGHTFLOW_PORT=18080
BRIGHTFLOW_WORKERS=4
BRIGHTFLOW_SECURE_COOKIE=false
BRIGHTFLOW_CREDENTIAL_KEY_PATH=/home/<user>/work/brightflow/secrets/credential-key
```

The key file is mode 0644 so the container user (65532) can read the bind-mounted secret; the 0700 directory keeps other host users out. Losing the key makes stored Jira secrets unreadable: back it up together with the `brightflow_database` and `brightflow_credentials` volumes.

The application listens on `127.0.0.1:18080` only. 8080, 8081 and 8090 are used or referenced by other services: check `grep -rhoE "127\.0\.0\.1:[0-9]+" /etc/nginx` before choosing a port, because a port that nginx already proxies to is exposed as soon as BrightFlow listens on it. Open it through an SSH tunnel:

```
ssh -L 18080:127.0.0.1:18080 pi-local-server   # then browse http://localhost:18080
```

## Public access

`https://app.brightnetworks.kr` reaches BrightFlow through the existing Cloudflare proxy (TLS at the edge) and the Pi's nginx HTTP origin. The server block lives in `/etc/nginx/sites-available/default`; the previous BrightRelay/memo block is kept in `default.bak-20261125-brightflow-app`. Because browsers see HTTPS, `.env` sets `BRIGHTFLOW_SECURE_COOKIE=true` (browsers also accept secure cookies on `http://localhost` through the tunnel).

- nginx denies every method except GET on `/api/v1/setup`, so the first administrator can only be created through the SSH tunnel. After setup the endpoint returns 409 regardless.
- `proxy_buffering off` and a 300 s read timeout keep execution Server-Sent Events flowing.
- Known limitation: login throttling is keyed by the connecting address, which is nginx (127.0.0.1) for all public users. Trusted-proxy client addresses (Cloudflare `CF-Connecting-IP` via nginx `real_ip`) are a follow-up.

Change nginx with a dated backup, `sudo nginx -t`, then `sudo nginx -s reload`.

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

## Hosted operation (Bright SSO and the admin console)

`app.brightnetworks.kr` runs in hosted mode (ADR 0014). In addition to the layout above:

```
~/work/brightflow/secrets/operator-token   # 0644 in the 0700 directory; 48 random bytes, base64
```

`.env` additions:

```
COMPOSE_FILE=app/docker-compose.yml:app/deployments/docker/compose.jira.yml:app/deployments/docker/compose.hosted.yml
BRIGHTFLOW_SSO_ISSUER=https://admin.brightnetworks.kr
BRIGHTFLOW_SSO_CLIENT_ID=brightflow
BRIGHTFLOW_SSO_REDIRECT_URI=https://app.brightnetworks.kr/api/auth/sso/callback
BRIGHTFLOW_SSO_TERMS_VERSION=<version registered in /admin/sso>
BRIGHTFLOW_SSO_PRIVACY_VERSION=<version registered in /admin/sso>
BRIGHTFLOW_DEFAULT_TIMEZONE=Asia/Seoul
BRIGHTFLOW_OPERATOR_TOKEN_PATH=/home/<user>/work/brightflow/secrets/operator-token
BRIGHTFLOW_OPERATOR_PORT=18081
```

The operator API listens on `127.0.0.1:18081` only. No nginx block may proxy to it. The admin console on the same Pi reads `BRIGHTFLOW_OPERATOR_URL=http://127.0.0.1:18081` and `BRIGHTFLOW_OPERATOR_TOKEN=<same token>` from its ignored `.env.brightflow` (0600).

Activation order:

1. Publish BrightFlow's terms of service and privacy policy. Register the `brightflow` client in admin `/admin/sso` with the callback above, the policy URLs and their versions, and enable it.
2. Set the same versions in `.env`, then run `docker compose up -d`.
3. Check sign-up in a browser, then open admin `/admin/brightflow`.

Changing a policy version in `/admin/sso` requires the same change in `.env`. Otherwise sign-ins fail with `consent_outdated`.
