-- Inbound webhook triggers (ADR 0026).

-- name: UpsertWebhookSubscription :one
-- A new subscription gets the given token; an existing one keeps its token
-- unless rotate is set, so publishing a new version keeps the URL.
INSERT INTO webhook_subscriptions (workflow_id, workspace_id, version, node_id, token_hash, token_hint, activated_by)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (workflow_id) DO UPDATE SET
    version = EXCLUDED.version,
    node_id = EXCLUDED.node_id,
    token_hash = CASE WHEN sqlc.arg(rotate)::bool THEN EXCLUDED.token_hash ELSE webhook_subscriptions.token_hash END,
    token_hint = CASE WHEN sqlc.arg(rotate)::bool THEN EXCLUDED.token_hint ELSE webhook_subscriptions.token_hint END,
    activated_by = EXCLUDED.activated_by,
    activated_at = now()
RETURNING *, (xmax = 0 OR sqlc.arg(rotate)::bool)::bool AS token_issued;

-- name: GetWebhookSubscription :one
SELECT * FROM webhook_subscriptions WHERE workspace_id = $1 AND workflow_id = $2;

-- name: DeleteWebhookSubscription :execrows
DELETE FROM webhook_subscriptions WHERE workspace_id = $1 AND workflow_id = $2;

-- name: FindWebhookByToken :one
SELECT s.* FROM webhook_subscriptions s
JOIN workspaces w ON w.id = s.workspace_id AND w.suspended_at IS NULL
WHERE s.token_hash = $1;

-- name: TouchWebhook :exec
UPDATE webhook_subscriptions SET last_received_at = now() WHERE workflow_id = $1;
