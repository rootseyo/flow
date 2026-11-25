-- +goose Up
CREATE TABLE workflows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    latest_version integer NOT NULL DEFAULT 1 CHECK (latest_version > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id)
);
CREATE INDEX workflows_workspace_page ON workflows(workspace_id, id);

CREATE TABLE workflow_versions (
    workspace_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    definition json NOT NULL,
    published_by uuid NOT NULL REFERENCES users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, workflow_id, version),
    FOREIGN KEY (workspace_id, workflow_id) REFERENCES workflows(workspace_id, id)
);

CREATE TABLE workflow_executions (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    version integer NOT NULL,
    requested_by uuid NOT NULL REFERENCES users(id),
    job_id bigint NOT NULL UNIQUE,
    input json NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
    next_node integer NOT NULL DEFAULT 0 CHECK (next_node >= 0),
    error_code text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    FOREIGN KEY (workspace_id, workflow_id, version) REFERENCES workflow_versions(workspace_id, workflow_id, version)
);

CREATE TABLE workflow_node_executions (
    execution_id uuid NOT NULL REFERENCES workflow_executions(id),
    position integer NOT NULL CHECK (position >= 0),
    node_id text NOT NULL,
    status text NOT NULL CHECK (status IN ('succeeded', 'failed', 'skipped')),
    output json,
    branch text NOT NULL DEFAULT '' CHECK (branch IN ('', 'true', 'false')),
    error_code text NOT NULL DEFAULT '',
    started_at timestamptz,
    finished_at timestamptz NOT NULL,
    PRIMARY KEY (execution_id, position),
    UNIQUE (execution_id, node_id)
);

-- +goose Down
DROP TABLE workflow_node_executions, workflow_executions, workflow_versions, workflows;
