# MVP deployment on a Raspberry Pi

The MVP runs on a single Raspberry Pi (Debian 13, arm64, Docker 26 with Compose 2.26) next to other services. The image is built on the Pi from the committed source.

## Layout

```
~/services/brightflow/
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
BRIGHTFLOW_CREDENTIAL_KEY_PATH=/home/<user>/services/brightflow/secrets/credential-key
```

The key file is mode 0644 so the container user (65532) can read the bind-mounted secret; the 0700 directory keeps other host users out. Losing the key makes stored Jira secrets unreadable: back it up together with the `brightflow_database` and `brightflow_credentials` volumes.

The application listens on `127.0.0.1:18080` only. 8080, 8081 and 8090 are used or referenced by other services: check `grep -rhoE "127\.0\.0\.1:[0-9]+" /etc/nginx` before choosing a port, because a port that nginx already proxies to is exposed as soon as BrightFlow listens on it. Open it through an SSH tunnel:

```
ssh -L 18080:127.0.0.1:18080 pi-local-server   # then browse http://localhost:18080
```

## Public access

`https://app.brightnetworks.kr` reaches BrightFlow through the existing Cloudflare proxy (TLS at the edge) and the Pi's nginx HTTP origin. The server block lives in `/etc/nginx/sites-available/default`; the previous BrightRelay/memo block is kept in `default.bak-20261125-brightflow-app`. Because browsers see HTTPS, `.env` sets `BRIGHTFLOW_SECURE_COOKIE=true` (browsers also accept secure cookies on `http://localhost` through the tunnel).

- nginx still denies non-GET requests to `/api/v1/setup`; the endpoint no longer exists (ADR 0015) and the rule can be removed.
- `proxy_buffering off` and a 300 s read timeout keep execution Server-Sent Events flowing.
- Client addresses for sign-in throttling: the app server block trusts `CF-Connecting-IP` only from Cloudflare's ranges (`set_real_ip_from …; real_ip_header CF-Connecting-IP;`, list from https://www.cloudflare.com/ips/ fetched 2026-11-29) and passes the result as `X-Real-IP`, which `.env` names in `BRIGHTFLOW_CLIENT_IP_HEADER`. Requests that bypass Cloudflare keep their own address, so the header cannot be forged. nginx reaches the container from the Docker network gateway, which `BRIGHTFLOW_TRUSTED_PROXIES` (Compose default `172.16.0.0/12,192.168.0.0/16`) trusts. Refresh the Cloudflare list when it changes; a missing range only makes those visitors share Cloudflare's address.

Change nginx with a dated backup, `sudo nginx -t`, then `sudo nginx -s reload`.

## First install

```
ssh pi-local-server 'mkdir -p ~/services/brightflow/app ~/services/brightflow/secrets && chmod 700 ~/services/brightflow/secrets'
git archive --format=tar HEAD | ssh pi-local-server 'tar -x -C ~/services/brightflow/app'
ssh pi-local-server 'cd ~/services/brightflow && (umask 077; head -c 32 /dev/urandom | base64 > secrets/credential-key) && chmod 644 secrets/credential-key'
# write .env as above, then:
ssh pi-local-server 'cd ~/services/brightflow && docker compose build && docker compose up -d'
```

Create internal accounts with `create-account` (see README); customers sign up themselves.

## Update

```
git archive --format=tar HEAD | ssh pi-local-server 'rm -rf ~/services/brightflow/app.new && mkdir ~/services/brightflow/app.new && tar -x -C ~/services/brightflow/app.new'
ssh pi-local-server 'cd ~/services/brightflow && rm -rf app.old && mv app app.old && mv app.new app && docker compose build && docker compose up -d'
```

Migrations run on start. Roll back by restoring `app.old` and rebuilding; a schema rollback needs a database backup taken before the update: run `sh app/scripts/backup-db.sh` first.

## Backups

`scripts/backup-db.sh` (ADR 0017) runs from `~/services/brightflow`, dumps the database through the `postgres` service into `backups/` (0600, custom format), checks the dump with `pg_restore --list` and deletes dumps older than 14 days (`BRIGHTFLOW_BACKUP_KEEP_DAYS`). It runs daily at 03:30 from the user's crontab (installed 2026-12-27); check `backups/backup.log` for the last run:

```
30 3 * * * cd $HOME/services/brightflow && sh app/scripts/backup-db.sh >> backups/backup.log 2>&1
```

Restore stops the application, replaces the database in one transaction and starts it again:

```
cd ~/services/brightflow && sh app/scripts/restore-db.sh backups/brightflow-<timestamp>.dump --yes
```

- The dump holds connection secrets encrypted with `secrets/credential-key`, which is not in the dump. Keep a copy of the key apart from the dumps; a restore needs the same key.
- A fresh installation restores into an empty database after the first start (the app role is created then); the `brightflow_credentials` volume and its database password are regenerated and need no restore.

### Email when a backup fails

`scripts/backup-and-alert.sh` runs `backup-db.sh` and emails the operator through Resend if it fails or takes longer than 30 minutes (`BRIGHTFLOW_BACKUP_TIMEOUT`, in seconds). It uses the application's `BRIGHTFLOW_MAIL_FROM` and `BRIGHTFLOW_RESEND_API_KEY_PATH`. The email holds the host name, time, exit code and newest dump; the error stays in `backups/backup.log`. To install it after deploying the script:

1. Add `BRIGHTFLOW_ALERT_EMAIL=<recipient>` to `.env`. Resend receives this address.
2. Run `sh app/scripts/backup-and-alert.sh --test` in `~/services/brightflow` and check that the email arrives.
3. Change the crontab line to:

```
30 3 * * * cd $HOME/services/brightflow && sh app/scripts/backup-and-alert.sh >> backups/backup.log 2>&1
```

### Encrypted copies on a Mac

`scripts/pull-backup.sh` copies the dumps to `~/Backups/brightflow` on the owner's Mac. The Pi encrypts them, the Mac decrypts each one in memory and compares its SHA-256 before keeping it, and copies older than 14 days are deleted. The LaunchAgent `kr.brightnetworks.brightflow-backup` runs it hourly at :40 (after waking if the Mac slept) and a notification appears when the newest copy is older than 48 hours. It connects over the LAN only: an expired Cloudflare Access login cannot be answered unattended.

Installed 2026-12-31 in `~/Library/Application Support/brightflow-backup/` (`pull-backup.sh`, `backup-cert.pem`, `pull.log`). The installed script is a copy: repeat the `install` after changing it.

```
D="$HOME/Library/Application Support/brightflow-backup"
mkdir -p "$D" && install -m 700 scripts/pull-backup.sh "$D/pull-backup.sh"
"$D/pull-backup.sh" setup                               # once: key in the keychain, certificate in $D
"$D/pull-backup.sh"                                     # copy now
BRIGHTFLOW_BACKUP_HOST=pi-server "$D/pull-backup.sh"    # copy now from outside the LAN
```

The private key is the keychain item "BrightFlow backup key". Keep it and the Pi's `secrets/credential-key` in a password manager; if the Mac is lost, the key on it is lost too. To read a copy on another machine, save the key as `key.b64` and use OpenSSL 3 or later:

```
openssl base64 -d -A -in key.b64 | openssl pkey -inform DER -out key.pem
openssl cms -decrypt -binary -inform DER -in <copy>.dump.cms -inkey key.pem -out <copy>.dump
```

To restore from a copy on this Mac: `"$D/pull-backup.sh" decrypt <copy>.dump.cms <copy>.dump`, copy the dump to the server and run `restore-db.sh`. Delete the decrypted files afterwards. During an outage of many days, move one copy out of `~/Backups/brightflow` before it expires.

## Usage limits

`compose.hosted.yml` limits every workspace to 20 connections, 20 active workflows and 10,000 executions per month (ADR 0017). Change them in `.env` with `BRIGHTFLOW_LIMIT_CONNECTIONS`, `BRIGHTFLOW_LIMIT_ACTIVE_WORKFLOWS` and `BRIGHTFLOW_LIMIT_MONTHLY_EXECUTIONS` (0 = unlimited), then `docker compose up -d`. The startup log line `Usage limits` shows the values in effect.

## Hosted operation (accounts and the admin console)

`app.brightnetworks.kr` runs as a SaaS (ADR 0015). In addition to the layout above:

```
~/services/brightflow/secrets/operator-token         # 0644 in the 0700 directory; 48 random bytes
~/services/brightflow/secrets/smtp-password          # empty if the relay needs none
~/services/brightflow/secrets/resend-api-key         # 0644 like the others; empty while Resend is off
~/services/brightflow/secrets/google-client-secret   # empty while Google sign-in is off
```

`.env` additions:

```
COMPOSE_FILE=app/docker-compose.yml:app/deployments/docker/compose.jira.yml:app/deployments/docker/compose.hosted.yml
BRIGHTFLOW_PUBLIC_URL=https://app.brightnetworks.kr
BRIGHTFLOW_DEFAULT_TIMEZONE=Asia/Seoul
BRIGHTFLOW_CLIENT_IP_HEADER=X-Real-IP
BRIGHTFLOW_OPERATOR_TOKEN_PATH=/home/<user>/services/brightflow/secrets/operator-token
BRIGHTFLOW_OPERATOR_PORT=18081
BRIGHTFLOW_SMTP_PASSWORD_PATH=/home/<user>/services/brightflow/secrets/smtp-password
BRIGHTFLOW_RESEND_API_KEY_PATH=/home/<user>/services/brightflow/secrets/resend-api-key
BRIGHTFLOW_GOOGLE_CLIENT_SECRET_PATH=/home/<user>/services/brightflow/secrets/google-client-secret
# Set when available; sign-up stays closed until the policies and email (Resend or SMTP) or Google are configured.
# BRIGHTFLOW_MAIL_PROVIDER=resend / BRIGHTFLOW_MAIL_FROM
# BRIGHTFLOW_TERMS_URL / BRIGHTFLOW_PRIVACY_URL / BRIGHTFLOW_TERMS_VERSION / BRIGHTFLOW_PRIVACY_VERSION
# BRIGHTFLOW_SMTP_HOST / BRIGHTFLOW_SMTP_PORT / BRIGHTFLOW_SMTP_USERNAME / BRIGHTFLOW_MAIL_FROM
# BRIGHTFLOW_GOOGLE_CLIENT_ID
```

Email goes through the Resend API. In Resend, verify the sending domain (add the SPF and DKIM records it lists to the Cloudflare DNS zone) and create an API key with sending access for that domain only. Write the key on the Pi without passing it through a shell history or chat: `(umask 022; cat > secrets/resend-api-key)`, paste, Ctrl-D. Then set `BRIGHTFLOW_MAIL_PROVIDER=resend` and `BRIGHTFLOW_MAIL_FROM=BrightFlow <noreply@brightnetworks.kr>` in `.env` and run `docker compose up -d`; the `Accounts` startup log line shows `email=true` once sign-up is also open, and a password reset for an existing account is a quick delivery check. Failed deliveries are logged as `Account email failed` with Resend's error name only.

Google sign-in needs an OAuth client (type "Web application") in Google Cloud Console with the authorized redirect URI `https://app.brightnetworks.kr/api/auth/google/callback` and the consent screen published. Put its secret in `secrets/google-client-secret`.

Gmail connections (ADR 0016) reuse the same Google client and stay off until `BRIGHTFLOW_GMAIL_CONNECTOR=enabled` is set in `.env`. Before setting it: add the `https://www.googleapis.com/auth/gmail.send` scope to the OAuth consent screen, add `https://app.brightnetworks.kr/api/connections/oauth/callback` as an authorized redirect URI, and add Gmail to the privacy policy. Until Google verifies the app, users see an unverified-app warning. Jira Data Center connections use the same callback URL, which customers register in their incoming application link.

The operator API listens on `127.0.0.1:18081` only. No nginx block may proxy to it. The admin console on the same Pi reads `BRIGHTFLOW_OPERATOR_URL` and `BRIGHTFLOW_OPERATOR_TOKEN` from its ignored `.env.brightflow` (0600).

Opening sign-up:

1. Finalise the terms of service and privacy policy. The app serves them at `/terms` and `/privacy` from `web/public/terms.html` and `privacy.html`; edit `docs/legal/*.ko.md` and regenerate them with `python3 scripts/render-legal.py`, then set `BRIGHTFLOW_TERMS_URL=https://app.brightnetworks.kr/terms`, `BRIGHTFLOW_PRIVACY_URL=https://app.brightnetworks.kr/privacy` and the two versions.
2. Configure email (Resend, below) and/or Google.
3. Run `docker compose up -d`.
4. Sign up in a browser: confirm the email link, reset the password and sign in with Google.

### Jira Cloud app authorization

Register BrightFlow's OAuth 2.0 (3LO) app in the Atlassian developer console and enable sharing for the intended users. Configure the Jira scopes `read:jira-user`, `read:jira-work` and `write:jira-work`. Register `https://app.brightnetworks.kr/api/connections/oauth/callback` as the callback URL, or use the configured `BRIGHTFLOW_PUBLIC_URL` with the same callback path for another deployment. The consent request also asks for `offline_access` to refresh credentials for polling.

For the app's distribution settings, use `https://app.brightnetworks.kr/atlassian/privacy` as the privacy policy and `https://app.brightnetworks.kr/atlassian/terms` as the terms of service. Their sources are `docs/legal/atlassian-*.md`; edit both languages, raise the version, and regenerate the pages with `python3 scripts/render-legal.py`.

Set `BRIGHTFLOW_ATLASSIAN_CLIENT_ID` and `BRIGHTFLOW_ATLASSIAN_CLIENT_SECRET_FILE` for the application and any roles that run Jira jobs. For Docker Compose, mount the secret file read-only at that container path using a local Compose override. See [Atlassian's OAuth 3LO documentation](https://developer.atlassian.com/cloud/jira/platform/oauth-2-3lo-apps/).

With the app configured, the worker reports stored Atlassian accounts and erases personal data when Atlassian asks for it (ADR 0033). Set `BRIGHTFLOW_ATLASSIAN_REPORT_CONNECTION` to the ID of a Jira Cloud connection authorized by the app owner's Atlassian account; without it any Jira Cloud connection signs the reports. A failed `privacy.report` job or the log line "cannot be reported" means that reports are not arriving.

Administrators start from Connections → Jira Cloud → Connect on Atlassian. BrightFlow names the connection after the granted site. If Atlassian returns several Jira sites, the administrator chooses which one to connect after returning to BrightFlow.
