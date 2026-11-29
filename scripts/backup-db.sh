#!/bin/sh
# Back up the BrightFlow database of a Compose installation.
#
# Run from the directory that holds the installation's .env (for example
# ~/services/brightflow on the Raspberry Pi). Writes a pg_dump custom-format file
# to $BRIGHTFLOW_BACKUP_DIR (default ./backups), checks that pg_restore can
# read it, and deletes dumps older than $BRIGHTFLOW_BACKUP_KEEP_DAYS (default 14).
#
# The dump contains connection secrets encrypted with the credential key, which
# is not in the dump. Keep the key (secrets/credential-key) backed up separately:
# without it the restored secrets cannot be read.
#
# BRIGHTFLOW_BACKUP_LOCAL=1 runs pg_dump against PGHOST/PGUSER directly instead
# of inside the Compose postgres service (used to verify the script).
set -eu

dir=${BRIGHTFLOW_BACKUP_DIR:-backups}
keep=${BRIGHTFLOW_BACKUP_KEEP_DAYS:-14}
case $keep in
  '' | *[!0-9]*) echo "BRIGHTFLOW_BACKUP_KEEP_DAYS must be a whole number of days" >&2; exit 2 ;;
esac

pg() {
  if [ -n "${BRIGHTFLOW_BACKUP_LOCAL:-}" ]; then
    "$@"
  else
    docker compose exec -T postgres "$@"
  fi
}
user=${PGUSER:-postgres}

umask 077
mkdir -p "$dir"
name="brightflow-$(date -u +%Y%m%dT%H%M%SZ).dump"
partial="$dir/.$name.partial"
trap 'rm -f "$partial"' EXIT
pg pg_dump -U "$user" -d brightflow --format=custom > "$partial"
# A dump that pg_restore cannot list is incomplete.
pg pg_restore --list < "$partial" > /dev/null
mv "$partial" "$dir/$name"
trap - EXIT
find "$dir" -maxdepth 1 -type f -name 'brightflow-*.dump' -mtime +"$keep" -exec rm -f {} +
echo "$dir/$name"
