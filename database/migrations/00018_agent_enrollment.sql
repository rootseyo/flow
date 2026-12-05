-- +goose Up
CREATE TABLE agent_registrations (
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name text NOT NULL,
    digest bytea NOT NULL UNIQUE CHECK (length(digest) = 32),
    tasks text[] NOT NULL,
    PRIMARY KEY (workspace_id, name)
);
CREATE TABLE agent_presence (
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name text NOT NULL,
    digest bytea NOT NULL,
    last_seen timestamptz NOT NULL,
    platform text NOT NULL,
    architecture text NOT NULL,
    PRIMARY KEY (workspace_id, name)
);
ALTER TABLE agent_jobs ADD COLUMN credential_digest bytea;

-- +goose Down
ALTER TABLE agent_jobs DROP COLUMN credential_digest;
DROP TABLE agent_presence, agent_registrations;
