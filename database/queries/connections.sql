-- name: ListConnections :many
SELECT * FROM connections WHERE workspace_id = $1
AND id > sqlc.arg(after_id)::uuid ORDER BY id LIMIT 51;

-- name: GetConnection :one
SELECT * FROM connections WHERE workspace_id = $1 AND id = $2;

-- name: GetConnectionSecret :one
SELECT c.*, s.key_version, s.ciphertext
FROM connections c JOIN credentials s ON s.connection_id = c.id
WHERE c.workspace_id = $1 AND c.id = $2;

-- name: CreateConnection :one
INSERT INTO connections(id, workspace_id, name, auth_type, site, cloud_id, email, client_id, event_mode, connector)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING *;

-- name: UpdateConnection :one
UPDATE connections SET name=$3, auth_type=$4, site=$5, cloud_id=$6, email=$7, client_id=$9, event_mode=$10,
    revision=revision+1, updated_at=now(),
    status=CASE WHEN sqlc.arg(credentials_changed)::boolean THEN 'CONFIGURATION_REQUIRED' ELSE status END
WHERE workspace_id=$1 AND id=$2 AND revision=$8 RETURNING *;

-- name: DeleteConnection :execrows
DELETE FROM connections WHERE workspace_id=$1 AND id=$2 AND revision=$3;

-- name: PutCredential :exec
INSERT INTO credentials(connection_id, key_version, ciphertext) VALUES ($1,$2,$3)
ON CONFLICT(connection_id) DO UPDATE SET key_version=EXCLUDED.key_version,ciphertext=EXCLUDED.ciphertext;

-- name: AuditResource :exec
INSERT INTO audit_logs(workspace_id, actor_id, action, resource_id) VALUES ($1,$2,$3,$4);

-- name: GetConnectionMetadata :one
SELECT m.value FROM connection_metadata m JOIN connections c ON c.id=m.connection_id
WHERE c.workspace_id=$1 AND c.id=$2 AND c.revision=$3
AND m.resource=$4 AND m.cache_key='' AND m.refreshed_at>now()-interval '5 minutes';

-- name: PutConnectionMetadata :exec
INSERT INTO connection_metadata(connection_id, resource, cache_key, value)
SELECT c.id, sqlc.arg(resource)::text, '', sqlc.arg(value)::jsonb
FROM connections c WHERE c.workspace_id=$1 AND c.id=$2 AND c.revision=$3 FOR NO KEY UPDATE
ON CONFLICT(connection_id, resource, cache_key)
DO UPDATE SET value=EXCLUDED.value,refreshed_at=now();

-- name: ClearConnectionMetadata :exec
DELETE FROM connection_metadata WHERE connection_id=$1;

-- name: GetConnectionByID :one
SELECT c.*, s.key_version, s.ciphertext
FROM connections c JOIN credentials s ON s.connection_id = c.id WHERE c.id = $1;

-- name: ListConnectionOptions :many
SELECT id, name, connector, auth_type, status,
    (connector = 'jira' AND auth_type = 'oauth_authorization_code' AND client_id <> '') AS data_center
FROM connections WHERE workspace_id = $1 ORDER BY name LIMIT 200;

-- name: RecordConnectionTest :exec
UPDATE connections
SET status = sqlc.arg(status)::text, last_tested_at = now(), last_error = sqlc.arg(last_error)::text,
    last_success_at = CASE WHEN sqlc.arg(status)::text = 'CONNECTED' THEN now() ELSE last_success_at END,
    account_time_zone = CASE WHEN sqlc.arg(account_time_zone)::text <> '' THEN sqlc.arg(account_time_zone)::text ELSE account_time_zone END
WHERE id = $1;

-- name: RecordConnectionOutcome :exec
UPDATE connections
SET status = CASE WHEN sqlc.arg(status)::text = 'CONNECTED' AND rate_limited_until > now() THEN status ELSE sqlc.arg(status)::text END,
    last_error = sqlc.arg(last_error)::text,
    last_success_at = CASE WHEN sqlc.arg(status)::text = 'CONNECTED' THEN now() ELSE last_success_at END,
    -- A request that was already in flight must not lift an active pause.
    rate_limit_reason = CASE WHEN sqlc.narg(rate_limited_until)::timestamptz IS NOT NULL THEN sqlc.arg(rate_limit_reason)::text
        WHEN rate_limited_until > now() THEN rate_limit_reason ELSE '' END,
    rate_limited_until = CASE WHEN sqlc.narg(rate_limited_until)::timestamptz IS NOT NULL THEN sqlc.narg(rate_limited_until)::timestamptz
        WHEN rate_limited_until > now() THEN rate_limited_until END
WHERE id = $1;

-- name: MarkNearLimit :exec
UPDATE connections SET near_limit_at = now() WHERE id = $1;

-- name: LockOAuthToken :one
INSERT INTO oauth_tokens (connection_id) VALUES ($1)
ON CONFLICT (connection_id) DO UPDATE SET connection_id = EXCLUDED.connection_id
RETURNING *;

-- name: StoreOAuthToken :exec
UPDATE oauth_tokens SET key_version = $2, ciphertext = $3, scope = $4, expires_at = $5, obtained_at = now()
WHERE connection_id = $1;

-- name: ClearOAuthToken :exec
UPDATE oauth_tokens SET ciphertext = NULL, expires_at = 'epoch' WHERE connection_id = $1;

-- name: RecordAPIRequest :exec
INSERT INTO api_request_metrics (connection_id, bucket, kind, requests, failures, rate_limited, total_ms)
VALUES ($1, date_trunc('hour', now()), $2, 1, $3, $4, $5)
ON CONFLICT (connection_id, bucket, kind) DO UPDATE SET
    requests = api_request_metrics.requests + 1,
    failures = api_request_metrics.failures + EXCLUDED.failures,
    rate_limited = api_request_metrics.rate_limited + EXCLUDED.rate_limited,
    total_ms = api_request_metrics.total_ms + EXCLUDED.total_ms;

-- name: APIUsage :many
SELECT m.connection_id, c.name AS connection_name, c.connector, m.kind,
    sum(m.requests)::bigint AS requests, sum(m.failures)::bigint AS failures,
    sum(m.rate_limited)::bigint AS rate_limited, sum(m.total_ms)::bigint AS total_ms
FROM api_request_metrics m JOIN connections c ON c.id = m.connection_id
WHERE c.workspace_id = $1 AND m.bucket >= now() - make_interval(hours => sqlc.arg(hours)::int)
GROUP BY m.connection_id, c.name, c.connector, m.kind ORDER BY c.name, m.kind;

-- name: GetCredential :one
SELECT key_version, ciphertext FROM credentials WHERE connection_id = $1;

-- name: CreateConnectionAuthorization :exec
INSERT INTO connection_authorizations (state_hash, binding_hash, connection_id, user_id, verifier, expires_at)
VALUES ($1, $2, $3, $4, $5, now() + interval '10 minutes');

-- name: DeleteExpiredConnectionAuthorizations :exec
DELETE FROM connection_authorizations WHERE expires_at < now();

-- name: TakeConnectionAuthorization :one
DELETE FROM connection_authorizations
WHERE state_hash = $1 AND binding_hash = $2 AND expires_at > now()
RETURNING connection_id, user_id, verifier;

-- name: MarkConnectionAuthorized :exec
UPDATE connections
SET email = CASE WHEN connector = 'gmail' THEN sqlc.arg(email)::text ELSE email END,
    status = 'CONNECTED', last_error = '', last_tested_at = now(), last_success_at = now(), updated_at = now()
WHERE id = $1;
