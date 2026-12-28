-- +goose Up
-- Workspace rule: only Administrators publish workflows with agent steps (ADR 0030).
ALTER TABLE workspaces ADD COLUMN agent_tasks_admin_only boolean NOT NULL DEFAULT false;

-- Whether an Administrator published the version. Kept with the version because
-- the publisher's role can change later.
ALTER TABLE workflow_versions ADD COLUMN admin_published boolean NOT NULL DEFAULT false;
-- The role at that time was not recorded, so existing versions use today's.
UPDATE workflow_versions v SET admin_published = true
FROM workspace_members m
WHERE m.workspace_id = v.workspace_id AND m.user_id = v.published_by AND m.role = 'Administrator';

-- +goose Down
ALTER TABLE workflow_versions DROP COLUMN admin_published;
ALTER TABLE workspaces DROP COLUMN agent_tasks_admin_only;
