-- AI agents (ADR 0028).

-- name: ListAIAgents :many
-- Usage covers the last 30 days.
SELECT a.id, a.name, a.provider, a.model, a.system_prompt, a.key_hint, a.created_at, a.updated_at,
       a.last_test_at, a.last_test_ok, a.last_error,
       COALESCE(u.calls, 0)::bigint AS calls,
       COALESCE(u.failures, 0)::bigint AS failures,
       COALESCE(u.input_tokens, 0)::bigint AS input_tokens,
       COALESCE(u.output_tokens, 0)::bigint AS output_tokens,
       u.last_call_at::timestamptz AS last_call_at
FROM ai_agents a
LEFT JOIN LATERAL (
    SELECT count(*) AS calls, count(*) FILTER (WHERE c.status = 'failed') AS failures,
           sum(c.input_tokens) AS input_tokens, sum(c.output_tokens) AS output_tokens, max(c.created_at) AS last_call_at
    FROM ai_agent_calls c WHERE c.ai_agent_id = a.id AND c.created_at > now() - interval '30 days'
) u ON true
WHERE a.workspace_id = $1
ORDER BY a.name;

-- name: GetAIAgent :one
SELECT * FROM ai_agents WHERE workspace_id = $1 AND id = $2;

-- name: CountAIAgents :one
SELECT count(*) FROM ai_agents WHERE workspace_id = $1;

-- name: CreateAIAgent :exec
INSERT INTO ai_agents (id, workspace_id, name, provider, model, system_prompt, key_ciphertext, key_version, key_hint, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: UpdateAIAgent :execrows
-- A new key replaces the stored one only when given.
UPDATE ai_agents SET name = $3, model = $4, system_prompt = $5,
    key_ciphertext = COALESCE(sqlc.narg(key_ciphertext), key_ciphertext),
    key_version = COALESCE(sqlc.narg(key_version), key_version),
    key_hint = COALESCE(sqlc.narg(key_hint), key_hint),
    last_test_at = CASE WHEN sqlc.narg(key_ciphertext)::bytea IS NULL THEN last_test_at END,
    last_test_ok = CASE WHEN sqlc.narg(key_ciphertext)::bytea IS NULL THEN last_test_ok END,
    last_error = CASE WHEN sqlc.narg(key_ciphertext)::bytea IS NULL THEN last_error END,
    updated_at = now()
WHERE workspace_id = $1 AND id = $2;

-- name: DeleteAIAgent :execrows
DELETE FROM ai_agents WHERE workspace_id = $1 AND id = $2;

-- name: RecordAIAgentTest :exec
UPDATE ai_agents SET last_test_at = now(), last_test_ok = $3, last_error = sqlc.narg(last_error)
WHERE workspace_id = $1 AND id = $2;

-- name: InsertAIAgentCall :one
INSERT INTO ai_agent_calls (workspace_id, ai_agent_id, source, execution_id, node_id, model, prompt, response,
    input_tokens, output_tokens, duration_ms, status, error_code)
VALUES ($1, $2, $3, sqlc.narg(execution_id), sqlc.narg(node_id), $4, $5, $6, $7, $8, $9, $10, sqlc.narg(error_code))
RETURNING id, created_at;

-- name: ListAIAgentCalls :many
SELECT id, source, execution_id, node_id, model, prompt, response, input_tokens, output_tokens, duration_ms,
       status, error_code, created_at
FROM ai_agent_calls
WHERE workspace_id = $1 AND ai_agent_id = $2 AND (sqlc.narg(before)::bigint IS NULL OR id < sqlc.narg(before)::bigint)
ORDER BY id DESC
LIMIT $3;

-- name: AIAgentDailyUsage :many
SELECT (date_trunc('day', created_at AT TIME ZONE 'UTC'))::date AS day,
       count(*)::bigint AS calls,
       COALESCE(sum(input_tokens), 0)::bigint AS input_tokens,
       COALESCE(sum(output_tokens), 0)::bigint AS output_tokens
FROM ai_agent_calls
WHERE workspace_id = $1 AND ai_agent_id = $2 AND created_at > now() - interval '30 days'
GROUP BY 1 ORDER BY 1;

-- name: DeleteOldAIAgentCalls :exec
DELETE FROM ai_agent_calls WHERE created_at < now() - interval '90 days';

-- name: WorkspacePlan :one
SELECT plan FROM workspaces WHERE id = $1;

-- name: SetWorkspacePlan :execrows
UPDATE workspaces SET plan = $2 WHERE id = $1;
