-- +goose Up
ALTER TABLE workflow_versions ADD COLUMN layout json NOT NULL DEFAULT '{}';

-- One shared draft per workflow. Drafts may be invalid; publishing validates them.
CREATE TABLE workflow_drafts (
    workspace_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    definition json NOT NULL,
    layout json NOT NULL,
    base_version integer NOT NULL CHECK (base_version > 0),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_by uuid NOT NULL REFERENCES users(id),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, workflow_id),
    FOREIGN KEY (workspace_id, workflow_id) REFERENCES workflows(workspace_id, id)
);

CREATE INDEX workflow_executions_recent ON workflow_executions(workspace_id, workflow_id, created_at DESC, id DESC);

-- +goose Down
DROP INDEX workflow_executions_recent;
DROP TABLE workflow_drafts;
ALTER TABLE workflow_versions DROP COLUMN layout;
