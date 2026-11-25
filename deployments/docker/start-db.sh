#!/bin/sh
set -eu
# One persistent app password, generated before postgres drops privileges.
umask 077
if [ ! -s /run/brightflow/db-password ]; then
  if [ -s "$PGDATA/PG_VERSION" ]; then
    echo "Restore the BrightFlow database password volume before starting PostgreSQL." >&2
    exit 1
  fi
  head -c 32 /dev/urandom | base64 > /run/brightflow/db-password.new
  chown 65532:postgres /run/brightflow/db-password.new
  chmod 0440 /run/brightflow/db-password.new
  mv /run/brightflow/db-password.new /run/brightflow/db-password
fi
# The application connects as the restricted database owner.
export POSTGRES_PASSWORD="$(head -c 32 /dev/urandom | base64)"
exec docker-entrypoint.sh postgres
