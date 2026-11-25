#!/bin/sh
set -eu
export APP_PASSWORD="$(cat /run/brightflow/db-password)"
psql --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" --set ON_ERROR_STOP=1 <<'SQL'
\getenv app_password APP_PASSWORD
CREATE ROLE brightflow LOGIN PASSWORD :'app_password';
ALTER DATABASE brightflow OWNER TO brightflow;
REVOKE ALL ON DATABASE brightflow FROM PUBLIC;
SQL
