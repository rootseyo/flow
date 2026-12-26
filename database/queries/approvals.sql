-- Human approval steps (ADR 0029).

-- name: ApprovalRequester :one
-- Who started the execution by hand; empty when an event started it.
SELECT CASE WHEN trigger_kind = 'manual' THEN requested_by::text ELSE '' END::text AS requester
FROM workflow_executions WHERE id = $1 AND workspace_id = $2;

-- name: EligibleApprovers :many
-- Active members who may decide: the named ones, or every Administrator when none is named.
SELECT m.user_id FROM workspace_members m JOIN users u ON u.id = m.user_id
WHERE m.workspace_id = $1 AND u.disabled_at IS NULL AND u.deleted_at IS NULL
  AND (m.user_id = ANY(sqlc.arg(approver_ids)::uuid[])
       OR (cardinality(sqlc.arg(approver_ids)::uuid[]) = 0 AND m.role = 'Administrator'))
  AND m.user_id::text <> sqlc.arg(excluded)::text
ORDER BY m.user_id;

-- name: CreateApproval :one
INSERT INTO workflow_approvals (workspace_id, execution_id, node_id, title, message, approver_ids, allow_requester, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, now() + sqlc.arg(timeout_hours)::int * interval '1 hour')
ON CONFLICT (execution_id, node_id) DO NOTHING RETURNING id;

-- name: ExpireApproval :exec
-- Waits for a decision being stored at the same moment, so exactly one of the two wins.
UPDATE workflow_approvals SET state = 'expired'
WHERE execution_id = $1 AND node_id = $2 AND state = 'open' AND expires_at <= clock_timestamp();

-- name: ApprovalOutcome :one
SELECT state, coalesce(decided_by::text, '')::text AS decided_by, decided_at, comment,
    greatest(extract(epoch FROM expires_at - clock_timestamp()), 0)::float8 AS remaining_seconds
FROM workflow_approvals WHERE execution_id = $1 AND node_id = $2;

-- name: LockApproval :one
SELECT a.state, a.approver_ids, a.allow_requester, a.expires_at <= clock_timestamp() AS expired,
    x.status AS execution_status, x.job_id,
    CASE WHEN x.trigger_kind = 'manual' THEN x.requested_by::text ELSE '' END::text AS requester
FROM workflow_approvals a JOIN workflow_executions x ON x.id = a.execution_id
WHERE a.workspace_id = $1 AND a.id = $2 FOR UPDATE OF a;

-- name: DecideApproval :exec
UPDATE workflow_approvals SET state = $2, decided_by = sqlc.arg(user_id)::uuid, decided_at = clock_timestamp(), comment = $3
WHERE id = $1 AND state = 'open';

-- name: ListOpenApprovals :many
-- Everyone in the workspace sees what is waiting, as they see executions; what
-- the caller can decide comes first.
SELECT a.id, a.execution_id, a.node_id, x.workflow_id, w.name AS workflow_name, a.title, a.message, a.created_at, a.expires_at,
    x.trigger_kind, coalesce(e.connector, '')::text AS trigger_connector, coalesce(e.resource_key, '')::text AS trigger_resource,
    CASE WHEN x.trigger_kind = 'manual' AND r.deleted_at IS NULL THEN coalesce(nullif(r.name, ''), r.email) ELSE '' END::text AS requested_by,
    ((sqlc.arg(user_id)::uuid = ANY(a.approver_ids) OR (cardinality(a.approver_ids) = 0 AND sqlc.arg(administrator)::bool))
     AND (a.allow_requester OR x.trigger_kind <> 'manual' OR x.requested_by <> sqlc.arg(user_id)::uuid))::bool AS can_decide
FROM workflow_approvals a
JOIN workflow_executions x ON x.id = a.execution_id AND x.status = 'running'
JOIN workflows w ON w.id = x.workflow_id
JOIN users r ON r.id = x.requested_by
LEFT JOIN normalized_events e ON e.id = x.event_id
WHERE a.workspace_id = $1 AND a.state = 'open' AND a.expires_at > now()
ORDER BY can_decide DESC, a.expires_at, a.id LIMIT 200;

-- name: ListDecidedApprovals :many
SELECT a.id, a.execution_id, a.node_id, x.workflow_id, w.name AS workflow_name, a.title, a.state, a.comment, a.decided_at,
    (u.deleted_at IS NOT NULL)::bool AS decider_deleted,
    CASE WHEN u.deleted_at IS NULL THEN coalesce(nullif(u.name, ''), u.email) ELSE '' END::text AS decided_by
FROM workflow_approvals a
JOIN workflow_executions x ON x.id = a.execution_id
JOIN workflows w ON w.id = x.workflow_id
JOIN users u ON u.id = a.decided_by
WHERE a.workspace_id = $1 AND a.decided_at IS NOT NULL
ORDER BY a.decided_at DESC, a.id LIMIT 50;

-- name: ExecutionWaitsForApproval :one
SELECT EXISTS (SELECT 1 FROM workflow_approvals WHERE execution_id = $1 AND state = 'open')::bool;

-- name: ApprovalMail :one
-- What one approver is told, or no row when the request is no longer theirs to decide.
SELECT u.email, a.title, a.expires_at, w.name AS workflow_name, s.name AS workspace_name, s.timezone
FROM workflow_approvals a
JOIN workflow_executions x ON x.id = a.execution_id AND x.status = 'running'
JOIN workflows w ON w.id = x.workflow_id
JOIN workspaces s ON s.id = a.workspace_id AND s.suspended_at IS NULL
JOIN workspace_members m ON m.workspace_id = a.workspace_id AND m.user_id = sqlc.arg(user_id)::uuid
JOIN users u ON u.id = m.user_id
WHERE a.id = $1 AND a.state = 'open' AND a.expires_at > now()
  AND u.email_verified_at IS NOT NULL AND u.disabled_at IS NULL AND u.deleted_at IS NULL
  AND (m.user_id = ANY(a.approver_ids) OR (cardinality(a.approver_ids) = 0 AND m.role = 'Administrator'));
