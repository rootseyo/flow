-- +goose Up
CREATE TABLE agent_jobs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    execution_id uuid NOT NULL REFERENCES workflow_executions(id) ON DELETE CASCADE,
    node_id text NOT NULL,
    agent text NOT NULL,
    task text NOT NULL,
    requested_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    lease uuid,
    expires_at timestamptz NOT NULL DEFAULT clock_timestamp() + interval '5 minutes',
    result integer CHECK (result BETWEEN -3 AND 255),
    UNIQUE (execution_id, node_id)
);
CREATE INDEX agent_jobs_pending ON agent_jobs (agent, requested_at) WHERE lease IS NULL;
CREATE INDEX agent_jobs_inflight ON agent_jobs (agent, expires_at) WHERE lease IS NOT NULL AND result IS NULL;

-- +goose Down
DROP TABLE agent_jobs;
