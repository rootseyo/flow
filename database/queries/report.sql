-- Approval and execution report (ADR 0031).

-- name: ReportSteps :many
-- Steps that asked a person or acted outside BrightFlow, of runs created in
-- [since, until), oldest first. The step's settings come from the published
-- version; only the job knows which agent took a step addressed to a label.
SELECT x.id AS execution_id, x.created_at AS started_at, x.finished_at AS run_finished_at, x.status AS run_status, x.trigger_kind, x.version,
    w.name AS workflow_name, t.position, t.node_id, t.created_at AS requested_at,
    (r.deleted_at IS NOT NULL)::bool AS requester_deleted, coalesce(nullif(r.name, ''), r.email)::text AS requester,
    coalesce(e.connector, '')::text AS trigger_connector, coalesce(e.resource_key, '')::text AS trigger_resource,
    coalesce(c.node->>'type', '')::text AS node_type,
    coalesce(c.node->'config'->>'task', c.node->'config'->>'command', '')::text AS task,
    coalesce(j.agent, c.node->'config'->>'agent', c.node->'config'->>'label', '')::text AS target,
    coalesce(a.state, '')::text AS approval_state, coalesce(a.title, '')::text AS title, coalesce(a.message, '')::text AS message,
    coalesce(a.comment, '')::text AS comment, a.decided_at,
    (d.deleted_at IS NOT NULL)::bool AS decider_deleted, coalesce(nullif(d.name, ''), d.email, '')::text AS decider,
    coalesce(n.status, '')::text AS step_status, coalesce(n.error_code, '')::text AS error_code, n.finished_at,
    -- A handled failure keeps its output below "detail".
    (CASE WHEN c.node->>'type' = 'agent.run' THEN coalesce(n.output->>'exitCode', n.output->'detail'->>'exitCode', '') ELSE '' END)::text AS exit_code
FROM workflow_executions x
JOIN workflows w ON w.workspace_id = x.workspace_id AND w.id = x.workflow_id
JOIN workflow_versions v ON v.workspace_id = x.workspace_id AND v.workflow_id = x.workflow_id AND v.version = x.version
JOIN users r ON r.id = x.requested_by
JOIN workflow_action_attempts t ON t.execution_id = x.id
LEFT JOIN LATERAL (SELECT node FROM json_array_elements(v.definition->'nodes') node WHERE node->>'id' = t.node_id LIMIT 1) c ON true
LEFT JOIN workflow_approvals a ON a.execution_id = x.id AND a.node_id = t.node_id
LEFT JOIN users d ON d.id = a.decided_by
LEFT JOIN agent_jobs j ON j.execution_id = x.id AND j.node_id = t.node_id
LEFT JOIN workflow_node_executions n ON n.execution_id = x.id AND n.position = t.position
LEFT JOIN normalized_events e ON e.id = x.event_id
WHERE x.workspace_id = $1 AND x.created_at >= sqlc.arg(since)::timestamptz AND x.created_at < sqlc.arg(until)::timestamptz
  AND (x.created_at, x.id, t.position) > (sqlc.arg(after_created)::timestamptz, sqlc.arg(after_id)::uuid, sqlc.arg(after_position)::int)
ORDER BY x.created_at, x.id, t.position LIMIT sqlc.arg(max_rows);
