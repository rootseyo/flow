#!/bin/sh
# Run backup-db.sh and email the operator through Resend when it fails.
#
#   sh app/scripts/backup-and-alert.sh          run the backup (for cron)
#   sh app/scripts/backup-and-alert.sh --test   send a test email, no backup
#
# Run from the directory that holds the installation's .env, which supplies
#   BRIGHTFLOW_ALERT_EMAIL            the recipient; without it nothing is sent
#   BRIGHTFLOW_MAIL_FROM              the sender the application uses
#   BRIGHTFLOW_RESEND_API_KEY_PATH    the file with the Resend API key
# Variables in the environment take precedence.
#
# The email names the host, the time, the exit code and the newest dump. It
# leaves out the error output, which stays in the log. The exit code is that of
# the backup. It cannot report a host that is down: pull-backup.sh on another
# machine notices that no new dump arrives.
set -u

here=$(cd "$(dirname "$0")" && pwd)
dir=${BRIGHTFLOW_BACKUP_DIR:-backups}
limit=${BRIGHTFLOW_BACKUP_TIMEOUT:-1800} # seconds; a hanging dump is a failure

# Reads one value; .env is not a shell script (values hold spaces and <>).
setting() {
  eval "value=\${$1:-}"
  if [ -z "$value" ] && [ -f .env ]; then
    value=$(sed -n "s/^$1=//p" .env | tail -n 1 | tr -d '\r' | sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'\$/\1/")
  fi
  printf %s "$value"
}

# send <subject> <text>; both may hold only characters that JSON takes as they are.
send() {
  to=$(setting BRIGHTFLOW_ALERT_EMAIL)
  from=$(setting BRIGHTFLOW_MAIL_FROM)
  key_file=$(setting BRIGHTFLOW_RESEND_API_KEY_PATH)
  if [ -z "$to" ]; then echo "No alert sent: BRIGHTFLOW_ALERT_EMAIL is not set" >&2; return 1; fi
  if [ -z "$from" ] || [ ! -s "$key_file" ]; then
    echo "No alert sent: BRIGHTFLOW_MAIL_FROM or the Resend API key is missing" >&2; return 1
  fi
  case $to$from in
    *[\"\\]*) echo "No alert sent: quotes and backslashes are not supported in the addresses" >&2; return 1 ;;
  esac
  body=$(mktemp) || return 1
  printf '{"from":"%s","to":["%s"],"subject":"%s","text":"%s"}' "$from" "$to" "$1" "$2" > "$body"
  # The key goes through standard input, so that it is not in the process list.
  # The idempotency key keeps a retry from sending the email twice.
  # The loop replaces curl's --retry, which some versions give up on when the
  # response goes to /dev/null.
  id="brightflow-backup-$(date -u +%Y%m%dT%H%M%SZ)-$$"
  try=1
  while :; do
    status=$(printf 'header = "Authorization: Bearer %s"\n' "$(tr -d '\r\n' < "$key_file")" |
      curl -q -sS -K - -o /dev/null -w '%{http_code}' --max-time 20 \
        -H 'Content-Type: application/json' -H 'User-Agent: BrightFlow' -H "Idempotency-Key: $id" \
        --data-binary "@$body" "${BRIGHTFLOW_ALERT_ENDPOINT:-https://api.resend.com/emails}")
    case $status in
      '' | 000 | 408 | 429 | 5??) [ "$try" -lt 6 ] || break ;;
      *) break ;;
    esac
    try=$((try + 1))
    sleep "${BRIGHTFLOW_ALERT_RETRY_DELAY:-30}"
  done
  rm -f "$body"
  # Only the status: Resend's message can repeat the recipient.
  case $status in
    2??) echo "Alert sent" ;;
    *) echo "Alert not sent: Resend answered with status ${status:-none}" >&2; return 1 ;;
  esac
}

host=$(uname -n | tr -cd 'A-Za-z0-9.-')
now=$(date -u '+%Y-%m-%d %H:%M UTC')

case ${1:-} in
  '') ;;
  --test)
    send "[BrightFlow] Backup alert test" "This is a test from $host at $now. Failed database backups are reported to this address."
    exit
    ;;
  *) echo "usage: $0 [--test]" >&2; exit 2 ;;
esac

if command -v timeout >/dev/null 2>&1; then
  timeout -k 60 "$limit" sh "$here/backup-db.sh"
else
  sh "$here/backup-db.sh"
fi
code=$?
[ "$code" -eq 0 ] && exit 0

echo "$now backup failed with exit code $code" >&2
newest=$(ls "$dir" 2>/dev/null | grep -E '^brightflow-[0-9]{8}T[0-9]{6}Z\.dump$' | sort | tail -n 1)
send "[BrightFlow] Database backup failed on $host" \
  "The database backup on $host failed at $now (exit code $code).\\n\\nNewest backup: ${newest:-none}\\n\\nSee backup.log in the backup directory for the error. The next run is as scheduled; to run it now, use scripts/backup-and-alert.sh."
exit "$code"
