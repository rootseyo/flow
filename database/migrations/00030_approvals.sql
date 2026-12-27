-- +goose Up
-- Requests for a person's decision made by core.approval steps (ADR 0029).
-- The text is what the approver saw; it is rendered once and never changes.
-- An empty approver list means every Administrator of the workspace.
CREATE TABLE workflow_approvals (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    execution_id uuid NOT NULL REFERENCES workflow_executions(id) ON DELETE CASCADE,
    node_id text NOT NULL,
    title text NOT NULL,
    message text NOT NULL,
    approver_ids uuid[] NOT NULL DEFAULT '{}',
    allow_requester boolean NOT NULL,
    state text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'approved', 'rejected', 'expired')),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    -- No cascade: a deleted account that decided something is anonymised (ADR 0019).
    decided_by uuid REFERENCES users(id),
    decided_at timestamptz,
    comment text NOT NULL DEFAULT '',
    UNIQUE (execution_id, node_id),
    CHECK ((state IN ('approved', 'rejected')) = (decided_by IS NOT NULL AND decided_at IS NOT NULL))
);
CREATE INDEX workflow_approvals_open ON workflow_approvals (workspace_id, expires_at) WHERE state = 'open';
CREATE INDEX workflow_approvals_decided ON workflow_approvals (workspace_id, decided_at DESC) WHERE decided_at IS NOT NULL;

ALTER TABLE workflow_node_executions DROP CONSTRAINT workflow_node_executions_branch_check;
ALTER TABLE workflow_node_executions ADD CONSTRAINT workflow_node_executions_branch_check
    CHECK (branch IN ('', 'true', 'false', 'error', 'approved', 'rejected'));

-- Visits that only found the external job still running. They do not count
-- towards the limit of attempts.
ALTER TABLE workflow_action_attempts ADD COLUMN waits integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE workflow_action_attempts DROP COLUMN waits;
UPDATE workflow_node_executions SET branch = '' WHERE branch IN ('approved', 'rejected');
ALTER TABLE workflow_node_executions DROP CONSTRAINT workflow_node_executions_branch_check;
ALTER TABLE workflow_node_executions ADD CONSTRAINT workflow_node_executions_branch_check
    CHECK (branch IN ('', 'true', 'false', 'error'));
DROP TABLE workflow_approvals;
