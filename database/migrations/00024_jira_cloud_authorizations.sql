-- +goose Up
CREATE TABLE jira_cloud_authorizations (
    id uuid PRIMARY KEY,
    state_hash bytea UNIQUE,
    binding_hash bytea NOT NULL UNIQUE,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    ciphertext bytea,
    expires_at timestamptz NOT NULL DEFAULT now() + interval '10 minutes'
);
CREATE INDEX jira_cloud_authorizations_expiry ON jira_cloud_authorizations (expires_at);

-- +goose Down
DROP TABLE jira_cloud_authorizations;
