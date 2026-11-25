-- name: ExecutionStatusCounts :many
SELECT status, count(*)::int AS executions FROM workflow_executions
WHERE workspace_id = $1 AND created_at > $2 GROUP BY status;

-- name: StalledExecutions :one
SELECT count(*)::int FROM workflow_executions
WHERE workspace_id = $1 AND status IN ('queued', 'running') AND created_at < $2;

-- name: PollingHealth :one
SELECT count(*)::int AS streams,
    count(*) FILTER (WHERE status = 'active')::int AS active,
    count(*) FILTER (WHERE status = 'paused')::int AS paused,
    count(*) FILTER (WHERE status = 'failing')::int AS failing,
    count(*) FILTER (WHERE status <> 'paused' AND next_poll_at < sqlc.arg(overdue_before)::timestamptz)::int AS overdue,
    max(last_success_at)::timestamptz AS last_success_at
FROM polling_streams WHERE workspace_id = $1;

-- name: ScheduleHealth :one
SELECT count(*)::int AS schedules,
    count(*) FILTER (WHERE next_run_at < sqlc.arg(overdue_before)::timestamptz)::int AS overdue,
    max(last_run_at)::timestamptz AS last_run_at
FROM schedule_subscriptions WHERE workspace_id = $1;

-- name: ConnectionHealth :many
SELECT id, name, status, last_error, rate_limited_until, last_success_at FROM connections
WHERE workspace_id = $1 ORDER BY name LIMIT 200;
