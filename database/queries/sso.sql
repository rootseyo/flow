-- Pending OAuth sign-ins (Google). The state is looked up by hash and bound to
-- the browser by a cookie nonce; rows are consumed once.

-- name: CreatePendingLogin :exec
INSERT INTO sso_logins (state_hash, binding_hash, verifier, nonce, accepted, expires_at, link_user_id)
VALUES (@state_hash, @binding_hash, @verifier, @nonce, @accepted, @expires_at, sqlc.narg(link_user_id));

-- name: ConsumePendingLogin :one
DELETE FROM sso_logins WHERE state_hash = $1 AND expires_at > now() RETURNING binding_hash, verifier, nonce, accepted, link_user_id;

-- name: CleanPendingLogins :exec
DELETE FROM sso_logins WHERE expires_at <= now();

-- name: FindIdentity :one
SELECT u.id, (u.disabled_at IS NOT NULL)::bool AS disabled
FROM user_identities i JOIN users u ON u.id = i.user_id
WHERE i.provider = $1 AND i.subject = $2;

-- name: FindMembership :one
SELECT m.workspace_id, (w.suspended_at IS NOT NULL)::bool AS suspended
FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
WHERE m.user_id = $1 ORDER BY w.created_at, w.id LIMIT 1;

-- name: InsertIdentity :execrows
INSERT INTO user_identities (provider, subject, user_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: CreateSignupWorkspace :one
INSERT INTO workspaces (name, timezone, created_via) VALUES ($1, $2, $3) RETURNING id;

-- name: AuditUser :exec
INSERT INTO audit_logs (workspace_id, actor_id, action) VALUES ($1, $2, $3);

-- name: GoogleIdentityOf :one
SELECT subject FROM user_identities WHERE user_id = $1 AND provider = 'google';

-- name: DeleteGoogleIdentity :execrows
DELETE FROM user_identities WHERE user_id = $1 AND provider = 'google';
