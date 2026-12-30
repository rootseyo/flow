#!/bin/bash
# Keep encrypted off-host copies of the BrightFlow database backups on a Mac.
#
#   pull-backup.sh setup                    create the key pair (once)
#   pull-backup.sh                          copy new backups, delete expired copies
#   pull-backup.sh decrypt <file> <output>  decrypt a copy for restore-db.sh
#
# The server encrypts each dump with the public certificate, so no plain dump
# is written to this Mac. Every copy is decrypted in memory and compared with
# the SHA-256 of the original before it is kept. Nothing is changed or deleted
# on the server. A notification appears when the newest copy is too old.
#
# The private key is in the login keychain ("BrightFlow backup key"). Keep a
# second copy of it, and of the server's secrets/credential-key, in a password
# manager: without the first the copies cannot be read, without the second the
# connection secrets in them cannot be.
#
# Needs OpenSSL 3 or later on both sides. See docs/deployment/raspberry-pi.md.
set -uo pipefail
umask 077

HOST=${BRIGHTFLOW_BACKUP_HOST:-pi-local-server}
REMOTE=${BRIGHTFLOW_BACKUP_REMOTE_DIR:-services/brightflow/backups}
DEST=${BRIGHTFLOW_BACKUP_DEST:-$HOME/Backups/brightflow}
CONFIG=${BRIGHTFLOW_BACKUP_CONFIG:-$HOME/Library/Application Support/brightflow-backup}
OPENSSL=${BRIGHTFLOW_BACKUP_OPENSSL:-/opt/homebrew/bin/openssl}
KEEP_DAYS=${BRIGHTFLOW_BACKUP_KEEP_DAYS:-14} # the privacy policies promise at most 15 days
WARN_HOURS=${BRIGHTFLOW_BACKUP_WARN_HOURS:-48}
SSH=${BRIGHTFLOW_BACKUP_SSH:-/usr/bin/ssh}            # replaced by the test
KEY_FILE=${BRIGHTFLOW_BACKUP_KEY_FILE:-}              # replaces the keychain in the test
NOTIFY=${BRIGHTFLOW_BACKUP_NOTIFY:-/usr/bin/osascript} # replaced by the test
CERT="$CONFIG/backup-cert.pem"
SERVICE="BrightFlow backup key"
DUMP='brightflow-[0-9]{8}T[0-9]{6}Z\.dump'

for value in "$KEEP_DAYS" "$WARN_HOURS"; do
  [[ "$value" =~ ^[1-9][0-9]*$ ]] || { echo "keep days and warn hours must be whole numbers above 0" >&2; exit 2; }
done

log() { echo "$(date '+%Y-%m-%d %H:%M:%S') $*"; }
remote() { "$SSH" -T -o BatchMode=yes -o ConnectTimeout=20 -o ServerAliveInterval=15 "$HOST" "$@"; }

# The private key as base64 PKCS#8 DER.
stored_key() {
  if [ -n "$KEY_FILE" ]; then cat "$KEY_FILE"; else /usr/bin/security find-generic-password -s "$SERVICE" -w; fi
}
private_key() { stored_key | "$OPENSSL" base64 -d -A | "$OPENSSL" pkey -inform DER; }
decrypt() { "$OPENSSL" cms -decrypt -binary -inform DER -in "$1" -recip "$CERT" -inkey <(private_key 2>/dev/null); }
copies() { ls -1 "$DEST" | grep -E "^$DUMP\.cms$" | sort; }

setup() {
  if [ -e "$CERT" ] || stored_key >/dev/null 2>&1; then
    echo "A backup key already exists; copies made with it would become unreadable. Nothing changed." >&2
    return 1
  fi
  mkdir -p "$CONFIG" && chmod 700 "$CONFIG" || return 1
  local key
  key=$("$OPENSSL" genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -outform DER 2>/dev/null | "$OPENSSL" base64 -A)
  [ -n "$key" ] || { echo "Could not create a key" >&2; return 1; }
  if [ -n "$KEY_FILE" ]; then
    printf %s "$key" > "$KEY_FILE" || return 1
  else
    # On standard input, so that the key is not in the process list.
    printf 'add-generic-password -a brightflow -s "%s" -w "%s"\n' "$SERVICE" "$key" | /usr/bin/security -i >/dev/null || return 1
  fi
  [ "$(stored_key)" = "$key" ] || { echo "The key was not stored correctly" >&2; return 1; }
  "$OPENSSL" req -x509 -new -key <(private_key) -subj "/CN=BrightFlow backup" -days 36500 -out "$CERT" || return 1
  echo "Created the key and $CERT"
}

prune() {
  local cutoff name
  cutoff="brightflow-$(date -u -v-"${KEEP_DAYS}"d +%Y%m%dT%H%M%SZ).dump"
  while read -r name; do
    if [[ -n "$name" && "$name" < "$cutoff" ]]; then rm -f "$DEST/$name" && log "deleted expired $name"; fi
  done <<< "$(copies)"
}

pull() {
  local list sum name cutoff got
  cutoff="brightflow-$(date -u -v-"${KEEP_DAYS}"d +%Y%m%dT%H%M%SZ).dump"
  list=$(remote "cd '$REMOTE' && sha256sum brightflow-*.dump" 2>&1 < /dev/null) || { log "server or backups not reachable: $(tail -1 <<< "$list")"; return 1; }
  part="$DEST/.partial.$$"
  trap 'rm -f "$part"' EXIT
  while read -r sum name; do
    [[ "$sum" =~ ^[0-9a-f]{64}$ && "$name" =~ ^$DUMP$ ]] || continue
    [[ "$name" < "$cutoff" || -f "$DEST/$name.cms" ]] && continue
    if ! remote "openssl cms -encrypt -binary -aes-256-gcm -outform DER -in '$REMOTE/$name' -recip /dev/stdin -keyopt rsa_padding_mode:oaep -keyopt rsa_oaep_md:sha256" < "$CERT" > "$part"; then
      log "copy failed: $name"; return 1
    fi
    got=$(decrypt "$part" 2>/dev/null | /usr/bin/shasum -a 256 | cut -d' ' -f1)
    if [ "$got" != "$sum" ]; then log "copy cannot be decrypted or is damaged: $name"; return 1; fi
    mv "$part" "$DEST/$name.cms" && log "copied $name" || return 1
  done <<< "$list"
}

warn_if_old() {
  local newest limit title text
  newest=$(copies | tail -1)
  limit="brightflow-$(date -u -v-"${WARN_HOURS}"H +%Y%m%dT%H%M%SZ).dump"
  [[ -n "$newest" && ! "$newest" < "$limit" ]] && return
  log "no copy from the last $WARN_HOURS hours; newest: ${newest:-none}"
  [ "$(cat "$DEST/.warned" 2>/dev/null)" = "$(date +%F)" ] && return # once a day
  case $(defaults read -g AppleLocale 2>/dev/null) in
    ko*) title="BrightFlow 백업"; text="최근 ${WARN_HOURS}시간 안에 만든 DB 백업이 이 Mac에 없습니다." ;;
    *) title="BrightFlow backup"; text="This Mac has no database backup from the last $WARN_HOURS hours." ;;
  esac
  "$NOTIFY" -e "display notification \"$text\" with title \"$title\"" >/dev/null 2>&1 && date +%F > "$DEST/.warned"
}

case ${1:-pull} in
  setup) setup ;;
  decrypt)
    [ $# -eq 3 ] && [ -f "$2" ] || { echo "usage: $0 decrypt <file.dump.cms> <output>" >&2; exit 2; }
    [ -e "$3" ] && { echo "$3 already exists" >&2; exit 2; }
    decrypt "$2" > "$3" || { rm -f "$3"; echo "Could not decrypt $2" >&2; exit 1; }
    ;;
  pull)
    [ -f "$CERT" ] || { log "no backup key; run: $0 setup"; exit 1; }
    mkdir -p "$DEST" && chmod 700 "$DEST" || exit 1
    pull; status=$?
    prune # also when the server is away, to keep the promised retention
    warn_if_old
    exit $status
    ;;
  *) echo "usage: $0 [setup | decrypt <file> <output>]" >&2; exit 2 ;;
esac
