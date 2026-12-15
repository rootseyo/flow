-- +goose Up
-- Inbound webhook triggers (ADR 0026). Only the SHA-256 of the URL token is
-- stored; the URL is shown once when it is created.
CREATE TABLE webhook_subscriptions (
    workflow_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    version integer NOT NULL,
    node_id text NOT NULL,
    token_hash bytea NOT NULL UNIQUE,
    token_hint text NOT NULL,
    activated_by uuid NOT NULL REFERENCES users(id),
    activated_at timestamptz NOT NULL DEFAULT now(),
    last_received_at timestamptz,
    FOREIGN KEY (workspace_id, workflow_id, version) REFERENCES workflow_versions(workspace_id, workflow_id, version)
);
CREATE INDEX webhook_subscriptions_workspace ON webhook_subscriptions(workspace_id);

-- +goose Down
DROP TABLE webhook_subscriptions;
