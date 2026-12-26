-- name: ExecutionStatusCounts :many
SELECT status, count(*)::int AS executions FROM workflow_executions
WHERE (sqlc.narg(workspace_id)::uuid IS NULL OR workspace_id = sqlc.narg(workspace_id)::uuid) AND created_at > sqlc.arg(since)::timestamptz GROUP BY status;

-- name: StalledExecutions :one
-- A run that waits for a person's decision is not stalled (ADR 0029).
SELECT count(*)::int FROM workflow_executions x
WHERE (sqlc.narg(workspace_id)::uuid IS NULL OR x.workspace_id = sqlc.narg(workspace_id)::uuid) AND x.status IN ('queued', 'running') AND x.created_at < sqlc.arg(before)::timestamptz
  AND NOT EXISTS (SELECT 1 FROM workflow_approvals a WHERE a.execution_id = x.id AND a.state = 'open' AND a.expires_at > now());

-- name: PollingHealth :one
SELECT count(*)::int AS streams,
    count(*) FILTER (WHERE status = 'active')::int AS active,
    count(*) FILTER (WHERE status = 'paused')::int AS paused,
    count(*) FILTER (WHERE status = 'failing')::int AS failing,
    count(*) FILTER (WHERE status <> 'paused' AND next_poll_at < sqlc.arg(overdue_before)::timestamptz)::int AS overdue,
    max(last_success_at)::timestamptz AS last_success_at
FROM polling_streams WHERE sqlc.narg(workspace_id)::uuid IS NULL OR workspace_id = sqlc.narg(workspace_id)::uuid;

-- name: ScheduleHealth :one
SELECT count(*)::int AS schedules,
    count(*) FILTER (WHERE next_run_at < sqlc.arg(overdue_before)::timestamptz)::int AS overdue,
    max(last_run_at)::timestamptz AS last_run_at
FROM schedule_subscriptions WHERE sqlc.narg(workspace_id)::uuid IS NULL OR workspace_id = sqlc.narg(workspace_id)::uuid;

-- name: ConnectionHealth :many
SELECT id, name, status, last_error, rate_limited_until, last_success_at, near_limit_at FROM connections
WHERE sqlc.narg(workspace_id)::uuid IS NULL OR workspace_id = sqlc.narg(workspace_id)::uuid ORDER BY name LIMIT 1000;
