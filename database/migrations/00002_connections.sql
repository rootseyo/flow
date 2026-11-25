-- +goose Up
CREATE TABLE connections (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id),
    name text NOT NULL,
    auth_type text NOT NULL CHECK (auth_type IN ('api_token','scoped_token','service_account')),
    site text NOT NULL DEFAULT '',
    cloud_id text NOT NULL DEFAULT '',
    email text NOT NULL DEFAULT '',
    revision bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, name)
);
CREATE TABLE credentials (
    connection_id uuid PRIMARY KEY REFERENCES connections(id) ON DELETE CASCADE,
    key_version integer NOT NULL CHECK (key_version > 0),
    ciphertext bytea NOT NULL
);
CREATE TABLE connection_metadata (
    connection_id uuid NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
    resource text NOT NULL,
    cache_key text NOT NULL,
    value jsonb NOT NULL,
    refreshed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (connection_id, resource, cache_key)
);
ALTER TABLE audit_logs ADD COLUMN resource_id uuid;

-- +goose Down
ALTER TABLE audit_logs DROP COLUMN resource_id;
DROP TABLE connection_metadata, credentials, connections;
