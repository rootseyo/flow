-- Failure notifications (ADR 0024).

-- name: GetWorkspaceNotifications :one
SELECT failure_email, last_sent_at FROM workspace_notifications WHERE workspace_id = $1;

-- name: SetWorkspaceNotifications :exec
INSERT INTO workspace_notifications (workspace_id, failure_email)
VALUES ($1, $2)
ON CONFLICT (workspace_id) DO UPDATE SET
    failure_email = EXCLUDED.failure_email,
    -- Turning alerts back on does not report what failed while they were off.
    failures_reported_until = CASE WHEN EXCLUDED.failure_email AND NOT workspace_notifications.failure_email
        THEN greatest(workspace_notifications.failures_reported_until, now())
        ELSE workspace_notifications.failures_reported_until END,
    updated_at = now();

-- name: WorkspacesWithNewFailures :many
-- Workspaces with a failure finished after their cursor and at or before the
-- cutoff. A workspace without a settings row counts failures since the cutoff
-- minus the scan window, so a new workspace's first failures are reported.
SELECT DISTINCT x.workspace_id
FROM workflow_executions x
JOIN workspaces s ON s.id = x.workspace_id AND s.suspended_at IS NULL
LEFT JOIN workspace_notifications n ON n.workspace_id = x.workspace_id
WHERE x.status = 'failed'
  AND x.finished_at <= sqlc.arg(cutoff)::timestamptz
  AND x.finished_at > COALESCE(n.failures_reported_until, sqlc.arg(cutoff)::timestamptz - sqlc.arg(scan_window)::interval)
  AND COALESCE(n.failure_email, true);

-- name: EnsureWorkspaceNotifications :exec
INSERT INTO workspace_notifications (workspace_id, failures_reported_until)
VALUES ($1, sqlc.arg(since)::timestamptz)
ON CONFLICT (workspace_id) DO NOTHING;

-- name: LockWorkspaceNotifications :one
SELECT n.failure_email, n.failures_reported_until, w.name AS workspace_name, w.timezone
FROM workspace_notifications n JOIN workspaces w ON w.id = n.workspace_id
WHERE n.workspace_id = $1
FOR UPDATE OF n SKIP LOCKED;

-- name: NewFailures :many
SELECT x.id, x.workflow_id, f.name AS workflow_name, x.error_code, x.finished_at::timestamptz AS finished_at,
       count(*) OVER ()::int AS total
FROM workflow_executions x JOIN workflows f ON f.id = x.workflow_id
WHERE x.workspace_id = $1 AND x.status = 'failed'
  AND x.finished_at > sqlc.arg(after)::timestamptz AND x.finished_at <= sqlc.arg(cutoff)::timestamptz
ORDER BY x.finished_at DESC, x.id DESC
LIMIT sqlc.arg(max_rows);

-- name: FailureRecipients :many
-- Administrators with a verified, active address.
SELECT u.email FROM workspace_members m JOIN users u ON u.id = m.user_id
WHERE m.workspace_id = $1 AND m.role = 'Administrator'
  AND u.email_verified_at IS NOT NULL AND u.disabled_at IS NULL AND u.deleted_at IS NULL
ORDER BY u.email;

-- name: AdvanceFailureCursor :exec
UPDATE workspace_notifications
SET failures_reported_until = greatest(failures_reported_until, sqlc.arg(cutoff)::timestamptz),
    last_sent_at = CASE WHEN sqlc.arg(sent)::bool THEN now() ELSE last_sent_at END
WHERE workspace_id = $1;
