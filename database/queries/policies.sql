-- Workspace rules set by Administrators (ADR 0030).

-- name: AgentTasksAdminOnly :one
SELECT agent_tasks_admin_only FROM workspaces WHERE id = $1;

-- name: SetAgentTasksAdminOnly :execrows
-- Returns 0 when the setting already has this value.
UPDATE workspaces SET agent_tasks_admin_only = $2 WHERE id = $1 AND agent_tasks_admin_only <> $2;
