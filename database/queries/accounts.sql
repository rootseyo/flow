-- Self-service accounts (hosted operation).

-- name: EmailInUse :one
SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)::bool;

-- name: DeleteUnverifiedAccount :execrows
-- Removes an unverified account that has no Google identity and no workspace,
-- so that the verified owner of the address can sign up with Google.
DELETE FROM users u WHERE u.email = $1 AND u.email_verified_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM user_identities i WHERE i.user_id = u.id)
  AND NOT EXISTS (SELECT 1 FROM workspace_members m WHERE m.user_id = u.id);

-- name: CreateAccount :one
-- password_hash is NULL for Google-only accounts; Google accounts are verified on creation.
INSERT INTO users (email, name, password_hash, email_verified_at, terms_version, privacy_version, accepted_at)
VALUES ($1, $2, $3, $4, $5, $6, now()) RETURNING id;

-- name: AcceptPolicies :exec
-- Records that the account accepted the current terms and privacy policy.
UPDATE users SET terms_version = @terms_version, privacy_version = @privacy_version, accepted_at = now()
WHERE id = @id;

-- name: FindAccountByEmail :one
SELECT id, (email_verified_at IS NOT NULL)::bool AS verified, (disabled_at IS NOT NULL)::bool AS disabled,
    (password_hash IS NOT NULL)::bool AS has_password
FROM users WHERE email = $1;

-- name: CreateEmailToken :exec
INSERT INTO email_tokens (token_hash, user_id, purpose, expires_at, password_hash, new_email)
VALUES (@token_hash, @user_id, @purpose, @expires_at, sqlc.narg(password_hash), sqlc.narg(new_email));

-- name: RecentEmailTokens :one
SELECT count(*)::int FROM email_tokens WHERE user_id = $1 AND purpose = $2 AND created_at > $3;

-- name: ConsumeEmailToken :one
UPDATE email_tokens SET used_at = now()
WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > now()
RETURNING user_id, password_hash, new_email;

-- name: InvalidateEmailTokens :exec
UPDATE email_tokens SET used_at = now() WHERE user_id = $1 AND purpose = $2 AND used_at IS NULL;

-- name: CleanEmailTokens :exec
DELETE FROM email_tokens WHERE expires_at < now() - interval '7 days';

-- name: MarkEmailVerified :exec
UPDATE users SET email_verified_at = coalesce(email_verified_at, now()) WHERE id = $1;

-- name: SetPassword :exec
UPDATE users SET password_hash = $2 WHERE id = $1;

-- name: GetAccount :one
SELECT u.id, u.email, u.name, coalesce(u.password_hash, '')::text AS password_hash, u.created_at,
    u.terms_version, u.privacy_version, u.accepted_at,
    EXISTS (SELECT 1 FROM user_identities i WHERE i.user_id = u.id AND i.provider = 'google')::bool AS google
FROM users u WHERE u.id = $1;

-- name: UpdateAccountName :exec
UPDATE users SET name = $2 WHERE id = $1;

-- name: AccountWorkspaces :many
SELECT m.workspace_id, (SELECT count(*) FROM workspace_members o WHERE o.workspace_id = m.workspace_id)::int AS members
FROM workspace_members m WHERE m.user_id = $1;

-- Workspace deletion, in foreign-key order. Queued jobs for deleted executions finish as no-ops.

-- name: DeleteWorkspaceTriggers :exec
WITH p AS (DELETE FROM polling_subscriptions WHERE polling_subscriptions.workspace_id = $1),
     h AS (DELETE FROM webhook_subscriptions WHERE webhook_subscriptions.workspace_id = $1)
DELETE FROM schedule_subscriptions WHERE schedule_subscriptions.workspace_id = $1;

-- name: DeleteWorkspaceEvents :exec
DELETE FROM normalized_events WHERE workspace_id = $1;

-- name: DeleteWorkspaceConnections :exec
DELETE FROM connections WHERE workspace_id = $1;

-- name: DeleteWorkspaceExecutionDetails :exec
WITH a AS (DELETE FROM workflow_action_attempts WHERE execution_id IN (SELECT id FROM workflow_executions x WHERE x.workspace_id = $1))
DELETE FROM workflow_node_executions WHERE execution_id IN (SELECT id FROM workflow_executions x WHERE x.workspace_id = $1);

-- name: DeleteWorkspaceExecutions :exec
DELETE FROM workflow_executions WHERE workspace_id = $1;

-- name: DeleteWorkspaceWorkflows :exec
WITH d AS (DELETE FROM workflow_drafts WHERE workflow_drafts.workspace_id = $1),
     v AS (DELETE FROM workflow_versions WHERE workflow_versions.workspace_id = $1 RETURNING workflow_id)
SELECT count(*) FROM v;

-- name: DeleteWorkflowsOnly :exec
DELETE FROM workflows WHERE workspace_id = $1;

-- name: DeleteWorkspaceRecords :exec
WITH a AS (DELETE FROM audit_logs WHERE audit_logs.workspace_id = $1),
     s AS (DELETE FROM sessions WHERE sessions.workspace_id = $1)
DELETE FROM workspace_members WHERE workspace_members.workspace_id = $1;

-- name: DeleteWorkspaceRow :exec
DELETE FROM workspaces WHERE id = $1;

-- name: DeleteAccount :exec
DELETE FROM users WHERE id = $1;

-- name: AnonymizeAccount :exec
-- The row stays because shared records reference it; nothing personal remains,
-- and with no password, identity or membership the account cannot sign in.
UPDATE users SET email = 'deleted-' || id::text || '@deleted.invalid', name = '', password_hash = NULL,
    email_verified_at = NULL, last_login_at = NULL, disabled_at = coalesce(disabled_at, now()), deleted_at = now()
WHERE id = $1;

-- name: DeleteAccountData :exec
-- What the cascade would remove on deletion: sign-in identities, mail links and pending authorizations.
WITH identities AS (DELETE FROM user_identities i WHERE i.user_id = sqlc.arg(user_id)::uuid),
    tokens AS (DELETE FROM email_tokens t WHERE t.user_id = sqlc.arg(user_id)::uuid),
    jira_cloud AS (DELETE FROM jira_cloud_authorizations a WHERE a.user_id = sqlc.arg(user_id)::uuid)
DELETE FROM connection_authorizations c WHERE c.user_id = sqlc.arg(user_id)::uuid;

-- name: ChangeAccountEmail :execrows
-- Opening the link verified the new address.
UPDATE users SET email = $2, email_verified_at = now() WHERE id = $1 AND deleted_at IS NULL AND disabled_at IS NULL;
