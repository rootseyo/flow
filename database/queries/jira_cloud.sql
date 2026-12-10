-- name: CreateJiraCloudAuthorization :exec
INSERT INTO jira_cloud_authorizations (id, state_hash, binding_hash, workspace_id, user_id)
VALUES ($1, $2, $3, $4, $5);

-- name: DeleteExpiredJiraCloudAuthorizations :exec
DELETE FROM jira_cloud_authorizations WHERE expires_at <= now();

-- name: ClaimJiraCloudAuthorization :one
UPDATE jira_cloud_authorizations SET state_hash = NULL
WHERE state_hash = $1 AND binding_hash = $2 AND expires_at > now()
RETURNING id, workspace_id, user_id;

-- name: SaveJiraCloudSiteChoices :execrows
UPDATE jira_cloud_authorizations SET ciphertext = $2, expires_at = now() + interval '10 minutes'
WHERE id = $1 AND expires_at > now();

-- name: GetJiraCloudSiteChoices :one
SELECT id, ciphertext FROM jira_cloud_authorizations
WHERE binding_hash = $1 AND workspace_id = $2 AND user_id = $3 AND ciphertext IS NOT NULL AND expires_at > now();

-- name: TakeJiraCloudSiteChoices :one
DELETE FROM jira_cloud_authorizations
WHERE binding_hash = $1 AND workspace_id = $2 AND user_id = $3 AND ciphertext IS NOT NULL AND expires_at > now()
RETURNING id, ciphertext;

-- name: DeleteJiraCloudAuthorization :exec
DELETE FROM jira_cloud_authorizations WHERE id = $1;

-- name: JiraCloudConnectionAdministrator :one
SELECT m.user_id FROM workspace_members m
JOIN users u ON u.id = m.user_id
JOIN workspaces w ON w.id = m.workspace_id
WHERE m.workspace_id = $1 AND m.user_id = $2 AND m.role = 'Administrator'
    AND u.disabled_at IS NULL AND w.suspended_at IS NULL;

-- name: CreateJiraCloudConnection :one
INSERT INTO connections (id, workspace_id, name, auth_type, site, cloud_id, event_mode, connector)
VALUES ($1, $2, $3, 'oauth_authorization_code', $4, $5, 'polling', 'jira')
ON CONFLICT (workspace_id, name) DO NOTHING RETURNING *;
