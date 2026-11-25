-- name: Configured :one
SELECT EXISTS (SELECT 1 FROM system_settings WHERE key = 'setup_completed');

-- name: ClaimSetup :execrows
INSERT INTO system_settings(key, value) VALUES ('setup_completed', 'true') ON CONFLICT DO NOTHING;

-- name: CreateUser :one
INSERT INTO users(email, password_hash) VALUES ($1, $2) RETURNING id;

-- name: CreateWorkspace :one
INSERT INTO workspaces(name, timezone) VALUES ($1, $2) RETURNING id;

-- name: AddAdministrator :exec
INSERT INTO workspace_members(workspace_id, user_id, role) VALUES ($1, $2, 'Administrator');

-- name: AuditSetup :exec
INSERT INTO audit_logs(workspace_id, actor_id, action) VALUES ($1, $2, 'setup.completed');

-- name: FindLogin :one
-- Password sign-in applies to local accounts only; SSO accounts have no password.
SELECT u.id, m.workspace_id, u.password_hash::text AS password_hash,
    (u.disabled_at IS NOT NULL)::bool AS disabled, (w.suspended_at IS NOT NULL)::bool AS suspended
FROM users u JOIN workspace_members m ON m.user_id = u.id JOIN workspaces w ON w.id = m.workspace_id
WHERE u.email = $1 AND u.password_hash IS NOT NULL ORDER BY m.workspace_id LIMIT 1;

-- name: TouchLogin :exec
UPDATE users SET last_login_at = now() WHERE id = $1;

-- name: CreateSession :exec
INSERT INTO sessions(user_id, workspace_id, token_hash, expires_at)
VALUES ($1, $2, $3, now() + make_interval(secs => sqlc.arg(lifetime_seconds)::float8));

-- name: SessionIdentity :one
SELECT u.id AS user_id, u.email, w.name AS workspace, w.id AS workspace_id, m.role, w.timezone
FROM sessions s
JOIN workspace_members m USING (workspace_id, user_id)
JOIN users u ON u.id = m.user_id
JOIN workspaces w ON w.id = m.workspace_id
WHERE s.token_hash = $1 AND s.expires_at > now() AND u.disabled_at IS NULL AND w.suspended_at IS NULL;

-- name: RevokeSession :exec
DELETE FROM sessions WHERE token_hash = $1;

-- name: CleanExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= now();
