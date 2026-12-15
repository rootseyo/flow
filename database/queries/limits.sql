-- Usage limits (ADR 0017).

-- name: LockWorkspaceForLimits :one
-- Serializes limit checks of one workspace without blocking foreign-key inserts.
SELECT id FROM workspaces WHERE id = $1 FOR NO KEY UPDATE;

-- name: CountWorkspaceConnections :one
SELECT count(*) FROM connections WHERE workspace_id = $1;

-- name: CountOtherActiveWorkflows :one
SELECT (SELECT count(*) FROM polling_subscriptions p WHERE p.workspace_id = @workspace_id AND p.workflow_id <> @workflow_id)
     + (SELECT count(*) FROM schedule_subscriptions s WHERE s.workspace_id = @workspace_id AND s.workflow_id <> @workflow_id)
     + (SELECT count(*) FROM webhook_subscriptions h WHERE h.workspace_id = @workspace_id AND h.workflow_id <> @workflow_id);

-- name: CountActiveWorkflows :one
SELECT (SELECT count(*) FROM polling_subscriptions p WHERE p.workspace_id = $1)
     + (SELECT count(*) FROM schedule_subscriptions s WHERE s.workspace_id = $1)
     + (SELECT count(*) FROM webhook_subscriptions h WHERE h.workspace_id = $1);

-- name: ReserveExecution :one
-- Counts one execution in the current month of the workspace time zone unless
-- the monthly limit (0 = unlimited) is reached; no row means the limit was reached.
INSERT INTO workspace_usage AS u (workspace_id, period, executions)
SELECT w.id, date_trunc('month', now() AT TIME ZONE w.timezone)::date, 1 FROM workspaces w WHERE w.id = @workspace_id
ON CONFLICT (workspace_id, period) DO UPDATE SET executions = u.executions + 1
WHERE @monthly_limit::integer <= 0 OR u.executions < @monthly_limit::integer
RETURNING u.executions;

-- name: MonthlyExecutions :one
SELECT coalesce((SELECT u.executions FROM workspace_usage u JOIN workspaces w ON w.id = u.workspace_id
  WHERE u.workspace_id = $1 AND u.period = date_trunc('month', now() AT TIME ZONE w.timezone)::date), 0)::integer;
