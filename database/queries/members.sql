-- Workspace members and invitations.

-- name: ListMembers :many
SELECT u.id, u.email, u.name, m.role, (u.disabled_at IS NOT NULL)::bool AS disabled
FROM workspace_members m JOIN users u ON u.id = m.user_id
WHERE m.workspace_id = $1 ORDER BY lower(u.name), u.email;

-- name: IsMemberByEmail :one
SELECT EXISTS (SELECT 1 FROM workspace_members m JOIN users u ON u.id = m.user_id
  WHERE m.workspace_id = $1 AND u.email = $2)::bool;

-- name: CountOpenInvitations :one
SELECT count(*)::int FROM workspace_invitations
WHERE workspace_id = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now();

-- name: RecentInvitations :one
SELECT count(*)::int FROM workspace_invitations WHERE workspace_id = $1 AND created_at > now() - interval '1 hour';

-- name: RevokeOpenInvitationFor :exec
UPDATE workspace_invitations SET revoked_at = now()
WHERE workspace_id = $1 AND email = $2 AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: CreateInvitation :one
INSERT INTO workspace_invitations (workspace_id, email, role, token_hash, invited_by, expires_at)
VALUES (@workspace_id, @email, @role, @token_hash, @invited_by, @expires_at)
RETURNING id, email, role, created_at, expires_at;

-- name: ListInvitations :many
SELECT i.id, i.email, i.role, i.created_at, i.expires_at, coalesce(u.name, '')::text AS invited_by
FROM workspace_invitations i LEFT JOIN users u ON u.id = i.invited_by
WHERE i.workspace_id = $1 AND i.accepted_at IS NULL AND i.revoked_at IS NULL
ORDER BY i.created_at DESC;

-- name: RevokeInvitation :execrows
UPDATE workspace_invitations SET revoked_at = now()
WHERE id = $1 AND workspace_id = $2 AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: FindInvitation :one
SELECT i.id, i.workspace_id, i.email, i.role, i.expires_at, w.name AS workspace, (w.suspended_at IS NOT NULL)::bool AS suspended,
    coalesce(u.name, '')::text AS invited_by
FROM workspace_invitations i JOIN workspaces w ON w.id = i.workspace_id LEFT JOIN users u ON u.id = i.invited_by
WHERE i.token_hash = $1 AND i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > now();

-- name: LockInvitation :one
SELECT id, workspace_id, email, role FROM workspace_invitations
WHERE token_hash = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()
FOR UPDATE;

-- name: NewestInvitationFor :one
-- The most recent open invitation for an address, used when a new account
-- would otherwise get its own workspace.
SELECT i.id, i.workspace_id, i.role FROM workspace_invitations i JOIN workspaces w ON w.id = i.workspace_id
WHERE i.email = $1 AND i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > now() AND w.suspended_at IS NULL
ORDER BY i.created_at DESC LIMIT 1 FOR UPDATE OF i;

-- name: MarkInvitationAccepted :exec
UPDATE workspace_invitations SET accepted_at = now(), accepted_by = $2 WHERE id = $1;

-- name: AddMember :execrows
INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: RemoveMember :execrows
DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2;

-- name: UserWorkspaces :many
SELECT w.id, w.name, m.role, (w.suspended_at IS NOT NULL)::bool AS suspended
FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
WHERE m.user_id = $1 ORDER BY w.created_at, w.id;

-- name: AuditMember :exec
INSERT INTO audit_logs (workspace_id, actor_id, action, detail) VALUES ($1, $2, $3, $4);

-- name: DetachAuditActor :exec
-- Audit entries in workspaces a deleted account had left keep the action but not the account.
UPDATE audit_logs SET actor_id = NULL WHERE actor_id = $1;
