#!/bin/sh
# Restore a dump written by backup-db.sh into a Compose installation.
#
#   scripts/restore-db.sh backups/brightflow-20261128T030000Z.dump --yes
#
# Run from the directory that holds the installation's .env. The application
# container is stopped during the restore and started again afterwards. The
# restore runs in one transaction: on any error the database is unchanged.
# The installation must use the credential key the dump was taken with.
#
# BRIGHTFLOW_BACKUP_LOCAL=1 restores into PGHOST/PGUSER directly and does not
# stop or start containers (used to verify the script).
set -eu

file=${1:-}
if [ -z "$file" ] || [ ! -f "$file" ]; then
  echo "usage: $0 <dump file> --yes" >&2
  exit 2
fi
if [ "${2:-}" != "--yes" ]; then
  echo "This replaces the BrightFlow database with $file. Run again with --yes to continue." >&2
  exit 2
fi

pg() {
  if [ -n "${BRIGHTFLOW_BACKUP_LOCAL:-}" ]; then
    "$@"
  else
    docker compose exec -T postgres "$@"
  fi
}
user=${PGUSER:-postgres}

pg pg_restore --list < "$file" > /dev/null
if [ -z "${BRIGHTFLOW_BACKUP_LOCAL:-}" ]; then
  docker compose stop brightflow
  trap 'docker compose start brightflow' EXIT
fi
pg pg_restore -U "$user" -d brightflow --clean --if-exists --single-transaction --exit-on-error < "$file"
echo "Restored $file"
