-- +goose Up
-- Agent jobs may now come from the Agents page as well as from workflows, and
-- carry either a named task or a shell command, plus the captured output.
ALTER TABLE agent_jobs
    ALTER COLUMN execution_id DROP NOT NULL,
    ALTER COLUMN node_id DROP NOT NULL,
    ALTER COLUMN task DROP NOT NULL,
    ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE,
    ADD COLUMN command text CHECK (length(command) BETWEEN 1 AND 4096),
    ADD COLUMN output text CHECK (length(output) <= 16384),
    ADD COLUMN requested_by uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN started_at timestamptz,
    ADD COLUMN finished_at timestamptz;
UPDATE agent_jobs job SET workspace_id = e.workspace_id
FROM workflow_executions e WHERE e.id = job.execution_id;
ALTER TABLE agent_jobs
    ALTER COLUMN workspace_id SET NOT NULL,
    ADD CONSTRAINT agent_jobs_work CHECK ((task IS NULL) <> (command IS NULL)),
    ADD CONSTRAINT agent_jobs_origin CHECK ((execution_id IS NULL) = (node_id IS NULL));
CREATE INDEX agent_jobs_history ON agent_jobs (workspace_id, agent, requested_at DESC);

-- Whether the agent host allows remote shell commands, as the agent reports it.
ALTER TABLE agent_presence
    ADD COLUMN commands boolean NOT NULL DEFAULT false,
    ADD COLUMN version text NOT NULL DEFAULT '' CHECK (length(version) <= 64);

-- +goose Down
ALTER TABLE agent_presence DROP COLUMN version, DROP COLUMN commands;
DELETE FROM agent_jobs WHERE execution_id IS NULL OR command IS NOT NULL;
DROP INDEX agent_jobs_history;
ALTER TABLE agent_jobs
    DROP CONSTRAINT agent_jobs_origin,
    DROP CONSTRAINT agent_jobs_work,
    DROP COLUMN finished_at,
    DROP COLUMN started_at,
    DROP COLUMN requested_by,
    DROP COLUMN output,
    DROP COLUMN command,
    DROP COLUMN workspace_id,
    ALTER COLUMN task SET NOT NULL,
    ALTER COLUMN node_id SET NOT NULL,
    ALTER COLUMN execution_id SET NOT NULL;
