-- name: UpsertScheduleSubscription :one
INSERT INTO schedule_subscriptions (workflow_id, workspace_id, version, node_id, cron, time_zone, next_run_at, activated_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (workflow_id) DO UPDATE SET
    version = EXCLUDED.version, node_id = EXCLUDED.node_id, cron = EXCLUDED.cron, time_zone = EXCLUDED.time_zone,
    next_run_at = EXCLUDED.next_run_at, activated_by = EXCLUDED.activated_by, activated_at = now()
RETURNING *;

-- name: GetScheduleSubscription :one
SELECT * FROM schedule_subscriptions WHERE workspace_id = $1 AND workflow_id = $2;

-- name: DeleteScheduleSubscription :execrows
DELETE FROM schedule_subscriptions WHERE workspace_id = $1 AND workflow_id = $2;

-- name: ClaimDueSchedules :many
-- Suspended workspaces are skipped; their due ticks run once after resumption.
SELECT sub.* FROM schedule_subscriptions sub
WHERE sub.next_run_at <= now()
  AND NOT EXISTS (SELECT 1 FROM workspaces w WHERE w.id = sub.workspace_id AND w.suspended_at IS NOT NULL)
ORDER BY sub.next_run_at LIMIT sqlc.arg(max_schedules)::int FOR UPDATE OF sub SKIP LOCKED;

-- name: AdvanceSchedule :exec
UPDATE schedule_subscriptions SET next_run_at = $2, last_run_at = $3 WHERE workflow_id = $1;

-- name: DeleteOldEvents :execrows
DELETE FROM normalized_events WHERE id IN (
    SELECT id FROM normalized_events WHERE received_at < sqlc.arg(before)::timestamptz LIMIT 10000);

-- name: DeleteOldConnectorWrites :execrows
DELETE FROM connector_writes WHERE created_at < sqlc.arg(before)::timestamptz;

-- name: DeleteOldPollingRuns :execrows
DELETE FROM polling_runs WHERE finished_at < sqlc.arg(before)::timestamptz;

-- name: DeleteOldMetrics :execrows
DELETE FROM api_request_metrics WHERE bucket < sqlc.arg(before)::timestamptz;
