-- +goose Up
-- AI agents (ADR 0028): a provider API key, stored encrypted like connection
-- secrets, with a model choice. Workflow steps and test runs call the
-- provider; each call is recorded with its token usage and response.
CREATE TABLE ai_agents (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name text NOT NULL,
    provider text NOT NULL CHECK (provider IN ('anthropic', 'openai', 'gemini')),
    model text NOT NULL,
    system_prompt text NOT NULL DEFAULT '',
    key_ciphertext bytea NOT NULL,
    key_version integer NOT NULL,
    key_hint text NOT NULL,
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    last_test_at timestamptz,
    last_test_ok boolean,
    last_error text,
    UNIQUE (workspace_id, name)
);

CREATE TABLE ai_agent_calls (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    ai_agent_id uuid NOT NULL REFERENCES ai_agents(id) ON DELETE CASCADE,
    source text NOT NULL CHECK (source IN ('test', 'workflow')),
    execution_id uuid,
    node_id text,
    model text NOT NULL,
    prompt text NOT NULL,
    response text NOT NULL DEFAULT '',
    input_tokens integer NOT NULL DEFAULT 0,
    output_tokens integer NOT NULL DEFAULT 0,
    duration_ms integer NOT NULL DEFAULT 0,
    status text NOT NULL CHECK (status IN ('succeeded', 'failed')),
    error_code text,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ai_agent_calls_agent ON ai_agent_calls (ai_agent_id, created_at DESC);
CREATE INDEX ai_agent_calls_created ON ai_agent_calls (created_at);

-- Machine agents can be limited to premium workspaces
-- (BRIGHTFLOW_AGENTS_PLAN=premium).
ALTER TABLE workspaces ADD COLUMN plan text NOT NULL DEFAULT 'standard' CHECK (plan IN ('standard', 'premium'));

-- +goose Down
ALTER TABLE workspaces DROP COLUMN plan;
DROP TABLE ai_agent_calls;
DROP TABLE ai_agents;
