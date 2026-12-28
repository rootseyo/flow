-- name: CreateWorkflow :one
INSERT INTO workflows (workspace_id, name)
VALUES ($1, $2) RETURNING *;

-- name: ListWorkflows :many
SELECT w.id, w.name, w.latest_version, w.created_at,
    coalesce(s.version, p.version, h.version, 0)::int AS active_version,
    CASE WHEN s.workflow_id IS NOT NULL THEN 'schedule' WHEN p.workflow_id IS NOT NULL THEN 'polling'
         WHEN h.workflow_id IS NOT NULL THEN 'webhook' ELSE '' END::text AS trigger_kind,
    coalesce(x.id::text, '')::text AS last_execution_id, coalesce(x.status, '')::text AS last_execution_status, x.created_at AS last_execution_at,
    (coalesce(x.status, '') = 'running' AND EXISTS (SELECT 1 FROM workflow_approvals a WHERE a.execution_id = x.id AND a.state = 'open'))::bool AS last_execution_waiting,
    s.next_run_at, r.runs AS runs_24h, r.failed AS failed_24h,
    coalesce(st.type, '')::text AS start_type, coalesce(st.cron, '')::text AS start_cron, coalesce(st.zone, '')::text AS start_time_zone
FROM workflows w
LEFT JOIN schedule_subscriptions s ON s.workspace_id = w.workspace_id AND s.workflow_id = w.id
LEFT JOIN polling_subscriptions p ON p.workspace_id = w.workspace_id AND p.workflow_id = w.id
LEFT JOIN webhook_subscriptions h ON h.workspace_id = w.workspace_id AND h.workflow_id = w.id
LEFT JOIN LATERAL (
    SELECT e.id, e.status, e.created_at FROM workflow_executions e
    WHERE e.workspace_id = w.workspace_id AND e.workflow_id = w.id
    ORDER BY e.created_at DESC, e.id DESC LIMIT 1) x ON true
CROSS JOIN LATERAL (
    SELECT count(*)::int AS runs, (count(*) FILTER (WHERE e.status = 'failed'))::int AS failed FROM workflow_executions e
    WHERE e.workspace_id = w.workspace_id AND e.workflow_id = w.id AND e.created_at > now() - interval '24 hours') r
-- The trigger node of the active version, or of the latest version when inactive.
LEFT JOIN workflow_versions v ON v.workspace_id = w.workspace_id AND v.workflow_id = w.id
    AND v.version = coalesce(s.version, p.version, h.version, w.latest_version)
LEFT JOIN LATERAL (
    SELECT n->>'type' AS type, n->'config'->>'cron' AS cron, n->'config'->>'timeZone' AS zone
    FROM json_array_elements(v.definition->'nodes') n
    WHERE n->>'type' IN ('core.trigger', 'core.schedule', 'core.webhook') OR n->>'type' LIKE '%.trigger'
    LIMIT 1) st ON true
WHERE w.workspace_id = $1
  AND (sqlc.narg(q)::text IS NULL OR w.name ILIKE '%' || sqlc.narg(q)::text || '%' ESCAPE '\')
  AND (sqlc.narg(after_name)::text IS NULL OR (lower(w.name), w.id) > (sqlc.narg(after_name)::text, sqlc.narg(after_id)::uuid))
ORDER BY lower(w.name), w.id
LIMIT 51;

-- name: RenameWorkflow :one
UPDATE workflows SET name = $3 WHERE workspace_id = $1 AND id = $2 RETURNING *;

-- name: GetWorkflow :one
SELECT * FROM workflows WHERE workspace_id = $1 AND id = $2;

-- name: LockLatestVersion :one
-- Keeps a new version from being published until the caller has committed.
SELECT latest_version FROM workflows WHERE workspace_id = $1 AND id = $2 FOR SHARE;

-- name: AdvanceWorkflowVersion :one
UPDATE workflows SET latest_version = latest_version + 1
WHERE workspace_id = $1 AND id = $2 AND latest_version = sqlc.arg(base_version)
RETURNING latest_version;

-- name: PublishWorkflowVersion :one
INSERT INTO workflow_versions (workspace_id, workflow_id, version, definition, layout, published_by, admin_published)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: GetWorkflowVersion :one
SELECT * FROM workflow_versions WHERE workspace_id = $1 AND workflow_id = $2 AND version = $3;

-- name: CreateWorkflowExecution :one
INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: GetWorkflowExecution :one
SELECT * FROM workflow_executions WHERE workspace_id = $1 AND id = $2;

-- name: LockWorkflowExecution :one
SELECT * FROM workflow_executions WHERE id = $1 AND job_id = $2 FOR UPDATE;

-- name: ListWorkflowNodeExecutions :many
SELECT * FROM workflow_node_executions WHERE execution_id = $1 ORDER BY position;

-- name: SaveWorkflowNodeExecution :exec
INSERT INTO workflow_node_executions
    (execution_id, position, node_id, status, output, branch, error_code, started_at, finished_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: AdvanceWorkflowExecution :exec
UPDATE workflow_executions
SET next_node = next_node + 1,
    status = sqlc.arg(new_status)::text,
    error_code = $2,
    started_at = coalesce(started_at, $3),
    finished_at = CASE WHEN sqlc.arg(new_status)::text IN ('succeeded', 'failed') THEN sqlc.arg(step_finished_at)::timestamptz ELSE NULL END
WHERE id = $1;

-- name: InterruptWorkflowExecution :exec
UPDATE workflow_executions
SET status = 'failed', error_code = 'execution_interrupted', finished_at = now()
WHERE workspace_id = $1 AND id = $2 AND status IN ('queued', 'running');

-- name: GetLatestWorkflowVersion :one
SELECT v.* FROM workflow_versions v
JOIN workflows w ON w.workspace_id = v.workspace_id AND w.id = v.workflow_id AND w.latest_version = v.version
WHERE w.workspace_id = $1 AND w.id = $2;

-- name: GetWorkflowDraft :one
SELECT * FROM workflow_drafts WHERE workspace_id = $1 AND workflow_id = $2;

-- name: InsertWorkflowDraft :one
INSERT INTO workflow_drafts (workspace_id, workflow_id, definition, layout, base_version, updated_by)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING RETURNING *;

-- name: UpdateWorkflowDraft :one
UPDATE workflow_drafts
SET definition = $3, layout = $4, base_version = $5, updated_by = $6, revision = revision + 1, updated_at = now()
WHERE workspace_id = $1 AND workflow_id = $2 AND revision = sqlc.arg(expected_revision)
RETURNING *;

-- name: DeleteWorkflowDraft :execrows
DELETE FROM workflow_drafts
WHERE workspace_id = $1 AND workflow_id = $2 AND revision = sqlc.arg(expected_revision);

-- name: ListWorkflowExecutions :many
SELECT sqlc.embed(x), (x.status = 'running' AND EXISTS (SELECT 1 FROM workflow_approvals a WHERE a.execution_id = x.id AND a.state = 'open'))::bool AS waiting_approval
FROM workflow_executions x WHERE x.workspace_id = $1 AND x.workflow_id = $2
ORDER BY x.created_at DESC, x.id DESC LIMIT 20;

-- name: CreateEventExecution :one
INSERT INTO workflow_executions (id, workspace_id, workflow_id, version, requested_by, job_id, input, event_id, trigger_kind)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'event') RETURNING *;

-- name: GetActionAttempt :one
SELECT * FROM workflow_action_attempts WHERE execution_id = $1 AND position = $2;

-- name: CreateActionAttempt :one
INSERT INTO workflow_action_attempts (execution_id, position, node_id, idempotency_key, request)
VALUES ($1, $2, $3, $4, $5) RETURNING *;

-- name: BeginActionAttempt :one
UPDATE workflow_action_attempts SET attempts = attempts + 1, updated_at = now()
WHERE execution_id = $1 AND position = $2 RETURNING attempts, waits;

-- name: RecordActionWait :exec
-- The visit found the external job still running. It proves that checking works
-- again, so earlier errors no longer count towards the limit: a step may wait
-- for weeks. waits is the number of attempts up to the last such visit.
UPDATE workflow_action_attempts SET waits = attempts, state = 'pending', last_error = $3, updated_at = now()
WHERE execution_id = $1 AND position = $2;

-- name: RecordActionOutcome :exec
UPDATE workflow_action_attempts SET state = $3, last_error = $4, response = $5, updated_at = now()
WHERE execution_id = $1 AND position = $2;

-- name: ListWorkspaceExecutions :many
SELECT x.id, x.workflow_id, w.name AS workflow_name, x.version, x.status, x.error_code,
    x.created_at, x.started_at, x.finished_at, x.trigger_kind,
    (x.status = 'running' AND EXISTS (SELECT 1 FROM workflow_approvals a WHERE a.execution_id = x.id AND a.state = 'open'))::bool AS waiting_approval,
    coalesce(e.connector, '')::text AS trigger_connector, coalesce(e.type, '')::text AS trigger_type,
    coalesce(e.resource_key, '')::text AS trigger_resource,
    coalesce((SELECT n.node_id FROM workflow_node_executions n
        WHERE n.execution_id = x.id AND n.status = 'failed' AND COALESCE(n.branch, '') <> 'error' ORDER BY n.position LIMIT 1), '')::text AS failed_node
FROM workflow_executions x
JOIN workflows w ON w.workspace_id = x.workspace_id AND w.id = x.workflow_id
LEFT JOIN normalized_events e ON e.id = x.event_id
WHERE x.workspace_id = $1
  AND (sqlc.narg(status)::text IS NULL OR x.status = sqlc.narg(status)::text)
  AND (sqlc.narg(workflow_id)::uuid IS NULL OR x.workflow_id = sqlc.narg(workflow_id)::uuid)
  AND (sqlc.narg(before_created)::timestamptz IS NULL
       OR (x.created_at, x.id) < (sqlc.narg(before_created)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY x.created_at DESC, x.id DESC
LIMIT 51;

-- name: LatestEventInput :one
-- The input of the workflow's most recent run started by an event.
SELECT id, input, created_at FROM workflow_executions
WHERE workspace_id = $1 AND workflow_id = $2 AND event_id IS NOT NULL
ORDER BY created_at DESC, id DESC LIMIT 1;

-- Deleting a workflow, in foreign-key order. Queued jobs for deleted executions finish as no-ops.

-- name: LockWorkflow :one
SELECT name FROM workflows WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: DeleteWorkflowTriggers :many
-- Returns the polling streams whose interval must be recomputed.
WITH s AS (DELETE FROM schedule_subscriptions WHERE schedule_subscriptions.workspace_id = $1 AND schedule_subscriptions.workflow_id = $2),
     h AS (DELETE FROM webhook_subscriptions WHERE webhook_subscriptions.workspace_id = $1 AND webhook_subscriptions.workflow_id = $2)
DELETE FROM polling_subscriptions WHERE polling_subscriptions.workspace_id = $1 AND polling_subscriptions.workflow_id = $2
RETURNING stream_id;

-- name: LockWorkflowVersions :exec
-- Holds back new runs, whose foreign key needs these rows, until the
-- transaction ends.
SELECT version FROM workflow_versions WHERE workspace_id = $1 AND workflow_id = $2 ORDER BY version FOR UPDATE;

-- name: HasAccountableRuns :one
-- Whether a run reached a step that is not one of the given ordinary types, or
-- still may because it has not ended.
SELECT EXISTS (
    SELECT 1 FROM workflow_executions x
    JOIN workflow_versions v ON v.workspace_id = x.workspace_id AND v.workflow_id = x.workflow_id AND v.version = x.version
    CROSS JOIN LATERAL json_array_elements(v.definition->'nodes') node
    WHERE x.workspace_id = $1 AND x.workflow_id = $2
      AND node->>'type' <> ALL (sqlc.arg(ordinary_types)::text[])
      AND (x.status IN ('queued', 'running')
           OR EXISTS (SELECT 1 FROM workflow_action_attempts t WHERE t.execution_id = x.id AND t.node_id = node->>'id')));

-- name: AuditWorkflowDeleted :exec
-- The name is kept here because nothing else holds it afterwards.
INSERT INTO audit_logs (workspace_id, actor_id, action, resource_id, detail)
VALUES ($1, $2, 'workflow.deleted', $3, json_build_object('name', sqlc.arg(name)::text));

-- name: DeleteWorkflowExecutionDetails :exec
WITH d AS (DELETE FROM event_deliveries WHERE event_deliveries.workflow_id = sqlc.arg(workflow_id)::uuid),
     a AS (DELETE FROM workflow_action_attempts WHERE execution_id IN (
        SELECT id FROM workflow_executions x WHERE x.workspace_id = sqlc.arg(workspace_id)::uuid AND x.workflow_id = sqlc.arg(workflow_id)::uuid))
DELETE FROM workflow_node_executions WHERE execution_id IN (
    SELECT id FROM workflow_executions x WHERE x.workspace_id = sqlc.arg(workspace_id)::uuid AND x.workflow_id = sqlc.arg(workflow_id)::uuid);

-- name: DeleteWorkflowExecutions :exec
DELETE FROM workflow_executions WHERE workspace_id = $1 AND workflow_id = $2;

-- name: DeleteWorkflowDefinitions :exec
WITH d AS (DELETE FROM workflow_drafts WHERE workflow_drafts.workspace_id = $1 AND workflow_drafts.workflow_id = $2)
DELETE FROM workflow_versions WHERE workflow_versions.workspace_id = $1 AND workflow_versions.workflow_id = $2;

-- name: DeleteWorkflowRow :exec
DELETE FROM workflows WHERE workspace_id = $1 AND id = $2;
