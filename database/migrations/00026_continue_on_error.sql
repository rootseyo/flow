-- +goose Up
-- A step that continues on error records its failure with the "error" branch (ADR 0025).
ALTER TABLE workflow_node_executions DROP CONSTRAINT workflow_node_executions_branch_check;
ALTER TABLE workflow_node_executions ADD CONSTRAINT workflow_node_executions_branch_check
    CHECK (branch IN ('', 'true', 'false', 'error'));

-- +goose Down
-- Handled failures become ordinary failed records again before the old check returns.
UPDATE workflow_node_executions SET branch = '' WHERE branch = 'error';
ALTER TABLE workflow_node_executions DROP CONSTRAINT workflow_node_executions_branch_check;
ALTER TABLE workflow_node_executions ADD CONSTRAINT workflow_node_executions_branch_check
    CHECK (branch IN ('', 'true', 'false'));
