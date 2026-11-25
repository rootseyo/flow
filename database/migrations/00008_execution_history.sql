-- +goose Up
-- Workspace-wide execution history, newest first, optionally filtered by status.
CREATE INDEX workflow_executions_workspace ON workflow_executions(workspace_id, created_at DESC, id DESC);
CREATE INDEX workflow_executions_workspace_status ON workflow_executions(workspace_id, status, created_at DESC, id DESC);
-- event_id is cleared when retention removes the event, so the trigger kind is kept separately.
ALTER TABLE workflow_executions ADD COLUMN trigger_kind text NOT NULL DEFAULT 'manual' CHECK (trigger_kind IN ('manual', 'event'));
UPDATE workflow_executions SET trigger_kind = 'event' WHERE event_id IS NOT NULL;

-- +goose Down
ALTER TABLE workflow_executions DROP COLUMN trigger_kind;
DROP INDEX workflow_executions_workspace_status;
DROP INDEX workflow_executions_workspace;
