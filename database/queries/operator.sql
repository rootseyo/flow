-- Queries for the operator API used by the Bright admin console. They span
-- every workspace and never return secrets.

-- name: OperatorOverview :one
SELECT
    (SELECT count(*) FROM workspaces)::int AS workspaces,
    (SELECT count(*) FROM workspaces WHERE suspended_at IS NOT NULL)::int AS suspended_workspaces,
    (SELECT count(*) FROM users WHERE deleted_at IS NULL)::int AS users,
    (SELECT count(*) FROM users WHERE disabled_at IS NOT NULL AND deleted_at IS NULL)::int AS disabled_users,
    (SELECT count(*) FROM user_identities WHERE provider = 'google')::int AS google_users,
    (SELECT count(*) FROM users WHERE email_verified_at IS NULL AND deleted_at IS NULL)::int AS unverified_users,
    (SELECT count(*) FROM users WHERE last_login_at > sqlc.arg(active_since)::timestamptz)::int AS active_users,
    (SELECT count(*) FROM workflows)::int AS workflows,
    ((SELECT count(*) FROM polling_subscriptions) + (SELECT count(*) FROM schedule_subscriptions)
     + (SELECT count(*) FROM webhook_subscriptions))::int AS active_triggers;

-- name: OperatorSignupsDaily :many
SELECT to_char(created_at AT TIME ZONE sqlc.arg(zone)::text, 'YYYY-MM-DD')::text AS day, count(*)::int AS signups
FROM workspaces WHERE created_at >= sqlc.arg(since)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: OperatorExecutionCounts :many
SELECT status, count(*)::int AS executions FROM workflow_executions
WHERE created_at > sqlc.arg(since)::timestamptz
  AND (sqlc.narg(workspace_id)::uuid IS NULL OR workspace_id = sqlc.narg(workspace_id)::uuid)
GROUP BY status;

-- name: OperatorListWorkspaces :many
SELECT w.id, w.name, w.created_at, w.created_via, w.suspended_at, w.suspended_reason,
    coalesce((SELECT u.email FROM workspace_members m JOIN users u ON u.id = m.user_id
        WHERE m.workspace_id = w.id AND m.role = 'Administrator' ORDER BY u.created_at, u.id LIMIT 1), '')::text AS owner_email,
    (SELECT count(*) FROM workspace_members m WHERE m.workspace_id = w.id)::int AS members,
    (SELECT count(*) FROM workflows f WHERE f.workspace_id = w.id)::int AS workflows,
    (SELECT count(*) FROM workflow_executions x WHERE x.workspace_id = w.id AND x.created_at > sqlc.arg(since)::timestamptz)::int AS executions,
    (SELECT count(*) FROM workflow_executions x WHERE x.workspace_id = w.id AND x.status = 'failed' AND x.created_at > sqlc.arg(since)::timestamptz)::int AS failed,
    (SELECT max(x.created_at) FROM workflow_executions x WHERE x.workspace_id = w.id)::timestamptz AS last_execution_at
FROM workspaces w
WHERE (sqlc.narg(pattern)::text IS NULL OR w.name ILIKE sqlc.narg(pattern)::text OR EXISTS (
        SELECT 1 FROM workspace_members m JOIN users u ON u.id = m.user_id
        WHERE m.workspace_id = w.id AND u.email ILIKE sqlc.narg(pattern)::text))
  AND (sqlc.narg(suspended)::bool IS NULL OR sqlc.narg(suspended)::bool = (w.suspended_at IS NOT NULL))
  AND (sqlc.narg(before_created)::timestamptz IS NULL
       OR (w.created_at, w.id) < (sqlc.narg(before_created)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY w.created_at DESC, w.id DESC
LIMIT 51;

-- name: OperatorGetWorkspace :one
SELECT id, name, timezone, created_at, created_via, suspended_at, suspended_reason, plan FROM workspaces WHERE id = $1;

-- name: OperatorMembers :many
SELECT u.id, u.email, u.name, m.role, u.created_at, u.disabled_at, u.last_login_at,
    EXISTS (SELECT 1 FROM user_identities i WHERE i.user_id = u.id AND i.provider = 'google')::bool AS google,
    (u.password_hash IS NOT NULL)::bool AS has_password, (u.email_verified_at IS NOT NULL)::bool AS verified
FROM workspace_members m JOIN users u ON u.id = m.user_id
WHERE m.workspace_id = $1 ORDER BY u.created_at, u.id LIMIT 500;

-- name: OperatorWorkspaceCounts :one
SELECT
    (SELECT count(*) FROM workflows f WHERE f.workspace_id = $1)::int AS workflows,
    (SELECT count(*) FROM polling_subscriptions p WHERE p.workspace_id = $1)::int AS polling_triggers,
    (SELECT count(*) FROM schedule_subscriptions s WHERE s.workspace_id = $1)::int AS schedule_triggers;

-- name: OperatorWorkspaceAPIUsage :one
SELECT coalesce(sum(m.requests), 0)::bigint AS requests, coalesce(sum(m.failures), 0)::bigint AS failures,
    coalesce(sum(m.rate_limited), 0)::bigint AS rate_limited
FROM api_request_metrics m JOIN connections c ON c.id = m.connection_id
WHERE c.workspace_id = $1 AND m.bucket > sqlc.arg(since)::timestamptz;

-- name: OperatorConnections :many
SELECT id, name, connector, auth_type, status, last_success_at FROM connections
WHERE workspace_id = $1 ORDER BY name LIMIT 200;

-- name: SuspendWorkspace :execrows
UPDATE workspaces SET suspended_at = coalesce(suspended_at, now()), suspended_reason = $2 WHERE id = $1;

-- name: ResumeWorkspace :execrows
UPDATE workspaces SET suspended_at = NULL, suspended_reason = '' WHERE id = $1;

-- name: RevokeWorkspaceSessions :exec
DELETE FROM sessions WHERE workspace_id = $1;

-- name: SetUserDisabled :execrows
UPDATE users SET disabled_at = CASE WHEN sqlc.arg(disabled)::bool THEN coalesce(disabled_at, now()) ELSE NULL END
WHERE id = $1 AND deleted_at IS NULL;

-- name: RevokeUserSessions :exec
DELETE FROM sessions WHERE user_id = $1;

-- name: LockWorkspaceMembers :many
SELECT m.user_id, m.role, (u.disabled_at IS NOT NULL)::bool AS disabled
FROM workspace_members m JOIN users u ON u.id = m.user_id
WHERE m.workspace_id = $1 ORDER BY m.user_id FOR UPDATE OF m;

-- name: SetMemberRole :execrows
UPDATE workspace_members SET role = $3 WHERE workspace_id = $1 AND user_id = $2;

-- name: AuditOperatorWorkspace :exec
INSERT INTO audit_logs (workspace_id, actor, action, detail) VALUES ($1, 'operator', $2, $3);

-- name: AuditOperatorUser :exec
INSERT INTO audit_logs (workspace_id, actor, action, detail)
SELECT m.workspace_id, 'operator', $2, $3 FROM workspace_members m WHERE m.user_id = $1;
